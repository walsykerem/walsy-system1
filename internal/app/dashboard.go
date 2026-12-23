package app

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

//go:embed web/index.html web/style.css
var dashboardAssets embed.FS

type dashboardProvider struct {
	Name        string   `json:"name"`
	Base        string   `json:"base"`
	KeyEnv      string   `json:"key_env"`
	Baked       bool     `json:"baked"`
	Cost        int      `json:"cost"`
	Models      []string `json:"models"`
	KeySet      bool     `json:"keySet"`
	KeyCount    int      `json:"-"`
	KeySlots    []int    `json:"-"`
	DefaultBase string   `json:"-"`
	CanReset    bool     `json:"-"`
}

const defaultKeyEnv = "API_KEY"

type providersResponse struct {
	Providers  []dashboardProvider `json:"providers"`
	CustomSlot string              `json:"custom_slot"`
}

type saveProviderRequest struct {
	Name   string `json:"name"`
	Base   string `json:"base"`
	KeyEnv string `json:"keyEnv"`
}

type sheetProviderRequest struct {
	Name     string   `json:"name"`
	Key      string   `json:"key"`
	Models   []string `json:"models"`
	ClearKey bool     `json:"clearKey"`
}

type comboStepJSON struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Weight   int    `json:"weight,omitempty"`
}

type comboRequest struct {
	Names []string         `json:"names"`
	Steps *[]comboStepJSON `json:"steps"`
}

func isBakedName(name string) bool {
	for _, p := range bakedProviders {
		if p.Name == name {
			return true
		}
	}
	return false
}

// bakedDefaultBase is the default only for a baked provider: the Evren alias
// in bakedBase must not make a custom provider named Evren look resettable.
func bakedDefaultBase(name string) string {
	if !isBakedName(name) {
		return ""
	}
	return bakedBase(name)
}

// providerView tolerates a missing state file, but a corrupt or rejected state
// must surface in the API response instead of being hidden.
func providerView() (providersResponse, error) {
	reg, overrides, err := loadRegistryWithOverrides()
	if err != nil {
		return providersResponse{}, err
	}
	models, err := loadModels()
	if err != nil {
		return providersResponse{}, err
	}
	out := providersResponse{Providers: make([]dashboardProvider, 0, len(reg))}
	for _, p := range reg {
		baked := isBakedName(p.Name)
		list := models[p.Name]
		if list == nil {
			list = []string{}
		}
		count, err := keyCountErr(p.Name)
		if err != nil {
			return providersResponse{}, err
		}
		slots := make([]int, 0, count)
		for i := 1; i <= count; i++ {
			slots = append(slots, i)
		}
		out.Providers = append(out.Providers, dashboardProvider{
			Name: p.Name, Base: p.Base, KeyEnv: p.KeyEnv, Baked: baked, Cost: p.Cost,
			Models: list, KeySet: count > 0, KeyCount: count, KeySlots: slots,
			DefaultBase: bakedDefaultBase(p.Name), CanReset: overrides[p.Name] && bakedDefaultBase(p.Name) != "",
		})
		if !baked {
			out.CustomSlot = p.Name
		}
	}
	return out, nil
}

func providerExists(view providersResponse, name string) bool {
	for _, p := range view.Providers {
		if p.Name == name {
			return true
		}
	}
	return false
}

