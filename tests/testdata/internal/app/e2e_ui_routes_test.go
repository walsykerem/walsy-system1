package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// uir_ helpers: this file owns /ui/* route end-to-end tests only.
func uirHandler(t *testing.T) (http.Handler, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return NewDashboardHandler(), home
}

func uirForm(t *testing.T, h http.Handler, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := dashRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func uirGet(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, dashRequest(http.MethodGet, path, nil))
	return rec
}

// uirMsg decodes the msg query parameter a 303 redirect carries.
func uirMsg(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	loc := rec.Header().Get("Location")
	if loc == "" {
		return ""
	}
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("bad Location %q: %v", loc, err)
	}
	return u.Query().Get("msg")
}

// uirRedirect asserts a 303 whose msg is exactly want.
func uirRedirect(t *testing.T, rec *httptest.ResponseRecorder, want string) string {
	t.Helper()
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 (body %q)", rec.Code, rec.Body.String())
	}
	if got := uirMsg(t, rec); got != want {
		t.Fatalf("msg = %q, want %q (Location %q)", got, want, rec.Header().Get("Location"))
	}
	return rec.Header().Get("Location")
}

// uirPage asserts a 200 HTML page carrying an exact banner string.
// uirRedirectAny accepts any of the listed refusal texts: a degraded state can
// be reported by whichever read fails first.
func uirRedirectAny(t *testing.T, rec *httptest.ResponseRecorder, want ...string) {
	t.Helper()
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 (body %q)", rec.Code, rec.Body.String())
	}
	got := uirMsg(t, rec)
	for _, w := range want {
		if got == w {
			return
		}
	}
	t.Fatalf("msg = %q, want one of %q", got, want)
}

func uirPage(t *testing.T, rec *httptest.ResponseRecorder, want string) string {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, want) {
		t.Fatalf("page missing %q", want)
	}
	return body
}

func uirStateDir(t *testing.T, home string) string {
	t.Helper()
	return filepath.Join(home, ".walsy-system1")
}

func uirRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// uirSeedCombo writes the persisted combo file directly so a test can start from
// a weighted ordering the UI itself never produces.
func uirSeedCombo(t *testing.T, home, body string) {
	t.Helper()
	if err := os.MkdirAll(uirStateDir(t, home), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uirStateDir(t, home), "combo.txt"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

// uirLoopback starts a loopback upstream the key test and combo run may probe.
func uirLoopback(t *testing.T, code int) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
	}))
	t.Cleanup(s.Close)
	return s
}

// uirDeadLoopback reserves a loopback port and closes it so probes fail fast
// without ever leaving the machine.
func uirDeadLoopback(t *testing.T) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	u := s.URL
	s.Close()
	return u
}

// --- toast plumbing -------------------------------------------------------

func TestUirMsgMsClampAndRender(t *testing.T) {
	h, _ := uirHandler(t)
	cases := map[string]string{
		"6000":  "6000",
		"abc":   "6000",
		"":      "6000",
		"10":    "1000",
		"30001": "30000",
		"20000": "20000",
	}
	for raw, want := range cases {
		path := "/?msg=KEY+ADDED"
		if raw != "" {
			path += "&ms=" + raw
		}
		body := uirPage(t, uirGet(t, h, path), "KEY ADDED")
		if got := "style=\"--ms:" + want + "ms\""; !strings.Contains(body, got) {
			t.Fatalf("ms=%q: body missing %s", raw, got)
		}
	}

	// A write message in a sheet must post the refresh to the parent document;
	// a refusal must not, or the toast would vanish with the reload.
	add := uirGet(t, h, "/ui/combo/add/sheet?msg=MODEL+ADDED&ms=2000")
	body := uirPage(t, add, "MODEL ADDED")
	if !strings.Contains(body, "postMessage('walsy-refresh") {
		t.Fatal("sheet write toast must refresh the parent")
	}
	if !strings.Contains(body, "toast-ok") || !strings.Contains(body, "style=\"--ms:2000ms\"") {
		t.Fatal("write toast must be toast-ok with the requested lifetime")
	}
	refused := uirGet(t, h, "/ui/combo/add/sheet?msg=INVALID+FIELD")
	body = uirPage(t, refused, "INVALID FIELD")
	if strings.Contains(body, "postMessage('walsy-refresh") {
		t.Fatal("refusal toast must not refresh the parent")
	}
	if !strings.Contains(body, "toast-error") {
		t.Fatal("refusal toast must be toast-error")
	}
	if !strings.Contains(uirGet(t, h, "/?msg=INVALID+FIELD").Body.String(), "style=\"--ms:6000ms\"") {
		t.Fatal("no ms parameter must default to 6000ms")
	}
}

func TestUirHelpersAndWriteMessageTable(t *testing.T) {
	if !keytestEnabled("clef") || keytestEnabled("") {
		t.Fatal("keytestEnabled must track a selected model")
	}
	if got := sheetTarget("A B"); got != "/ui/providers/sheet?name=A+B" {
		t.Fatalf("sheetTarget = %q", got)
	}
	for _, msg := range []string{"KEY ADDED", "KEY REMOVED", "KEYS CLEARED", "MODEL ADDED", "MODEL REMOVED",
		"ENDPOINT SAVED", "ENDPOINT RESET", "PROVIDER SAVED", "PROVIDER REMOVED", "PROMPT SAVED", "PROMPT REMOVED"} {
		if !uiWroteState(msg) {
			t.Fatalf("%q must count as a state write", msg)
		}
	}
	for _, msg := range []string{"", "INVALID FIELD", "KEY OK", "STATE UNAVAILABLE"} {
		if uiWroteState(msg) {
			t.Fatalf("%q must not count as a state write", msg)
		}
	}
}

// --- 8-key cap, duplicate key, unknown index/provider ---------------------

func TestUirProviderKeyRoute(t *testing.T) {
	h, home := uirHandler(t)
	const name = "Evren System One"
	sheet := "/ui/providers/sheet?name=" + url.QueryEscape(name)
	if loc := uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"add"}, "key": {paritySecret}}), "KEY ADDED"); loc != sheet+"&msg=KEY+ADDED" {
		t.Fatalf("add key location = %q", loc)
	}
	keysDir := filepath.Join(uirStateDir(t, home), "keys")
	saved := uirRead(t, filepath.Join(keysDir, keyFileName(name, t)))
	if saved != paritySecret {
		t.Fatalf("key file = %q", saved)
	}

	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"add"}, "key": {paritySecret}}), "KEY ALREADY SAVED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"add"}, "key": {""}}), "INVALID KEY")
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"add"}, "key": {"bad\nkey"}}), "INVALID KEY")

	// Fill to the 8-key cap; the ninth add is refused and the file is unchanged.
	for i := 2; i <= maxKeysPerProvider; i++ {
		uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"add"}, "key": {"k" + string(rune('0'+i))}}), "KEY ADDED")
	}
	before := uirRead(t, filepath.Join(keysDir, keyFileName(name, t)))
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"add"}, "key": {"overflow"}}), "KEY LIMIT REACHED")
	if after := uirRead(t, filepath.Join(keysDir, keyFileName(name, t))); after != before || strings.Contains(after, "overflow") {
		t.Fatalf("ninth key changed the list: %q", after)
	}

	// Unknown index, demo provider and unknown provider are refusals, not panics.
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"remove"}, "index": {"99"}}), "INVALID KEY")
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"remove"}}), "INVALID KEY")
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"test"}}), "INVALID KEY")
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"bogus"}, "index": {"1"}}), "INVALID ACTION")
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {"DEMO/X"}, "action": {"add"}, "key": {"k"}}), "INVALID PROVIDER")
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {"Ghost"}, "action": {"add"}, "key": {"k"}}), "INVALID PROVIDER")
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"action": {"add"}, "key": {"k"}}), "INVALID PROVIDER")

	// Remove follows the rendered key id, so a shifted list cannot delete the
	// wrong credential.
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"remove"}, "index": {"1"}, "id": {keySlotID(paritySecret)}}), "KEY REMOVED")
	list := uirRead(t, filepath.Join(keysDir, keyFileName(name, t)))
	if list != "k2\nk3\nk4\nk5\nk6\nk7\nk8" {
		t.Fatalf("remove key left %q", list)
	}
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"clear"}}), "KEYS CLEARED")
	if _, err := os.Stat(filepath.Join(keysDir, keyFileName(name, t))); !os.IsNotExist(err) {
		t.Fatalf("clear left the key file: %v", err)
	}
	uirPage(t, uirGet(t, h, sheet), "KEY TEST")
}

// The TEST action must probe, report a coarse verdict, and never echo the key.
func TestUirProviderKeyTestProbesLoopback(t *testing.T) {
	h, _ := uirHandler(t)
	okUp := uirLoopback(t, http.StatusOK)
	denyUp := uirLoopback(t, http.StatusUnauthorized)

	for _, tc := range []struct {
		name, base, want string
	}{
		{"UIR-OK", okUp.URL, "KEY OK"},
		{"UIR-DENY", denyUp.URL, "KEY REJECTED"},
		{"UIR-DEAD", uirDeadLoopback(t), "ENDPOINT UNREACHABLE"},
	} {
		uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm(tc.name, tc.base, "K")), "PROVIDER SAVED")
		uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {tc.name}, "action": {"add"}, "key": {paritySecret}}), "KEY ADDED")
		rec := uirForm(t, h, "/ui/providers/keys", url.Values{"name": {tc.name}, "action": {"test"}, "index": {"1"}})
		if got := uirMsg(t, rec); got != tc.want {
			t.Fatalf("%s test verdict = %q, want %q", tc.name, got, tc.want)
		}
		if strings.Contains(rec.Header().Get("Location"), paritySecret) {
			t.Fatal("key echoed in a Location header")
		}
	}
	// Index past the stored list is a refusal, not a probe.
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {"UIR-OK"}, "action": {"test"}, "index": {"9"}}), "INVALID KEY")
}

