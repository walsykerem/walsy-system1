package app

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// provider is one registry slot. KeyEnv holds an env var NAME, never the key.
type provider struct {
	Name   string
	Base   string
	KeyEnv string
	Cost   int // optional per-call cost from the 4th registry column; lower is tried first
	// Meta is the optional 5th column. It carries the data policy and context
	// facts a candidate advertises; an empty value is unknown, not a promise.
	Meta providerMeta
}

// providerMeta is the optional capability and data-policy column. The format is
// key=value pairs separated by ';': region, retention, tenant, zdr, context,
// signals (codes joined by '|').
type providerMeta struct {
	Region        string
	Retention     string
	Tenant        string
	ZDR           bool
	ContextTokens int
	Signals       []string
}

func (m providerMeta) empty() bool {
	return m.Region == "" && m.Retention == "" && m.Tenant == "" && !m.ZDR &&
		m.ContextTokens == 0 && len(m.Signals) == 0
}

func (m providerMeta) String() string {
	parts := make([]string, 0, 6)
	if m.Region != "" {
		parts = append(parts, "region="+m.Region)
	}
	if m.Retention != "" {
		parts = append(parts, "retention="+m.Retention)
	}
	if m.Tenant != "" {
		parts = append(parts, "tenant="+m.Tenant)
	}
	if m.ZDR {
		parts = append(parts, "zdr=1")
	}
	if m.ContextTokens > 0 {
		parts = append(parts, "context="+strconv.Itoa(m.ContextTokens))
	}
	if len(m.Signals) > 0 {
		parts = append(parts, "signals="+strings.Join(m.Signals, "|"))
	}
	return strings.Join(parts, ";")
}

// parseProviderMeta is the registry boundary for the optional column. Every
// key and value is validated, and an unknown key is an error rather than
// silently dropped.
func parseProviderMeta(s string) (providerMeta, error) {
	var m providerMeta
	if strings.TrimSpace(s) == "" {
		return m, nil
	}
	for _, part := range strings.Split(s, ";") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			return m, fmt.Errorf("registry meta rejected")
		}
		k := strings.TrimSpace(kv[0])
		v := strings.TrimSpace(kv[1])
		switch k {
		case "region":
			if !safeMetaValue(v) {
				return m, fmt.Errorf("registry meta rejected")
			}
			m.Region = v
		case "retention":
			if !safeMetaValue(v) {
				return m, fmt.Errorf("registry meta rejected")
			}
			m.Retention = v
		case "tenant":
			if !safeMetaValue(v) {
				return m, fmt.Errorf("registry meta rejected")
			}
			m.Tenant = v
		case "zdr":
			switch v {
			case "1", "true":
				m.ZDR = true
			case "0", "false":
				m.ZDR = false
			default:
				return m, fmt.Errorf("registry meta rejected")
			}
		case "context":
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 || n > 100000000 {
				return m, fmt.Errorf("registry meta rejected")
			}
			m.ContextTokens = n
		case "signals":
			for _, code := range strings.Split(v, "|") {
				if !routerV2Contains(routerV2SignalCodes, code) {
					return m, fmt.Errorf("registry meta rejected")
				}
				m.Signals = append(m.Signals, code)
			}
		default:
			return m, fmt.Errorf("registry meta rejected")
		}
	}
	return m, nil
}

