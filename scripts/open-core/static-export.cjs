'use strict';
const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');
const assert = require('node:assert/strict');

const digest = (data) => crypto.createHash('sha256').update(data).digest('hex');

// Shared by the UI migrations. Each migration verifies its own inputs and
// passes only syntax changes for that version of the external UI.
function prepareExport(
  root,
  dest,
  { required, removed, inputs, transform, forbidden, clientModule = false, studio = false },
) {
  const excluded = (p) => removed.some((root) => p === root || p.startsWith(root + '/'));
  root = fs.realpathSync(root);
  dest = path.resolve(dest);
  assert(
    !fs.existsSync(dest) && !dest.startsWith(root + path.sep),
    'choose a new output directory outside the source',
  );
  assert(!path.resolve(fs.realpathSync(path.dirname(dest)), path.basename(dest)).startsWith(root + path.sep));
  const files = fs.readdirSync(root, { recursive: true });
  assert(files.includes(required), 'missing required page: ' + required);
  for (const p of files)
    assert(!fs.lstatSync(path.join(root, p)).isSymbolicLink(), 'unexpected symlink ' + p);
  const rename = new Map(),
    edited = new Map();
  for (const name of Object.keys(inputs)) {
    const [p, expected] = inputs[name];
    const raw = fs.readFileSync(path.join(root, p));
    assert.equal(digest(raw), expected, 'different legacy asset: ' + p);
    const data = transform(name, raw.toString('utf8'), rename);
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
    if (clientModule && !html.includes('name="axottle-client"'))
      html = html.replace('</head>', '<meta name="axottle-client" content="module"></head>');
    if (studio && !html.includes('name="axottle-studio"'))
      html = html.replace('</head>', '<meta name="axottle-studio" content="2"></head>');
    for (const name of removed) assert(!html.includes('/' + name), 'shared dependency: ' + name);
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
    assert(!forbidden.test(data), 'integration reference in ' + p);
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
module.exports = { prepareExport };
