'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const crypto = require('node:crypto');
const assets = require('./flow-126-ui.json');
const { prepare } = require('./prune-providers.cjs');

function workspace(t) {
  const base = fs.mkdtempSync(path.join(os.tmpdir(), 'axo-providers-'));
  t.after(() => fs.rmSync(base, { recursive: true, force: true }));
  return base;
}

test('rejects unknown builds without editing an installed export', (t) => {
  const base = workspace(t);
  const src = path.join(base, 'src'),
    dest = path.join(base, 'dest');
  const file = path.join(src, assets.layout.file);
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, 'modified');
  fs.mkdirSync(path.join(src, 'new'));
  fs.writeFileSync(path.join(src, 'new/providers.html'), '');
  assert.throws(() => prepare(src, dest), /different legacy asset/);
  assert(!fs.existsSync(dest));
  assert.equal(fs.readFileSync(file, 'utf8'), 'modified');
});

const fixture = process.env.AXOTTLE_LEGACY_UI_FIXTURE;
const current = process.env.AXOTTLE_UI_126_FIXTURE;
test(
  'remove cloud orders from the export while retaining node labels, SSH, DNS, auth and probes',
  { skip: !fixture && !current },
  (t) => {
    const base = workspace(t);
    const output = (n) => path.join(base, String(n));
    if (!current) {
      require('./prune-support.cjs').prepare(fixture, output(112));
      require('./prune-integrations.cjs').prepare(output(112), output(113));
      require('./prune-telepurte.cjs').prepare(output(113), output(126));
    }
    const src = current || output(126),
      dest = output(132);
    prepare(src, dest);
    const files = fs.readdirSync(dest, { recursive: true });
    const read = (file) => fs.readFileSync(path.join(dest, file), 'utf8');
    assert(!files.some((file) => file.includes('new/providers')));
    const pages = fs
      .readdirSync(src, { recursive: true })
      .filter((file) => file.endsWith('.html') && !file.startsWith('new/providers'));
    assert.deepEqual(files.filter((f) => f.endsWith('.html')).sort(), pages.sort());
    for (const page of pages) {
      for (const [, asset] of read(page).matchAll(/(?:src|href)="\/(_next\/static\/[^?" ]+\.(?:js|css))/g)) {
        assert(
          files.includes(asset) || files.includes(decodeURIComponent(asset)),
          page + ' missing ' + asset,
        );
      }
    }
    const changed = {};
    for (const [name, { file }] of Object.entries(assets)) {
      const next = files.find((p) => p.startsWith(file.slice(0, -19)));
      assert(next && !files.includes(file), file);
      assert(
        next.endsWith(crypto.createHash('sha256').update(read(next)).digest('hex').slice(0, 16) + '.js'),
      );
      changed[name] = next;
    }
    assert(read(changed.runtime).includes(path.basename(changed.health)));
    const all = files
      .filter((f) => /\.(js|html|txt)$/.test(f))
      .map(read)
      .join('\n');
    // A legacy CDN graph payload has an unrelated provider_account_id field.
    // Check cloud account references in the edited modules, keeping the canvas intact.
    for (const asset of Object.values(changed)) assert(!read(asset).includes('provider_account_id'), asset);
    assert.doesNotMatch(
      all,
      /\/new\/providers|\/api\/v1\/providers|operations\/providers|provider_api|allow_ip_rotation|allow_replacement|provider_bundle_id|provider_resource_id|provisioning_mode|deleteAlsoProvider|deleteProviderHint|provider-provision|provider-accounts|create_replacement_server|resume_provider_order|check_provider_|transfer_replacement_|reboot_provider_server|rotate_provider_ip|replacementServer\.|через API провайдера/i,
    );
    for (const value of [
      '/api/v1/nodes',
      '/api/v1/auth/providers',
      '/api/v1/health/external-providers',
      '/api/v1/agent/cloud-init-campaign',
      '/api/v1/integrations/cloudflare',
      'nodes.bulk.deleteRemnawave',
      'provider_logo_url',
      'provider.combobox.placeholder',
      'nodes.detail.client.providerLabel',
      '/api/v1/health/recovery/actions/catalog',
      'switch_route_reserve',
    ])
      assert(all.includes(value), value);
    const dictionaries = [...read(changed.translations).matchAll(/"(?:\\.|[^"\\])*"/g)]
      .filter(([s]) => s.startsWith('"{\\"telegramInvite'))
      .map(([s]) => JSON.parse(JSON.parse(s)));
    assert.equal(dictionaries.length, 2);
    for (const d of dictionaries) {
      assert(!d.nav.providers && !d.providers && !d.provider.account && !d.replacementServer);
      assert(d.provider.combobox.placeholder && d.node.create.sshAccessLabel && d.settings.providers.title);
      assert.doesNotMatch(
        d.page.quickActionAddNodeHint + ' ' + d.login.heroDescription + ' ' + d.nodes.emptyDescriptionNone,
        /provider|провайд/i,
      );
    }
    assert.throws(() => prepare(dest, output('second')), /missing required page/);
  },
);