func safeMetaValue(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// bakedProviders: compile-time default registry (plan.md S1e, line 17).
// Endpoint defaults come from each provider's public API docs; user m04250
// requires every slot to show a real, editable default.
var bakedProviders = [...]provider{
	{Name: "OpenRouter", Base: "https://openrouter.ai/api/v1/systemone"},
	{Name: "Ollama Cloud", Base: "https://ollama.com/v1/systemone"},
	{Name: "v1m System One", Base: "https://v1m.ir/v1/systemone"},
	{Name: "Evren System One", Base: "https://evren-llmapi.ssyz.org.tr/v1/systemone", KeyEnv: "EVREN_API_KEY"},
	{Name: "Command Code", Base: "https://api.commandcode.ai/provider/v1/systemone", KeyEnv: "COMMANDCODE_API_KEY"},
	{Name: "Nace Drex", Base: "https://console.nace.ai/v1/systemone"},
	{Name: "Ollama Local", Base: "http://localhost:11434/v1/systemone"},
	{Name: "Flide Local", Base: "http://127.0.0.1:8788/v1/systemone"},
	{Name: "Cloudflare Clef", Base: "https://api.cloudflare.com/client/v4/accounts/YOUR_ACCOUNT_ID/ai/run/@cf/cloudflare/clef"},
	{Name: "OpenCode Zen", Base: "https://opencode.ai/zen/v1/systemone"},
	// Decision endpoint from opencode.ai/docs/console/go; model jev-1.14.
	{Name: "OpenCode Go", Base: "https://opencode.ai/inference/go/systemone/v1/systemone", KeyEnv: "OPENCODE_API_KEY"},
	// TypeSafe serves JEV directly. Appended, never inserted: existing provider
	// order is part of the operator's saved combo order.
	{Name: "TypeSafe", Base: "https://api.typesafe.ai/v1/systemone", KeyEnv: "TYPESAFE_API_KEY"},
}

// providerJEVModel is the baked JEV pin for providers that serve JEV directly.
// Other providers keep their configured model or the clef default.
var providerJEVModel = map[string]string{
	"TypeSafe": "jev-1.16.0",
}

func providerJEVModelFor(name string) string {
	if i := strings.IndexByte(name, '/'); i > 0 {
		name = name[:i]
	}
	return providerJEVModel[name]
}

func bakedRegistry() []provider {
	return append([]provider(nil), bakedProviders[:]...)
}

func registryPath() (string, error) {
	home, err := userHomeDir()
	if err != nil {
		return "", fmt.Errorf("home unavailable")
	}
	return filepath.Join(home, ".walsy-system1", "providers.txt"), nil
}

// loadRegistry reads the fixed #10 slot path; missing file is not an error.
func loadRegistry() ([]provider, error) {
	list, _, err := loadRegistryWithOverrides()
	return list, err
}

// loadRegistryWithOverrides also reports which names own a registry line, so
// the UI can offer a reset back to the baked default.
func loadRegistryWithOverrides() ([]provider, map[string]bool, error) {
	path, err := registryPath()
	if err != nil {
		return bakedRegistry(), nil, nil
	}
	return loadRegistryFromWithOverrides(path)
}

// loadRegistryFrom is the parameterizable trust-boundary check used by tests.
func loadRegistryFrom(path string) ([]provider, error) {
	list, _, err := loadRegistryFromWithOverrides(path)
	return list, err
}

func loadRegistryFromWithOverrides(path string) ([]provider, map[string]bool, error) {
	data, err := readRegistryData(path)
	if err != nil {
		return nil, nil, err
	}
	lines, err := parseRegistryLines(data)
	if err != nil {
		return nil, nil, err
	}
	enforcing := soMode() == soModeEnforcing
	// shortcut: a costed loopback line defines the local probe pool and drops
	// baked loopback slots; uncosted registries keep every baked slot. Upgrade:
	// expose slot priority in the UI instead of inferring it from the cost column.
	explicitLocal := false
	for _, p := range lines {
		if enforcing && soProviderOverrideDeniedLine(p) {
			continue
		}
		if p.Cost > 0 && isLoopbackBase(p.Base) {
			explicitLocal = true
			break
		}
	}
	out := bakedRegistry()
	if explicitLocal {
		kept := out[:0]
		for _, p := range out {
			if !isLoopbackBase(p.Base) {
				kept = append(kept, p)
			}
		}
		out = kept
	}
	index := make(map[string]int, len(out)+len(lines))
	for i, p := range out {
		index[p.Name] = i
	}
	overrides := make(map[string]bool)
	for _, p := range lines {
		if enforcing && soProviderOverrideDeniedLine(p) {
			routerAudit("provider", "reason", soProviderOverrideDenied)
			continue
		}
		overrides[p.Name] = true
		if i, ok := index[p.Name]; ok {
			out[i] = p // a later line for the same name wins
		} else {
			index[p.Name] = len(out)
			out = append(out, p)
		}
	}
	return out, overrides, nil
}

// readRegistryData applies the 0600 regular non-symlink trust boundary.
func readRegistryData(path string) ([]byte, error) {
	if _, err := stateRootIfSafe(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("registry dir rejected")
	}
	st, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("registry stat failed")
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("registry symlink rejected")
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("registry not regular")
	}
	if st.Mode().Perm() != 0600 {
		return nil, fmt.Errorf("registry mode rejected")
	}
	f, err := openStateRead(path)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("registry symlink rejected")
		}
		return nil, fmt.Errorf("registry read failed")
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0600 {
		return nil, fmt.Errorf("registry mode rejected")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxStateFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("registry read failed")
	}
	if len(data) > maxStateFileBytes {
		return nil, fmt.Errorf("registry too large")
	}
	return data, nil
}

