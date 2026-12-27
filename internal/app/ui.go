package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// This file is the entire client layer: plain forms and server-rendered pages.
// No external assets and no client-side state; two small inline helpers only
// (Escape closes a sheet, the combo search filters the rendered list).

type uiChoice string

func (e uiChoice) Error() string { return string(e) }

type uiStep struct {
	Index  int
	Number int
	Label  string
	First  bool
	Last   bool
}

type uiOption struct {
	Provider string
	Model    string
	Active   bool
}

// uiKeySlot carries the displayed number plus the stable identity a remove
// posts back. The number is for humans and TEST; removal follows the id.
type uiKeySlot struct {
	Index int
	ID    string
}

type uiPage struct {
	Title string
	// Msg/MsgMs are the frontend toast contract: Msg is the flash text and
	// MsgMs its lifetime in milliseconds.
	Msg         string
	MsgMs       int
	Name        string
	Models      []string
	Providers   []dashboardProvider
	Combo       []uiStep
	Options     []uiOption
	Search      string
	Winner      string
	Results     []ComboResult
	KeyCount    int
	KeySlots    []uiKeySlot
	BuildTarget string
	BuildStatus string
	// Standalone provider sheet fields mirror dashboardProvider so the shared
	// providerKeys template renders with a flat uiPage too.
	Base        string
	DefaultBase string
	CanReset    bool
	KeySet      bool
	// Add-provider form echo: a refused save keeps what was typed and the
	// details element open instead of wiping the form.
	AddOpen   bool
	AddName   string
	AddBase   string
	AddKeyEnv string
	// SheetMode renders the standalone provider iframe document.
	// ComboSheetMode renders the inner combo form; ComboResultMode its result;
	// ComboAddMode the inner add-to-combo form. All are false on the home
	// document.
	SheetMode       bool
	ComboSheetMode  bool
	ComboResultMode bool
	ComboAddMode    bool
	// LogsSheetMode renders the inner LOGS sheet with its call ring.
	LogsSheetMode bool
	Log           LogTotals
	Logs          []LogEntry
	// PromptSheetMode renders the inner PROMPTS sheet; Prompts lists saved prompts.
	PromptSheetMode bool
	Prompts         []Prompt
	// Prompt is the legacy single system prompt kept for checker parity.
	Prompt string
	// RefreshParent tells the sheet document to ask its parent to reload after
	// an in-sheet write, so the home document drops stale counts and combo.
	RefreshParent bool
	// MsgOK marks a toast that follows a successful write, so a refusal and a
	// confirmation do not look identical.
	MsgOK bool
	// Operator feedback is read-only: the mode banner names the active SO mode
	// and the embedded feedback widget never accepts a mutation.
	SOMode string
	// DecisionReadOnly marks the read-only decision surface, not the whole
	// dashboard: mutations (keys, providers, prompts) are accepted, a mutation
	// token never changes a decision.
	DecisionReadOnly bool
}

var uiTemplate = template.Must(template.New("index.html").ParseFS(dashboardAssets, "web/index.html"))

const (
	defaultMsgMs = 6000
	minMsgMs     = 1000
	maxMsgMs     = 30000
)

// uiMsgMs reads the optional ms query parameter and clamps it so a crafted URL
// can neither pin a toast forever nor flash it invisible.
func uiMsgMs(r *http.Request) int {
	raw := r.URL.Query().Get("ms")
	if raw == "" {
		return defaultMsgMs
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return defaultMsgMs
	}
	if n < minMsgMs {
		return minMsgMs
	}
	if n > maxMsgMs {
		return maxMsgMs
	}
	return n
}

// uiWriteMessages lists the toasts that follow a persisted write. Every other
// sheet message (rejection, key test) is read-only and must not reload the home.
var uiWriteMessages = map[string]bool{
	"KEY ADDED":        true,
	"KEY REMOVED":      true,
	"KEYS CLEARED":     true,
	"MODEL ADDED":      true,
	"MODEL REMOVED":    true,
	"ENDPOINT SAVED":   true,
	"ENDPOINT RESET":   true,
	"PROVIDER SAVED":   true,
	"PROVIDER REMOVED": true,
	"PROMPT SAVED":     true,
	"PROMPT REMOVED":   true,
}