// TEST must take its key-and-base snapshot under the provider locks that
// endpoint saves hold, so an old key can never be paired with a new host.
func TestUirKeytestSnapshotWaitsForProviderLocks(t *testing.T) {
	h, _ := uirHandler(t)
	up := uirLoopback(t, http.StatusOK)
	uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm("UIR-SNAP", up.URL, "K")), "PROVIDER SAVED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {"UIR-SNAP"}, "action": {"add"}, "key": {paritySecret}}), "KEY ADDED")
	keyPath, err := keyFilePath("UIR-SNAP")
	if err != nil {
		t.Fatal(err)
	}
	locked, release := make(chan struct{}), make(chan struct{})
	lockDone := make(chan struct{})
	go func() {
		_ = withStateFileLocks([]string{"providers.txt", keyLockName(keyPath)}, func() error {
			close(locked)
			<-release
			return nil
		})
		close(lockDone)
	}()
	<-locked
	result := make(chan string, 1)
	go func() { result <- testProviderKey("UIR-SNAP", 1) }()
	select {
	case got := <-result:
		t.Fatalf("probe finished while provider locks were held: %q", got)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	<-lockDone
	select {
	case got := <-result:
		if got != "KEY OK" {
			t.Fatalf("probe after unlock = %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("probe did not finish after unlock")
	}
}

// --- provider add / endpoint / reset / remove ---------------------------

func TestUirProviderRemoveRoute(t *testing.T) {
	h, home := uirHandler(t)
	up := uirLoopback(t, http.StatusOK)

	uirRedirect(t, uirForm(t, h, "/ui/providers/remove", url.Values{"name": {"OpenRouter"}}), "BUILT IN PROVIDER")
	uirRedirect(t, uirForm(t, h, "/ui/providers/remove", url.Values{"name": {"Ghost"}}), "INVALID PROVIDER")
	uirRedirect(t, uirForm(t, h, "/ui/providers/remove", url.Values{"name": {"DEMO/X"}}), "INVALID PROVIDER")
	uirRedirect(t, uirForm(t, h, "/ui/providers/remove", url.Values{"name": {""}}), "INVALID PROVIDER")

	const name = "UIR-TEMP"
	uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm(name, up.URL, "K")), "PROVIDER SAVED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"add"}, "model": {"m1"}}), "MODEL ADDED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"add"}, "key": {"k1"}}), "KEY ADDED")
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {name}, "model": {"m1"}}), "MODEL ADDED")
	modelsPath := filepath.Join(uirStateDir(t, home), "models.txt")
	comboPath := filepath.Join(uirStateDir(t, home), "combo.txt")
	if !strings.Contains(uirRead(t, modelsPath), name+"\tm1\n") || !strings.Contains(uirRead(t, comboPath), name+"\tm1\n") {
		t.Fatal("fixture did not persist model and combo rows")
	}

	uirRedirect(t, uirForm(t, h, "/ui/providers/remove", url.Values{"name": {name}}), "PROVIDER REMOVED")
	if got := uirRead(t, modelsPath); strings.Contains(got, name) {
		t.Fatalf("models survived removal: %q", got)
	}
	if got := uirRead(t, comboPath); strings.Contains(got, name) {
		t.Fatalf("combo survived removal: %q", got)
	}
	if _, err := os.Stat(filepath.Join(uirStateDir(t, home), "keys", keyFileName(name, t))); !os.IsNotExist(err) {
		t.Fatalf("keys survived removal: %v", err)
	}
	if got := uirRead(t, filepath.Join(uirStateDir(t, home), "providers.txt")); strings.Contains(got, name) {
		t.Fatalf("registry survived removal: %q", got)
	}
	uirPage(t, uirGet(t, h, "/"), "Providers")
	if strings.Contains(uirGet(t, h, "/").Body.String(), name) {
		t.Fatal("removed provider still listed")
	}
}

// An unremovable key file must be reported, not silently skipped.
func TestUirProviderRemoveKeyFailure(t *testing.T) {
	h, home := uirHandler(t)
	up := uirLoopback(t, http.StatusOK)
	const name = "UIR-STUCK"
	uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm(name, up.URL, "K")), "PROVIDER SAVED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"add"}, "model": {"m1"}}), "MODEL ADDED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"add"}, "key": {"k1"}}), "KEY ADDED")
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {name}, "model": {"m1"}}), "MODEL ADDED")
	keysDir := filepath.Join(uirStateDir(t, home), "keys")
	if err := os.Chmod(keysDir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(keysDir, 0700) })
	uirRedirect(t, uirForm(t, h, "/ui/providers/remove", url.Values{"name": {name}}), "KEY REMOVE FAILED")
	if err := os.Chmod(keysDir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(keysDir, keyFileName(name, t))); err != nil {
		t.Fatalf("key file vanished despite the refusal: %v", err)
	}
	if view, err := providerView(); err != nil || !providerExists(view, name) {
		t.Fatalf("failed removal lost provider registry: err=%v", err)
	}
	models, err := loadModels()
	if err != nil || len(models[name]) != 1 || models[name][0] != "m1" {
		t.Fatalf("failed removal lost models: models=%v err=%v", models, err)
	}
	steps, err := loadCombo()
	if err != nil || len(steps) != 1 || steps[0].Provider != name || steps[0].Model != "m1" {
		t.Fatalf("failed removal lost combo step: steps=%v err=%v", steps, err)
	}
	uirRedirect(t, uirForm(t, h, "/ui/providers/remove", url.Values{"name": {name}}), "PROVIDER REMOVED")
	if _, err := os.Stat(filepath.Join(keysDir, keyFileName(name, t))); !os.IsNotExist(err) {
		t.Fatalf("key survived successful removal: %v", err)
	}
}

