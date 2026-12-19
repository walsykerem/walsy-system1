package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoop14Keytest403DoesNotAdvanceModel(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	html, err := os.ReadFile(filepath.Join("internal", "app", "web", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(html)
	start := strings.Index(src, "    // Item 3+6:")
	end := strings.Index(src, "    // The reload above")
	if start < 0 || end <= start {
		t.Fatal("keytest block markers missing from index.html")
	}
	block := src[start:end]
	harness := `
const assert = require('assert');
const modelMock = {
  options: [{value: 'm1'}, {value: 'm2'}],
  selectedIndex: 0,
  value: 'm1',
  _change: [],
  addEventListener(type, fn) { if (type === 'change') this._change.push(fn); },
  dispatchEvent(ev) { if (ev.type === 'change') this._change.forEach(fn => fn(ev)); return true; }
};
const resultMock = {textContent: ''};
const btnMock = {
  disabled: false,
  _click: [],
  addEventListener(type, fn) { if (type === 'click') this._click.push(fn); },
  click() { if (this.disabled) return; this._click.forEach(fn => fn()); }
};
global.document = {
  querySelector(sel) { if (sel === '[data-test=keytest]') return btnMock; return null; },
  getElementById(id) {
    if (id === 'keytest-model') return modelMock;
    if (id === 'keytest-result') return resultMock;
    if (id === 'keytest-provider') return {value: 'P'};
    return null;
  }
};
let calls = 0, resolveFirst;
global.fetch = function () {
  calls++;
  return new Promise(resolve => {
    resolveFirst = () => resolve({ok: true, status: 200, json: () => Promise.resolve({status: 403, result: 'KEY REJECTED'})});
  });
};
` + block + `
(async () => {
  btnMock.click();
  await new Promise(r => setTimeout(r, 0));
  assert.strictEqual(calls, 1, 'only the selected model is probed');
  assert.strictEqual(btnMock.disabled, true, 'button stays disabled while the probe is pending');
  resolveFirst();
  await new Promise(r => setTimeout(r, 0));
  assert.strictEqual(calls, 1, 'a 403 does not start another model request');
  assert.strictEqual(modelMock.value, 'm1', 'select does not advance to a later model');
  assert.strictEqual(modelMock.selectedIndex, 0);
  assert.strictEqual(resultMock.textContent, 'KEY REJECTED');
  assert.strictEqual(btnMock.disabled, false, 'button re-enables after the probe finishes');
})().catch(e => { console.error(e); process.exit(1); });
`
	dir := t.TempDir()
	path := filepath.Join(dir, "keytest_harness.cjs")
	if err := os.WriteFile(path, []byte(harness), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, path).CombinedOutput()
	if err != nil {
		t.Fatalf("node harness failed: %v\n%s", err, out)
	}
}