// parseRegistryLines validates newline-separated name,base,keyEnv lines.
func parseRegistryLines(data []byte) ([]provider, error) {
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil, nil
	}
	out := make([]provider, 0)
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if len(out) >= maxProviders {
			return nil, fmt.Errorf("registry has too many providers")
		}
		if strings.Contains(line, "\r") {
			return nil, fmt.Errorf("registry line has CR")
		}
		fields := strings.Split(line, ",")
		if len(fields) != 3 && len(fields) != 4 && len(fields) != 5 {
			return nil, fmt.Errorf("registry line needs 3 to 5 fields")
		}
		name := strings.TrimSpace(fields[0])
		base := strings.TrimSpace(fields[1])
		keyEnv := strings.TrimSpace(fields[2])
		if name == "" || base == "" || keyEnv == "" {
			return nil, fmt.Errorf("registry line has empty field")
		}
		// Same field rules as writeRegistryLines: a line the registry accepts
		// on load must be writable, or remove/save wedges on the poisoned line.
		if len(name) > maxProviderNameLen || hasControl(name+base+keyEnv) {
			return nil, fmt.Errorf("registry field rejected")
		}
		if isDemoName(name) {
			return nil, fmt.Errorf("registry name rejected")
		}
		if !validProviderBase(base) {
			return nil, fmt.Errorf("registry endpoint rejected")
		}
		cost := 0
		if len(fields) >= 4 {
			var err error
			cost, err = strconv.Atoi(strings.TrimSpace(fields[3]))
			if err != nil || cost < 0 {
				return nil, fmt.Errorf("registry cost rejected")
			}
		}
		var meta providerMeta
		if len(fields) == 5 {
			var err error
			meta, err = parseProviderMeta(fields[4])
			if err != nil {
				return nil, err
			}
		}
		out = append(out, provider{Name: name, Base: base, KeyEnv: keyEnv, Cost: cost, Meta: meta})
	}
	return out, nil
}

// parseRegistryLinesForEdit is parseRegistryLines for the repair path: a line
// that no longer parses is dropped instead of wedging every remove or save.
// dropped reports that a rewrite is needed even when the caller's own target
// line was not found, so a poisoned line can always be removed.
func parseRegistryLinesForEdit(data []byte) (lines []provider, dropped bool, err error) {
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil, false, nil
	}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		got, lineErr := parseRegistryLines([]byte(line))
		if lineErr != nil {
			dropped = true
			continue
		}
		lines = append(lines, got...)
	}
	if len(lines) > maxProviders {
		return nil, false, fmt.Errorf("registry has too many providers")
	}
	return lines, dropped, nil
}

