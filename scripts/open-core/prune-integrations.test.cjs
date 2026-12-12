const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const crypto = require('node:crypto');
const assets = require('./flow-112-ui.json');
const { prepare } = require('./prune-integrations.cjs');
const support = require('./prune-support.cjs');

function workspace(t) {
  const base = fs.mkdtempSync(path.join(os.tmpdir(), 'axo-static-'));
  t.after(() => fs.rmSync(base, { recursive: true, force: true }));
  return base;
}
test('retired integrations migration rejects modified UI without touching input', (t) => {
  const base = workspace(t);
  const orig = path.join(base, 'source'),
    dest = path.join(base, 'destination');
  const file = path.join(orig, assets.layout.file);
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, 'different');
  fs.mkdirSync(path.join(orig, 'new'));
  fs.writeFileSync(path.join(orig, 'new/cdn.html'), '');
  assert.throws(() => prepare(orig, dest), /different legacy asset/);
  assert.equal(fs.readFileSync(file, 'utf8'), 'different');
  assert(!fs.existsSync(dest));
});
test('pinned edits do not overlap or address files outside the export', () => {
  for (const { file, sha256, orphanProperties = [] } of Object.values(assets)) {
    assert.match(file, /^_next\/static\/chunks\/[A-Za-z0-9%/_-]+[.-][a-f0-9]{16}\.js$/);
    assert.match(sha256, /^[a-f0-9]{64}$/);
    let prev = 0;
    for (const [a, b] of orphanProperties) {
      assert(a >= prev && a < b);
      prev = b;
    }
  }
});
const fixture = process.env.AXOTTLE_LEGACY_UI_FIXTURE;
test(
  'both migrations preserve navigation, Flow lazy loading and unrelated services',
  { skip: !fixture },
  (t) => {
    const base = workspace(t);
    const before = path.join(base, '112'),
      after = path.join(base, '113');
    support.prepare(fixture, before);
    prepare(before, after);
    const files = fs.readdirSync(after, { recursive: true });
    const read = (p) => fs.readFileSync(path.join(after, p), 'utf8');
    const expected = fs
      .readdirSync(before, { recursive: true })
      .filter((p) => p.endsWith('.html') && p !== 'new/cdn.html')
      .sort();
    assert.deepEqual(files.filter((p) => p.endsWith('.html')).sort(), expected);
    for (const p of expected) {
      for (const [, url] of read(p).matchAll(/(?:src|href)="\/(_next\/static\/[^?" ]+\.(?:js|css))/g)) {
        assert(files.includes(url) || files.includes(decodeURIComponent(url)), p + ' missing ' + url);
      }
    }
    const chunks = files.filter((p) => p.endsWith('.js'));
    const runtime = read(chunks.find((p) => p.includes('/webpack-')));
    for (const { file } of Object.values(assets)) {
      const slug = file.slice(0, -19);
      const updated = chunks.find((p) => p.startsWith(slug));
      assert(updated && updated !== file && !files.includes(file), file);
      const hash = crypto.createHash('sha256').update(read(updated)).digest('hex').slice(0, 16);
      assert(updated.endsWith(hash + '.js'));
      assert(!runtime.includes(file.slice(-19, -3)));
      if (file === assets.editor.file) assert(runtime.includes(hash));
    }
    const overview = read(chunks.find((p) => p.startsWith(assets.flow.file.slice(0, -19))));
    assert(overview.includes("'grid-cols-2 md:grid-cols-4'"));
    assert(!overview.includes("'yhjHs':'CDN'"));
    const all = chunks.map(read).join('\n');
    assert.doesNotMatch(
      all,
      /\/new\/(?:cdn|support)\b|\/api\/v1\/(?:telegram-proxies|cdn-provider|support)\b|MTProto|telegram-proxy|cdn_provider_account_id|cdn\.manage/i,
    );
    for (const url of [
      '/api/v1/notifications/telegram',
      '/api/v1/auth/telegram',
      '/api/v1/providers/accounts',
      '/api/v1/geo-assets/profiles',
      '/api/v1/statuspage/instances',
      'external_ingress',
      'cdn_xhttp_public_port',
    ])
      assert(all.includes(url), url);
    assert.throws(() => prepare(after, path.join(base, 'second')), /missing required page/);
  },
);