func TestUirProviderRemoveComboFailureKeepsKey(t *testing.T) {
	h, home := uirHandler(t)
	up := uirLoopback(t, http.StatusOK)
	const name = "UIR-COMBO-FAIL"
	uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm(name, up.URL, "K")), "PROVIDER SAVED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"add"}, "model": {"m1"}}), "MODEL ADDED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"add"}, "key": {"k1"}}), "KEY ADDED")
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {name}, "model": {"m1"}}), "MODEL ADDED")

	err := withStateFileNamedLock("combo.txt", func() error {
		uirRedirect(t, uirForm(t, h, "/ui/providers/remove", url.Values{"name": {name}}), "STATE WRITE FAILED")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	keys, err := loadKeys(name)
	if err != nil || len(keys) != 1 || keys[0] != "k1" {
		t.Fatalf("failed combo prune destroyed key: keys=%v err=%v", keys, err)
	}
	if view, err := providerView(); err != nil || !providerExists(view, name) {
		t.Fatalf("failed removal lost provider registry: err=%v", err)
	}

	uirRedirect(t, uirForm(t, h, "/ui/providers/remove", url.Values{"name": {name}}), "PROVIDER REMOVED")
	keysDir := filepath.Join(uirStateDir(t, home), "keys")
	if _, err := os.Stat(filepath.Join(keysDir, keyFileName(name, t))); !os.IsNotExist(err) {
		t.Fatalf("key survived successful removal: %v", err)
	}
}

func TestUirKeyAddCannotResurrectRemovedProvider(t *testing.T) {
	h, home := uirHandler(t)
	up := uirLoopback(t, http.StatusOK)
	const name = "UIR-REMOVE-RACE"
	uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm(name, up.URL, "K")), "PROVIDER SAVED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"add"}, "model": {"m1"}}), "MODEL ADDED")

	stateMu.Lock()
	addRec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		req := dashRequest(http.MethodPost, "/ui/providers/keys", strings.NewReader(url.Values{"name": {name}, "action": {"add"}, "key": {"late-key"}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		uiProviderKey(addRec, req)
	}()
	time.Sleep(100 * time.Millisecond)
	if err := pruneCombo(name, ""); err != nil {
		t.Fatal(err)
	}
	if err := updateModels(func(all map[string][]string) error { delete(all, name); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := removeRegistryEntry(name); err != nil {
		t.Fatal(err)
	}
	if err := saveKey(name, ""); err != nil {
		t.Fatal(err)
	}
	stateMu.Unlock()
	<-done

	if got := uirMsg(t, addRec); got != "INVALID PROVIDER" {
		t.Fatalf("add after removal = %q, want INVALID PROVIDER", got)
	}
	if _, err := os.Stat(filepath.Join(uirStateDir(t, home), "keys", keyFileName(name, t))); !os.IsNotExist(err) {
		t.Fatalf("orphan key survived provider removal: %v", err)
	}
}

func TestUirKeyAddRechecksProviderUnderRegistryLock(t *testing.T) {
	h, home := uirHandler(t)
	up := uirLoopback(t, http.StatusOK)
	const name = "UIR-KEY-REGISTRY-RACE"
	uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm(name, up.URL, "K")), "PROVIDER SAVED")

	rec := httptest.NewRecorder()
	done := make(chan struct{})
	early := false
	err := withStateFileNamedLock("providers.txt", func() error {
		go func() {
			defer close(done)
			req := dashRequest(http.MethodPost, "/ui/providers/keys", strings.NewReader(url.Values{"name": {name}, "action": {"add"}, "key": {"late-key"}}.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			uiProviderKey(rec, req)
		}()
		select {
		case <-done:
			early = true
		case <-time.After(100 * time.Millisecond):
		}
		return removeRegistryEntryLocked(name)
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("key add did not finish after releasing providers.txt")
	}
	if early {
		t.Fatal("key add bypassed providers.txt registry lock")
	}
	if got := uirMsg(t, rec); got != "INVALID PROVIDER" {
		t.Fatalf("add after concurrent removal = %q, want INVALID PROVIDER", got)
	}
	if _, err := os.Stat(filepath.Join(uirStateDir(t, home), "keys", keyFileName(name, t))); !os.IsNotExist(err) {
		t.Fatalf("orphan key survived concurrent provider removal: %v", err)
	}
}

func TestProviderSheetRechecksProviderUnderRegistryLock(t *testing.T) {
	h, _ := uirHandler(t)
	up := uirLoopback(t, http.StatusOK)
	const name = "UIR-SHEET-REGISTRY-RACE"
	uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm(name, up.URL, "K")), "PROVIDER SAVED")

	done := make(chan error, 1)
	early := false
	err := withStateFileNamedLock("providers.txt", func() error {
		go func() {
			done <- applyProviderSheet(sheetProviderRequest{Name: name, Models: []string{"m1"}}, false)
		}()
		select {
		case <-done:
			early = true
		case <-time.After(100 * time.Millisecond):
		}
		return removeRegistryEntryLocked(name)
	})
	if err != nil {
		t.Fatal(err)
	}
	var sheetErr error
	select {
	case sheetErr = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("provider sheet save did not finish after releasing providers.txt")
	}
	if early {
		t.Fatal("provider sheet save bypassed providers.txt registry lock")
	}
	if !errors.Is(sheetErr, errInvalidProvider) {
		t.Fatalf("sheet save after concurrent removal = %v, want invalid provider", sheetErr)
	}
	models, err := loadModels()
	if err != nil {
		t.Fatal(err)
	}
	if len(models[name]) != 0 {
		t.Fatalf("orphan models survived concurrent provider removal: %v", models[name])
	}
}

func TestProviderSaveAndRemoveDoNotInvertLocks(t *testing.T) {
	h, _ := uirHandler(t)
	up1 := uirLoopback(t, http.StatusOK)
	up2 := uirLoopback(t, http.StatusOK)
	const name = "UIR-LOCK-ORDER"
	uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm(name, up1.URL, "K")), "PROVIDER SAVED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"add"}, "key": {"k1"}}), "KEY ADDED")

	keyPath, err := keyFilePath(name)
	if err != nil {
		t.Fatal(err)
	}
	locked := make(chan struct{})
	release := make(chan struct{})
	holdDone := make(chan error, 1)
	go func() {
		holdDone <- withStateFileNamedLock(keyLockName(keyPath), func() error {
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked

	saveDone := make(chan error, 1)
	go func() { saveDone <- saveCustomProvider(name, up2.URL, "K") }()
	time.Sleep(100 * time.Millisecond)

	removeRec := httptest.NewRecorder()
	removeDone := make(chan struct{})
	go func() {
		defer close(removeDone)
		req := dashRequest(http.MethodPost, "/ui/providers/remove", strings.NewReader(url.Values{"name": {name}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		uiProviderRemove(removeRec, req)
	}()
	time.Sleep(100 * time.Millisecond)
	close(release)
	if err := <-holdDone; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-saveDone:
		if err != nil {
			t.Fatalf("provider save failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("provider save deadlocked")
	}
	select {
	case <-removeDone:
	case <-time.After(3 * time.Second):
		t.Fatal("provider remove deadlocked")
	}
	if got := uirMsg(t, removeRec); got != "PROVIDER REMOVED" {
		t.Fatalf("provider remove = %q, want PROVIDER REMOVED", got)
	}
}

func TestUirKeyAddWaitsForCrossProcessLock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path, err := keyFilePath("UIR-KEY-LOCK")
	if err != nil {
		t.Fatal(err)
	}
	lockName := "key-" + filepath.Base(path)
	locked := make(chan struct{})
	release := make(chan struct{})
	holdDone := make(chan error, 1)
	go func() {
		holdDone <- withStateFileNamedLock(lockName, func() error {
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	addDone := make(chan error, 1)
	go func() { addDone <- addKey("UIR-KEY-LOCK", "k1") }()
	select {
	case err := <-addDone:
		close(release)
		<-holdDone
		t.Fatalf("addKey bypassed inter-process lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-holdDone; err != nil {
		t.Fatal(err)
	}
	if err := <-addDone; err != nil {
		t.Fatal(err)
	}
	keys, err := loadKeys("UIR-KEY-LOCK")
	if err != nil || len(keys) != 1 || keys[0] != "k1" {
		t.Fatalf("locked key add lost key: keys=%v err=%v", keys, err)
	}
}

func TestUirEndpointAndResetRoutes(t *testing.T) {
	h, home := uirHandler(t)
	const name = "OpenRouter"
	sheet := sheetTarget(name)

	uirRedirect(t, uirForm(t, h, "/ui/providers/endpoint", url.Values{"name": {name}, "base": {"http://remote.example.com/v1"}}), "ENDPOINT REJECTED: PLAIN HTTP ONLY FOR 127.0.0.1 OR localhost, USE https:// HERE")
	uirRedirect(t, uirForm(t, h, "/ui/providers/endpoint", url.Values{"name": {name}, "base": {"api.example.com"}}), "ENDPOINT REJECTED: NEEDS A FULL URL WITH https:// AND A HOST")
	uirRedirect(t, uirForm(t, h, "/ui/providers/endpoint", url.Values{"name": {"DEMO/X"}, "base": {"https://a.example"}}), "INVALID PROVIDER")
	uirRedirect(t, uirForm(t, h, "/ui/providers/endpoint", url.Values{"name": {""}, "base": {"https://a.example"}}), "INVALID PROVIDER")
	loc := uirRedirect(t, uirForm(t, h, "/ui/providers/endpoint", url.Values{"name": {name}, "base": {"https://uir.example/v1"}}), "ENDPOINT SAVED")
	if !strings.HasPrefix(loc, sheet) {
		t.Fatalf("endpoint save left the sheet: %q", loc)
	}
	if got := uirRead(t, filepath.Join(uirStateDir(t, home), "providers.txt")); !strings.Contains(got, name+",https://uir.example/v1") {
		t.Fatalf("endpoint not persisted: %q", got)
	}

	uirRedirect(t, uirForm(t, h, "/ui/providers/reset", url.Values{"name": {name}}), "ENDPOINT RESET")
	if got := uirRead(t, filepath.Join(uirStateDir(t, home), "providers.txt")); strings.Contains(got, name) {
		t.Fatalf("reset left the registry line: %q", got)
	}
	// A custom slot has no baked default to fall back to.
	uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm("UIR-CUSTOM", "https://uir.example/v2", "K")), "PROVIDER SAVED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/reset", url.Values{"name": {"UIR-CUSTOM"}}), "NO DEFAULT ENDPOINT TO RESET")
	uirRedirect(t, uirForm(t, h, "/ui/providers/reset", url.Values{"name": {"DEMO/X"}}), "INVALID PROVIDER")
}

// --- model add / remove --------------------------------------------------

func TestUirModelRouteKeepsComboConsistent(t *testing.T) {
	h, home := uirHandler(t)
	up := uirLoopback(t, http.StatusOK)
	const name = "UIR-MODELS"
	uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm(name, up.URL, "K")), "PROVIDER SAVED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"add"}, "model": {"m1"}}), "MODEL ADDED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"add"}, "model": {"m2"}}), "MODEL ADDED")
	modelsPath := filepath.Join(uirStateDir(t, home), "models.txt")
	if got := uirRead(t, modelsPath); got != name+"\tm1\n"+name+"\tm2\n" {
		t.Fatalf("models.txt = %q", got)
	}
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {name}, "model": {"m2"}}), "MODEL ADDED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"add"}, "model": {"m1"}}), "MODEL EXISTS")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"add"}, "model": {""}}), "INVALID MODEL")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"nope"}, "model": {"m1"}}), "INVALID ACTION")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {"Ghost"}, "action": {"add"}, "model": {"m1"}}), "INVALID PROVIDER")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {"DEMO/X"}, "action": {"add"}, "model": {"m1"}}), "INVALID PROVIDER")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"remove"}, "model": {"ghost"}}), "MODEL NOT FOUND")

	// Removing a model must also drop it from the combo, or the run would probe
	// a model the provider no longer serves.
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"remove"}, "model": {"m2"}}), "MODEL REMOVED")
	if got := uirRead(t, filepath.Join(uirStateDir(t, home), "combo.txt")); strings.Contains(got, "m2") {
		t.Fatalf("combo kept the removed model: %q", got)
	}
	// MODELS FULL is decided before the write, so the file stays put.
	full := make([]string, maxModelsPerProvider)
	for i := range full {
		full[i] = "f" + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	if err := saveModels(map[string][]string{name: full}); err != nil {
		t.Fatal(err)
	}
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"add"}, "model": {"extra"}}), "MODELS FULL")
}

