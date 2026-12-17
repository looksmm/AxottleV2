#!/usr/bin/env node
'use strict';
// The external application's component slots are bound once at build time.
// Replace only our own, pinned function declarations. Never rewrite translated
// text in a running React tree or infer component identity from visible labels.
const path = require('node:path'),
  crypto = require('node:crypto'),
  assert = require('node:assert/strict'),
  vm = require('node:vm');
const ts = require('../../web/admin/node_modules/typescript');
const hashes = require('./operations-191.json');
const dir = path.resolve(__dirname, '../../web/admin/components/new/operations');
const { pollVisible } = require(path.join(dir, 'poll.cjs'));
const inputs = {
  login: [
    'app/login/page-e22e67208e91d407.js',
    'e22e67208e91d4070eafae1e0213ccf5b1b0ae2ae7fc588d53c58d53163912a5',
  ],
  client: ['1701-5cd641bc8d61173a.js', '5cd641bc8d61173a4db0fd044c9798ff130465e1697700b692cc560aa7a9f460'],
  layout: [
    'app/new/layout-cb6a73c74597eb82.js',
    'cb6a73c74597eb823bfa7a8af3333de1b54465e7d323ed1f5e291af3693c7189',
  ],
  settings: [
    'app/new/settings/page-06e4c4eb5cbeb880.js',
    '06e4c4eb5cbeb880755e275f045ace5816169650d2b94c8b00384d36bd98c547',
  ],
  security: [
    'app/new/abuse/page-3137ea638a4be187.js',
    '3137ea638a4be1878946d8ea3b802d6dc6ab36f0708d65d58a73c4a825067e07',
  ],
  wizard: [
    'app/new/nodes/page-d87c14588ac9cea8.js',
    'd87c14588ac9cea8be040595f4cdbbf3c10eaf716f3f55028557460f9505c2a9',
  ],
};
const groups = {
  settings: ['health', 'abuse', 'probes', 'telegram', 'availability'],
  security: ['security'],
  wizard: ['wizard'],
  services: ['availability'],
};
function componentSource(name, source) {
  const components = new Map(
    groups[name].flatMap((file) => Object.entries(require(path.join(dir, file + '.cjs')))),
  );
  const tree = ts.createSourceFile('panel.js', source, ts.ScriptTarget.Latest, true);
  const ranges = [];
  const scopes = new Set();
  function visit(node) {
    const key = ts.isFunctionDeclaration(node) && node.name?.text;
    if (!key || !components.has(key)) return ts.forEachChild(node, visit);
    assert.equal(crypto.createHash('sha256').update(node.getText(tree)).digest('hex'), hashes[key], key);
    const code = components.get(key).toString();
    components.delete(key);
    let setup = '';
    if (code.includes('pollVisible(') && !scopes.has(node.parent)) {
      setup = pollVisible.toString() + '\n';
      scopes.add(node.parent);
    }
    ranges.push([node.getStart(tree), node.end, setup + code]);
  }
  visit(tree);
  assert.deepEqual([...components.keys()], [], 'missing panel slot');
  for (const [a, b, code] of ranges.reverse()) source = source.slice(0, a) + code + source.slice(b);
  return source;
}
function replace(s, a, b) {
  assert.equal(s.split(a).length, 2, 'unsupported panel adapter: ' + a);
  return s.replace(a, () => b);
}
// Webpack repeats its API client in three entry chunks. On a cold start any of
// them can register first. Adapt every copy of that module by its syntax only.
function bindClient(source) {
  const tree = ts.createSourceFile('client.js', source, ts.ScriptTarget.Latest, true);
  const calls = [];
  let body;
  function findClient(node) {
    if (
      ts.isPropertyAssignment(node) &&
      ts.isNumericLiteral(node.name) &&
      Number(node.name.text) === 0x92f5 &&
      ts.isArrowFunction(node.initializer)
    ) {
      assert(!body, 'duplicate API module');
      body = node.initializer.body;
      return;
    }
    ts.forEachChild(node, findClient);
  }
  function findRequests(node) {
    if (ts.isCallExpression(node) && node.arguments[0]?.getText(tree) === 'fetch') {
      calls.push(node.arguments[0].getStart(tree));
    }
    ts.forEachChild(node, findRequests);
  }
  findClient(tree);
  assert(body && ts.isBlock(body), 'missing API module');
  findRequests(body);
  assert.equal(calls.length, 2, 'API request signatures changed');
  for (const pos of calls.reverse()) source = source.slice(0, pos) + 'panelRequest' + source.slice(pos + 5);
  const first = body.statements.find(
    (n) => !ts.isExpressionStatement(n) || !ts.isStringLiteral(n.expression),
  );
  const start = first.getStart(tree);
  return (
    source.slice(0, start) +
    `
    const panelRequest=(...args)=>{
      if(!/^\\/new(?:\\/|$)/.test(location.pathname))return fetch(...args);
      return import('/axottle-assets/flow-tools.js').then(api=>api.panelFetch(...args));
    };
  ` +
    source.slice(start)
  );
}
function transform(name, source) {
  if (['layout', 'client', 'login'].includes(name)) {
    source = bindClient(source);
    if (name === 'layout') source = replace(source, "'label':'GeoAssets'", "'label':'Маршрутизация'");
  } else {
    source = componentSource(name, source);
    if (name === 'settings')
      source = replace(
        source,
        'createElement(TelegramForm,{React:',
        'createElement(TelegramForm,{Modal:_0x4fb717(0x17683).lG,React:',
      );
  }
  new vm.Script(source);
  return source;
}
function panelInputs() {
  return Object.fromEntries(
    Object.entries(inputs).map(([k, [file, hash]]) => [k, ['_next/static/chunks/' + file, hash]]),
  );
}
module.exports = { panelInputs, transform, componentSource };
