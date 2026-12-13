'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const crypto = require('node:crypto');
const assets = require('./flow-113-ui.json');
const { prepare } = require('./prune-telepurte.cjs');

function workspace(t) {
  const base = fs.mkdtempSync(path.join(os.tmpdir(), 'axo-telepurte-'));
  t.after(() => fs.rmSync(base, { recursive: true, force: true }));
  return base;
}

test('rejects unknown builds before writing output', (t) => {
  const base = workspace(t);
  const src = path.join(base, 'src');
  const dest = path.join(base, 'dest');
  const file = path.join(src, assets.layout.file);
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, 'changed layout');
  fs.mkdirSync(path.join(src, 'new'));
  fs.writeFileSync(path.join(src, 'new/telepurte.html'), '');
  assert.throws(() => prepare(src, dest), /different legacy asset/);
  assert(!fs.existsSync(dest));
  assert.equal(fs.readFileSync(file, 'utf8'), 'changed layout');
});

const fixture = process.env.AXOTTLE_LEGACY_UI_FIXTURE;
test(
  'legacy UI removes Telepurte without breaking node, login or Statuspage assets',
  { skip: !fixture },
  (t) => {
    const base = workspace(t);
    const src = path.join(base, '113');
    const dest = path.join(base, '126');
    require('./prune-support.cjs').prepare(fixture, path.join(base, '112'));
    require('./prune-integrations.cjs').prepare(path.join(base, '112'), src);
    prepare(src, dest);
    const files = fs.readdirSync(dest, { recursive: true });
    const read = (file) => fs.readFileSync(path.join(dest, file), 'utf8');
    assert(!files.some((file) => /telepurte/i.test(file)));
    const pages = fs
      .readdirSync(src, { recursive: true })
      .filter((f) => f.endsWith('.html') && f !== 'new/telepurte.html');
    assert.deepEqual(files.filter((f) => f.endsWith('.html')).sort(), pages.sort());
    for (const p of pages) {
      for (const [, url] of read(p).matchAll(/(?:src|href)="\/(_next\/static\/[^?" ]+\.(?:js|css))/g)) {
        assert(files.includes(url) || files.includes(decodeURIComponent(url)), p + ' missing ' + url);
      }
    }
    for (const { file } of Object.values(assets)) {
      const next = files.find((p) => p.startsWith(file.slice(0, -19)));
      assert(next && !files.includes(file), file);
      const hash = crypto.createHash('sha256').update(read(next)).digest('hex').slice(0, 16);
      assert(next.endsWith(hash + '.js'));
    }
    const all = files
      .filter((p) => /\.(js|html|txt)$/.test(p))
      .map(read)
      .join('\n');
    assert.doesNotMatch(all, /telep(?:[uú]|\\xfa|\\u00fa)rte|Доступ ко всем SSH-машинам/i);
    for (const name of [
      '(statuspage)\\/sso',
      'nodes.bulk.deleteRemnawave',
      'nodes.bulk.deleteProviderHint',
      'settings.accounts.globalProjects',
      '/api/v1/statuspage/instances',
      '/api/v1/auth/telegram',
      '/api/v1/agent/releases/latest',
    ])
      assert(all.includes(name), name);
    // The SSH access label lives inside a nested translation object.
    function sshLabels(root) {
      const dir = path.join(root, '_next/static/chunks');
      const file = fs.readdirSync(dir).find((f) => f.startsWith('999-'));
      const chunk = fs.readFileSync(path.join(dir, file), 'utf8');
      return [...chunk.matchAll(/"(?:\\.|[^"\\])*"/g)]
        .filter(([s]) => s.startsWith('"{\\"telegramInvite'))
        .map(([s]) => JSON.parse(JSON.parse(s)).node.create.sshAccessLabel);
    }
    const labels = sshLabels(src);
    assert.equal(labels.length, 2);
    assert(labels.every(Boolean));
    assert.deepEqual(sshLabels(dest), labels);
    assert.throws(() => prepare(dest, path.join(base, 'second')), /missing required page/);
  },
);