// --- combo add / move ----------------------------------------------------

func TestUirComboRoutes(t *testing.T) {
	h, home := uirHandler(t)
	up := uirLoopback(t, http.StatusOK)
	const a, b = "UIR-A", "UIR-B"
	for _, name := range []string{a, b} {
		uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm(name, up.URL, "K")), "PROVIDER SAVED")
		uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"add"}, "model": {"m1"}}), "MODEL ADDED")
	}
	comboPath := filepath.Join(uirStateDir(t, home), "combo.txt")
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {a}, "model": {"m1"}}), "MODEL ADDED")
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {b}, "model": {"m1"}}), "MODEL ADDED")
	if got := uirRead(t, comboPath); got != a+"\tm1\n"+b+"\tm1\n" {
		t.Fatalf("combo.txt = %q", got)
	}
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {a}, "model": {"m1"}}), "MODEL ALREADY IN COMBO")
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {a}, "model": {"ghost"}}), "INVALID FIELD")
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {"Ghost"}, "model": {"m1"}}), "INVALID FIELD")
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {"DEMO/X"}, "model": {"m1"}}), "INVALID FIELD")

	// sheet=1 keeps the add form inside the iframe.
	rec := uirForm(t, h, "/ui/combo/add?sheet=1", url.Values{"provider": {a}, "model": {"m1"}})
	if !strings.HasPrefix(rec.Header().Get("Location"), "/ui/combo/add/sheet?msg=") {
		t.Fatalf("sheet add left the iframe: %q", rec.Header().Get("Location"))
	}

	uirRedirect(t, uirForm(t, h, "/ui/combo", url.Values{"action": {"up"}, "index": {"1"}}), "")
	if got := uirRead(t, comboPath); got != b+"\tm1\n"+a+"\tm1\n" {
		t.Fatalf("up reorder = %q", got)
	}
	uirRedirect(t, uirForm(t, h, "/ui/combo", url.Values{"action": {"down"}, "index": {"0"}}), "")
	if got := uirRead(t, comboPath); got != a+"\tm1\n"+b+"\tm1\n" {
		t.Fatalf("down reorder = %q", got)
	}
	uirRedirect(t, uirForm(t, h, "/ui/combo", url.Values{"action": {"remove"}, "index": {"0"}}), "")
	if got := uirRead(t, comboPath); got != b+"\tm1\n" {
		t.Fatalf("remove reorder = %q", got)
	}
	uirRedirect(t, uirForm(t, h, "/ui/combo", url.Values{"action": {"up"}, "index": {"0"}}), "")
	uisRedirect := uirForm(t, h, "/ui/combo", url.Values{"action": {"down"}, "index": {"0"}})
	if uisRedirect.Code != http.StatusSeeOther || uisRedirect.Header().Get("Location") != "/" {
		t.Fatalf("edge move = %d %q", uisRedirect.Code, uisRedirect.Header().Get("Location"))
	}
	if got := uirRead(t, comboPath); got != b+"\tm1\n" {
		t.Fatalf("edge move rewrote the combo: %q", got)
	}
	uirRedirect(t, uirForm(t, h, "/ui/combo", url.Values{"action": {"remove"}, "index": {"9"}}), "INVALID FIELD")
	uirRedirect(t, uirForm(t, h, "/ui/combo", url.Values{"action": {"remove"}, "index": {"-1"}}), "INVALID FIELD")
	uirRedirect(t, uirForm(t, h, "/ui/combo", url.Values{"action": {"remove"}, "index": {"abc"}}), "INVALID FIELD")
	uirRedirect(t, uirForm(t, h, "/ui/combo", url.Values{"action": {"sideways"}, "index": {"0"}}), "INVALID FIELD")

	// COMBO FULL is decided before the write.
	steps := make([]stateStep, maxComboSteps)
	for i := range steps {
		steps[i] = stateStep{Provider: a, Model: "f" + string(rune('a'+i%26)) + string(rune('a'+i/26))}
	}
	if err := saveCombo(steps); err != nil {
		t.Fatal(err)
	}
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {b}, "model": {"m1"}}), "COMBO FULL")
}

// TestUirComboMoveBeatsStoredWeight is the A6 regression: the home page promises
// "Order is persisted exactly as shown", so a manual move must decide the probe
// order even when /api/combo gave a step a higher Weight.
func TestUirComboMoveBeatsStoredWeight(t *testing.T) {
	h, home := uirHandler(t)
	up := uirLoopback(t, http.StatusOK)
	const first, second = "UIR-WEIGHTED", "UIR-PLAIN"
	for _, name := range []string{first, second} {
		uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm(name, up.URL, "K")), "PROVIDER SAVED")
	}
	uirSeedCombo(t, home, first+"\t\t9\n"+second+"\t\n")

	probeOrder := func() []string {
		t.Helper()
		steps, err := loadCombo()
		if err != nil {
			t.Fatal(err)
		}
		view, err := providerView()
		if err != nil {
			t.Fatal(err)
		}
		run, err := toComboSteps(view, steps)
		if err != nil {
			t.Fatal(err)
		}
		order := comboOrder(run)
		out := make([]string, 0, len(order))
		for _, i := range order {
			out = append(out, run[i].Name)
		}
		return out
	}
	if got := strings.Join(probeOrder(), ","); got != first+","+second {
		t.Fatalf("fixture probe order = %q", got)
	}

	uirRedirect(t, uirForm(t, h, "/ui/combo", url.Values{"action": {"down"}, "index": {"0"}}), "")

	comboPath := filepath.Join(uirStateDir(t, home), "combo.txt")
	wantFile := second + "\t\n" + first + "\t\n"
	if got := uirRead(t, comboPath); got != wantFile {
		t.Fatalf("combo.txt = %q, want %q", got, wantFile)
	}
	if got := strings.Join(probeOrder(), ","); got != second+","+first {
		t.Fatalf("run probes %q but the page shows %q; weight still overrides the move", got, second+","+first)
	}
	page := uirGet(t, h, "/").Body.String()
	list := page[strings.Index(page, "Ordered Combo"):]
	if i, j := strings.Index(list, second), strings.Index(list, first); i < 0 || j < 0 || i > j {
		t.Fatalf("home list does not show the moved order")
	}
	// The displayed order is now authoritative, so a later UP also survives.
	uirRedirect(t, uirForm(t, h, "/ui/combo", url.Values{"action": {"up"}, "index": {"1"}}), "")
	if got := uirRead(t, comboPath); got != first+"\t\n"+second+"\t\n" {
		t.Fatalf("second move = %q", got)
	}

	// End-to-end: the first displayed step is the one that wins the run.
	rec := uirForm(t, h, "/ui/combo/run", url.Values{})
	body := uirPage(t, rec, "WINNER ON ROUND 1: "+first)
	if strings.Contains(body, "WINNER ON ROUND 1: "+second) {
		t.Fatal("run picked the step the page shows second")
	}
}

// --- combo sheets -------------------------------------------------------

func TestUirComboSheetsAndSearch(t *testing.T) {
	h, _ := uirHandler(t)
	up := uirLoopback(t, http.StatusOK)
	const name = "UIR-SEARCH"
	uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm(name, up.URL, "K")), "PROVIDER SAVED")
	for _, m := range []string{"alpha", "beta"} {
		uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"add"}, "model": {m}}), "MODEL ADDED")
	}
	body := uirPage(t, uirGet(t, h, "/ui/combo/add"), name)
	if !strings.Contains(body, "alpha") || !strings.Contains(body, "beta") {
		t.Fatal("unfiltered list must show both models")
	}
	filtered := uirPage(t, uirGet(t, h, "/ui/combo/add?q=BETA"), name)
	if strings.Contains(filtered, ">alpha<") || !strings.Contains(filtered, "beta") {
		t.Fatal("search must be case-insensitive and drop non-matching models")
	}
	if !strings.Contains(filtered, "value=\"BETA\"") {
		t.Fatal("search box must keep the typed query")
	}
	uirPage(t, uirGet(t, h, "/ui/combo/add?q=nomatch"), "NO MODELS MATCH THAT SEARCH")

	// An active step must be marked so the sheet disables its button.
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {name}, "model": {"alpha"}}), "MODEL ADDED")
	if !strings.Contains(uirGet(t, h, "/ui/combo/add").Body.String(), "model-toggle selected") {
		t.Fatal("stored step must render as selected")
	}
	uirPage(t, uirGet(t, h, "/ui/combo/sheet?msg=INVALID+FIELD"), "INVALID FIELD")
	uirPage(t, uirGet(t, h, "/ui/combo/sheet"), "COMBO")
	uirPage(t, uirForm(t, h, "/ui/combo/run", url.Values{}), "WINNER ON ROUND 1: "+name+"/alpha")
}

// --- prompts sheet -------------------------------------------------------