func uiWroteState(msg string) bool {
	return uiWriteMessages[msg]
}

func renderPage(w http.ResponseWriter, page uiPage) {
	if page.MsgMs == 0 {
		page.MsgMs = defaultMsgMs
	}
	// A sheet that just wrote state must refresh the home document: only the
	// iframe navigated, so without this the parent keeps stale rows. A refusal
	// or a key-test result must stay on screen instead of being reloaded away.
	page.MsgOK = uiWroteState(page.Msg)
	page.RefreshParent = page.MsgOK &&
		(page.SheetMode || page.ComboSheetMode || page.ComboResultMode || page.ComboAddMode)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Sheets re-render the same URLs; a cached document hides freshly added state.
	w.Header().Set("Cache-Control", "no-store")
	// Sheets are same-origin iframes of this dashboard, so framing must stay
	// allowed for self and refused for any other site: sameOrigin() cannot help
	// a framed POST, whose Origin is this very host.
	uiFrameHeaders(w)
	// Render aside first: a template error after the body started would make
	// the handler write a second header on a half-written page.
	var buf bytes.Buffer
	if err := uiTemplate.ExecuteTemplate(&buf, "index.html", page); err != nil {
		http.Error(w, "render failed", http.StatusInternalServerError)
		return
	}
	_, _ = buf.WriteTo(w)
}

