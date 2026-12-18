import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  readDirectory,
  paths,
  connections,
  keyFor,
  linkStatus,
  proxyMeasurement,
} from '../../web/admin/app/new/haproxy/resources.mjs';

const server = {
  kind: 'instance',
  id: 's',
  spec: { instance: { listeners: [{ id: 'p', listen_port: 8443 }] } },
};
const pool = {
  kind: 'pool',
  id: 'g',
  spec: {
    pool: {
      members: [
        { instance_id: 's', listener_id: 'p' },
        { instance_id: 's2', listener_id: 'missing' },
      ],
    },
  },
};
test('HAProxy links resolve by instance and listener in both directions', () => {
  const rows = [server, pool];
  const members = connections(pool, rows);
  assert.equal(members.length, 2);
  assert.equal(members[0].item, server);
  assert.equal(members[0].port, 8443);
  assert.equal(members[1].port, undefined);
  assert.equal(connections(server, rows)[0].item, pool);
  assert.deepEqual(connections({ kind: 'proxy', id: 's' }, rows), []);
  assert.notEqual(keyFor(server), keyFor({ kind: 'proxy', id: 's' }));
});
test('partial park failure and project mismatch do not erase other inventories', async () => {
  const log = [];
  const data = await readDirectory(
    {
      async get(p) {
        log.push(p);
        if (p === paths.resources) return { resources: [server] };
        if (p === paths.proxies) return { items: [{ id: 's' }] };
        if (p === paths.usage) return { project_id: 'other', links: [{ name: 'Private' }] };
        throw Error('unavailable');
      },
    },
    'project',
    false,
  );
  assert.equal(log.length, 4);
  assert(!log.includes(paths.nodes));
  assert.equal(keyFor(data.proxies[0]), 'proxy:s');
  assert.equal(data.resources[0], server);
  assert.deepEqual(data.usage, []);
  assert.deepEqual(data.errors, { groups: true, usage: true });
});
test('unverified and pending links never look idle or healthy', () => {
  assert.equal(linkStatus({ active: true, draft: true })[1], 'Опубликован');
  assert.equal(linkStatus({ draft: true })[1], 'Черновик');
  assert.equal(linkStatus({ active: true, pending: true })[0], 'warn');
  assert.equal(linkStatus({ unverified: true })[1], 'Нужна сверка');
});
test('stale measurements and disabled proxies do not show a positive check', () => {
  const item = {
    enabled: true,
    health_status: 'healthy',
    last_checked_at: '2026-01-03T08:00:00Z',
    latency_ms: 0,
  };
  assert.equal(proxyMeasurement(item)[1], '0 мс');
  assert.equal(proxyMeasurement({ ...item, enabled: false })[1], 'Отключён');
  assert.equal(proxyMeasurement({ ...item, health_status: 'unknown' })[1], 'Нет замера');
  assert.equal(proxyMeasurement({ ...item, last_checked_at: null })[1], 'Нет замера');
});