func TestUirPromptRoutes(t *testing.T) {
	h, home := uirHandler(t)
	promptsPath := filepath.Join(uirStateDir(t, home), "prompts.json")
	uirPage(t, uirGet(t, h, "/ui/prompts"), "PROMPTS")

	uirRedirect(t, uirForm(t, h, "/ui/prompts/add", url.Values{"name": {"p1"}, "text": {"be terse"}}), "PROMPT SAVED")
	var saved []Prompt
	if err := json.Unmarshal([]byte(uirRead(t, promptsPath)), &saved); err != nil {
		t.Fatalf("prompts.json: %v", err)
	}
	if len(saved) != 1 || saved[0].Name != "p1" || saved[0].Text != "be terse" {
		t.Fatalf("prompts.json = %+v", saved)
	}
	uirPage(t, uirForm(t, h, "/ui/prompts/add", url.Values{"name": {"p1"}, "text": {"again"}}), "PROMPT SAVE FAILED")
	uirPage(t, uirForm(t, h, "/ui/prompts/add", url.Values{"name": {""}, "text": {"x"}}), "NAME AND TEXT REQUIRED")
	uirPage(t, uirForm(t, h, "/ui/prompts/add", url.Values{"name": {"p2"}, "text": {" "}}), "NAME AND TEXT REQUIRED")
	// addPrompt caps the text silently, so an over-cap paste was saved truncated
	// with no word to the operator. The form refuses instead and stores nothing.
	uirPage(t, uirForm(t, h, "/ui/prompts/add", url.Values{"name": {"p2"}, "text": {strings.Repeat("a", maxSystemPrompt+1)}}), "PROMPT TOO LONG (8192 MAX)")
	if err := json.Unmarshal([]byte(uirRead(t, promptsPath)), &saved); err != nil {
		t.Fatalf("prompts.json after refusal: %v", err)
	}
	if len(saved) != 1 || saved[0].Name != "p1" {
		t.Fatalf("prompts.json after refused over-cap add = %+v, want only p1", saved)
	}
	uirPage(t, uirForm(t, h, "/ui/prompts/remove", url.Values{"name": {"ghost"}}), "PROMPT REMOVE FAILED")

	uirRedirect(t, uirForm(t, h, "/ui/prompts/remove", url.Values{"name": {"p1"}}), "PROMPT REMOVED")
	if err := json.Unmarshal([]byte(uirRead(t, promptsPath)), &saved); err != nil {
		t.Fatalf("prompts.json after remove: %v", err)
	}
	if len(saved) != 0 {
		t.Fatalf("remove left %+v", saved)
	}
	// The prompts sheet reads its msg so a write can toast inside the iframe.
	body := uirPage(t, uirGet(t, h, "/ui/prompts?msg=PROMPT+REMOVED"), "PROMPT REMOVED")
	if !strings.Contains(body, "toast-ok") {
		t.Fatal("PROMPT REMOVED must toast as a success")
	}
}

// --- hostile names: html/template must escape every rendered name ---------

func TestUirHostileNamesAreEscaped(t *testing.T) {
	h, home := uirHandler(t)
	up := uirLoopback(t, http.StatusOK)
	const hostile = `<script>alert(1)</script>`
	const model = `"><img src=x onerror=alert(2)>`

	uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm(hostile, up.URL, "K")), "PROVIDER SAVED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {hostile}, "action": {"add"}, "model": {model}}), "MODEL ADDED")
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {hostile}, "model": {model}}), "MODEL ADDED")
	if got := uirRead(t, filepath.Join(uirStateDir(t, home), "providers.txt")); !strings.Contains(got, hostile) {
		t.Fatalf("fixture did not store the hostile name: %q", got)
	}

	for _, path := range []string{
		"/",
		"/?msg=" + url.QueryEscape(hostile),
		"/ui/providers/sheet?name=" + url.QueryEscape(hostile),
		"/ui/combo/add?q=" + url.QueryEscape(hostile),
		"/ui/combo/add/sheet",
		"/ui/combo/sheet",
		"/ui/prompts?msg=" + url.QueryEscape(hostile),
	} {
		rec := uirGet(t, h, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", path, rec.Code)
		}
		body := rec.Body.String()
		if strings.Contains(body, "<script>alert(1)") || strings.Contains(body, "<img src=x onerror") {
			t.Fatalf("%s rendered a hostile string unescaped", path)
		}
		if strings.Contains(body, hostile) && !strings.Contains(body, "&lt;script&gt;") {
			t.Fatalf("%s echoed the raw payload", path)
		}
	}
	// The escaped form must still be visible: escaping, not dropping.
	body := uirGet(t, h, "/").Body.String()
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatal("provider name missing from the home page (or escaped twice)")
	}
}

// --- guards, oversized bodies, missing fields ----------------------------

func TestUirGuardsPerRoute(t *testing.T) {
	h, _ := uirHandler(t)
	postOnly := []string{"/ui/providers", "/ui/providers/endpoint", "/ui/providers/reset",
		"/ui/providers/remove", "/ui/providers/keys", "/ui/providers/models", "/ui/combo",
		"/ui/prompts/add", "/ui/prompts/remove", "/ui/build-target", "/ui/build"}
	for _, path := range postOnly {
		rec := uirGet(t, h, path)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "method or origin not allowed") {
			t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
	for _, path := range []string{"/ui/providers/sheet", "/ui/combo/add/sheet", "/ui/combo/sheet", "/ui/logs", "/ui/prompts"} {
		rec := uirForm(t, h, path, url.Values{})
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "method not allowed") {
			t.Fatalf("POST %s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
	// GET /ui/combo/add is the search form, not a guard failure.
	if rec := uirGet(t, h, "/ui/combo/add"); rec.Code != http.StatusOK {
		t.Fatalf("GET /ui/combo/add = %d", rec.Code)
	}
	// POST /ui/combo/run is the iframe target: METHOD first, then origin.
	rec := uirGet(t, h, "/ui/combo/run")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "method not allowed") {
		t.Fatalf("GET /ui/combo/run = %d %s", rec.Code, rec.Body.String())
	}

	// A cross-origin form POST must be refused before any handler runs.
	for _, path := range postOnly {
		req := dashRequest(http.MethodPost, path, strings.NewReader("name=x"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "http://evil.example")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "method or origin not allowed") {
			t.Fatalf("cross-origin POST %s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
	req := dashRequest(http.MethodPost, "/ui/combo/run", strings.NewReader(""))
	req.Header.Set("Origin", "http://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "cross-origin request rejected") {
		t.Fatalf("cross-origin combo run = %d %s", rec.Code, rec.Body.String())
	}
	// GET "/" is a page; every other method is refused as JSON.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, dashRequest(http.MethodPut, "/", nil))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "method not allowed") {
		t.Fatalf("PUT / = %d %s", rec.Code, rec.Body.String())
	}
}

func TestUirOversizedAndMissingFormsNeverPanic(t *testing.T) {
	h, _ := uirHandler(t)
	postRoutes := []string{"/ui/providers", "/ui/providers/endpoint", "/ui/providers/reset",
		"/ui/providers/remove", "/ui/providers/keys", "/ui/providers/models", "/ui/combo",
		"/ui/combo/add", "/ui/prompts/add", "/ui/prompts/remove", "/ui/combo/run"}

	// maxRequestBytes+1 bytes of form data must be refused, never parsed.
	oversized := "name=" + strings.Repeat("x", maxRequestBytes)
	for _, path := range postRoutes {
		req := dashRequest(http.MethodPost, path, strings.NewReader(oversized))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == http.StatusInternalServerError {
			t.Fatalf("oversized POST %s panicked the handler: %s", path, rec.Body.String())
		}
		if rec.Code == http.StatusSeeOther {
			msg := uirMsg(t, rec)
			if msg != "INVALID FORM" && msg != "INVALID PROVIDER" && msg != "INVALID FIELD" && msg != "INVALID KEY" {
				t.Fatalf("oversized POST %s redirected with %q", path, msg)
			}
		}
	}

	// Every field missing: each handler answers, none panics.
	for _, path := range postRoutes {
		rec := uirForm(t, h, path, url.Values{})
		switch rec.Code {
		case http.StatusOK, http.StatusSeeOther, http.StatusBadRequest:
		default:
			t.Fatalf("empty POST %s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
	// Junk values for every field of every handler.
	for _, path := range postRoutes {
		rec := uirForm(t, h, path, url.Values{
			"name": {"\x00"}, "base": {":::"}, "keyEnv": {" "}, "key": {"\n"},
			"model": {"\t"}, "provider": {"\n"}, "action": {"\x00"}, "index": {"-999"},
			"target": {"../etc"}, "text": {"\x00"},
		})
		switch rec.Code {
		case http.StatusOK, http.StatusSeeOther, http.StatusBadRequest:
		default:
			t.Fatalf("junk POST %s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
}

// --- home, logs, build target, degraded state ---------------------------

// uirHoldBuildSlot takes the production single-slot guard with a bounded wait,
// so a token leaked by an earlier failing test names itself instead of hanging
// the whole package with no diagnostic.
func uirHoldBuildSlot(t *testing.T) {
	t.Helper()
	select {
	case buildSlot <- struct{}{}:
		t.Cleanup(func() { <-buildSlot })
	case <-time.After(2 * time.Second):
		t.Fatalf("build slot held 2s")
	}
}

func TestUirHomeLogsAndBuildTarget(t *testing.T) {
	h, home := uirHandler(t)
	body := uirPage(t, uirGet(t, h, "/"), "Providers")
	if !strings.Contains(body, "TARGET: ") {
		t.Fatal("home must show the build target")
	}
	uirPage(t, uirGet(t, h, "/ui/logs"), "LOGS")

	rec := uirForm(t, h, "/ui/build-target", url.Values{"target": {"linux/amd64"}})
	body = uirPage(t, rec, "TARGET SET: linux/amd64")
	if !strings.Contains(body, "TARGET: linux/amd64") {
		t.Fatal("status page must show the new target")
	}
	if got := uirRead(t, filepath.Join(uirStateDir(t, home), "build-target.txt")); got != "linux/amd64\n" {
		t.Fatalf("build-target.txt = %q", got)
	}
	bad := uirForm(t, h, "/ui/build-target", url.Values{"target": {"plan9/mips"}})
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "unknown build target") {
		t.Fatalf("unknown target = %d %s", bad.Code, bad.Body.String())
	}
	if got := uirRead(t, filepath.Join(uirStateDir(t, home), "build-target.txt")); got != "linux/amd64\n" {
		t.Fatalf("refused target rewrote the file: %q", got)
	}

	// A second build while one is running is refused, not queued.
	uirHoldBuildSlot(t)
	if body := uirPage(t, uirForm(t, h, "/ui/build", url.Values{}), "BUILD ALREADY RUNNING"); strings.Contains(body, "BUILD OK") {
		t.Fatal("second build must not run")
	}
}

// A corrupt state file must degrade to STATE UNAVAILABLE, never a panic or a
// silent empty page that looks healthy.
func TestUirCorruptStateDegradesLoudly(t *testing.T) {
	h, home := uirHandler(t)
	dir := uirStateDir(t, home)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	// 0644 is rejected by the trust boundary, so every reader reports an error.
	if err := os.WriteFile(filepath.Join(dir, "providers.txt"), []byte("UIR-CORRUPT,https://x.example,K\n"), 0644); err != nil {
		t.Fatal(err)
	}
	body := uirPage(t, uirGet(t, h, "/"), "STATE UNAVAILABLE")
	if strings.Contains(body, "UIR-CORRUPT") {
		t.Fatal("unreadable registry must not render rows")
	}
	uirPage(t, uirGet(t, h, "/ui/combo/add"), "STATE UNAVAILABLE")
	uirPage(t, uirGet(t, h, "/ui/combo/add/sheet"), "STATE UNAVAILABLE")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {"UIR-CORRUPT"}, "action": {"add"}, "model": {"m"}}), "INVALID PROVIDER")
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {"UIR-CORRUPT"}, "model": {"m"}}), "INVALID FIELD")

	// models.txt unreadable: every reader that needs the model list degrades or
	// refuses. The provider sheet cannot even confirm the name, so it bounces home
	// instead of rendering a half-empty editor (providerView reads models too).
	if err := os.Remove(filepath.Join(dir, "providers.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models.txt"), []byte("Evren System One\tclef\n"), 0644); err != nil {
		t.Fatal(err)
	}
	uirRedirect(t, uirGet(t, h, "/ui/providers/sheet?name="+url.QueryEscape("Evren System One")), "INVALID PROVIDER")
	uirPage(t, uirGet(t, h, "/"), "STATE UNAVAILABLE")
	uirPage(t, uirGet(t, h, "/ui/combo/add"), "STATE UNAVAILABLE")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {"Evren System One"}, "action": {"add"}, "model": {"m"}}), "INVALID PROVIDER")
	// A baked name is refused before any state read, so the refusal is stable.
	uirRedirect(t, uirForm(t, h, "/ui/providers/remove", url.Values{"name": {"Evren System One"}}), "BUILT IN PROVIDER")
	// The add form cannot verify the model list, so it refuses the pair.
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {"Evren System One"}, "model": {"clef"}}), "INVALID FIELD")
	uirPage(t, uirForm(t, h, "/ui/combo/run", url.Values{}), "STATE UNAVAILABLE")
}

