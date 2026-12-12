package app

import (
	"bytes"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var (
	ttIframeTagRe = regexp.MustCompile(`(?is)<iframe\b[^>]*\btitle="Prompts"[^>]*>`)
	ttFormTagRe   = regexp.MustCompile(`(?is)<form\b[^>]*\bdata-prompt-add\b[^>]*>`)
	ttAPIPathRe   = regexp.MustCompile(`fetch\('(/api/prompts/add)'`)
	ttInputRe     = regexp.MustCompile(`(?is)<input\b[^>]*\bname="([^"]+)"[^>]*>`)
	ttAreaRe      = regexp.MustCompile(`(?is)<textarea\b[^>]*\bname="([^"]+)"[^>]*>`)
	ttAttrRe      = regexp.MustCompile(`(?i)\b([a-z-]+)\s*=\s*"([^"]*)"`)
)

func ttDo(t *testing.T, h http.Handler, method, path string, body io.Reader, ctype string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, body)
	req.Host = "127.0.0.1:8791"
	req.Header.Set("Origin", "http://"+req.Host)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func ttAttr(tag, want string) string {
	for _, m := range ttAttrRe.FindAllStringSubmatch(tag, -1) {
		if strings.EqualFold(m[1], want) {
			return html.UnescapeString(m[2])
		}
	}
	return ""
}

func ttNoLeak(t *testing.T, stage, body, canary string) {
	t.Helper()
	if strings.Contains(body, canary) {
		t.Errorf("%s leaked the stored key canary", stage)
	}
}

// TestTaskTrackingE2EContract drives the PROMPTS/TASK board from the home page's
// lazy sheet iframe through the JSON add route, the task list API and the
// rendered sheet. It runs entirely in-process with a temp HOME and state.
func TestTaskTrackingE2EContract(t *testing.T) {
	const canary = "TT-CANARY-DO-NOT-RENDER"
	const taskName = "TT-E2E-TASK"
	const taskText = "keep this task on the board"

	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "")
	routerReset()
	t.Cleanup(routerReset)
	if err := saveKey("Evren System One", canary); err != nil {
		t.Fatalf("seed fake key canary: %v", err)
	}
	h := NewDashboardHandler()

	home := ttDo(t, h, http.MethodGet, "/", nil, "")
	if home.Code != http.StatusOK {
		t.Fatalf("GET / = %d (body %q)", home.Code, home.Body.String())
	}
	ttNoLeak(t, "home", home.Body.String(), canary)

	iframe := ttIframeTagRe.FindString(home.Body.String())
	if iframe == "" {
		t.Fatal("home has no PROMPTS sheet iframe")
	}
	if got := ttAttr(iframe, "src"); got != "about:blank" {
		t.Fatalf("iframe src = %q, want about:blank", got)
	}
	dataSrc := ttAttr(iframe, "data-src")
	if dataSrc == "" {
		t.Fatal("PROMPTS iframe has no data-src")
	}
	u, err := url.Parse(dataSrc)
	if err != nil || u.Path == "" {
		t.Fatalf("bad sheet data-src %q: %v", dataSrc, err)
	}
	sheetPath := u.RequestURI()

	sheet := ttDo(t, h, http.MethodGet, sheetPath, nil, "")
	if sheet.Code != http.StatusOK {
		t.Fatalf("GET %s = %d (body %q)", sheetPath, sheet.Code, sheet.Body.String())
	}
	ttNoLeak(t, "sheet", sheet.Body.String(), canary)

	formTag := ttFormTagRe.FindString(sheet.Body.String())
	if formTag == "" {
		t.Fatal("sheet has no task add form")
	}
	if got := ttAttr(formTag, "action"); got != "/ui/prompts/add" {
		t.Fatalf("task form action = %q, want /ui/prompts/add", got)
	}
	offset := strings.Index(sheet.Body.String(), formTag) + len(formTag)
	formBody := sheet.Body.String()[offset:]
	if end := strings.Index(formBody, "</form>"); end >= 0 {
		formBody = formBody[:end]
	}
	nameField := ttInputRe.FindStringSubmatch(formBody)
	textField := ttAreaRe.FindStringSubmatch(formBody)
	if len(nameField) != 2 || nameField[1] != "name" {
		t.Fatalf("task name field = %v, want name", nameField)
	}
	if len(textField) != 2 || textField[1] != "text" {
		t.Fatalf("task text field = %v, want text", textField)
	}
	apiPath := ttAPIPathRe.FindStringSubmatch(sheet.Body.String())
	if len(apiPath) != 2 {
		t.Fatal("task form has no JSON add route")
	}

	payload, err := json.Marshal(map[string]string{nameField[1]: taskName, textField[1]: taskText})
	if err != nil {
		t.Fatal(err)
	}
	added := ttDo(t, h, http.MethodPost, apiPath[1], bytes.NewReader(payload), "application/json")
	if added.Code != http.StatusOK {
		t.Fatalf("POST %s = %d (body %q)", apiPath[1], added.Code, added.Body.String())
	}
	var ack struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(added.Body.Bytes(), &ack); err != nil || !ack.OK {
		t.Fatalf("POST %s response = %q (err %v)", apiPath[1], added.Body.String(), err)
	}

	list := ttDo(t, h, http.MethodGet, "/api/prompts", nil, "")
	if list.Code != http.StatusOK {
		t.Fatalf("GET /api/prompts = %d (body %q)", list.Code, list.Body.String())
	}
	ttNoLeak(t, "task list API", list.Body.String(), canary)
	var tasks []Prompt
	if err := json.Unmarshal(list.Body.Bytes(), &tasks); err != nil {
		t.Fatalf("decode /api/prompts: %v (body %q)", err, list.Body.String())
	}
	found := false
	for _, task := range tasks {
		if task.Name == taskName && task.Text == taskText {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("GET /api/prompts missing %q/%q: %s", taskName, taskText, list.Body.String())
	}

	rendered := ttDo(t, h, http.MethodGet, sheetPath, nil, "")
	if rendered.Code != http.StatusOK {
		t.Fatalf("GET %s after save = %d (body %q)", sheetPath, rendered.Code, rendered.Body.String())
	}
	itemRe := regexp.MustCompile(`(?s)<span class="item-name">` + regexp.QuoteMeta(taskName) + `</span>`)
	if !itemRe.MatchString(rendered.Body.String()) {
		t.Fatalf("rendered sheet missing saved task %q", taskName)
	}
	ttNoLeak(t, "rendered sheet", rendered.Body.String(), canary)

	providers := ttDo(t, h, http.MethodGet, "/api/providers", nil, "")
	if providers.Code != http.StatusOK {
		t.Fatalf("GET /api/providers = %d", providers.Code)
	}
	ttNoLeak(t, "providers API", providers.Body.String(), canary)
}
