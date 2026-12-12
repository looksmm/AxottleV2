const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const inputs = require('./legacy-ui-files.json');
const { prepare, excluded, transform } = require('./prune-support.cjs');

test('only legacy help desk pages and their own chunks are removed', () => {
  for (const name of [
    'new/support.html',
    'new/support/ai.html',
    '_next/static/chunks/app/new/support/page.js',
  ]) {
    assert.equal(excluded(name), true);
  }
  for (const name of [
    'new/supporting.html',
    'new/nodes/support.html',
    'new/telegram.html',
    '_next/static/chunks/app/new/settings/page.js',
  ]) {
    assert.equal(excluded(name), false);
  }
  const css =
    '[data-axo-support]{color:blue}[data-axo-mode=dark] [data-axo-support]{color:red}body{color:green}';
  assert.equal(transform('palette', css), 'body{color:green}');
});

test('rejects unknown builds before writing output', (t) => {
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'axo-export-'));
  t.after(() => fs.rmSync(temp, { recursive: true, force: true }));
  const src = path.join(temp, 'src'),
    dst = path.join(temp, 'dst');
  const file = path.join(src, inputs._layout[0]);
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, 'another version');
  fs.mkdirSync(path.join(src, 'new/support'), { recursive: true });
  fs.writeFileSync(path.join(src, 'new/support/tickets.html'), '');
  assert.throws(() => prepare(src, dst), /different legacy asset/);
  assert.throws(() => prepare(src, src), /new output directory/);
  assert(!fs.existsSync(dst));
  assert.equal(fs.readFileSync(file, 'utf8'), 'another version');
});

const fixture = process.env.AXOTTLE_LEGACY_UI_FIXTURE;
test('real export retains every unrelated page and static dependency', { skip: !fixture }, (t) => {
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'axo-prune-'));
  t.after(() => fs.rmSync(temp, { recursive: true, force: true }));
  const out = path.join(temp, 'out');
  prepare(fixture, out);
  const files = fs.readdirSync(out, { recursive: true });
  assert.equal(files.filter(excluded).length, 0);
  const pages = (dir) =>
    fs
      .readdirSync(dir, { recursive: true })
      .filter((p) => p.endsWith('.html') && !excluded(p))
      .sort();
  assert.deepEqual(pages(out), pages(fixture));
  for (const alias of ['favicons', 'manifest.json']) {
    const src = path.join(fixture, alias);
    if (!fs.existsSync(src) || !fs.statSync(src).isFile()) continue;
    const prev = fs.readFileSync(src);
    const isIndex = prev.equals(fs.readFileSync(path.join(fixture, 'index.html')));
    const expected = isIndex ? fs.readFileSync(path.join(out, 'index.html')) : prev;
    assert.deepEqual(fs.readFileSync(path.join(out, alias)), expected);
  }
  for (const page of pages(out)) {
    const html = fs.readFileSync(path.join(out, page), 'utf8');
    for (const [, url] of html.matchAll(/(?:src|href)="\/(_next\/static\/[^?" ]+\.(?:js|css))/g)) {
      assert(files.includes(url) || files.includes(decodeURIComponent(url)), page + ' missing ' + url);
    }
  }
  for (const [file] of Object.values(inputs)) assert(!files.includes(file), file);
});