// An unreadable combo.txt must not silently render an empty ordered list: the
// run would look like "nothing configured" while the file still holds steps.
func TestUirCorruptComboDegradesLoudly(t *testing.T) {
	h, home := uirHandler(t)
	dir := uirStateDir(t, home)
	uirSeedCombo(t, home, "Evren System One\tclef\n")
	if err := os.Chmod(filepath.Join(dir, "combo.txt"), 0644); err != nil {
		t.Fatal(err)
	}
	uirPage(t, uirGet(t, h, "/"), "STATE UNAVAILABLE")
	uirPage(t, uirGet(t, h, "/ui/combo/add"), "STATE UNAVAILABLE")
	uirPage(t, uirGet(t, h, "/ui/combo/add/sheet"), "STATE UNAVAILABLE")
	uirPage(t, uirGet(t, h, "/ui/combo/sheet"), "STATE UNAVAILABLE")
	uirPage(t, uirForm(t, h, "/ui/combo/run", url.Values{}), "STATE UNAVAILABLE")
	uirRedirect(t, uirForm(t, h, "/ui/combo", url.Values{"action": {"up"}, "index": {"0"}}), "STATE UNAVAILABLE")
	// No model list is stored, so the pair is rejected before the combo is read.
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {"Evren System One"}, "model": {"clef"}}), "INVALID FIELD")
	// Removing a model must prune the combo; that read fails, so nothing is written.
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {"Evren System One"}, "action": {"remove"}, "model": {"clef"}}), "MODEL NOT FOUND")
	// With a real model on file the add form gets past its field check and hits
	// the unreadable combo itself.
	if err := os.WriteFile(filepath.Join(dir, "models.txt"), []byte("Evren System One\tclef\n"), 0600); err != nil {
		t.Fatal(err)
	}
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {"Evren System One"}, "model": {"clef"}}), "STATE UNAVAILABLE")
	if got := uirRead(t, filepath.Join(dir, "combo.txt")); !strings.Contains(got, "clef") {
		t.Fatalf("unreadable combo was rewritten: %q", got)
	}
}

// uirGo keeps the hash fragment and merges msg with an existing query, and the
// remaining write failures are reported instead of being swallowed.
func TestUirWriteFailuresAreReported(t *testing.T) {
	rec := httptest.NewRecorder()
	uiGo(rec, dashRequest(http.MethodPost, "/", nil), "/ui/combo/add/sheet?sheet=1#list", "MODEL ADDED")
	if loc := rec.Header().Get("Location"); loc != "/ui/combo/add/sheet?sheet=1&msg=MODEL+ADDED#list" {
		t.Fatalf("uiGo location = %q", loc)
	}

	h, home := uirHandler(t)
	dir := uirStateDir(t, home)
	up := uirLoopback(t, http.StatusOK)
	const name = "UIR-WRITEFAIL"
	uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm(name, up.URL, "K")), "PROVIDER SAVED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"add"}, "model": {"m1"}}), "MODEL ADDED")
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"add"}, "key": {"k1"}}), "KEY ADDED")
	uirRedirect(t, uirForm(t, h, "/ui/combo/add", url.Values{"provider": {name}, "model": {"m1"}}), "MODEL ADDED")

	// A key file that cannot be deleted is reported by CLEAR as well as remove.
	keysDir := filepath.Join(dir, "keys")
	if err := os.Chmod(keysDir, 0500); err != nil {
		t.Fatal(err)
	}
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"clear"}}), "STATE WRITE FAILED")
	if err := os.Chmod(keysDir, 0700); err != nil {
		t.Fatal(err)
	}
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"clear"}}), "KEYS CLEARED")

	// A model removal must prune the combo; an unreadable combo aborts it loudly
	// rather than leaving a dangling step behind.
	comboPath := filepath.Join(dir, "combo.txt")
	if err := os.Chmod(comboPath, 0644); err != nil {
		t.Fatal(err)
	}
	uirRedirect(t, uirForm(t, h, "/ui/providers/models", url.Values{"name": {name}, "action": {"remove"}, "model": {"m1"}}), "STATE UNAVAILABLE")
	if got := uirRead(t, filepath.Join(dir, "models.txt")); !strings.Contains(got, name+"\tm1") {
		t.Fatalf("failed prune removed the model anyway: %q", got)
	}
	// An unreadable combo blocks provider removal before the registry line goes:
	// the provider must stay listed so a later retry can finish the job.
	uirRedirect(t, uirForm(t, h, "/ui/providers/remove", url.Values{"name": {name}}), "STATE UNAVAILABLE")
	if got := uirRead(t, filepath.Join(dir, "providers.txt")); !strings.Contains(got, name) {
		t.Fatalf("failed removal still edited the registry: %q", got)
	}
	if got := uirRead(t, filepath.Join(dir, "models.txt")); !strings.Contains(got, name+"\tm1") {
		t.Fatalf("failed removal still dropped the models: %q", got)
	}
	if err := os.Remove(comboPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "models.txt"), 0644); err != nil {
		t.Fatal(err)
	}
	uirRedirect(t, uirForm(t, h, "/ui/providers/remove", url.Values{"name": {name}}), "STATE UNAVAILABLE")
	if got := uirRead(t, filepath.Join(dir, "providers.txt")); !strings.Contains(got, name) {
		t.Fatalf("failed removal still edited the registry: %q", got)
	}
}

// A provider sheet for an unknown name bounces home instead of rendering a
// blank editor that would create state on submit.
func TestUirProviderSheetRefusals(t *testing.T) {
	h, _ := uirHandler(t)
	if loc := uirRedirect(t, uirGet(t, h, "/ui/providers/sheet?name=Nope"), "INVALID PROVIDER"); loc != "/?msg=INVALID+PROVIDER" {
		t.Fatalf("unknown provider location = %q", loc)
	}
	uirRedirect(t, uirGet(t, h, "/ui/providers/sheet"), "INVALID PROVIDER")
	uirRedirect(t, uirGet(t, h, "/ui/providers/sheet?name=DEMO%2FX"), "INVALID PROVIDER")
	body := uirPage(t, uirGet(t, h, "/ui/providers/sheet?name="+url.QueryEscape("Evren System One")), "Evren System One")
	if !strings.Contains(body, "KEY TEST") {
		t.Fatal("provider sheet must render the key panel")
	}
}