// writeRegistryLines promotes a validated 0600 temp file over the registry.
func writeRegistryLines(lines []provider) error {
	path, err := registryPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("registry dir failed")
	}
	if _, err := stateRootIfSafe(dir); err != nil {
		return fmt.Errorf("registry dir failed")
	}
	if len(lines) > maxProviders {
		return fmt.Errorf("registry has too many providers")
	}
	var b strings.Builder
	for _, p := range lines {
		if p.Name == "" || p.Base == "" || p.KeyEnv == "" || p.Cost < 0 || isDemoName(p.Name) ||
			len(p.Name) > maxProviderNameLen ||
			strings.ContainsRune(p.Name+p.Base+p.KeyEnv, ',') || hasControl(p.Name+p.Base+p.KeyEnv) ||
			!validProviderBase(p.Base) {
			return fmt.Errorf("invalid field")
		}
		meta := p.Meta.String()
		if _, err := parseProviderMeta(meta); err != nil {
			return fmt.Errorf("invalid field")
		}
		b.WriteString(p.Name)
		b.WriteByte(',')
		b.WriteString(p.Base)
		b.WriteByte(',')
		b.WriteString(p.KeyEnv)
		if p.Cost > 0 || meta != "" {
			b.WriteByte(',')
			b.WriteString(strconv.Itoa(p.Cost))
		}
		if meta != "" {
			b.WriteByte(',')
			b.WriteString(meta)
		}
		b.WriteByte('\n')
	}
	f, err := os.CreateTemp(dir, ".providers-*")
	if err != nil {
		return fmt.Errorf("temp file failed")
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return fmt.Errorf("temp mode failed")
	}
	if _, err := f.WriteString(b.String()); err != nil {
		f.Close()
		return fmt.Errorf("temp write failed")
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("temp sync failed")
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("temp close failed")
	}
	if _, err := loadRegistryFrom(tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("registry replace failed")
	}
	// The rename already committed the new registry. A failed directory sync is
	// a durability nit, not a failed write, so it must not be reported as one:
	// the caller would retry a save that already landed.
	_ = syncDir(dir)
	return nil
}

// removeRegistryEntry drops one registry line; baked defaults then return.
func removeRegistryEntry(name string) error {
	if name == "" || isDemoName(name) {
		return fmt.Errorf("invalid field")
	}
	return withStateFileNamedLock("providers.txt", func() error {
		return removeRegistryEntryLocked(name)
	})
}

func removeRegistryEntryLocked(name string) error {
	if name == "" || isDemoName(name) {
		return fmt.Errorf("invalid field")
	}
	path, err := registryPath()
	if err != nil {
		return err
	}
	data, err := readRegistryData(path)
	if err != nil {
		return err
	}
	lines, dropped, err := parseRegistryLinesForEdit(data)
	if err != nil {
		return err
	}
	out := make([]provider, 0, len(lines))
	changed := false
	for _, p := range lines {
		if p.Name == name {
			changed = true
			continue
		}
		out = append(out, p)
	}
	if !changed && !dropped {
		return nil
	}
	return writeRegistryLines(out)
}

const soProviderOverrideDenied = "so-provider-override-denied"

const flideLocalKeyEnv = "FLIDE_API_KEY"

// soProviderOverrideDeniedLine reports a registry line that would replace a
// baked provider, its SO credential, or bind an unrelated env secret to a
// baked/loopback slot in enforcing mode.
func soProviderOverrideDeniedLine(p provider) bool {
	if sameSOEndpointIgnoringQuery(p.Base, bakedBase("Evren System One")) || strings.EqualFold(p.KeyEnv, "EVREN_API_KEY") {
		return true
	}
	for _, b := range bakedProviders {
		if b.KeyEnv != "" && strings.EqualFold(b.KeyEnv, p.KeyEnv) {
			return true
		}
	}
	if strings.EqualFold(p.KeyEnv, flideLocalKeyEnv) && !strings.EqualFold(p.Name, "Flide Local") {
		return true
	}
	for _, b := range bakedProviders {
		if sameSOEndpointIgnoringQuery(p.Base, b.Base) && !strings.EqualFold(p.Name, b.Name) {
			return true
		}
		if strings.EqualFold(b.Name, p.Name) {
			return !(b.Name == "Flide Local" && bakedEquivalentLoopback(b, p))
		}
	}
	return false
}

