import test from 'node:test';
import assert from 'node:assert/strict';
import {
  channels,
  chartWindow,
  segments,
  tabName,
  timeline,
  checkRows,
  diagnosis,
} from '../../web/admin/app/new/nodes/editor/detail-model.mjs';

const as_of = '2026-12-18T16:30:45Z';
const ts = Date.parse(as_of) / 1000;
const ago = (minutes) => new Date((ts - minutes * 60) * 1000).toISOString();
const network = channels.find((c) => c.id === 'network');

test('node chart keeps measured zeroes, individual gaps and the requested time window', () => {
  const data = {
    as_of,
    hours: 6,
    samples: [
      { at: ago(361), rx: 10000 },
      { at: ago(360), rx: 0 },
      { at: ago(3), rx: 1, tx: 0 },
      { at: ago(2), rx: null, tx: 1 },
      { at: ago(1), rx: 0, tx: -1 },
      { at: ago(0), rx: 2 },
    ],
  };
  assert.equal(chartWindow(data, 1, network), null);
  const { points, max } = chartWindow(data, 6, network);
  assert.equal(max, 2);
  assert.equal(points.length, 361);
  assert.equal(points[0].rx, 0);
  assert.equal(points.at(-2).tx, undefined);
  assert.equal(points.at(-3).rx, undefined);
  assert.deepEqual(
    segments(points, 'rx', max).map((p) => p.length),
    [1, 1, 2],
  );
  assert.deepEqual(
    segments(points, 'tx', max).map((p) => p.length),
    [2],
  );
  assert.equal(chartWindow(data, 6, channels[1]).hasSamples, false);
});

test('legacy availability links select the monitoring tab', () => {
  assert.equal(tabName(''), 'overview');
  assert.equal(tabName('?tab=availability'), 'monitoring');
  assert.equal(tabName('?tab=services'), 'services');
});

test('timeline shows actual transitions, ignoring stale or repeated samples and other nodes', () => {
  const history = [false, false, true, false, true]
    .map((ok, i) => ({
      source: 'xray',
      total: 2,
      at: ts + i,
      code: ok ? 'ok' : 'failed',
      ok: ok ? 2 : 0,
      stale: i === 2,
    }))
    .reverse();
  const events = [{ kind: 'remnanode.state', details: { to: 'active' }, created_at: ago(1), id: 1 }];
  const health = { nodes: [{ id: 'one', history }] };
  assert.deepEqual(
    timeline(events, health, 'one').map((e) => [e.marker, e.tone, e.tab]),
    [
      ['Восстановление', 'good', 'monitoring'],
      ['Запуск', 'good', 'services'],
    ],
  );
  assert.equal(timeline([], health, 'two').length, 0);
});

test('a relay uses its bridge check and missing access does not invent a tunnel failure', () => {
  const n = {
    id: 'a',
    isRelay: true,
    relay: { backend: 'nginx', target: 'RU-5' },
    agent: { tone: 'good' },
    service: { tone: 'good' },
    notices: [{ tone: 'good', label: 'В сети' }],
    metrics: [],
  };
  const rows = checkRows(n, null, as_of);
  assert.deepEqual(
    rows.map((r) => r.name),
    ['Агент Axottle', 'Nginx Stream → RU-5'],
  );
  const health = {
    nodes: [
      {
        id: 'a',
        sources: {
          core: { at: ts, total: 1, ok: 1, code: 'ok' },
          xray: { at: ts - 60, total: 2, ok: 0, code: 'failed', stale: true },
        },
      },
    ],
  };
  const stale = checkRows(n, health, as_of);
  assert.equal(diagnosis(n, stale).tone, 'muted');
  health.nodes[0].sources.xray.stale = false;
  assert.equal(diagnosis(n, checkRows(n, health, as_of)).tone, 'bad');
  health.scheduler = false;
  assert.equal(checkRows(n, health, as_of).at(-1).label, 'Отключено');
});

test('unassigned and disabled probes do not mark a verified bridge as incomplete', () => {
  const n = {
    id: 'relay',
    isRelay: true,
    service: { tone: 'good' },
    agent: { tone: 'good' },
    notices: [{ tone: 'good', label: 'Мост доступен' }],
    metrics: [],
  };
  const health = { nodes: [{ id: n.id, sources: { core: { at: ts, total: 1, ok: 1, code: 'ok' } } }] };
  const rows = checkRows(n, health, as_of);
  assert.equal(
    rows.some((r) => r.source === 'xray'),
    false,
  );
  assert.equal(diagnosis(n, rows).title, 'Мост доступен');
  health.scheduler = false;
  assert.equal(diagnosis(n, checkRows(n, health, as_of)).title, 'Мост доступен');
  health.scheduler = true;
  health.nodes[0].sources = {};
  assert.match(diagnosis(n, checkRows(n, health, as_of)).body, /HTTPS/);
});

test('site install polls slow down, missing or old timestamps explain the delay', async () => {
  const { siteDelay, siteWait } = await import('../../web/admin/app/new/nodes/editor/detail-model.mjs');
  const start = Date.parse('2026-01-30T00:00:00Z');
  const site = { metadata: { last_install_scheduled_at: new Date(start).toISOString() } };
  assert.equal(siteDelay(site, start), 4000);
  assert.equal(siteDelay(site, start + 120000), 12000);
  assert.equal(siteDelay(site, start + 720000), 30000);
  assert.match(siteWait(site, start + 721000), /задерживается.*12 мин 1 с/);
  assert.match(siteWait({}, start), /Нет времени/);
});