// A key that is well formed but cannot be persisted is a storage failure, not a
// credential rejection: the operator must not go hunting a good key.
func TestUirKeySaveFailureIsNotBlamedOnTheKey(t *testing.T) {
	h, home := uirHandler(t)
	up := uirLoopback(t, http.StatusOK)
	const name = "UIR-KEYWRITE"
	uirRedirect(t, uirForm(t, h, "/ui/providers", addProviderForm(name, up.URL, "K")), "PROVIDER SAVED")
	keysDir := filepath.Join(uirStateDir(t, home), "keys")
	if err := os.MkdirAll(keysDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(keysDir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(keysDir, 0700) })
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"add"}, "key": {"k-good"}}), "STATE WRITE FAILED")

	// An unreadable store is reported as such, still without blaming the key.
	if err := os.Chmod(keysDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keysDir, keyFileName(name, t)), []byte("k1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"add"}, "key": {"k-good"}}), "STATE UNAVAILABLE")
	// clear must still delete the unreadable key file.
	uirRedirect(t, uirForm(t, h, "/ui/providers/keys", url.Values{"name": {name}, "action": {"clear"}}), "KEYS CLEARED")
	if _, err := os.Stat(filepath.Join(keysDir, keyFileName(name, t))); !os.IsNotExist(err) {
		t.Fatalf("clear left the unreadable key file: %v", err)
	}
}

// cssBlock returns the declaration body of the first rule whose selector list
// contains sel, so assertions cannot be satisfied by an unrelated rule.
func cssBlock(t *testing.T, css, sel string) string {
	t.Helper()
	for _, chunk := range strings.Split(css, "}") {
		head, body, ok := strings.Cut(chunk, "{")
		if !ok {
			continue
		}
		for _, s := range strings.Split(head, ",") {
			if strings.TrimSpace(s) == sel {
				return body
			}
		}
	}
	t.Fatalf("internal/app/web/style.css has no rule for %q", sel)
	return ""
}

// The add-provider form must keep one left/right edge: an overlaid form and a
// bordered hint indented its text 16px away from the field labels. Both are
// layout bugs the user reported, so pin the CSS that prevents them.
func TestAddProviderFormAlignment(t *testing.T) {
	raw, err := os.ReadFile("internal/app/web/style.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(raw)
	for {
		start := strings.Index(css, "/*")
		end := strings.Index(css, "*/")
		if start < 0 || end < start {
			break
		}
		css = css[:start] + css[end+2:]
	}

	form := cssBlock(t, css, ".add-provider > form")
	if !strings.Contains(form, "position: absolute") || !strings.Contains(form, "inset: 100% 0 auto 0") {
		t.Fatalf(".add-provider > form must overlay so opening does not move BUILD TARGET: %q", form)
	}
	if !strings.Contains(form, "max-height: 80vh") || !strings.Contains(form, "overflow-y: auto") {
		t.Fatalf(".add-provider > form lost its spacing below the summary: %q", form)
	}

	hint := cssBlock(t, css, ".add-provider > form > .hint")
	for _, want := range []string{"padding: 0", "border: 0", "background: none", "margin: 0"} {
		if !strings.Contains(hint, want) {
			t.Fatalf(".add-provider hint must not indent its text (%q missing): %q", want, hint)
		}
	}

	if !strings.Contains(css, ".btn {") || !strings.Contains(css, "display: inline-flex") {
		t.Fatal(".btn base rule changed; SAVE PROVIDER may stop stretching to the field width")
	}
}

// A rewrite must not silently drop the fixed markup or the form's single
// accessible name.
func TestAddProviderMarkup(t *testing.T) {
	raw, err := os.ReadFile("internal/app/web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	for _, want := range []string{
		"- ADD PROVIDER",
		"SAVE PROVIDER",
		`aria-label="Add provider"`,
		`<span class="add-open" aria-hidden="true">`,
		`<span class="add-close" aria-hidden="true">`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("internal/app/web/index.html missing %q", want)
		}
	}
}

const paritySecret = "sk-test-DO-NOT-LEAK-928374"

func parityServer(t *testing.T) *httptest.Server {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	s := httptest.NewServer(NewDashboardHandler())
	t.Cleanup(s.Close)
	return s
}

func parityPostJSON(t *testing.T, s *httptest.Server, path string, payload any, out any) int {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := authHTTPPost(s.URL+path, "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if out != nil && json.Unmarshal(data, out) != nil {
		t.Fatalf("decode %s: %s", path, data)
	}
	return resp.StatusCode
}

func parityForm(t *testing.T, s *httptest.Server, path string, form url.Values) int {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.PostForm(s.URL+path, form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func parityPostPage(t *testing.T, s *httptest.Server, path string, form url.Values) string {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.PostForm(s.URL+path, form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s = %d: %s", path, resp.StatusCode, data)
	}
	return string(data)
}

func parityGet(t *testing.T, s *httptest.Server, path string) string {
	t.Helper()
	resp, err := authHTTPGet(s.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", path, resp.StatusCode, data)
	}
	return string(data)
}

func parityPaths(t *testing.T) (models, combo, keys string) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(home, ".walsy-system1")
	return filepath.Join(base, "models.txt"), filepath.Join(base, "combo.txt"), filepath.Join(base, "keys")
}

func parityNoSecret(t *testing.T, bodies ...string) {
	t.Helper()
	for _, b := range bodies {
		if strings.Contains(b, paritySecret) {
			t.Fatal("secret leaked into response")
		}
	}
}

// Baseline: the JSON contract app.js used before migration stays unchanged.
func TestJSParityJSONBaselineFlows(t *testing.T) {
	s := parityServer(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("OK"))
	}))
	defer up.Close()
	modelsPath, comboPath, _ := parityPaths(t)
	var out map[string]any

	if c := parityPostJSON(t, s, "/api/providers", saveProviderRequest{
		Name: "LOCAL-A", Base: up.URL, KeyEnv: "EVREN_API_KEY",
	}, &out); c != http.StatusOK {
		t.Fatalf("add provider = %d %v", c, out)
	}
	if c := parityPostJSON(t, s, "/api/providers/sheet", sheetProviderRequest{
		Name: "LOCAL-A", Key: paritySecret, Models: []string{"m1", "m2"},
	}, &out); c != http.StatusOK {
		t.Fatalf("sheet save = %d %v", c, out)
	}
	data, err := os.ReadFile(modelsPath)
	if err != nil || !strings.Contains(string(data), "LOCAL-A\tm1\n") {
		t.Fatalf("models = %q err = %v", data, err)
	}
	steps := []comboStepJSON{{Provider: "LOCAL-A", Model: "m2"}, {Provider: "LOCAL-A", Model: "m1"}}
	if c := parityPostJSON(t, s, "/api/combo", map[string]any{"steps": steps}, &out); c != http.StatusOK {
		t.Fatalf("combo save = %d %v", c, out)
	}
	saved, err := os.ReadFile(comboPath)
	if err != nil || !strings.HasPrefix(string(saved), "LOCAL-A\tm2\n") {
		t.Fatalf("combo order = %q err = %v", saved, err)
	}
	var run ComboOutcome
	if c := parityPostJSON(t, s, "/api/combo/run", comboRequest{}, &run); c != http.StatusOK {
		t.Fatalf("combo run = %d", c)
	}
	if run.Winner != "LOCAL-A/m2" {
		t.Fatalf("winner = %q, want LOCAL-A/m2", run.Winner)
	}
	parityNoSecret(t, parityGet(t, s, "/api/providers"))
}