func registryProviderExists(name string) (bool, error) {
	list, err := loadRegistry()
	if err != nil {
		return false, err
	}
	for _, p := range list {
		if p.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func providerBase(view providersResponse, name string) string {
	for _, p := range view.Providers {
		if p.Name == name {
			return p.Base
		}
	}
	return ""
}

func providerCost(view providersResponse, name string) int {
	for _, p := range view.Providers {
		if p.Name == name {
			return p.Cost
		}
	}
	return 0
}

// saveCustomProvider upserts one registry line without touching the others.
// It validates through the real trust boundary before promoting the temp file;
// field values are never logged or echoed in errors.
func saveCustomProvider(name, base, keyEnv string) error {
	name, base, keyEnv = strings.TrimSpace(name), strings.TrimSpace(base), strings.TrimSpace(keyEnv)
	switch {
	case name == "":
		return fmt.Errorf("name required")
	case base == "":
		return fmt.Errorf("base required")
	case keyEnv == "":
		return fmt.Errorf("key env required")
	case isDemoName(name):
		return fmt.Errorf("name reserved")
	case strings.ContainsRune(name+base+keyEnv, ',') || hasControl(name+base+keyEnv):
		return fmt.Errorf("field has separator")
	case validProviderBase(base):
	default:
		return fmt.Errorf("base rejected: %s", baseRejectReason(base))
	}
	keyPath, err := keyFilePath(name)
	if err != nil {
		return err
	}
	return withStateFileLocks([]string{"providers.txt", keyLockName(keyPath)}, func() error {
		path, err := registryPath()
		if err != nil {
			return err
		}
		data, err := readRegistryData(path)
		if err != nil {
			return err
		}
		// A poisoned line must not block overwriting its own provider: the
		// rewrite below writes only the lines that still parse.
		lines, _, err := parseRegistryLinesForEdit(data)
		if err != nil {
			return err
		}
		next := provider{Name: name, Base: base, KeyEnv: keyEnv}
		if soMode() == soModeEnforcing && soProviderOverrideDeniedLine(next) {
			// loadRegistry already drops such a line; refusing the write keeps the
			// operator from believing a baked provider was replaced.
			return fmt.Errorf("baked provider override denied in enforcing mode")
		}
		prevBase := bakedBase(name)
		for _, p := range lines {
			if p.Name == name {
				// The form has no cost or meta field; replacing a line must not
				// silently drop an explicit loopback slot marker or the data
				// policy V2 routing reads. Later duplicate lines win on load, so
				// the last values are the effective ones.
				next.Cost = p.Cost
				next.Meta = p.Meta
				prevBase = p.Base
			}
		}
		// A stored key belongs to the base it was entered for. Re-pointing the
		// provider must not carry it to a new host, so drop it first: a failed
		// registry write then costs a re-paste, never a leak.
		if prevBase != base {
			if err := dropKeyForBaseChangeLocked(name, keyPath); err != nil {
				return err
			}
		}
		found := false
		out := make([]provider, 0, len(lines))
		for _, p := range lines {
			if p.Name == name {
				if !found {
					out = append(out, next)
					found = true
				}
				continue
			}
			out = append(out, p)
		}
		if !found {
			out = append(out, next)
		}
		return writeRegistryLines(out)
	})
}

func dropKeyForBaseChangeLocked(name, keyPath string) error {
	count, err := keyCountErr(name)
	if err != nil || count == 0 {
		return err
	}
	if err := saveKeyLocked(keyPath, ""); err != nil {
		return err
	}
	routerAudit("provider", "provider", name, "reason", "base-changed", "outcome", "key-dropped")
	return nil
}

func existingKeyEnv(name string) string {
	list, err := loadRegistry()
	if err != nil {
		return ""
	}
	for _, p := range list {
		if p.Name == name {
			return p.KeyEnv
		}
	}
	return ""
}

func uiProviderEndpoint(w http.ResponseWriter, r *http.Request) {
	form, ok := uiForm(w, r)
	if !ok {
		uiGo(w, r, "/", "INVALID FORM")
		return
	}
	name := strings.TrimSpace(form.Get("name"))
	target := sheetTarget(name)
	base := strings.TrimSpace(form.Get("base"))
	keyEnv := strings.TrimSpace(form.Get("keyEnv"))
	if name == "" || isDemoName(name) {
		uiGo(w, r, target, "INVALID PROVIDER")
		return
	}
	if reason := baseRejectReason(base); reason != "" {
		uiGo(w, r, target, "ENDPOINT REJECTED: "+reason)
		return
	}
	if keyEnv == "" {
		keyEnv = existingKeyEnv(name)
		if keyEnv == "" {
			keyEnv = defaultKeyEnv
		}
	}
	if err := saveCustomProvider(name, base, keyEnv); err != nil {
		uiGo(w, r, target, "ENDPOINT SAVE FAILED")
		return
	}
	uiGo(w, r, target, "ENDPOINT SAVED")
}

func uiProviderEndpointReset(w http.ResponseWriter, r *http.Request) {
	form, ok := uiForm(w, r)
	if !ok {
		uiGo(w, r, "/", "INVALID FORM")
		return
	}
	name := strings.TrimSpace(form.Get("name"))
	target := sheetTarget(name)
	if name == "" || isDemoName(name) {
		uiGo(w, r, target, "INVALID PROVIDER")
		return
	}
	defaultBase := bakedDefaultBase(name)
	if defaultBase == "" {
		// A custom slot has no default: resetting it used to delete the provider
		// and leave its stored key behind on disk.
		uiGo(w, r, target, "NO DEFAULT ENDPOINT TO RESET")
		return
	}
	keyPath, err := keyFilePath(name)
	if err != nil {
		uiGo(w, r, target, "ENDPOINT RESET FAILED")
		return
	}
	err = withStateFileLocks([]string{"providers.txt", keyLockName(keyPath)}, func() error {
		list, loadErr := loadRegistry()
		if loadErr != nil {
			return loadErr
		}
		currentBase := ""
		for _, p := range list {
			if p.Name == name {
				currentBase = p.Base
				break
			}
		}
		if currentBase != "" && currentBase != defaultBase {
			if err := dropKeyForBaseChangeLocked(name, keyPath); err != nil {
				return err
			}
		}
		return removeRegistryEntryLocked(name)
	})
	if err != nil {
		uiGo(w, r, target, "ENDPOINT RESET FAILED")
		return
	}
	uiGo(w, r, target, "ENDPOINT RESET")
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	// JSON answer bodies are state snapshots too: a heuristic cache would serve
	// a stale provider list after a write.
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeAPIError(w http.ResponseWriter, msg string) {
	writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": msg})
}

// promptStateProblem reports why prompts.json cannot be read. loadPrompts
// swallows every read error and returns no prompts, so without this check the
// API would answer 200 with the built-in default while the operator's file is
// corrupt or unreadable.
func promptStateProblem() string {
	path, err := promptsPath()
	if err != nil {
		return "unavailable"
	}
	data, err := readStateFile(path)
	if err != nil {
		return "unreadable"
	}
	if len(data) == 0 {
		return ""
	}
	var ps []Prompt
	if json.Unmarshal(data, &ps) != nil {
		return "corrupt"
	}
	return ""
}

const maxRequestBytes = 1 << 16

// decodeRequest accepts only a single JSON value with the expected content
// type. A trailing value is rejected so a request cannot hide a second body.
func decodeRequest(w http.ResponseWriter, r *http.Request, v any) bool {
	raw, ok := decodeRequestRaw(w, r)
	if !ok {
		return false
	}
	return json.Unmarshal(raw, v) == nil
}

// decodeRequestRaw applies the same media type, size and strict-object checks,
// and returns the body so a caller can scan it before unmarshalling.
func decodeRequestRaw(w http.ResponseWriter, r *http.Request) (json.RawMessage, bool) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		return nil, false
	}
	dec := json.NewDecoder(boundTransportBody(w, r, maxRequestBytes))
	var raw json.RawMessage
	if dec.Decode(&raw) != nil || dec.Decode(&struct{}{}) != io.EOF {
		return nil, false
	}
	if _, err := strictObject(raw, maxRequestBytes, nil); err != nil {
		return nil, false
	}
	return raw, true
}

// stateMu serializes dashboard writes. Every mutating POST is a
// load-modify-save cycle, so parallel saves would lose updates.
var stateMu sync.Mutex

// mcpDashboardAddr holds the chosen loopback address for system1_status.
var mcpDashboardAddr atomic.Value

// retryAfterSeconds reads RFC 7231 delay-seconds or an HTTP-date. The caller
// clamps the result so a key test never blocks for minutes.
func retryAfterSeconds(v string, now time.Time) int {
	v = strings.TrimSpace(v)
	var secs int
	if _, err := fmt.Sscanf(v, "%d", &secs); err == nil {
		return secs
	}
	if t, err := http.ParseTime(v); err == nil {
		return int(t.Sub(now).Seconds())
	}
	return 0
}

// keyTestResult names a probe outcome. It never echoes a key value.
func keyTestResult(status int) string {
	switch {
	case status == http.StatusUnauthorized:
		return "INVALID KEY"
	case status == http.StatusForbidden:
		return "FORBIDDEN"
	case status == http.StatusNotFound:
		return "MODEL NOT FOUND"
	case status == http.StatusTooManyRequests:
		return "RATE LIMITED"
	case status == http.StatusBadRequest, status == http.StatusUnprocessableEntity:
		return "BAD REQUEST"
	case status == 0:
		return "ENDPOINT UNREACHABLE"
	case status >= 500:
		return "SERVER ERROR"
	default:
		return "ENDPOINT RESPONDED"
	}
}

// unlockedPost lists POST routes the router leaves unlocked. The probe/run
// routes never write state; /ui/providers/keys takes stateMu itself for its
// add/remove/clear actions so a 2s key TEST cannot stall every other save.
// /api/release writes no state either and makes an outbound SO call, so the
// write lock must not be held across it.
var unlockedPost = map[string]bool{
	"/api/keytest":              true,
	"/api/combo/run":            true,
	"/ui/combo/run":             true,
	"/ui/build":                 true,
	"/ui/providers/keys":        true,
	"/api/release":              true,
	"/api/router/v2/route-test": true,
}

// unlockedGet lists the only routes readable from another origin; every other
// GET exposes SO/provider state and requires a matching browser Origin.
var unlockedGet = map[string]bool{
	"/style.css":   true,
	"/favicon.ico": true,
}

// loopbackHost rejects DNS rebinding: a hostile name that resolves to
// 127.0.0.1 would otherwise pass any Origin==Host comparison. Any loopback IP
// accepted by the listener is accepted here.
func loopbackHost(r *http.Request) bool {
	return transportLoopbackHost(r)
}

// sameOrigin requires the Origin to equal r.Host exactly. Any other localhost
// port is still a different origin, so a name allowlist would hand every local
// dev page the write API. r.Host is loopback-validated before this runs.
// Requests without an Origin (curl, CLI clients) are allowed.
func sameOrigin(r *http.Request) bool {
	return transportSameOrigin(r)
}

// uiFrameHeaders refuses framing by other sites while keeping this dashboard's
// own sheets (same-origin iframes of /ui/...) working.
func uiFrameHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'self'")
}