func uiGo(w http.ResponseWriter, r *http.Request, path, msg string) {
	if msg != "" {
		fragment := ""
		if i := strings.IndexByte(path, '#'); i >= 0 {
			fragment, path = path[i:], path[:i]
		}
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		path += sep + "msg=" + url.QueryEscape(msg) + fragment
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}

func uiPromptsSheet(w http.ResponseWriter, r *http.Request) {
	renderPage(w, uiPage{Title: "Prompts", PromptSheetMode: true, Prompts: loadPrompts(), Msg: r.URL.Query().Get("msg"), MsgMs: uiMsgMs(r)})
}

func uiPromptAdd(w http.ResponseWriter, r *http.Request) {
	form, ok := uiForm(w, r)
	if !ok {
		renderPage(w, uiPage{Title: "Prompts", PromptSheetMode: true, Prompts: loadPrompts(), Msg: "INVALID FORM", MsgMs: uiMsgMs(r)})
		return
	}
	name, text := strings.TrimSpace(form.Get("name")), strings.TrimSpace(form.Get("text"))
	if name == "" || text == "" {
		renderPage(w, uiPage{Title: "Prompts", PromptSheetMode: true, Prompts: loadPrompts(), Msg: "NAME AND TEXT REQUIRED", MsgMs: uiMsgMs(r)})
		return
	}
	// addPrompt caps the text silently, so a pasted long prompt would be saved
	// truncated while the page said PROMPT SAVED. Refuse instead.
	if len(text) > maxSystemPrompt {
		renderPage(w, uiPage{Title: "Prompts", PromptSheetMode: true, Prompts: loadPrompts(), Msg: fmt.Sprintf("PROMPT TOO LONG (%d MAX)", maxSystemPrompt), MsgMs: uiMsgMs(r)})
		return
	}
	if err := addPrompt(name, text); err != nil {
		renderPage(w, uiPage{Title: "Prompts", PromptSheetMode: true, Prompts: loadPrompts(), Msg: "PROMPT SAVE FAILED", MsgMs: uiMsgMs(r)})
		return
	}
	uiGo(w, r, "/ui/prompts", "PROMPT SAVED")
}

func uiPromptRemove(w http.ResponseWriter, r *http.Request) {
	form, ok := uiForm(w, r)
	if !ok {
		renderPage(w, uiPage{Title: "Prompts", PromptSheetMode: true, Prompts: loadPrompts(), Msg: "INVALID FORM", MsgMs: uiMsgMs(r)})
		return
	}
	if err := removePrompt(strings.TrimSpace(form.Get("name"))); err != nil {
		renderPage(w, uiPage{Title: "Prompts", PromptSheetMode: true, Prompts: loadPrompts(), Msg: "PROMPT REMOVE FAILED", MsgMs: uiMsgMs(r)})
		return
	}
	uiGo(w, r, "/ui/prompts", "PROMPT REMOVED")
}

// keytestEnabled is the Go mirror of the inline JS rule: a model must be
// selected before the TEST button can be used.
// UI markup lives in web/index.html: [data-test=keytest] and textarea#system-prompt
// are kept as DOM anchors; this rule mirrors the inline JS enable condition.
func keytestEnabled(selected string) bool { return selected != "" }

// sheetTarget is the post-action redirect for every form inside the provider
// sheet iframe, so only the iframe navigates and the home document stays put.
func sheetTarget(name string) string {
	return "/ui/providers/sheet?name=" + url.QueryEscape(name)
}

func uiForm(w http.ResponseWriter, r *http.Request) (url.Values, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	if err := r.ParseForm(); err != nil {
		return nil, false
	}
	return r.PostForm, true
}

func uiSteps(steps []stateStep) []uiStep {
	out := make([]uiStep, 0, len(steps))
	for i, s := range steps {
		label := s.Provider
		if s.Model != "" {
			label += "/" + s.Model
		}
		out = append(out, uiStep{
			Index:  i,
			Number: i + 1,
			Label:  label,
			First:  i == 0,
			Last:   i == len(steps)-1,
		})
	}
	return out
}

func uiHomePage(msg string) uiPage {
	goos, goarch := effectiveBuildTarget()
	p := uiPage{Title: "Providers / Combo", Msg: msg, BuildTarget: goos + "/" + goarch, Prompt: loadSystemPrompt(),
		SOMode: soMode(), DecisionReadOnly: true}
	view, err := providerView()
	if err != nil {
		p.Msg = msg + " STATE UNAVAILABLE"
		return p
	}
	p.Providers = view.Providers
	steps, err := loadCombo()
	if err != nil {
		p.Msg = msg + " STATE UNAVAILABLE"
		return p
	}
	p.Combo = uiSteps(steps)
	return p
}

func uiHome(r *http.Request) uiPage {
	p := uiHomePage(r.URL.Query().Get("msg"))
	p.MsgMs = uiMsgMs(r)
	return p
}

func uiMain(w http.ResponseWriter, r *http.Request) {
	renderPage(w, uiHome(r))
}

func uiAddProvider(w http.ResponseWriter, r *http.Request) {
	form, ok := uiForm(w, r)
	if !ok {
		uiGo(w, r, "/", "INVALID FORM")
		return
	}
	if err := saveCustomProvider(form.Get("name"), form.Get("base"), form.Get("keyEnv")); err != nil {
		page := uiHomePage("PROVIDER SAVE FAILED: " + strings.ToUpper(err.Error()))
		page.AddOpen, page.AddName = true, form.Get("name")
		page.AddBase, page.AddKeyEnv = form.Get("base"), form.Get("keyEnv")
		if page.AddKeyEnv == "" {
			page.AddKeyEnv = "API_KEY" // placeholder default never gets lost
		}
		renderPage(w, page)
		return
	}
	uiGo(w, r, "/", "PROVIDER SAVED")
}

func uiProviderSheet(w http.ResponseWriter, r *http.Request) {
	page, ok := providerSheetPage(r)
	if !ok {
		uiGo(w, r, "/", "INVALID PROVIDER")
		return
	}
	renderPage(w, page)
}

// uiKeySlots reads the list once so every rendered row's id belongs to the
// number shown beside it.
func uiKeySlots(name string) []uiKeySlot {
	keys, err := loadKeys(name)
	if err != nil {
		return nil
	}
	slots := make([]uiKeySlot, len(keys))
	for i, key := range keys {
		slots[i] = uiKeySlot{Index: i + 1, ID: keySlotID(key)}
	}
	return slots
}

func providerSheetPage(r *http.Request) (uiPage, bool) {
	name := r.URL.Query().Get("name")
	view, err := providerView()
	if err != nil || name == "" || isDemoName(name) || !providerExists(view, name) {
		return uiPage{}, false
	}
	all, err := loadModels()
	if err != nil {
		return uiPage{Title: "Provider", Msg: "STATE UNAVAILABLE", Name: name, SheetMode: true, MsgMs: uiMsgMs(r)}, true
	}
	var provider dashboardProvider
	for _, p := range view.Providers {
		if p.Name == name {
			provider = p
			break
		}
	}
	return uiPage{
		Title:       "Provider: " + name,
		Msg:         r.URL.Query().Get("msg"),
		MsgMs:       uiMsgMs(r),
		Name:        name,
		Models:      all[name],
		KeyCount:    keyCount(name),
		KeySlots:    uiKeySlots(name),
		Base:        provider.Base,
		DefaultBase: provider.DefaultBase,
		CanReset:    provider.CanReset,
		KeySet:      provider.KeySet,
		SheetMode:   true,
		Prompt:      loadSystemPrompt(),
	}, true
}

func withProviderKeyLock(name string, fn func(keyPath string) error) error {
	keyPath, err := keyFilePath(name)
	if err != nil {
		return err
	}
	return withStateFileLocks([]string{"providers.txt", keyLockName(keyPath)}, func() error {
		if view, err := providerView(); err != nil || !providerExists(view, name) {
			return uiChoice("INVALID PROVIDER")
		}
		return fn(keyPath)
	})
}

// clear must not depend on reading the key store it is about to delete.
func withProviderKeyClearLock(name string, fn func(keyPath string) error) error {
	keyPath, err := keyFilePath(name)
	if err != nil {
		return err
	}
	return withStateFileLocks([]string{"providers.txt", keyLockName(keyPath)}, func() error {
		exists, err := registryProviderExists(name)
		if err != nil {
			return uiChoice("STATE UNAVAILABLE")
		}
		if !exists {
			return uiChoice("INVALID PROVIDER")
		}
		return fn(keyPath)
	})
}

func uiProviderKey(w http.ResponseWriter, r *http.Request) {
	form, ok := uiForm(w, r)
	if !ok {
		uiGo(w, r, "/", "INVALID FORM")
		return
	}
	name := strings.TrimSpace(form.Get("name"))
	action := form.Get("action")
	target := sheetTarget(name)
	if name == "" || isDemoName(name) {
		uiGo(w, r, target, "INVALID PROVIDER")
		return
	}
	// clear deletes the file without reading it, so an unreadable key store
	// must not trap the operator in a state they cannot clear.
	if action != "clear" {
		if _, loadErr := loadKeys(name); loadErr != nil {
			uiGo(w, r, target, "STATE UNAVAILABLE")
			return
		}
	}
	if action != "test" {
		stateMu.Lock()
		defer stateMu.Unlock()
	}
	if action == "clear" {
		if exists, err := registryProviderExists(name); err != nil {
			uiGo(w, r, target, "STATE UNAVAILABLE")
			return
		} else if !exists {
			uiGo(w, r, target, "INVALID PROVIDER")
			return
		}
	} else if view, err := providerView(); err != nil || !providerExists(view, name) {
		uiGo(w, r, target, "INVALID PROVIDER")
		return
	}
	switch action {
	case "add":
		key := form.Get("key")
		err := withProviderKeyLock(name, func(string) error { return addKeyLocked(name, key) })
		var choice uiChoice
		if errors.As(err, &choice) {
			uiGo(w, r, target, string(choice))
			return
		}
		switch {
		case errors.Is(err, errKeyDuplicate):
			uiGo(w, r, target, "KEY ALREADY SAVED")
			return
		case errors.Is(err, errKeyLimit):
			uiGo(w, r, target, "KEY LIMIT REACHED")
			return
		case err != nil && (strings.TrimSpace(form.Get("key")) == "" || !validKey(form.Get("key"))):
			uiGo(w, r, target, "INVALID KEY")
			return
		case err != nil:
			// The key itself is sound, so the failure was storage. Reporting
			// INVALID KEY here would send the operator hunting a bad credential
			// that is actually fine.
			if _, loadErr := loadKeys(name); loadErr != nil {
				uiGo(w, r, target, "STATE UNAVAILABLE")
				return
			}
			uiGo(w, r, target, "STATE WRITE FAILED")
			return
		}
		uiGo(w, r, target, "KEY ADDED")
	case "test":
		// The probe runs without stateMu; testProviderKey takes a short locked
		// snapshot of the key and base so its 2s client cannot stall writes.
		index, err := strconv.Atoi(form.Get("index"))
		if err != nil {
			uiGo(w, r, target, "INVALID KEY")
			return
		}
		uiGo(w, r, target, testProviderKey(name, index))
	case "remove":
		id := form.Get("id")
		if id == "" {
			uiGo(w, r, target, "INVALID KEY")
			return
		}
		removeErr := withProviderKeyLock(name, func(string) error { return removeKeyByIDLocked(name, id) })
		var choice uiChoice
		if errors.As(removeErr, &choice) {
			uiGo(w, r, target, string(choice))
			return
		}
		if errors.Is(removeErr, errKeySlotStale) {
			uiGo(w, r, target, "KEY LIST CHANGED")
			return
		}
		// A storage failure gets the same load-probe the add branch uses, so a
		// failed write never reads as "INVALID KEY".
		if removeErr != nil {
			if _, loadErr := loadKeys(name); loadErr != nil {
				uiGo(w, r, target, "STATE UNAVAILABLE")
				return
			}
			uiGo(w, r, target, "STATE WRITE FAILED")
			return
		}
		uiGo(w, r, target, "KEY REMOVED")
	case "clear":
		err := withProviderKeyClearLock(name, func(keyPath string) error { return saveKeyLocked(keyPath, "") })
		var choice uiChoice
		if errors.As(err, &choice) {
			uiGo(w, r, target, string(choice))
			return
		}
		if err != nil {
			uiGo(w, r, target, "STATE WRITE FAILED")
			return
		}
		uiGo(w, r, target, "KEYS CLEARED")
	default:
		uiGo(w, r, target, "INVALID ACTION")
	}
}

// uiProviderRemove drops a custom provider together with its keys and models.
// Baked slots keep their compiled default, so they cannot be removed.
func uiProviderRemove(w http.ResponseWriter, r *http.Request) {
	form, ok := uiForm(w, r)
	if !ok {
		uiGo(w, r, "/", "INVALID FORM")
		return
	}
	name := strings.TrimSpace(form.Get("name"))
	if name == "" || isDemoName(name) {
		uiGo(w, r, "/", "INVALID PROVIDER")
		return
	}
	if isBakedName(name) {
		uiGo(w, r, "/", "BUILT IN PROVIDER")
		return
	}
	dir, err := stateDir()
	if err != nil {
		uiGo(w, r, "/", "STATE UNAVAILABLE")
		return
	}
	keyPath, err := keyFilePath(name)
	if err != nil {
		uiGo(w, r, "/", "KEY REMOVE FAILED")
		return
	}
	regPath, err := registryPath()
	if err != nil {
		uiGo(w, r, "/", "PROVIDER REMOVE FAILED")
		return
	}
	comboPath := filepath.Join(dir, "combo.txt")
	modelsPath := filepath.Join(dir, "models.txt")
	err = withStateFileLocks([]string{"combo.txt", "models.txt", "providers.txt", keyLockName(keyPath)}, func() error {
		all, err := loadModels()
		if err != nil {
			return uiChoice("STATE UNAVAILABLE")
		}
		// A name with no registry line, no models and no keys is not a provider;
		// refuse instead of reporting a removal that did nothing.
		if view, err := providerView(); err != nil ||
			(!providerExists(view, name) && len(all[name]) == 0 && keyCount(name) == 0) {
			return uiChoice("INVALID PROVIDER")
		}
		snaps := make([]stateFileSnapshot, 0, 4)
		rollback := func() {
			for i := len(snaps) - 1; i >= 0; i-- {
				_ = snaps[i].restore()
			}
		}
		apply := func(path string, write func() error) error {
			snap, err := snapshotStateFile(path)
			if err != nil {
				return err
			}
			snaps = append(snaps, snap)
			return write()
		}
		steps, loadErr := loadCombo()
		if loadErr != nil {
			return uiChoice("STATE UNAVAILABLE")
		}
		next := pruneComboSteps(steps, name, "")
		if len(next) != len(steps) {
			if err := apply(comboPath, func() error { return writeComboLocked(next) }); err != nil {
				rollback()
				return uiChoice("STATE WRITE FAILED")
			}
		}
		if _, has := all[name]; has {
			delete(all, name)
			if err := apply(modelsPath, func() error { return writeModelsLocked(all) }); err != nil {
				rollback()
				return uiChoice("STATE WRITE FAILED")
			}
		}
		if err := apply(regPath, func() error { return removeRegistryEntryLocked(name) }); err != nil {
			rollback()
			return uiChoice("PROVIDER REMOVE FAILED")
		}
		if err := apply(keyPath, func() error { return removeStateFile(keyPath) }); err != nil {
			rollback()
			return uiChoice("KEY REMOVE FAILED")
		}
		return nil
	})
	msg := "PROVIDER REMOVED"
	if err != nil {
		msg = "STATE WRITE FAILED"
		var choice uiChoice
		if errors.As(err, &choice) {
			msg = string(choice)
		}
	}
	uiGo(w, r, "/", msg)
}

func uiProviderModel(w http.ResponseWriter, r *http.Request) {
	form, ok := uiForm(w, r)
	if !ok {
		uiGo(w, r, "/", "INVALID FORM")
		return
	}
	name := strings.TrimSpace(form.Get("name"))
	action := form.Get("action")
	model := strings.TrimSpace(form.Get("model"))
	target := sheetTarget(name)
	if name == "" || isDemoName(name) {
		uiGo(w, r, "/", "INVALID PROVIDER")
		return
	}
	if view, err := providerView(); err != nil || !providerExists(view, name) {
		uiGo(w, r, target, "INVALID PROVIDER")
		return
	}
	// A form with a missing model field must say so, never silently no-op.
	if !validModel(model) {
		uiGo(w, r, target, "INVALID MODEL")
		return
	}
	if action != "add" && action != "remove" {
		uiGo(w, r, target, "INVALID ACTION")
		return
	}
	msg := "MODEL ADDED"
	var err error
	if action == "remove" {
		msg = "MODEL REMOVED"
		err = withStateFileLocks([]string{"combo.txt", "models.txt", "providers.txt"}, func() error {
			if view, err := providerView(); err != nil || !providerExists(view, name) {
				return uiChoice("INVALID PROVIDER")
			}
			all, loadErr := loadModels()
			if loadErr != nil {
				return fmt.Errorf("%w: %v", errStateLoad, loadErr)
			}
			list := all[name]
			index := -1
			for i, m := range list {
				if m == model {
					index = i
					break
				}
			}
			if index < 0 {
				return uiChoice("MODEL NOT FOUND")
			}
			steps, loadErr := loadCombo()
			if loadErr != nil {
				return uiChoice("STATE UNAVAILABLE")
			}
			next := pruneComboSteps(steps, name, model)
			dir, dirErr := stateDir()
			if dirErr != nil {
				return uiChoice("STATE UNAVAILABLE")
			}
			comboPath := filepath.Join(dir, "combo.txt")
			modelsPath := filepath.Join(dir, "models.txt")
			snaps := make([]stateFileSnapshot, 0, 2)
			rollback := func() {
				for i := len(snaps) - 1; i >= 0; i-- {
					_ = snaps[i].restore()
				}
			}
			apply := func(path string, write func() error) error {
				snap, err := snapshotStateFile(path)
				if err != nil {
					return err
				}
				snaps = append(snaps, snap)
				return write()
			}
			if len(next) != len(steps) {
				if writeErr := apply(comboPath, func() error { return writeComboLocked(next) }); writeErr != nil {
					rollback()
					return uiChoice("STATE WRITE FAILED")
				}
			}
			all[name] = append(list[:index], list[index+1:]...)
			if writeErr := apply(modelsPath, func() error { return writeModelsLocked(all) }); writeErr != nil {
				rollback()
				return uiChoice("STATE WRITE FAILED")
			}
			return nil
		})
	} else {
		err = withStateFileLocks([]string{"models.txt", "providers.txt"}, func() error {
			if view, err := providerView(); err != nil || !providerExists(view, name) {
				return uiChoice("INVALID PROVIDER")
			}
			all, loadErr := loadModels()
			if loadErr != nil {
				return fmt.Errorf("%w: %v", errStateLoad, loadErr)
			}
			list := all[name]
			for _, m := range list {
				if m == model {
					return uiChoice("MODEL EXISTS")
				}
			}
			if len(list) >= maxModelsPerProvider {
				return uiChoice("MODELS FULL")
			}
			all[name] = append(list, model)
			return writeModelsLocked(all)
		})
	}
	var choice uiChoice
	if errors.As(err, &choice) {
		uiGo(w, r, target, string(choice))
		return
	}
	if errors.Is(err, errStateLoad) {
		uiGo(w, r, target, "STATE UNAVAILABLE")
		return
	}
	if err != nil {
		uiGo(w, r, target, "STATE WRITE FAILED")
		return
	}
	uiGo(w, r, target, msg)
}

func comboAddOptions(r *http.Request) ([]uiOption, string, error) {
	view, err := providerView()
	if err != nil {
		return nil, "", err
	}
	models, err := loadModels()
	if err != nil {
		return nil, "", err
	}
	steps, err := loadCombo()
	if err != nil {
		return nil, "", err
	}
	active := make(map[string]bool, len(steps))
	for _, s := range steps {
		active[s.Provider+"\x00"+s.Model] = true
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	options := make([]uiOption, 0)
	for _, p := range view.Providers {
		for _, m := range models[p.Name] {
			if q != "" && !strings.Contains(strings.ToLower(p.Name+"/"+m), q) {
				continue
			}
			options = append(options, uiOption{
				Provider: p.Name,
				Model:    m,
				Active:   active[p.Name+"\x00"+m],
			})
		}
	}
	return options, r.URL.Query().Get("q"), nil
}

func uiComboAddForm(w http.ResponseWriter, r *http.Request) {
	options, search, err := comboAddOptions(r)
	if err != nil {
		renderPage(w, uiPage{Title: "Add Model", Msg: "STATE UNAVAILABLE"})
		return
	}
	renderPage(w, uiPage{
		Title:   "Add Model",
		Options: options,
		Search:  search,
	})
}

// uiComboAddSheet renders the add-model form inside the dashboard sheet so the
// home document never navigates. Its form POSTs to /ui/combo/add?sheet=1.
func uiComboAddSheet(w http.ResponseWriter, r *http.Request) {
	options, search, err := comboAddOptions(r)
	if err != nil {
		renderPage(w, uiPage{Title: "Add Model", Msg: "STATE UNAVAILABLE", ComboAddMode: true, MsgMs: uiMsgMs(r)})
		return
	}
	renderPage(w, uiPage{
		Title:        "Add Model",
		ComboAddMode: true,
		Options:      options,
		Search:       search,
		Msg:          r.URL.Query().Get("msg"),
		MsgMs:        uiMsgMs(r),
	})
}

func uiComboAdd(w http.ResponseWriter, r *http.Request) {
	target := "/"
	if r.URL.Query().Get("sheet") == "1" {
		target = "/ui/combo/add/sheet"
	}
	form, ok := uiForm(w, r)
	if !ok {
		uiGo(w, r, target, "INVALID FORM")
		return
	}
	provider, model := form.Get("provider"), strings.TrimSpace(form.Get("model"))
	step := stateStep{Provider: provider, Model: model}
	err := withStateFileLocks([]string{"combo.txt", "models.txt", "providers.txt"}, func() error {
		view, viewErr := providerView()
		models, modelsErr := loadModels()
		if viewErr != nil || modelsErr != nil || isDemoName(provider) || !providerExists(view, provider) || !validModel(model) {
			return uiChoice("INVALID FIELD")
		}
		ok = false
		for _, m := range models[provider] {
			if m == model {
				ok = true
				break
			}
		}
		if !ok {
			return uiChoice("INVALID FIELD")
		}
		steps, loadErr := loadCombo()
		if loadErr != nil {
			return fmt.Errorf("%w: %v", errStateLoad, loadErr)
		}
		// Identity is the provider/model pair; Weight is only a priority hint, so
		// a weighted stored step must still block a duplicate add.
		for _, s := range steps {
			if s.Provider == step.Provider && s.Model == step.Model {
				return uiChoice("MODEL ALREADY IN COMBO")
			}
		}
		if len(steps) >= maxComboSteps {
			return uiChoice("COMBO FULL")
		}
		return writeComboLocked(append(steps, step))
	})
	var choice uiChoice
	if errors.As(err, &choice) {
		uiGo(w, r, target, string(choice))
		return
	}
	if errors.Is(err, errStateLoad) {
		uiGo(w, r, target, "STATE UNAVAILABLE")
		return
	}
	if err != nil {
		uiGo(w, r, target, "STATE WRITE FAILED")
		return
	}
	uiGo(w, r, target, "MODEL ADDED")
}

func uiComboMove(w http.ResponseWriter, r *http.Request) {
	form, ok := uiForm(w, r)
	if !ok {
		uiGo(w, r, "/", "INVALID FORM")
		return
	}
	i, err := strconv.Atoi(form.Get("index"))
	if err != nil || i < 0 {
		uiGo(w, r, "/", "INVALID FIELD")
		return
	}
	action := form.Get("action")
	err = updateCombo(func(steps []stateStep) ([]stateStep, error) {
		if i >= len(steps) {
			return nil, uiChoice("INVALID FIELD")
		}
		switch action {
		case "up":
			if i == 0 {
				return steps, errNoComboChange
			}
			steps[i-1], steps[i] = steps[i], steps[i-1]
		case "down":
			if i == len(steps)-1 {
				return steps, errNoComboChange
			}
			steps[i+1], steps[i] = steps[i], steps[i+1]
		case "remove":
			steps = append(steps[:i], steps[i+1:]...)
		default:
			return nil, uiChoice("INVALID FIELD")
		}
		// The combo panel promises "Order is persisted exactly as shown", and a
		// manual move is the strongest signal of that order. comboOrder sorts by
		// descending Weight first, so a weight set earlier through /api/combo would
		// silently resurrect the old order after a drag: drop the hints and let the
		// persisted line order decide.
		for j := range steps {
			steps[j].Weight = 0
		}
		return steps, nil
	})
	var choice uiChoice
	if errors.As(err, &choice) {
		uiGo(w, r, "/", string(choice))
		return
	}
	if errors.Is(err, errStateLoad) {
		uiGo(w, r, "/", "STATE UNAVAILABLE")
		return
	}
	if err != nil {
		uiGo(w, r, "/", "STATE WRITE FAILED")
		return
	}
	uiGo(w, r, "/", "")
}

// uiComboSheet renders the inner combo form document. Its form POSTs to
// /ui/combo/run with target self, so only the iframe navigates.
func uiComboSheet(w http.ResponseWriter, r *http.Request) {
	steps, err := loadCombo()
	if err != nil {
		renderPage(w, uiPage{Title: "Combo Run", Msg: "STATE UNAVAILABLE", ComboSheetMode: true})
		return
	}
	renderPage(w, uiPage{
		Title:          "Combo Run",
		ComboSheetMode: true,
		Combo:          uiSteps(steps),
		Msg:            r.URL.Query().Get("msg"),
		MsgMs:          uiMsgMs(r),
	})
}

func uiComboRun(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), comboDashboardDeadline)
	defer cancel()
	steps, out, err := runComboSteps(ctx)
	if err != nil {
		renderPage(w, uiPage{Title: "Combo Run", Msg: "STATE UNAVAILABLE", ComboResultMode: true})
		return
	}
	rounds := strconv.Itoa(out.Rounds)
	winner := out.Winner
	if out.Canceled {
		winner = "CANCELED"
	} else if winner == "" && len(steps) == 0 {
		winner = "NO COMBO STEPS TO RUN"
	} else if winner == "" {
		winner = "NO WINNER AFTER " + rounds + " ROUNDS"
	} else {
		winner = "WINNER ON ROUND " + rounds + ": " + winner
	}
	renderPage(w, uiPage{
		Title:           "Combo Run",
		Winner:          winner,
		Results:         out.Steps,
		ComboResultMode: true,
	})
}
