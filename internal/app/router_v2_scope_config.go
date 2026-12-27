package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

const routerScopeConfigVersion = 1
const routerScopeConfigMaxBytes = 1 << 20

type RouterScopeDesired struct {
	Quota            RouterQuota `json:"quota,omitempty"`
	PIIProfile       string      `json:"pii_profile,omitempty"`
	MaxInputBytes    int         `json:"max_input_bytes,omitempty"`
	MaxInputTokens   int         `json:"max_input_tokens,omitempty"`
	TimeoutMS        int         `json:"timeout_ms,omitempty"`
	MinEnvelopeScore float64     `json:"min_envelope_score,omitempty"`
}

type RouterScopeObserved struct {
	Requests int64 `json:"requests"`
	Tokens   int64 `json:"tokens"`
	Denials  int64 `json:"denials"`
	Selected int64 `json:"selected"`
}

type RouterScopeConfig struct {
	Desired    RouterScopeDesired  `json:"desired"`
	Observed   RouterScopeObserved `json:"observed"`
	Generation int                 `json:"generation"`
}

type RouterScopeConfigFile struct {
	Version    int                          `json:"version"`
	Generation int                          `json:"generation"`
	Scopes     map[string]RouterScopeConfig `json:"scopes"`
}

var routerScopeConfigMu sync.Mutex

func RouterScopeConfigPath() (string, error) {
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "router-v2-scopes.json"), nil
}

func defaultRouterScopeConfigFile() RouterScopeConfigFile {
	return RouterScopeConfigFile{Version: routerScopeConfigVersion, Scopes: map[string]RouterScopeConfig{}}
}

// ForScope returns the configured pair or a synthesized read-only default for
// a scope that has no file entry. Callers never mutate the shared map value.
func (f RouterScopeConfigFile) ForScope(scope string) RouterScopeConfig {
	scope, ok := NormalizeRouterScope(scope)
	if !ok {
		scope = "public"
	}
	if cfg, found := f.Scopes[scope]; found {
		return cfg
	}
	return RouterScopeConfig{Desired: RouterScopeDesired{Quota: RouterQuota{}}, Generation: f.Generation}
}

func normalizeRouterScopeConfigScopes(f *RouterScopeConfigFile) error {
	out := make(map[string]RouterScopeConfig, len(f.Scopes))
	for scope, cfg := range f.Scopes {
		norm, ok := NormalizeRouterScope(scope)
		if !ok || norm == "" {
			return fmt.Errorf("scope config: invalid scope")
		}
		if _, dup := out[norm]; dup {
			return fmt.Errorf("scope config: duplicate scope")
		}
		out[norm] = cfg
	}
	f.Scopes = out
	return nil
}

func validateRouterScopeConfigFile(f RouterScopeConfigFile) error {
	if f.Version != 0 && f.Version != routerScopeConfigVersion {
		return fmt.Errorf("scope config: unsupported version")
	}
	if f.Generation < 0 {
		return fmt.Errorf("scope config: negative generation")
	}
	for scope, cfg := range f.Scopes {
		if _, ok := NormalizeRouterScope(scope); !ok || scope == "" {
			return fmt.Errorf("scope config: invalid scope")
		}
		if cfg.Generation < 0 {
			return fmt.Errorf("scope config: negative scope generation")
		}
		d := cfg.Desired
		if d.PIIProfile != "" && d.PIIProfile != "off" && d.PIIProfile != "minimize" {
			return fmt.Errorf("scope config: invalid pii profile")
		}
		for _, n := range []int{d.Quota.MaxConcurrency, d.Quota.RPM, d.Quota.TPM,
			d.Quota.WindowSeconds, d.Quota.PublicMaxConcurrency, d.Quota.PublicRPM,
			d.Quota.PublicTPM, d.MaxInputBytes, d.MaxInputTokens, d.TimeoutMS} {
			if n < 0 {
				return fmt.Errorf("scope config: negative limit")
			}
		}
		if d.MaxInputBytes > 16<<20 || d.MaxInputTokens > 1<<20 || d.TimeoutMS > 600000 {
			return fmt.Errorf("scope config: limit out of range")
		}
		if d.MinEnvelopeScore < 0 || d.MinEnvelopeScore >= 1 {
			return fmt.Errorf("scope config: min_envelope_score must be in [0,1)")
		}
	}
	return nil
}

func LoadRouterScopeConfig(path string) (RouterScopeConfigFile, error) {
	if path == "" {
		return RouterScopeConfigFile{}, errors.New("scope config: empty path")
	}
	routerScopeConfigMu.Lock()
	defer routerScopeConfigMu.Unlock()
	return loadRouterScopeConfigLocked(path)
}

