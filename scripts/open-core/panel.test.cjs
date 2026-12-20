'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const { pollVisible } = require('../../web/admin/components/new/operations/poll.cjs');
const { validChats } = require('../../web/admin/components/new/operations/telegram.cjs');
const { currentRuntime } = require('../../web/admin/components/new/operations/security.cjs');
const { parseSelection } = require('../../web/admin/components/new/operations/probes.cjs');
const { installation, dnsAllowsNext } = require('../../web/admin/components/new/operations/wizard.cjs');

test('closing a tab while a poll is in flight does not start a second request or leave a timer', async () => {
  const page = new EventTarget(),
    timers = new Set(),
    starts = [];
  const clock = {
    setTimeout(f, delay) {
      assert.equal(delay, 500);
      timers.add(f);
      return f;
    },
    clearTimeout(f) {
      timers.delete(f);
    },
  };
  let done;
  const show = (visible) => {
    page.hidden = !visible;
    page.dispatchEvent(new Event('visibilitychange'));
  };
  show(false);
  const stop = pollVisible(
    (first) => {
      starts.push(first);
      return new Promise((resolve) => {
        done = resolve;
      });
    },
    500,
    page,
    clock,
  );
  assert.equal(starts.length, 0);
  show(true);
  show(false);
  show(true);
  assert.deepEqual(starts, [true]);
  assert.equal(timers.size, 0);
  done();
  await Promise.resolve();
  assert.equal(timers.size, 1);
  show(false);
  assert.equal(timers.size, 0);
  show(true);
  stop();
  done();
  await Promise.resolve();
  show(false);
  show(true);
  assert.deepEqual(starts, [true, false]);
  assert.equal(timers.size, 0);
});

test('probe ports, recipients and topics are validated by the source forms', () => {
  const node = { id: 'one', address: '192.0.2.3' };
  assert.deepEqual(
    parseSelection([{ node, ports: '443, 80' }]).map((t) => t.port),
    [443, 80],
  );
  for (const ports of ['443, 443', '-1', '65536', '0', '1,2,3,4,5,6,7,8,9'])
    assert.equal(parseSelection([{ node, ports }]), null);
  const chat = { chat: '-100123', topic: '9' };
  assert(validChats([chat]));
  assert(!validChats([chat, chat]));
  assert(!validChats([{ ...chat, topic: '2147483648' }]));
});
test('security statistics require current timestamps and the active policy revision', () => {
  const policy = { revision: 2, monitor: { enabled: true, detector_interval_sec: 60 } };
  const runtime = { revision: 2, now: '2026-01-01T01:00:01Z', at: '2026-01-01T01:00:00Z' };
  assert.equal(currentRuntime(policy, runtime), 'current');
  assert.equal(currentRuntime(policy, { ...runtime, revision: 1 }), 'stale');
  assert.equal(currentRuntime(policy, { ...runtime, now: '2026-01-01T01:02:01Z' }), 'stale');
  assert.equal(currentRuntime({}, runtime), 'paused');
});
test('standard and relay payloads do not inherit each other’s profile or firewall fields', () => {
  const form = {
    name: 'Lab',
    ip: '192.0.2.5',
    ssh_user: 'root',
    ssh_port: '22',
    node_port: '3000',
    config_profile_uuid: '@primary',
    use_domain: true,
    dns_mode: 'manual',
    cert_mode: 'auto_issue',
    relay_target_id: 'n',
    relay_port: '443',
    relay_limit: 100,
  };
  const domain = 'lab.example.org';
  assert(!dnsAllowsNext(domain, form, { domain, ip: '192.0.2.1', dns_ready: true }));
  assert(dnsAllowsNext(domain, form, { domain, ip: form.ip, dns_ready: true }));
  const node = installation(form, domain, 'fp', []);
  assert(node.setup_ufw && node.use_primary && !node.relay_target_id);
  const relay = installation({ ...form, remnawave_attach_mode: 'relay' }, '', 'fp', []);
  assert(!('use_primary' in relay) && !('setup_ufw' in relay));
  assert.equal(relay.relay_backend, 'nginx');
  assert.equal(relay.node_port, 443);
});

test('slow SSH login polls only the start ticket, never resubmits credentials', async () => {
  const { waitForLogin } = require('../../web/admin/components/new/operations/wizard.cjs');
  const ticket = 'ticket-1';
  const steps = [];
  let calls = 0;
  const api = {
    async post(path, body) {
      assert.equal(path, '/nodes/install/start-status');
      assert.deepEqual(body, { ticket });
      if (++calls === 1) throw Error('temporary network error');
      if (calls === 2) return { status: 'connecting', stage: 'check', ticket };
      return { status: 'running', id: 'node', recipe_id: 'recipe' };
    },
  };
  const initial = { status: 'connecting', stage: 'login', ticket };
  const res = await waitForLogin(
    api,
    '/nodes/install/',
    initial,
    (s) => steps.push(s),
    () => true,
    async () => {},
  );
  assert.equal(res.recipe_id, 'recipe');
  assert.deepEqual(steps, ['login', 'login', 'check']);
  assert.equal(await waitForLogin(api, '', res), res);
  assert.equal(
    await waitForLogin(
      api,
      '',
      initial,
      () => {},
      () => false,
    ),
    null,
  );
  assert.equal(calls, 3);
});

test('SSH authentication refusal is terminal even during a background check', async () => {
  const { waitForLogin } = require('../../web/admin/components/new/operations/wizard.cjs');
  let calls = 0;
  const api = {
    post: async () => {
      calls++;
      throw Object.assign(Error('rejected'), { status: 422 });
    },
  };
  await assert.rejects(
    waitForLogin(
      api,
      '',
      { status: 'connecting', ticket: 'ticket' },
      () => {},
      () => true,
      async () => {},
    ),
    /rejected/,
  );
  assert.equal(calls, 1);
});

test('bot runner ignores Remnawave, CDN and firewall values from previous wizard steps', () => {
  const request = installation(
    {
      name: 'Bots',
      ip: '192.0.2.9',
      ssh_user: 'root',
      ssh_port: '22',
      ssh_auth_mode: 'password',
      ssh_password: 'example',
      remnawave_attach_mode: 'bot_runner',
      connection_id: 'old',
      config_profile_uuid: 'profile',
      node_port: '3000',
      publish_inkdown: true,
      relay_target_id: 'relay',
      setup_ufw: true,
      cdn: true,
      use_domain: true,
      cert_mode: 'auto_issue',
    },
    'ignored.example.net',
    'example-pin',
    ['inbound'],
  );
  assert.equal(request.connection_id, '');
  assert.equal(request.domain, '');
  assert.equal(request.cert_mode, 'none');
  assert.equal(request.dns_mode, 'manual');
  for (const key of [
    'node_port',
    'active_inbounds',
    'yandex_cdn',
    'relay_target_id',
    'setup_ufw',
    'publish_inkdown',
    'config_profile_uuid',
  ]) {
    assert.equal(request[key], undefined, key);
  }
});