func serveAsset(w http.ResponseWriter, name, contentType string) {
	data, err := fs.ReadFile(dashboardAssets, "web/"+name)
	if err != nil {
		http.Error(w, "asset missing", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	uiFrameHeaders(w)
	_, _ = w.Write(data)
}

var (
	errStateUnavailable = errors.New("state unavailable")
	errInvalidProvider  = errors.New("invalid provider")
	errInvalidField     = errors.New("invalid field")
	errInvalidModel     = errors.New("invalid model")
	errInvalidStep      = errors.New("invalid step")
	errStateWriteFailed = errors.New("state write failed")
)

// applyProviderSheet is the single trust boundary for both JSON and form saves.
// preserveModels=true keeps the stored model list (form posts only edit the key).
// rollbackSnapshots restores in reverse order and names every file it could not
// restore. It never echoes the restored values, only their base names.
func rollbackSnapshots(applied []stateFileSnapshot) error {
	failed := make([]string, 0)
	for i := len(applied) - 1; i >= 0; i-- {
		if err := applied[i].restore(); err != nil {
			failed = append(failed, filepath.Base(applied[i].path))
		}
	}
	if len(failed) == 0 {
		return nil
	}
	return fmt.Errorf("rollback failed for %s", strings.Join(failed, ", "))
}

func applyProviderSheet(req sheetProviderRequest, preserveModels bool) error {
	if req.Name == "" || isDemoName(req.Name) {
		return errInvalidProvider
	}
	exists, err := registryProviderExists(req.Name)
	if err != nil {
		return errStateUnavailable
	}
	if !exists {
		return errInvalidProvider
	}
	// An empty key field means "keep", so only a non-empty one is validated.
	if (req.Key != "" && !validKey(req.Key)) || len(req.Models) > maxModelsPerProvider {
		return errInvalidField
	}
	models := make([]string, 0, len(req.Models))
	for _, m := range req.Models {
		m = strings.TrimSpace(m)
		if !validModel(m) {
			return errInvalidModel
		}
		models = append(models, m)
	}
	keyAction := req.ClearKey || req.Key != ""
	needModels := !preserveModels
	if !keyAction && !needModels {
		return nil
	}
	keyPath, err := keyFilePath(req.Name)
	if err != nil {
		return errStateUnavailable
	}
	dir, err := stateDir()
	if err != nil {
		return errStateUnavailable
	}
	locks := make([]string, 0, 4)
	locks = append(locks, "providers.txt")
	if keyAction {
		locks = append(locks, keyLockName(keyPath))
	}
	if needModels {
		locks = append(locks, "combo.txt", "models.txt")
	}
	return withStateFileLocks(locks, func() error {
		exists, err := registryProviderExists(req.Name)
		if err != nil {
			return errStateUnavailable
		}
		if !exists {
			return errInvalidProvider
		}
		var keys []string
		if keyAction {
			var loadErr error
			keys, loadErr = loadKeys(req.Name)
			if loadErr != nil {
				return loadErr
			}
			if !req.ClearKey {
				for _, existing := range keys {
					if existing == req.Key {
						return errKeyDuplicate
					}
				}
				if len(keys) >= maxKeysPerProvider {
					return errKeyLimit
				}
			}
		}
		var nextModels map[string][]string
		var nextCombo []stateStep
		comboChanged := false
		if needModels {
			all, loadErr := loadModels()
			if loadErr != nil {
				return errStateUnavailable
			}
			all[req.Name] = models
			nextModels = all
			steps, loadErr := loadCombo()
			if loadErr != nil {
				return errStateWriteFailed
			}
			kept := make(map[string]bool, len(models))
			for _, m := range models {
				kept[m] = true
			}
			next := steps[:0]
			for _, s := range steps {
				if s.Provider != req.Name || s.Model == "" || kept[s.Model] {
					next = append(next, s)
				}
			}
			if len(next) != len(steps) {
				nextCombo = next
				comboChanged = true
			}
		}
		applied := make([]stateFileSnapshot, 0, 3)
		rollback := func(base error) error {
			if rbErr := rollbackSnapshots(applied); rbErr != nil {
				return fmt.Errorf("%w (%v)", base, rbErr)
			}
			return base
		}
		apply := func(path string, write func() error) error {
			snap, err := snapshotStateFile(path)
			if err != nil {
				return err
			}
			applied = append(applied, snap)
			return write()
		}
		comboPath := filepath.Join(dir, "combo.txt")
		modelsPath := filepath.Join(dir, "models.txt")
		if needModels {
			if comboChanged {
				if err := apply(comboPath, func() error { return writeComboLocked(nextCombo) }); err != nil {
					return rollback(errStateWriteFailed)
				}
			}
			if err := apply(modelsPath, func() error { return writeModelsLocked(nextModels) }); err != nil {
				return rollback(errStateWriteFailed)
			}
		}
		// The key is committed last: duplicate and limit checks happen before
		// any state changes, and a failed retry can safely re-apply the rest.
		if keyAction {
			if req.ClearKey {
				if err := apply(keyPath, func() error { return removeStateFile(keyPath) }); err != nil {
					return rollback(errStateWriteFailed)
				}
			} else {
				nextKeys := append(keys, req.Key)
				if err := apply(keyPath, func() error { return writeKeyList(req.Name, nextKeys) }); err != nil {
					return rollback(err)
				}
			}
		}
		return nil
	})
}

func handleProviderSheet(w http.ResponseWriter, r *http.Request) {
	var req sheetProviderRequest
	if !decodeRequest(w, r, &req) {
		writeAPIError(w, "invalid JSON")
		return
	}
	// A JSON body without "models" means key-only: keep the stored list instead
	// of replacing it with nil, which would silently wipe every model.
	if err := applyProviderSheet(req, req.Models == nil); err != nil {
		writeAPIError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func handleComboGet(w http.ResponseWriter) {
	stored, err := loadCombo()
	if err != nil {
		writeAPIError(w, "state unavailable")
		return
	}
	steps := make([]comboStepJSON, 0, len(stored))
	for _, s := range stored {
		steps = append(steps, comboStepJSON{Provider: s.Provider, Model: s.Model, Weight: s.Weight})
	}
	writeJSON(w, http.StatusOK, map[string]any{"steps": steps})
}

func handleComboSave(w http.ResponseWriter, r *http.Request) {
	var req comboRequest
	if !decodeRequest(w, r, &req) || req.Steps == nil {
		writeAPIError(w, "invalid JSON")
		return
	}
	if len(*req.Steps) > maxComboSteps {
		writeAPIError(w, "too many steps")
		return
	}
	err := withStateFileLocks([]string{"combo.txt", "providers.txt"}, func() error {
		view, err := providerView()
		if err != nil {
			return errStateUnavailable
		}
		steps := make([]stateStep, 0, len(*req.Steps))
		for _, s := range *req.Steps {
			if s.Provider == "" || isDemoName(s.Provider) || !providerExists(view, s.Provider) ||
				(s.Model != "" && !validModel(s.Model)) {
				return errInvalidStep
			}
			steps = append(steps, stateStep{Provider: s.Provider, Model: s.Model, Weight: s.Weight})
		}
		return writeComboLocked(steps)
	})
	switch {
	case errors.Is(err, errStateUnavailable):
		writeAPIError(w, "state unavailable")
		return
	case errors.Is(err, errInvalidStep):
		writeAPIError(w, "invalid step")
		return
	case err != nil:
		writeAPIError(w, "state write failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func handleComboRun(w http.ResponseWriter, r *http.Request) {
	var req comboRequest
	if !decodeRequest(w, r, &req) {
		writeAPIError(w, "invalid JSON")
		return
	}
	if len(req.Names) > maxComboSteps {
		writeAPIError(w, "too many names")
		return
	}
	if req.Steps != nil && len(*req.Steps) > maxComboSteps {
		writeAPIError(w, "too many steps")
		return
	}
	view, steps, keys, errMsg := comboRunSnapshot(req)
	if errMsg != "" {
		writeAPIError(w, errMsg)
		return
	}
	writeJSON(w, http.StatusOK, RunCombo(toComboStepsWithKeys(view, steps, keys), 0))
}

// comboRunSnapshot validates steps and captures bases plus stored keys under
// stateMu, so the network run uses one consistent credential/base pair.
func comboRunSnapshot(req comboRequest) (providersResponse, []stateStep, map[string][]string, string) {
	stateMu.Lock()
	defer stateMu.Unlock()
	view, err := providerView()
	if err != nil {
		return providersResponse{}, nil, nil, "state unavailable"
	}
	steps := make([]stateStep, 0)
	switch {
	case req.Steps != nil:
		for _, s := range *req.Steps {
			if s.Provider == "" || isDemoName(s.Provider) || !providerExists(view, s.Provider) ||
				(s.Model != "" && !validModel(s.Model)) {
				return providersResponse{}, nil, nil, "invalid step"
			}
			steps = append(steps, stateStep{Provider: s.Provider, Model: s.Model, Weight: s.Weight})
		}
	case len(req.Names) > 0:
		for _, name := range req.Names {
			if name == "" || !providerExists(view, name) {
				return providersResponse{}, nil, nil, "invalid name"
			}
			steps = append(steps, stateStep{Provider: name})
		}
	default:
		stored, err := loadCombo()
		if err != nil {
			return providersResponse{}, nil, nil, "state unavailable"
		}
		steps = append(steps, stored...)
	}
	names := make([]string, 0, len(steps))
	for _, s := range steps {
		names = append(names, s.Provider)
	}
	keys, err := snapshotKeysLocked(names)
	if err != nil {
		return providersResponse{}, nil, nil, "state unavailable"
	}
	return view, steps, keys, ""
}

// snapshotKeysLocked reads the first stored keys while stateMu is held. An
// unreadable key store fails the run instead of degrading to a keyless probe.
func snapshotKeysLocked(names []string) (map[string][]string, error) {
	keys := make(map[string][]string, len(names))
	for _, name := range names {
		if _, ok := keys[name]; ok {
			continue
		}
		ks, err := loadKeys(name)
		if err != nil {
			return nil, err
		}
		keys[name] = ks
	}
	return keys, nil
}

// toComboSteps maps stored steps onto probe steps; separated from the run so
// ordering can be asserted without a network call.
func toComboSteps(view providersResponse, steps []stateStep) ([]ComboStep, error) {
	names := make([]string, 0, len(steps))
	for _, s := range steps {
		names = append(names, s.Provider)
	}
	stateMu.Lock()
	keys, err := snapshotKeysLocked(names)
	stateMu.Unlock()
	if err != nil {
		return nil, err
	}
	return toComboStepsWithKeys(view, steps, keys), nil
}

func toComboStepsWithKeys(view providersResponse, steps []stateStep, keys map[string][]string) []ComboStep {
	runSteps := make([]ComboStep, 0, len(steps))
	for _, s := range steps {
		name := providerBreakerKey(s.Provider, s.Model)
		step := ComboStep{Name: name, Base: providerBase(view, s.Provider), Weight: s.Weight, Cost: providerCost(view, s.Provider), Model: s.Model}
		// First stored key of the provider; a rejected key then fails over to the
		// next step instead of being reported as a reachable winner.
		if ks := keys[s.Provider]; len(ks) > 0 {
			step.Key = ks[0]
		}
		runSteps = append(runSteps, step)
	}
	return runSteps
}

func runComboSteps() ([]stateStep, ComboOutcome, error) {
	stateMu.Lock()
	view, err := providerView()
	if err != nil {
		stateMu.Unlock()
		return nil, ComboOutcome{}, err
	}
	steps, err := loadCombo()
	if err != nil {
		stateMu.Unlock()
		return nil, ComboOutcome{}, err
	}
	names := make([]string, 0, len(steps))
	for _, s := range steps {
		names = append(names, s.Provider)
	}
	keys, err := snapshotKeysLocked(names)
	stateMu.Unlock()
	if err != nil {
		return nil, ComboOutcome{}, err
	}
	return steps, RunCombo(toComboStepsWithKeys(view, steps, keys), 0), nil
}

// soReleaseComplete asks the same SO endpoint the decision hub uses for a
// typed "complete" verdict. A client-supplied verdict is never trusted.
func soReleaseComplete() bool {
	// Snapshot endpoint/key under the read lock, then release it: the SO call
	// is bounded by seconds and must not stall config rotation.
	soConfigMu.RLock()
	endpoint, client := soEndpoint, soClient
	soConfigMu.RUnlock()
	key := soAPIKeyFor(endpoint)
	if endpoint == "" || baseRejectReason(endpoint) != "" ||
		(soMode() == soModeEnforcing && !sameSOEndpoint(endpoint, soEndpointDefaultBase) && !isLoopbackBase(endpoint)) {
		return false
	}
	loopback := isLoopbackBase(endpoint)
	if !loopback && key == "" {
		return false
	}
	if client == nil {
		client = &http.Client{}
	}
	// Refuse redirects: a 30x would replay x-api-key to whatever host it names.
	probe := *client
	probe.CheckRedirect = transportRefuseRedirect
	releaseQ := soQuestion{Type: "choice", Criteria: map[string]string{
		"complete":   "every attestation verified",
		"incomplete": "one or more attestations missing",
	}}
	body, err := json.Marshal(map[string]any{
		"model": "clef",
		"state": "stable release gate: verify all four attestations",
		"questions": map[string]soQuestion{
			"release": releaseQ,
		},
	})
	if err != nil {
		return false
	}
	deadline := soTimeout
	if soMode() == soModeEnforcing {
		// An enforcing release gate must not call a slow-but-healthy SO
		// incomplete at the advisory 150ms cap.
		deadline = soEnforcingTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	if !loopback && key != "" {
		req.Header.Set("x-api-key", key)
	}
	resp, err := probe.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return false
	}
	if _, err := StrictSOObject(raw, map[string]bool{
		"model": true, "routed_model": true, "provider": true, "answers": true, "usage": true,
		"session_id": true, "prompt_cache_key": true, "id": true,
	}); err != nil {
		return false
	}
	var out struct {
		Model          string              `json:"model"`
		RoutedModel    string              `json:"routed_model"`
		Provider       string              `json:"provider"`
		Answers        map[string]soAnswer `json:"answers"`
		Usage          json.RawMessage     `json:"usage"`
		SessionID      string              `json:"session_id"`
		PromptCacheKey string              `json:"prompt_cache_key"`
		ID             string              `json:"id"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return false
	}
	a, ok := out.Answers["release"]
	if !ok || a.Noul || strings.EqualFold(strings.TrimSpace(a.Type), "noul") {
		return false
	}
	valid, _, ok := validSOAnswer(a, releaseQ)
	if !ok || lowMarginProb(valid.Probabilities) || valid.Choice != "complete" || valid.Confidence < 0.8 {
		return false
	}
	models := []string{out.Model, out.RoutedModel}
	seen := false
	for _, got := range models {
		if got == "" {
			continue
		}
		seen = true
		last := got
		if i := strings.LastIndex(got, "/"); i >= 0 {
			last = got[i+1:]
		}
		if last != "clef" {
			return false
		}
	}
	return seen
}

// feedbackMutationReject is the single guard for every feedback mutation path.
func feedbackMutationReject(w http.ResponseWriter) {
	writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "result": "MUTATION TOKEN REJECT"})
}

func NewDashboardHandler() http.Handler {
	sourceDir := findSourceDir()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !loopbackHost(r) {
			writeAPIError(w, "host not allowed")
			return
		}
		if r.Method == http.MethodGet && !unlockedGet[r.URL.Path] && !sameOrigin(r) {
			writeAPIError(w, "origin not allowed")
			return
		}
		if r.Method == http.MethodPost && !unlockedPost[r.URL.Path] {
			stateMu.Lock()
			defer stateMu.Unlock()
		}
		switch r.URL.Path {
		case "/style.css":
			serveAsset(w, "style.css", "text/css; charset=utf-8")
		case "/api/logs":
			if r.Method != http.MethodGet {
				writeAPIError(w, "method not allowed")
				return
			}
			rows, err := auditLogRows()
			if err != nil {
				writeAPIError(w, "logs unavailable")
				return
			}
			writeJSON(w, http.StatusOK, rows)
		case "/api/logs/clear":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method or origin not allowed")
				return
			}
			if err := clearLogs(); err != nil {
				writeAPIError(w, "logs clear failed")
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		case "/api/router/receipts/verify":
			if r.Method != http.MethodGet {
				writeAPIError(w, "method not allowed")
				return
			}
			handleRouterReceiptsVerify(w)
		case "/api/router/v2/route-test":
			handleRouterRouteTest(w, r)
		case "/api/keytest":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method or origin not allowed")
				return
			}
			var req struct {
				Provider string `json:"provider"`
				Model    string `json:"model"`
			}
			if !decodeRequest(w, r, &req) || req.Provider == "" {
				writeAPIError(w, "invalid request")
				return
			}
			stateMu.Lock()
			var models map[string][]string
			var keys []string
			var err, keyErr, lockErr error
			var view providersResponse
			var viewErr error
			keyPath, pathErr := keyFilePath(req.Provider)
			if pathErr == nil {
				lockErr = withStateFileLocks([]string{"providers.txt", keyLockName(keyPath)}, func() error {
					models, err = loadModels()
					keys, keyErr = loadKeys(req.Provider)
					view, viewErr = providerView()
					return nil
				})
			} else {
				lockErr = pathErr
			}
			stateMu.Unlock()
			if lockErr != nil {
				viewErr = lockErr
				keyErr = lockErr
			}
			if err != nil || len(models[req.Provider]) == 0 {
				writeJSON(w, http.StatusOK, map[string]any{"status": 400, "result": "NO MODEL CONFIGURED", "winner": ""})
				return
			}
			if keyErr != nil {
				writeJSON(w, http.StatusOK, map[string]any{"status": 500, "result": "STATE UNAVAILABLE", "winner": ""})
				return
			}
			if len(keys) == 0 {
				writeJSON(w, http.StatusOK, map[string]any{"status": 400, "result": "NO KEY STORED", "winner": ""})
				return
			}
			selected := req.Model
			if selected == "" {
				selected = models[req.Provider][0]
			} else {
				configured := false
				for _, m := range models[req.Provider] {
					if m == selected {
						configured = true
						break
					}
				}
				if !configured {
					writeJSON(w, http.StatusOK, map[string]any{"status": http.StatusNotFound, "result": keyTestResult(http.StatusNotFound), "winner": ""})
					return
				}
			}
			// Test every stored key for the selected model: the first key the
			// endpoint accepts wins. A rejected key does not end the test, the
			// next stored key may still be valid. An answer about the request
			// itself (400/404/422/429/5xx) ends it: another key would not change it.
			// A 429 is quota, not the credential: back off once, audit it, and
			// retry the same key before giving up.
			if viewErr != nil {
				writeJSON(w, http.StatusOK, map[string]any{"status": 0, "result": keyTestResult(0), "winner": ""})
				return
			}
			base := providerBase(view, req.Provider)
			if !validProviderBase(base) {
				writeJSON(w, http.StatusOK, map[string]any{"status": 0, "result": keyTestResult(0), "winner": ""})
				return
			}
			probe429 := func(index int) (status int, retryAfter string) {
				if index < 1 || index > len(keys) {
					return http.StatusUnauthorized, ""
				}
				httpReq, err := http.NewRequest(http.MethodPost, base, strings.NewReader(soProbeBody(providerModel(req.Provider, selected))))
				if err != nil {
					return 0, ""
				}
				httpReq.Header.Set("Content-Type", "application/json")
				httpReq.Header.Set("Authorization", "Bearer "+keys[index-1])
				httpReq.Header.Set("x-api-key", keys[index-1])
				resp, err := keyTestClient.Do(httpReq)
				if err != nil {
					return 0, ""
				}
				defer resp.Body.Close()
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				return resp.StatusCode, resp.Header.Get("Retry-After")
			}
			outcome := http.StatusUnauthorized
			for k := 1; k <= len(keys); k++ {
				status, retryAfter := probe429(k)
				if status == http.StatusTooManyRequests {
					secs := retryAfterSeconds(retryAfter, time.Now())
					if secs < 0 {
						secs = 0
					}
					if secs > 1 {
						secs = 1 // a key test must not block for minutes
					}
					routerAudit("quota", "provider", req.Provider, "status", "429", "reason", "retry-after", "count", fmt.Sprintf("%d", secs), "outcome", "backoff")
					if secs > 0 {
						time.Sleep(time.Duration(secs) * time.Second)
					}
					status, _ = probe429(k)
					if status == http.StatusTooManyRequests {
						routerAudit("quota", "provider", req.Provider, "status", "429", "reason", "retry-after", "count", fmt.Sprintf("%d", secs), "outcome", "exhausted")
					}
				}
				if status >= 200 && status < 300 {
					writeJSON(w, http.StatusOK, map[string]any{"status": 200, "result": "WINNER " + selected, "winner": selected})
					return
				}
				outcome = status
				if status != http.StatusUnauthorized && status != http.StatusForbidden {
					break
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"status": outcome, "result": keyTestResult(outcome), "winner": ""})
		case "/api/system-prompt":
			switch r.Method {
			case http.MethodGet:
				if why := promptStateProblem(); why != "" {
					writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "prompt state " + why})
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{"prompt": loadSystemPrompt()})
			case http.MethodPost:
				if !sameOrigin(r) {
					writeAPIError(w, "origin not allowed")
					return
				}
				var req struct {
					Prompt string `json:"prompt"`
				}
				if !decodeRequest(w, r, &req) {
					writeAPIError(w, "invalid request")
					return
				}
				prompt, truncated := capSystemPrompt(req.Prompt)
				if err := saveSystemPrompt(prompt); err != nil {
					writeAPIError(w, "prompt save failed")
					return
				}
				msg := "PROMPT SAVED"
				if truncated {
					msg = "PROMPT SAVED - TRUNCATED TO 8192 CHARS"
				}
				writeJSON(w, http.StatusOK, map[string]any{"ok": true, "warning": msg})
			default:
				writeAPIError(w, "method not allowed")
			}
		case "/api/prompts/add":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method or origin not allowed")
				return
			}
			var req struct {
				Name string `json:"name"`
				Text string `json:"text"`
			}
			if !decodeRequest(w, r, &req) {
				writeAPIError(w, "invalid request")
				return
			}
			name, text := strings.TrimSpace(req.Name), strings.TrimSpace(req.Text)
			if name == "" || text == "" || len(name) > maxPromptName || len(text) > maxSystemPrompt {
				writeAPIError(w, "invalid request")
				return
			}
			if err := addPrompt(name, text); err != nil {
				writeAPIError(w, "prompt save failed")
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		case "/api/prompts":
			switch r.Method {
			case http.MethodGet:
				if why := promptStateProblem(); why != "" {
					writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "prompt state " + why})
					return
				}
				writeJSON(w, http.StatusOK, loadPrompts())
			case http.MethodPost:
				if !sameOrigin(r) {
					writeAPIError(w, "cross-origin request rejected")
					return
				}
				var req struct {
					Name string `json:"name"`
					Text string `json:"text"`
				}
				// Same bounds as /api/prompts/add: without the length checks
				// addPrompt would silently cut the text to 8192 and still
				// answer ok, which is a save the caller did not get.
				if !decodeRequest(w, r, &req) {
					writeAPIError(w, "invalid request")
					return
				}
				name, text := strings.TrimSpace(req.Name), strings.TrimSpace(req.Text)
				if name == "" || text == "" || len(name) > maxPromptName || len(text) > maxSystemPrompt {
					writeAPIError(w, "invalid request")
					return
				}
				if err := addPrompt(name, text); err != nil {
					writeAPIError(w, "prompt save failed")
					return
				}
				writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			default:
				writeAPIError(w, "method not allowed")
			}
		case "/api/health":
			if r.Method != http.MethodGet {
				writeAPIError(w, "method not allowed")
				return
			}
			writeJSON(w, http.StatusOK, healthFingerprint())
		case "/api/feedback":
			switch r.Method {
			case http.MethodGet:
				writeJSON(w, http.StatusOK, map[string]any{
					"ok": true, "readonly": true, "so_mode": soMode(),
				})
			case http.MethodPost:
				feedbackMutationReject(w)
			default:
				writeAPIError(w, "method not allowed")
			}
		case "/api/feedback/mutation", "/ui/feedback", "/api/feedback/token", "/api/operator/feedback":
			if r.Method == http.MethodPost && sameOrigin(r) {
				feedbackMutationReject(w)
				return
			}
			writeAPIError(w, "method not allowed")
		case "/api/release":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method or origin not allowed")
				return
			}
			var rel struct {
				Criteria map[string]bool `json:"criteria"`
			}
			if !decodeRequest(w, r, &rel) {
				writeAPIError(w, "invalid request")
				return
			}
			for _, name := range []string{"f1_build_equivalence", "verify_pass", "so_final_complete", "m1_approval"} {
				if !rel.Criteria[name] {
					writeJSON(w, http.StatusOK, map[string]any{"stable_release": false})
					return
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"stable_release": soReleaseComplete()})
		case "/api/providers":
			if r.Method == http.MethodPost {
				if !sameOrigin(r) {
					writeAPIError(w, "cross-origin request rejected")
					return
				}
				var req saveProviderRequest
				if !decodeRequest(w, r, &req) {
					writeAPIError(w, "invalid JSON")
					return
				}
				if err := saveCustomProvider(req.Name, req.Base, req.KeyEnv); err != nil {
					writeAPIError(w, err.Error())
					return
				}
				writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
				return
			}
			if r.Method != http.MethodGet {
				// PUT/DELETE used to fall through to the read path and answer 200.
				writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
				return
			}
			view, err := providerView()
			if err != nil {
				writeAPIError(w, "state unavailable")
				return
			}
			writeJSON(w, http.StatusOK, view)
		case "/api/providers/sheet":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method not allowed")
				return
			}
			handleProviderSheet(w, r)
		case "/api/combo":
			switch r.Method {
			case http.MethodPost:
				if !sameOrigin(r) {
					writeAPIError(w, "cross-origin request rejected")
					return
				}
				handleComboSave(w, r)
			case http.MethodGet:
				handleComboGet(w)
			default:
				// PUT/DELETE/PATCH used to fall through to the read path and answer 200.
				writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
			}
		case "/api/combo/run":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method not allowed")
				return
			}
			handleComboRun(w, r)
		case "/favicon.ico":
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusNoContent)
		case "/":
			// The dashboard itself stays read-only, and a JSON-RPC frame posted
			// here is refused before anything runs: deciding it and then
			// answering 405 emitted a receipt for a call the client was told
			// never happened. Transit transports own that decision door.
			if r.Method != http.MethodGet {
				writeAPIError(w, "method not allowed")
				return
			}
			uiMain(w, r)
		case "/ui/providers":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method or origin not allowed")
				return
			}
			uiAddProvider(w, r)
		case "/ui/providers/endpoint":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method or origin not allowed")
				return
			}
			uiProviderEndpoint(w, r)
		case "/ui/providers/reset":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method or origin not allowed")
				return
			}
			uiProviderEndpointReset(w, r)
		case "/ui/providers/remove":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method or origin not allowed")
				return
			}
			uiProviderRemove(w, r)
		case "/ui/providers/sheet":
			// Read-only: the sheet writes through /ui/providers/{endpoint,keys,models}.
			if r.Method != http.MethodGet {
				writeAPIError(w, "method not allowed")
				return
			}
			uiProviderSheet(w, r)
		case "/ui/providers/keys":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method or origin not allowed")
				return
			}
			uiProviderKey(w, r)
		case "/ui/providers/models":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method or origin not allowed")
				return
			}
			uiProviderModel(w, r)
		case "/ui/combo/add":
			if r.Method == http.MethodGet {
				uiComboAddForm(w, r)
			} else if r.Method == http.MethodPost && sameOrigin(r) {
				uiComboAdd(w, r)
			} else {
				writeAPIError(w, "method or origin not allowed")
			}
		case "/ui/combo/add/sheet":
			if r.Method != http.MethodGet {
				writeAPIError(w, "method not allowed")
				return
			}
			uiComboAddSheet(w, r)
		case "/ui/combo":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method or origin not allowed")
				return
			}
			uiComboMove(w, r)
		case "/ui/combo/sheet":
			if r.Method != http.MethodGet {
				writeAPIError(w, "method not allowed")
				return
			}
			uiComboSheet(w, r)
		case "/ui/logs":
			if r.Method != http.MethodGet {
				writeAPIError(w, "method not allowed")
				return
			}
			uiLogsSheet(w, r)
		case "/ui/prompts":
			if r.Method != http.MethodGet {
				writeAPIError(w, "method not allowed")
				return
			}
			uiPromptsSheet(w, r)
		case "/ui/prompts/add":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method or origin not allowed")
				return
			}
			uiPromptAdd(w, r)
		case "/ui/prompts/remove":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method or origin not allowed")
				return
			}
			uiPromptRemove(w, r)
		case "/ui/combo/run":
			// POST only: this is the iframe form target, never a standalone page.
			if r.Method != http.MethodPost {
				writeAPIError(w, "method not allowed")
				return
			}
			if !sameOrigin(r) {
				writeAPIError(w, "cross-origin request rejected")
				return
			}
			uiComboRun(w)
		case "/ui/build-target":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method or origin not allowed")
				return
			}
			handleUISetBuildTarget(w, r)
		case "/ui/build":
			if r.Method != http.MethodPost || !sameOrigin(r) {
				writeAPIError(w, "method or origin not allowed")
				return
			}
			handleUIBuild(w, r, sourceDir)
		default:
			writeNotFound(w, r)
		}
	})
}

// handleRouterReceiptsVerify reports the V2 receipt chain's health from the
// same verifier the gate trusts, plus the count and head hash a reviewer would
// cite. The request never names a path: only the sidecar this process writes is
// read, so the route cannot become a file oracle.
func handleRouterReceiptsVerify(w http.ResponseWriter) {
	path := RouterReceiptPath()
	if path == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "verified": false, "error": "receipt path unavailable"})
		return
	}
	count, head, err := verifyRouterReceipts(path)
	if err != nil {
		// Chain errors are safe to show. OS errors embed the path, so they
		// collapse to one category instead.
		msg := err.Error()
		if !strings.HasPrefix(msg, "router receipt:") {
			msg = "receipt chain unreadable"
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "verified": false, "receipts": count, "head": head, "error": msg})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "verified": true, "receipts": count, "head": head})
}

// handleRouterRouteTest replays staged selection. It persists no policy, score
// or request text, and makes an SO call only when the caller asks for one.
func handleRouterRouteTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !sameOrigin(r) {
		writeAPIError(w, "forbidden")
		return
	}
	raw, ok := decodeRequestRaw(w, r)
	if !ok {
		writeAPIError(w, "invalid request")
		return
	}
	if guardrailSecretHit(string(raw)) {
		writeAPIError(w, "secret in request")
		return
	}
	var req routerCLIInput
	if json.Unmarshal(raw, &req) != nil {
		writeAPIError(w, "invalid request")
		return
	}
	// The raw scan sees only pre-unescape text, and the assignment regex knows
	// only its listed key names. Scan the decoded values too, so an escape or an
	// unknown key cannot carry a credential into the router.
	var decoded any
	if json.Unmarshal(raw, &decoded) == nil && guardrailSecretHitValue(decoded) {
		writeAPIError(w, "secret in request")
		return
	}
	policy := DefaultRouterPolicy()
	if req.Policy != nil {
		if err := ValidateRouterPolicy(*req.Policy); err != nil {
			writeAPIError(w, err.Error())
			return
		}
		policy = *req.Policy
	}
	set := NewCandidateSet("route-test", req.Candidates)
	if len(set.Items) == 0 {
		writeAPIError(w, "no candidates")
		return
	}
	var (
		dec RouterDecision
		err error
	)
	if req.CallSO {
		dec, err = TwoStageSelect(set, policy, routerSOScore(req.State, "", askSOQ))
	} else {
		dec, err = ReplayRouterDecision(set, policy, req.Scores)
	}
	if err != nil {
		writeAPIError(w, "route test failed")
		return
	}
	writeJSON(w, http.StatusOK, dec)
}

// guardrailSecretHitValue scans every string in a decoded JSON value. A string
// field is judged as "key: value" as well, so the assignment heuristic still
// applies after unescaping changed the text the raw scan saw.
func guardrailSecretHitValue(v any) bool {
	switch x := v.(type) {
	case string:
		return guardrailSecretHit(x)
	case []any:
		for _, e := range x {
			if guardrailSecretHitValue(e) {
				return true
			}
		}
	case map[string]any:
		for k, e := range x {
			if s, ok := e.(string); ok {
				if guardrailSecretHit(k + ": " + s) {
					return true
				}
				continue
			}
			if guardrailSecretHitValue(e) {
				return true
			}
		}
	}
	return false
}

// writeNotFound answers a browser with the styled page and anything else with
// the JSON error shape the API clients already parse.
func writeNotFound(w http.ResponseWriter, r *http.Request) {
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "not found"})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusNotFound)
	_, _ = io.WriteString(w, `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>NOT FOUND</title><link rel="stylesheet" href="/style.css"></head><body><main class="page"><h1 class="panel-title">NOT FOUND</h1><p class="hint">That address does not exist on this dashboard.</p><p><a class="btn" href="/">BACK TO DASHBOARD</a></p></main></body></html>`)
}

// RunDashboard serves the dashboard on loopback with explicit timeouts, matching
// the MCP HTTP server, so a slow client cannot pin a connection. The write
// deadline outlasts buildTimeout or a slow build's status page is cut off.
func RunDashboard(addr string) error {
	ln, err := dashboardListener(addr)
	if err != nil {
		return err
	}
	return serveDashboard(ln)
}

// dashboardListener accepts the documented bare port and the host:port form a
// user is likely to pass to -listen, and refuses to bind off loopback.
func dashboardListener(addr string) (net.Listener, error) {
	host, port := "127.0.0.1", strings.TrimPrefix(addr, ":")
	if addr == "" {
		port = "0"
	}
	if h, p, err := net.SplitHostPort(addr); err == nil {
		host, port = h, p
	}
	if host == "" {
		host = "127.0.0.1"
	}
	if !isLoopbackHost(host) {
		return nil, fmt.Errorf("dashboard listen host must be loopback")
	}
	return net.Listen("tcp", net.JoinHostPort(host, port))
}

// serveDashboard serves the dashboard on an already bound loopback listener.
func serveDashboard(ln net.Listener) error {
	return serveDashboardContext(context.Background(), ln)
}

const (
	dashboardShutdownTimeout = 5 * time.Second
	dashboardRetryInterval   = 100 * time.Millisecond
)

// serveDashboardContext drains in-flight requests when ctx is done, instead of
// leaving a loopback server behind after its MCP transport is gone.
func serveDashboardContext(ctx context.Context, ln net.Listener) error {
	srv := newTransportServer(ln.Addr().String(), NewDashboardHandler(), buildTimeout+httpWriteTimeout)
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			shutdownCtx, done := context.WithTimeout(context.Background(), dashboardShutdownTimeout)
			defer done()
			_ = srv.Shutdown(shutdownCtx)
		case <-stopped:
		}
	}()
	err := srv.Serve(ln)
	close(stopped)
	return err
}

// startDashboardWithMCP serves the dashboard next to an MCP transport, so the
// system comes up with the MCP server and goes down with it. Port "0" lets the
// OS pick a free loopback port; a busy explicit port is retried so another live
// MCP instance takes over. The caller owns the lifecycle context: a signal
// handler here would swallow SIGTERM for every transport without its own.
func startDashboardWithMCP(ctx context.Context, port string) func() {
	port = strings.TrimPrefix(port, ":")
	if port == "" {
		port = "0"
	}
	var cleanupMu sync.Mutex
	cleanup := func() {}
	closed := false
	stopRetry := make(chan struct{})
	var stopRetryOnce sync.Once
	var retryDone chan struct{}
	serve := func(ln net.Listener) {
		addr := ln.Addr().String()
		openDone := make(chan struct{})
		nonce := ""
		release := func() {
			<-openDone
			releaseDashboardClaimNonce(addr, nonce)
		}
		cleanupMu.Lock()
		if closed {
			cleanupMu.Unlock()
			_ = ln.Close()
			return
		}
		cleanup = release
		cleanupMu.Unlock()
		mcpDashboardAddr.Store(addr)
		emitMetric(metric{Seq: 1, PID: os.Getpid(), Decision: "passthrough", Reason: "shadow", Passthrough: true, ListenAddr: addr})
		go func() {
			defer close(openDone)
			nonce = maybeOpenDashboard(ctx, addr)
		}()
		go func() {
			if err := serveDashboardContext(ctx, ln); err != nil && err != http.ErrServerClosed {
				fmt.Fprintln(os.Stderr, "dashboard:", err)
			}
			if cur, ok := mcpDashboardAddr.Load().(string); ok && cur == addr {
				mcpDashboardAddr.Store("")
			}
			release()
		}()
	}
	cleanupFn := func() {
		cleanupMu.Lock()
		closed = true
		rd := retryDone
		cleanupMu.Unlock()
		stopRetryOnce.Do(func() { close(stopRetry) })
		if rd != nil {
			<-rd
		}
		cleanupMu.Lock()
		fn := cleanup
		cleanupMu.Unlock()
		fn()
	}
	ln, err := dashboardListener(port)
	if err == nil {
		serve(ln)
		return cleanupFn
	}
	if port == "0" || !errors.Is(err, syscall.EADDRINUSE) {
		fmt.Fprintln(os.Stderr, "dashboard: not started:", err)
		return func() {}
	}
	fmt.Fprintln(os.Stderr, "dashboard: port busy, waiting:", err)
	cleanupMu.Lock()
	retryDone = make(chan struct{})
	rd := retryDone
	cleanupMu.Unlock()
	go func() {
		defer close(rd)
		ticker := time.NewTicker(dashboardRetryInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stopRetry:
				return
			case <-ticker.C:
			}
			ln, err := dashboardListener(port)
			if err == nil {
				serve(ln)
				return
			}
			if !errors.Is(err, syscall.EADDRINUSE) {
				fmt.Fprintln(os.Stderr, "dashboard: not started:", err)
				return
			}
		}
	}()
	return cleanupFn
}
