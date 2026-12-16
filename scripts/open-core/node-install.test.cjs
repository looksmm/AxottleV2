'use strict';
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const assert = require('node:assert/strict');
const test = require('node:test');
const { migrate, dnsAllowsNext, installation } = require('./node-install.cjs');

const form = {
  name: 'test-1',
  use_domain: true,
  domain: 'test.example.org',
  ip: '192.0.2.1',
  cert_mode: 'auto_issue',
  dns_mode: 'manual',
  ssh_auth_mode: 'password',
  ssh_user: 'root',
  ssh_port: '22',
  ssh_key: 'unused',
  ssh_password: 'example',
  node_port: '3000',
  connection_id: 'c',
  remnawave_attach_mode: 'create_new',
  config_profile_uuid: 'profile',
};
test('manual DNS with auto TLS accepts a matching result only for the current domain and server', () => {
  const result = { dns_ready: true, domain: form.domain, ip: form.ip };
  assert(dnsAllowsNext(form.domain, form, result));
  for (const response of [
    null,
    { ...result, domain: 'old.example.org' },
    { ...result, ip: '192.0.2.2' },
    { ...result, dns_ready: false },
  ])
    assert(!dnsAllowsNext(form.domain, form, response));
  assert(dnsAllowsNext(form.domain, { ...form, cert_mode: 'install_later' }, null));
  assert(dnsAllowsNext('', { ...form, use_domain: false }, null));
  assert(!dnsAllowsNext(form.domain, { ...form, dns_mode: 'cloudflare_auto' }, null));
});
test('start sends only selected identity and applicable settings', () => {
  const out = installation(form, form.domain, 'pin', ['in']);
  assert.equal(out.ssh_fingerprint, 'pin');
  assert.equal(out.cert_mode, 'auto_issue');
  assert.equal(out.dns_mode, 'manual');
  assert.equal(out.ssh_password, 'example');
  assert.equal(out.ssh_port, 22);
  assert.equal(out.node_port, 3000);
  assert.equal(out.setup_ufw, true);
  assert.equal(out.publish_inkdown, false);
  assert.equal(installation({...form,setup_ufw:false},'', 'pin', []).setup_ufw, false);
  assert.deepEqual(out.active_inbounds, ['in']);
  assert(!('ssh_key' in out));
  const linked = installation(
    { ...form, ssh_auth_mode: 'key', remnawave_attach_mode: 'attach_existing', remnawave_node_id: 'node' },
    '',
    'pin',
    [],
  );
  assert.equal(linked.ssh_key, form.ssh_key);
  assert(!('setup_ufw' in linked || 'publish_inkdown' in linked));
  assert.equal(linked.remnawave_node_id, 'node');
  assert.equal(linked.cert_mode, 'none');
  assert(!('ssh_password' in linked || 'config_profile_uuid' in linked || 'active_inbounds' in linked));
});
const fixture = process.env.AXOTTLE_UI_147_FIXTURE;
test('migrates only the pinned nodes page and rewrites its references', { skip: !fixture }, (t) => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'axo-node-wizard-'));
  t.after(() => fs.rmSync(tmp, { recursive: true, force: true }));
  const dest = path.join(tmp, 'ui');
  migrate(fixture, dest);
  const page = fs.readFileSync(path.join(dest, 'new/nodes.html'), 'utf8');
  const name = page.match(/src="\/(\S+\/app\/new\/nodes\/page-[a-f0-9]{16}\.js)"/)[1];
  assert(!name.endsWith('ea336be39e8fb8c4.js'));
  const js = fs.readFileSync(path.join(dest, name), 'utf8');
  for (const k of [
    'dnsAllowsNext',
    '/api/v1/nodes/install/',
    'host-key',
    'auto_issue',
    'ssh_fingerprint',
    'active_inbounds',
    'onCreated(response.id)',
  ])
    assert(js.includes(k), k);
  assert.throws(() => migrate(dest, path.join(tmp, 'twice')));
});