// After migration: every app.js DOM action is a form POST and a server-rendered page.
func TestJSParityUIForms(t *testing.T) {
	s := parityServer(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("OK"))
	}))
	defer up.Close()
	modelsPath, comboPath, keysDir := parityPaths(t)

	home := parityGet(t, s, "/")
	// One inline handler is allowed: Escape clears the :target sheet. Anything
	// that loads a script file or binds a DOM event attribute is not.
	for _, bad := range []string{"/app.js", "onclick=", "onkeydown=", "<script src="} {
		if strings.Contains(home, bad) {
			t.Fatalf("HTML still depends on JS (%s)", bad)
		}
	}
	if !strings.Contains(home, "/style.css") {
		t.Fatal("style.css link missing")
	}
	for _, anchor := range []string{`href="#sheet-457672656e2053797374656d204f6e65"`, `id="sheet-457672656e2053797374656d204f6e65"`, `src="/ui/providers/sheet?name=Evren&#43;System&#43;One"`, `id="combo-result"`, `src="/ui/combo/sheet"`} {
		if !strings.Contains(home, anchor) {
			t.Fatalf("home sheet iframe missing: %s", anchor)
		}
	}
	if strings.Contains(home, "ADD API KEY") || strings.Contains(home, "CLEAR ALL KEYS") || strings.Contains(home, "/ui/combo/run") {
		t.Fatal("sheet content leaked into home document")
	}
	sheet := parityGet(t, s, "/ui/providers/sheet?name=Evren+System+One")
	for _, anchor := range []string{"ADD API KEY", "WALSY-SYSTEM1 CONFIG", "SAVE ENDPOINT", "KEY TEST"} {
		if !strings.Contains(sheet, anchor) {
			t.Fatalf("provider sheet document missing: %s", anchor)
		}
	}
	if strings.Contains(sheet, "CLEAR ALL KEYS") || strings.Contains(sheet, `formaction="/ui/providers/reset"`) {
		t.Fatal("empty sheet shows key/reset controls")
	}
	if !strings.Contains(parityGet(t, s, "/ui/combo/sheet"), `action="/ui/combo/run"`) {
		t.Fatal("combo sheet form missing")
	}

	if c := parityForm(t, s, "/ui/providers", url.Values{
		"name": {"LOCAL-A"}, "base": {up.URL}, "keyEnv": {"EVREN_API_KEY"},
	}); c != http.StatusSeeOther {
		t.Fatalf("add provider = %d", c)
	}
	for _, m := range []string{"m1", "m2"} {
		if c := parityForm(t, s, "/ui/providers/models", url.Values{
			"name": {"LOCAL-A"}, "model": {m}, "action": {"add"},
		}); c != http.StatusSeeOther {
			t.Fatalf("add model %s = %d", m, c)
		}
	}
	data, _ := os.ReadFile(modelsPath)
	if !strings.Contains(string(data), "LOCAL-A\tm1\n") || !strings.Contains(string(data), "LOCAL-A\tm2\n") {
		t.Fatalf("models after add = %q", data)
	}

	keyPath := filepath.Join(keysDir, keyFileName("LOCAL-A", t))
	for _, key := range []string{paritySecret, paritySecret + "2"} {
		if c := parityForm(t, s, "/ui/providers/keys", url.Values{
			"name": {"LOCAL-A"}, "action": {"add"}, "key": {key},
		}); c != http.StatusSeeOther {
			t.Fatalf("add key = %d", c)
		}
	}
	keyData, err := os.ReadFile(keyPath)
	if err != nil || strings.Count(string(keyData), "\n") != 1 {
		t.Fatalf("two-key save failed: %v", err)
	}
	parityNoSecret(t, parityGet(t, s, "/"))
	if c := parityForm(t, s, "/ui/providers/keys", url.Values{
		"name": {"LOCAL-A"}, "action": {"remove"}, "index": {"1"}, "id": {keySlotID(paritySecret)},
	}); c != http.StatusSeeOther {
		t.Fatalf("remove key = %d", c)
	}
	keyData, _ = os.ReadFile(keyPath)
	if strings.Contains(string(keyData), "\n") {
		t.Fatalf("one key should remain")
	}
	if c := parityForm(t, s, "/ui/providers/keys", url.Values{
		"name": {"LOCAL-A"}, "action": {"clear"},
	}); c != http.StatusSeeOther {
		t.Fatalf("clear keys = %d", c)
	}
	entries, _ := os.ReadDir(keysDir)
	if len(entries) != 0 {
		t.Fatalf("keys not cleared: %v", entries)
	}

	if c := parityForm(t, s, "/ui/providers/models", url.Values{
		"name": {"LOCAL-A"}, "model": {"m2"}, "action": {"remove"},
	}); c != http.StatusSeeOther {
		t.Fatalf("remove model = %d", c)
	}
	data, _ = os.ReadFile(modelsPath)
	if strings.Contains(string(data), "LOCAL-A\tm2\n") {
		t.Fatalf("model not removed: %q", data)
	}

	if c := parityForm(t, s, "/ui/combo/add", url.Values{
		"provider": {"LOCAL-A"}, "model": {"m1"},
	}); c != http.StatusSeeOther {
		t.Fatalf("combo add = %d", c)
	}
	if data, _ = os.ReadFile(comboPath); !strings.Contains(string(data), "LOCAL-A\tm1\n") {
		t.Fatalf("combo after add = %q", data)
	}
	if c := parityForm(t, s, "/ui/combo", url.Values{"action": {"remove"}, "index": {"0"}}); c != http.StatusSeeOther {
		t.Fatalf("combo remove = %d", c)
	}
	if data, _ = os.ReadFile(comboPath); strings.Contains(string(data), "LOCAL-A") {
		t.Fatalf("combo not empty: %q", data)
	}

	if c := parityForm(t, s, "/ui/combo/add", url.Values{
		"provider": {"LOCAL-A"}, "model": {"m1"},
	}); c != http.StatusSeeOther {
		t.Fatalf("combo re-add = %d", c)
	}
	runPage := parityPostPage(t, s, "/ui/combo/run", url.Values{})
	if !strings.Contains(runPage, "WINNER ON ROUND 1: LOCAL-A/m1") {
		t.Fatalf("server-rendered winner missing: %q", runPage)
	}
	if strings.Contains(runPage, "BACK") || strings.Contains(runPage, `class="topbar"`) {
		t.Fatalf("combo result must stay a bare iframe document: %q", runPage)
	}
	parityNoSecret(t, home, runPage)

	resp, err := authHTTPGet(s.URL + "/api/providers")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var view providersResponse
	if err := json.NewDecoder(resp.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	for _, p := range view.Providers {
		if p.Name == "LOCAL-A" {
			if p.KeySet {
				t.Fatal("keySet true after clear")
			}
			return
		}
	}
	t.Fatal("LOCAL-A missing from unchanged JSON API")
}

// Names with quotes or ampersands cannot use percent-encoding in an id: a
// browser percent-decodes the fragment before matching, so #sheet-O%27Brien
// never opens. The id and href must use the hex form instead.
func TestJSParityProviderSheetIDHandlesPunctuation(t *testing.T) {
	s := parityServer(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("OK"))
	}))
	defer up.Close()
	if c := parityForm(t, s, "/ui/providers", url.Values{
		"name": {"O'Brien & Co"}, "base": {up.URL}, "keyEnv": {"EVREN_API_KEY"},
	}); c != http.StatusSeeOther {
		t.Fatalf("add provider = %d", c)
	}
	home := parityGet(t, s, "/")
	const hexID = "4f27427269656e202620436f"
	if !strings.Contains(home, `href="#sheet-`+hexID+`"`) || !strings.Contains(home, `id="sheet-`+hexID+`"`) {
		t.Fatal("home provider sheet id/href missing hex form for a punctuated name")
	}
	if strings.Contains(home, "#sheet-O%27Brien") {
		t.Fatal("home uses a percent-encoded fragment id")
	}
}

// Item 3+6: DOM markup and the shared enable rule must stay in sync.
func TestJSGoParityItems36(t *testing.T) {
	s := parityServer(t)
	if err := saveCustomProvider("PARITY-P", "https://example.invalid", "key"); err != nil {
		t.Fatal(err)
	}
	if err := saveModels(map[string][]string{"PARITY-P": {"m1"}}); err != nil {
		t.Fatal(err)
	}
	home := parityGet(t, s, "/") + parityGet(t, s, "/ui/providers/sheet?name=PARITY-P") + parityGet(t, s, "/ui/logs")
	for _, anchor := range []string{
		`data-test="keytest"`,
		`id="keytest-model"`,
		`id="keytest-provider"`,
		`id="system-prompt"`,
		`class="logs-layout"`,
	} {
		if !strings.Contains(home, anchor) {
			t.Fatalf("home DOM missing %q", anchor)
		}
	}
	css := parityGet(t, s, "/style.css")
	for _, anchor := range []string{`.logs-layout { display: flex`, `.system-prompt-panel { display: flex`, `#system-prompt`} {
		if !strings.Contains(css, anchor) {
			t.Fatalf("style.css missing %q", anchor)
		}
	}
	// Same condition as the inline JS function keyEnabled().
	if keytestEnabled("") || !keytestEnabled("cloudflare/clef") {
		t.Fatal("Go/JS keytest enable rule diverged")
	}
	// Inline handler contract stays unchanged.
	for _, bad := range []string{"onclick=", "onkeydown=", "<script src="} {
		if strings.Contains(home, bad) {
			t.Fatalf("inline handler appeared: %s", bad)
		}
	}
}

func TestJSParityNoSOConfigPanel(t *testing.T) {
	s := parityServer(t)
	page := parityGet(t, s, "/")
	for _, gone := range []string{`id="so-config"`, `action="/ui/so"`, "SAVE SO CONFIG"} {
		if strings.Contains(page, gone) {
			t.Fatalf("SO config control still rendered: %q", gone)
		}
	}
	lower := strings.ToLower(page)
	for _, bad := range []string{"<script src=", "onclick", "onkeydown", "javascript:"} {
		if strings.Contains(lower, bad) {
			t.Fatalf("dashboard must not load external JS or inline handlers (%s)", bad)
		}
	}
	parityNoSecret(t, page)
}

func TestAcceptanceGap5HTTPOriginAndMethod(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "")
	frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)

	cases := []struct {
		name string
		mut  func(*http.Request)
	}{
		{"origin", func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }},
		{"method", func(r *http.Request) { r.Header.Set("Mcp-Method", "tools/call") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := authTestRequest(http.MethodPost, "/", bytes.NewReader(frame))
			tc.mut(req)
			mcpHTTPHandler().ServeHTTP(rec, req)
			if rec.Code == http.StatusOK {
				t.Fatalf("bad %s accepted with 200", tc.name)
			}
		})
	}
}