// bakedEquivalentLoopback lets a baked loopback slot change port without
// leaving loopback or changing the API path, so it stays a baked-equivalent pin.
func bakedEquivalentLoopback(b, p provider) bool {
	bu, err := url.Parse(b.Base)
	if err != nil || bu.User != nil || !isLoopbackHost(bu.Hostname()) {
		return false
	}
	pu, err := url.Parse(p.Base)
	return err == nil && pu.User == nil && isLoopbackHost(pu.Hostname()) &&
		strings.EqualFold(pu.Scheme, bu.Scheme) && pu.Path == bu.Path
}

func bakedBase(name string) string {
	if name == "Evren" {
		return bakedBase("Evren System One")
	}
	for _, p := range bakedProviders {
		if p.Name == name {
			return p.Base
		}
	}
	return ""
}

// validProviderBase permits remote HTTPS and loopback HTTP/HTTPS. Client-side
// listeners stay loopback-only; this is only an outbound provider endpoint.
func validProviderBase(base string) bool {
	return baseRejectReason(base) == ""
}

// SOEndpointRejectReason applies the provider URL boundary before a command
// loads or sends a key. The core gate calls baseRejectReason directly.
func SOEndpointRejectReason(base string) string { return baseRejectReason(base) }

// SOEndpointIsLoopback gates keyless local mocks; verdicts must not be forged
// by an unauthenticated endpoint on a remote host.
func SOEndpointIsLoopback(base string) bool { return isLoopbackBase(base) }

// baseRejectReason names why a base would leak a key or cannot be called, so
// the UI can say it instead of silently snapping the field back.
func baseRejectReason(base string) string {
	u, err := url.Parse(base)
	switch {
	case err != nil || u.Hostname() == "":
		return "NEEDS A FULL URL WITH https:// AND A HOST"
	case u.User != nil:
		return "CREDENTIALS BELONG IN THE KEY FIELD, NOT THE URL"
	case strings.EqualFold(u.Scheme, "https"):
		return ""
	case strings.EqualFold(u.Scheme, "http") && isLoopbackHost(u.Hostname()):
		return ""
	case strings.EqualFold(u.Scheme, "http"):
		return "PLAIN HTTP ONLY FOR 127.0.0.1 OR localhost, USE https:// HERE"
	}
	return "SCHEME MUST BE http OR https"
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isLoopbackBase(base string) bool {
	u, err := url.Parse(base)
	return err == nil && isLoopbackHost(u.Hostname())
}

// pinTTL bounds how long a sticky provider stays trusted without a fresh
// success. RAM only: restart -> empty -> config order.
const pinTTL = 15 * time.Minute

// pin is the sticky winner. RAM only: restart -> empty -> config order.
type pin struct {
	mu      sync.Mutex
	name    string
	list    []provider
	expires time.Time
	gen     atomic.Uint64 // engine identity; bumped on pin change, never time-based
}

func newPin(list []provider) *pin {
	return &pin{list: append([]provider(nil), list...)}
}

func (p *pin) current() provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Clock expiry drops the sticky choice but never rotates engine identity.
	if p.name != "" && !time.Now().Before(p.expires) {
		p.name = ""
		p.expires = time.Time{}
	}
	if p.name != "" && time.Now().Before(p.expires) {
		for _, pr := range p.list {
			if pr.Name == p.name {
				return pr
			}
		}
	}
	if len(p.list) == 0 {
		return provider{}
	}
	return p.list[0]
}

func (p *pin) markSuccess(name string) {
	p.mu.Lock()
	want := p.name
	if want == "" || !time.Now().Before(p.expires) {
		if len(p.list) > 0 {
			want = p.list[0].Name
		}
	}
	if want != "" && want != name {
		p.gen.Add(1)
	}
	p.name = name
	p.expires = time.Now().Add(pinTTL)
	p.mu.Unlock()
}

// generation reports the current engine identity. Never a TTL or wall clock.
func (p *pin) generation() uint64 { return p.gen.Load() }