func loadRouterScopeConfigLocked(path string) (RouterScopeConfigFile, error) {
	dir := filepath.Dir(path)
	if home, herr := userHomeDir(); herr == nil && dir == filepath.Join(home, routerDir) {
		if _, err := stateRootIfSafe(dir); err != nil {
			return RouterScopeConfigFile{}, errors.New("scope config: unsafe state root")
		}
	}
	b, st, err := readStateFileStamped(path)
	if err != nil {
		return RouterScopeConfigFile{}, fmt.Errorf("scope config: %w", err)
	}
	if st == nil {
		return RouterScopeConfigFile{}, fmt.Errorf("scope config: missing: %w", os.ErrNotExist)
	}
	if len(b) == 0 {
		return RouterScopeConfigFile{}, errors.New("scope config: empty")
	}
	var f RouterScopeConfigFile
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return RouterScopeConfigFile{}, fmt.Errorf("scope config: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return RouterScopeConfigFile{}, errors.New("scope config: trailing data")
	}
	if err := normalizeRouterScopeConfigScopes(&f); err != nil {
		return RouterScopeConfigFile{}, err
	}
	if err := validateRouterScopeConfigFile(f); err != nil {
		return RouterScopeConfigFile{}, err
	}
	if f.Version == 0 {
		f.Version = routerScopeConfigVersion
	}
	if f.Scopes == nil {
		f.Scopes = map[string]RouterScopeConfig{}
	}
	return f, nil
}

// SaveRouterScopeConfig writes atomically and keeps the previous file as the
// single rollback point. Observed counters are refreshed from the local meter
// so desired and observed travel together.
func SaveRouterScopeConfig(path string, f RouterScopeConfigFile) (RouterScopeConfigFile, error) {
	if path == "" {
		return RouterScopeConfigFile{}, errors.New("scope config: empty path")
	}
	if !routerV2Enabled() {
		return RouterScopeConfigFile{}, errors.New("scope config: router v2 disabled")
	}
	routerScopeConfigMu.Lock()
	defer routerScopeConfigMu.Unlock()
	old, err := loadRouterScopeConfigLocked(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return RouterScopeConfigFile{}, err
	}
	hasOld := err == nil
	f.Version = routerScopeConfigVersion
	f.Generation = old.Generation + 1
	if f.Scopes == nil {
		f.Scopes = map[string]RouterScopeConfig{}
	}
	if err := normalizeRouterScopeConfigScopes(&f); err != nil {
		return RouterScopeConfigFile{}, err
	}
	for scope, cfg := range f.Scopes {
		snap := routerLocalMeter.Snapshot(scope)
		cfg.Observed = RouterScopeObserved{Requests: snap.Requests, Tokens: snap.Tokens,
			Denials: snap.Denials, Selected: snap.Selected}
		cfg.Generation = f.Generation
		f.Scopes[scope] = cfg
	}
	if err := validateRouterScopeConfigFile(f); err != nil {
		return RouterScopeConfigFile{}, err
	}
	if hasOld {
		if err := writeRouterScopeFile(path+".bak", old); err != nil {
			return RouterScopeConfigFile{}, err
		}
	}
	if err := writeRouterScopeFile(path, f); err != nil {
		return RouterScopeConfigFile{}, err
	}
	return f, nil
}

// RollbackRouterScopeConfig restores the last saved file. The restored file
// keeps a higher generation than the current one, so a stale writer cannot win
// by generation alone.
func RollbackRouterScopeConfig(path string) (RouterScopeConfigFile, error) {
	if path == "" {
		return RouterScopeConfigFile{}, errors.New("scope config: empty path")
	}
	if !routerV2Enabled() {
		return RouterScopeConfigFile{}, errors.New("scope config: router v2 disabled")
	}
	routerScopeConfigMu.Lock()
	defer routerScopeConfigMu.Unlock()
	cur, err := loadRouterScopeConfigLocked(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return RouterScopeConfigFile{}, err
	}
	old, err := loadRouterScopeConfigLocked(path + ".bak")
	if err != nil {
		return RouterScopeConfigFile{}, err
	}
	old.Version = routerScopeConfigVersion
	old.Generation = cur.Generation + 1
	if err := writeRouterScopeFile(path, old); err != nil {
		return RouterScopeConfigFile{}, err
	}
	if err := os.Remove(path + ".bak"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return RouterScopeConfigFile{}, err
	}
	return old, nil
}

func writeRouterScopeFile(path string, f RouterScopeConfigFile) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if len(b) > routerScopeConfigMaxBytes {
		return errors.New("scope config: too large")
	}
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
			return errors.New("scope config: target rejected")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".router-scopes-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	return syncDir(dir)
}
