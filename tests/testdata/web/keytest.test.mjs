import fs from 'node:fs';
import assert from 'node:assert/strict';

const htmlPath = process.argv[2];
const src = fs.readFileSync(htmlPath, 'utf8');
const startMarker = 'function keyEnabled() {';
const endMarker = '\n    }\n    // The reload above';
const start = src.indexOf(startMarker);
const end = src.indexOf(endMarker, start);
assert.ok(start >= 0 && end > start, 'keytest handler block not found');
const block = src.slice(start, end + '\n    }'.length);

let click;
const keyResult = { textContent: '' };
const keyModel = {
  value: 'm',
  options: [],
  selectedIndex: 0,
  addEventListener() {},
  dispatchEvent() {},
};
const keyBtn = {
  disabled: false,
  addEventListener(type, fn) { if (type === 'click') click = fn; },
};
globalThis.document = {
  querySelector() { return keyBtn; },
  getElementById(id) {
    if (id === 'keytest-model') return keyModel;
    if (id === 'keytest-result') return keyResult;
    if (id === 'keytest-provider') return { value: 'p' };
    return null;
  },
};
globalThis.Event = class Event {};
let mode = 'error';
globalThis.fetch = async function () {
  if (mode === 'error') return { ok: false, status: 400, json: async () => ({ ok: false, error: 'bad key' }) };
  return { ok: true, status: 200, json: async () => ({ ok: true, result: 'OK' }) };
};

eval(block);
assert.ok(click, 'click handler not registered');

await click();
await new Promise((resolve) => setImmediate(resolve));
assert.equal(keyResult.textContent, 'bad key', '400 response must surface server error');
assert.equal(keyBtn.disabled, false, 'button must reenable after a 400');

keyResult.textContent = '';
mode = 'success';
await click();
await new Promise((resolve) => setImmediate(resolve));
assert.equal(keyResult.textContent, 'OK', '200 response must surface result');
assert.equal(keyBtn.disabled, false, 'button must reenable after a 200');

console.log('PASS keytest 400 error surfaced; 200 result surfaced');
