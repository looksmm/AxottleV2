#!/usr/bin/env node
// Offline migration for the separately installed Next.js static export.
// web/admin is built from source and does not need this migration.
// Never write into the live directory. Rollback switches back to the old export.
'use strict';
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const crypto = require('node:crypto');
const assert = require('node:assert/strict');

const digest = (data) => crypto.createHash('sha256').update(data).digest('hex');

// The original TSX for this export is not distributed with Core. These are
// UTF-16 ranges of complete syntax nodes in that exact build, including
// delimiters where needed. Check every input digest before making a copy.
// A different build must be reviewed separately, never patched by guessing.
const patches = {
  _layout: [
    [39151, 39260], // alternate session-expiry path
  ],
  _1701: [[18468, 18579]],
  new_providers_orders_page: [[26128, 26249]],
  login_page: [
    [26021, 26246],
    [39701, 39822],
  ], // help desk login errors and expiry
  new_layout: [
    [62392, 62446],
    [62942, 62977], // storage alert names
    [76591, 76712], // alternate login
    [126922, 126984], // sidebar toggle state
    [130246, 132240], // section list, access and selected section
    [132247, 132542], // navigation localStorage effect
    [137941, 141473], // collapsible navigation
  ],
  _9996: [
    [32917, 34574],
    [36152, 36491],
  ], // route help
  _2744: [
    [112342, 112427, "_0x4fa478('ноды','nodes')"], // MCP capabilities summary
    [136207, 137325], // MCP capabilities group and tasks
    [147592, 147682], // ticket reply operation
  ],
  new_settings_page: [
    [78858, 79079], // login errors
    [222206, 222231],
    [231533, 231562],
    [235659, 235704], // permission icons and labels
    [249288, 249613], // account badge
    [266352, 266426],
    [266864, 267016],
    [267478, 267697], // operator preset and payload
  ],
  new_nodes_id_page: [
    [437663, 442709],
    [995768, 995823], // proxy card including polling and deletion
  ],
  'new_connection-units_id_page': [
    [183941, 189091], // complaint summary card
    [336193, 336873],
    [339407, 339472], // Flow Guard event definitions and classification
    [499971, 500071],
    [500196, 500316, '_0x185b2f,'],
    [500326, 500423], // no complaint-only selection
    [508769, 508845],
    [510233, 510313],
    [513335, 513447],
    [513790, 513983], // category, checkbox and hint
    [654148, 654216],
    [658318, 658355], // obsolete signal labels
    [723509, 723897, '_0x199257=null'], // remove polling, use standard card widths
    [733217, 733368], // remove complaint card mount
  ],
  _3508: [
    [144132, 144905],
    [190279, 190903],
  ], // Flow Guard issue lookup and state
  _8180: [[10255, 10294]], // presentation defaults
  'new_subscription-page_page': [
    [
      105388,
      105404,
      JSON.stringify('{"theme":"ocean","announcement_mode":"custom","announcement":"Есть новости"}'),
    ],
    [
      108677,
      108693,
      "'Получателями могут быть пользователи, внутренние сквады или все в этом подключении. Личное временное сообщение имеет приоритет.'",
    ],
    [114869, 114885, "'/200 · Показывается, когда нет временного сообщения.'"],
    [
      115187,
      115203,
      "'Объявление видят пользователи, чьи подписки затронул дренаж. Оно доступно ещё час после возврата входа. Временное объявление имеет приоритет.'",
    ],
    [117027, 117043, "'Проверка учитывает срок объявления. Изменения не сохраняются.'"],
    [220521, 221646],
    [225329, 225433], // reply notices and their chat URL
  ],
  _3957: [
    [12798, 12836],
    [19487, 19525],
    [22650, 22679],
    [23921, 23994],
  ], // audit groups
  'new_audit-log_page': [[24798, 24823]],
  _3144: [
    [22576, 22630],
    [23167, 23202],
  ], // storage alerts
  new_page: [
    [31269, 31323],
    [31872, 31909],
  ],
  new_journal_page: [
    [34135, 34189],
    [34728, 34765],
  ],
  new_health_page: [[63721, 63764]],
  translations: [],
  palette: [],
};
const inputs = require('./legacy-ui-files.json');
const removed = [
  'new/support.html',
  'new/support',
  '_next/static/chunks/app/new/support',
  ...[
    '5735-9f980c991bd7fff7',
    '8047-98bbe53b0595cf95',
    '8780-37266d1b97845ee2',
    '577-d6a99d0c2b155346',
    '2243-8efce8e67a93e169',
    '3993-93eb2f5df1d2bc93',
  ].map((name) => '_next/static/chunks/' + name + '.js'),
];
function excluded(p) {
  return removed.some((root) => p === root || p.startsWith(root + '/'));
}
function translations(text) {
  let languages = 0;
  // Both JSON dictionaries are escaped string literals. Never execute a bundle.
  const result = text.replace(/'(?:\\.|[^'\\])*'/g, (literal) => {
    if (!literal.startsWith("'{\\x22telegramInvite")) return literal;
    const dict = JSON.parse(
      literal.slice(1, -1).replace(/\\x([\da-f]{2})/gi, (_, code) => String.fromCharCode(parseInt(code, 16))),
    );
    assert(dict.support?.nav && dict.flowStudio && dict.nodes);
    languages++;
    const prune = (obj) => {
      for (const [k, v] of Object.entries(obj)) {
        if (
          /^(support|support\.access|support_storage|supportProxy|supportDisabled|supportNoRole|presetOperator(Hint)?|supportChecked|supportHint|support_(ticket|complaint|incident)_.*|support(ComplaintActive|TicketSLABreach|IncidentOpen|TicketEscalated))$/.test(
            k,
          )
        )
          delete obj[k];
        else if (v && typeof v === 'object') prune(v);
      }
    };
    prune(dict);
    return JSON.stringify(JSON.stringify(dict)).replaceAll('<', '\\u003c');
  });
  assert.equal(languages, 2);
  return result;
}

