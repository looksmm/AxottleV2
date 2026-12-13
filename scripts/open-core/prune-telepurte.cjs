#!/usr/bin/env node
// Offline migration for the separate static export used in flow-113 through flow-125.
'use strict';
const assert = require('node:assert/strict');
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');
const assets = require('./flow-113-ui.json');

const removed = [
  'new/telepurte.html',
  'new/telepurte.txt',
  'new/telepurte',
  'new/telepurte.segments',
  '_next/static/chunks/app/new/telepurte',
];
const forbidden = /telep(?:[uú]|\\xfa|\\u00fa)rte/i;

// UTF-16 ranges for complete syntax nodes in the exact SHA-256 pinned assets.
// Also drop lookup properties used exclusively by the removed components.
// Never splice a shared string table, as its numeric indices must stay stable.
const edits = {
  layout: [
    [119580, 119605], // route constant
    [128109, 128206], // sidebar
    [260340, 260368], // pages available without a project
  ],
  nodes: [
    [196577, 196639], // bulk deletion state, inventory hook and request parameter
    [197181, 197257],
    [205208, 205407],
    [208772, 208816],
    [219234, 219959], // bulk deletion checkbox
  ],
  node: [
    [831882, 831951], // inventory polling
    [833842, 833976], // query parameter
    [834739, 834802], // deletion state, availability and consequences
    [837361, 837506],
    [838436, 838646],
    [848246, 849413], // Web SSH action
    [853687, 853748], // forced and ordinary deletion payloads
    [853832, 853893],
    [854398, 854869], // deletion checkbox
  ],
  settings: [
    [241040, 241102], // user status state and fetch
    [241542, 241806],
    [256370, 256401], // dialog props
    [258094, 258125],
    [261150, 262076], // grant control
    [262152, 262181], // create account
    [262419, 262481],
    [263627, 263671],
    [265757, 265787],
    [268856, 268955],
    [272681, 272710], // edit account
    [272940, 272996],
    [273526, 273594],
    [274564, 274654],
    [276469, 276618],
    [371553, 376017], // integration card including both polling hooks
    [380572, 380620], // card mount
  ],
};

function dictionaries(source) {
  let count = 0;
  const result = source.replace(/"(?:\\.|[^"\\])*"/g, (literal) => {
    if (!literal.startsWith('"{\\"telegramInvite')) return literal;
    let deleted = 0;
    const dict = JSON.parse(JSON.parse(literal), (key, value) => {
      if (!forbidden.test(key)) return value;
      deleted++;
      return undefined;
    });
    assert.equal(deleted, 10);
    count++;
    return JSON.stringify(JSON.stringify(dict)).replaceAll('<', '\\u003c');
  });
  assert.equal(count, 2);
  return result;
}

function transform(name, raw) {
  let data = '',
    offset = 0;
  const ranges = [...(assets[name].orphanProperties || []), ...(edits[name] || [])].sort(([a], [b]) => a - b);
  for (const [start, end] of ranges) {
    assert(offset <= start && start < end && end <= raw.length, name);
    data += raw.slice(offset, start);
    offset = end;
  }
  data += raw.slice(offset);
  if (name === 'translations') {
    data = dictionaries(data);
  } else {
    data = data
      .replaceAll('(telepurte|statuspage)', '(statuspage)')
      .replaceAll('|telepurte\\/sso(?:\\/|$)', '')
      .replace(/'(?:\\.|[^'\\])*'/g, (s) =>
        forbidden.test(s) ||
        /Доступ ко всем SSH-машинам назначенных проектов/.test(s.replaceAll('\\x20', ' '))
          ? "''"
          : s,
      );
  }
  new vm.Script(data, { filename: name, displayErrors: false });
  return data;
}

function prepare(root, dest) {
  const inputs = Object.fromEntries(
    Object.entries(assets).map(([name, { file, sha256 }]) => [name, [file, sha256]]),
  );
  prepareExport(root, dest, { required: 'new/telepurte.html', removed, inputs, transform, forbidden });
}

if (require.main === module) {
  if (process.argv.length !== 4)
    throw Error('Usage: node prune-telepurte.cjs <flow-113-export> <new-directory>');
  prepare(...process.argv.slice(2));
}
module.exports = { prepare };
