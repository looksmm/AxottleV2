'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const ts = require('../../web/admin/node_modules/typescript');
const src = fs.readFileSync(
  path.resolve(__dirname, '../../web/admin/components/new/flow-studio/settings.jsx'),
  'utf8',
);
const mod = {};
const { outputText, diagnostics } = ts.transpileModule(src, {
  fileName: 'settings.jsx',
  reportDiagnostics: true,
  compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.React, target: ts.ScriptTarget.ES2020 },
});
assert.equal(diagnostics.length, 0);
new Function('exports', outputText)(mod);
test('XHTTP entry preserves nested XMUX, accepts numeric singleton limits and resets fields', () => {
  const x = mod.checkedEntryExtra({
    xPaddingBytes: '100-800',
    xmux: { maxConnections: 3, maxConcurrency: 0, hKeepAlivePeriod: '-1', cMaxReuseTimes: '200-250' },
  });
  assert.deepEqual(x, {
    xPaddingBytes: '100-800',
    xmux: { maxConnections: '3', hKeepAlivePeriod: -1, cMaxReuseTimes: '200-250' },
  });
  assert.deepEqual(mod.checkedEntryExtra(x), x);
  assert.deepEqual(mod.checkedEntryExtra({ xmux: { hKeepAlivePeriod: '', maxConnections: '' } }), {});
  assert.equal(mod.checkedEntryExtra(null), null);
  assert.deepEqual(mod.clientOptions({ maxConcurrency: '16-32', maxConnections: '0' }), {
    managed: true,
    maxConcurrency: '16-32',
  });
});
test('XHTTP entry rejects unsupported keys, conflicting limits and invalid ranges', () => {
  for (const bad of [
    { xmux: { maxConnections: 4, maxConcurrency: 8 } },
    { xmux: { hKeepAlivePeriod: '30-60' } },
    { xmux: { maxConnections: 65 } },
    { xmux: { maxConcurrency: '16-2' } },
    { xmux: { arbitrary: '1' } },
    { downloadSettings: {} },
    { xmux: [] },
    { xPaddingBytes: '2000' },
  ])
    assert.throws(() => mod.checkedEntryExtra(bad));
});

test('editing one XMUX limit resets only its peer, including after a preset', () => {
  const initial = Object.freeze({ maxConnections: '2-6', hKeepAlivePeriod: 300, cMaxReuseTimes: '250-400' });
  const streams = mod.changeXHTTPField(initial, 'maxConcurrency', '16-32');
  assert.deepEqual(mod.checkedEntryExtra({ xmux: streams }), {
    xmux: { maxConcurrency: '16-32', hKeepAlivePeriod: 300, cMaxReuseTimes: '250-400' },
  });
  const connections = mod.changeXHTTPField(streams, 'maxConnections', '4');
  assert.deepEqual(mod.flowTransport(connections), { ...initial, managed: true, maxConnections: '4' });
  assert.equal(mod.changeXHTTPField(connections, 'hMaxRequestTimes', '100').maxConnections, '4');
  for (const neutral of [0, '0', '', ' ', '16-', '-1', '32-16', '1025']) {
    assert.equal(mod.changeXHTTPField(initial, 'maxConcurrency', neutral).maxConnections, '2-6');
  }
  assert.throws(
    () => mod.checkedEntryExtra({ xmux: { maxConcurrency: '16-32', maxConnections: '4' } }),
    /maxConnections.*maxConcurrency/,
  );
});

test('XMUX selection remembers validated values separately and only serializes the active limit', () => {
  const values = { maxConnections: '4', maxConcurrency: '16-32', hKeepAlivePeriod: 300 };
  const memo = mod.xmuxMemory(values);
  assert.deepEqual(memo, { maxConnections: '4', maxConcurrency: '16-32' });
  assert.deepEqual(mod.xmuxMemory({ maxConnections: '65', maxConcurrency: '32-16' }), {});
  for (const key of ['maxConnections', 'maxConcurrency', '']) {
    const expected = { hKeepAlivePeriod: 300 };
    if (key) expected[key] = values[key];
    const next = mod.selectXMUX(values, key, memo);
    assert.deepEqual(mod.checkedEntryExtra({ xmux: next }), { xmux: expected });
    assert.deepEqual(mod.flowTransport(next), { managed: true, ...expected });
  }
});