function transform(name, raw) {
  const ranges = patches[name];
  let out = '',
    offset = 0;
  for (const [start, end, replacement = ''] of ranges) {
    assert(offset <= start && start < end && end <= raw.length, name);
    out += raw.slice(offset, start) + replacement;
    offset = end;
  }
  out += raw.slice(offset);
  if (name === 'palette') {
    const css = out.replace(/(?:\[data-axo-mode=dark\] )?\[data-axo-support\]\{[^{}]*\}/g, '');
    assert(css !== out && !css.includes('data-axo-support'));
    return css;
  }
  if (name === 'translations') out = translations(out);
  // Remove orphaned paths/labels from string pools without reindexing any
  // entries used by unrelated modules.
  out = out.replace(/'(?:\\.|[^'\\])*'/g, (s) =>
    /^'(?:\/support-panel|\/new\/support(?:\/[^']*)?|\/api\/v1\/support\/[^']*|\/support\/analytics\/[^']*|support\/[^']*|support\.[^']*|support_(?:storage|disabled|no_role|url|notice)|support-(?:operators|channels|knowledge)|axottle-support-nav-open|axo-support-navigation|nodes\.detail\.supportProxy\.[^']*|flowStudio\.support\.[^']*|settings\.accounts\.presetOperator(?:Hint)?|auth\.error\.support(?:Disabled|NoRole))'$/.test(
      s,
    )
      ? "''"
      : s,
  );
  assert(
    !/\/(?:new|api\/v1)\/support\b|\/support\/analytics|support\.access/.test(out),
    'leftover integration in ' + name,
  );
  new vm.Script(out, { filename: name, displayErrors: false });
  return out;
}

function prepare(root, dest) {
  root = fs.realpathSync(root);
  dest = path.resolve(dest);
  assert(
    !fs.existsSync(dest) && !dest.startsWith(root + path.sep),
    'choose a new output directory outside the source',
  );
  assert(!path.resolve(fs.realpathSync(path.dirname(dest)), path.basename(dest)).startsWith(root + path.sep));
  const files = fs.readdirSync(root, { recursive: true });
  assert(files.includes('new/support/tickets.html'), 'expected the original export with ticket pages');
  for (const p of files)
    assert(!fs.lstatSync(path.join(root, p)).isSymbolicLink(), 'unexpected symlink ' + p);
  const rename = new Map(),
    edited = new Map();
  for (const name of Object.keys(patches)) {
    const [p, expected] = inputs[name];
    const raw = fs.readFileSync(path.join(root, p));
    assert.equal(digest(raw), expected, 'different legacy asset: ' + p);
    const data = transform(name, raw.toString('utf8'));
    const target = p.replace(/[a-f0-9]{16}(?=\.(?:js|css)$)/, digest(data).slice(0, 16));
    assert(p !== target && !files.includes(target), 'asset name collision');
    // Keep length constant for embedded Flight string records.
    rename.set(path.basename(p), path.basename(target));
    edited.set(p, [target, data]);
  }
  let pages = 0;
  for (const p of files.filter((p) => p.endsWith('.html') && !excluded(p))) {
    let html = fs.readFileSync(path.join(root, p), 'utf8');
    for (const [a, b] of rename) html = html.replaceAll(a, b);
    for (const name of removed) assert(!html.includes('/' + name), 'shared dependency: ' + name);
    assert(!html.includes('/new/support'), p);
    edited.set(p, [p, html]);
    pages++;
  }
  // Some static exports saved the SPA fallback at these two URLs. Refresh
  // only exact copies of the old index, leaving actual icons and manifests alone.
  const index = fs.readFileSync(path.join(root, 'index.html'));
  for (const p of ['favicons', 'manifest.json']) {
    const file = path.join(root, p);
    if (files.includes(p) && fs.statSync(file).isFile() && fs.readFileSync(file).equals(index)) {
      edited.set(p, [p, edited.get('index.html')[1]]);
    }
  }
  // Validate shared dependencies in HTML, Flight records and dynamic imports.
  // Never publish a mixed set of old and new content-addressed filenames.
  for (const p of files) {
    if (excluded(p) || !/\.(?:js|html|txt)$/.test(p)) continue;
    const data = edited.get(p)?.[1] ?? fs.readFileSync(path.join(root, p), 'utf8');
    for (const prev of rename.keys()) assert(!data.includes(prev), 'stale reference in ' + p + ': ' + prev);
    for (const obsolete of removed.filter((n) => n.endsWith('.js'))) {
      assert(!data.includes(path.basename(obsolete)), 'shared script required by ' + p);
    }
    assert(
      !/\/(?:new|api\/v1)\/support\b|\/support\/analytics|support\.access/.test(data),
      'integration reference in ' + p,
    );
  }
  fs.mkdirSync(dest, { mode: 0o755 });
  for (const p of files) {
    if (excluded(p)) continue;
    const src = path.join(root, p);
    if (fs.statSync(src).isDirectory()) continue;
    const [target, data] = edited.get(p) || [p];
    const dst = path.join(dest, target);
    fs.mkdirSync(path.dirname(dst), { recursive: true });
    if (data !== undefined) fs.writeFileSync(dst, data);
    else fs.copyFileSync(src, dst);
  }
  console.log('Prepared', pages, 'pages and', rename.size, 'updated assets');
}
if (require.main === module) {
  if (process.argv.length !== 4) throw Error('Usage: node prune-support.cjs <legacy-export> <new-directory>');
  prepare(...process.argv.slice(2));
}
module.exports = { prepare, transform, excluded };
