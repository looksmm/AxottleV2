'use strict';
const assert = require('node:assert/strict');

// These are local GET fixtures. The existing grant, revoke, schedule and
// incident scenarios handle writes separately.
async function managementScenarios(page, fixtures, navigate, base, capture) {
  const overview = fixtures['/api/v1/security/overview'];
  const policy = fixtures['/api/v1/panel/security'];
  const traffic = fixtures['/api/v1/panel/traffic'];
  const readiness = fixtures['/api/v1/security/readiness'];
  const availability = fixtures['/api/v1/health/availability'];
  const btn = name => page.getByRole('button', { name, exact: true });
  const locate = selector => page.locator(selector).first();
  const go = async (tab, selector) => {
    await navigate(base + '/new/' + (tab === 'health' ? tab : 'security?tab=' + tab));
    await locate(selector).waitFor();
  };
  const layout = require('./panel-layout.cjs').panelLayout(page, capture, 'manage');

  const original = structuredClone(overview);
  const at = Date.now();
  const stamp = new Date(at).toISOString();
  const blocked = {
    node_id: 'edge', node_name: 'Edge-NL', online: true, check_status: 'review', checked_at: stamp,
    issues: ['password', 'ids_inactive'], fail2ban: false, crowdsec: false,
    fail2ban_unit: 'failed', crowdsec_unit: 'absent', egress: 'no_reference',
    recovery: { state: 'blocked', revision: 'r3', supported: true, service: 'fail2ban', eligible: [],
      reason: 'cooldown', unit_state: 'failed', changed_at: stamp,
      last_attempt_at: new Date(at - 3600000).toISOString(), cooldown_until: new Date(at + 23 * 3600000).toISOString() },
  };
  const clean = { online: true, check_status: 'ok', checked_at: stamp, issues: [], egress: 'no_reference' };
  const nodes = Array.from({ length: 25 }, (_, i) => ({ ...clean, node_id: 'n' + i, node_name: 'CDN-' + i }));
  nodes.push(blocked, { ...blocked, node_id: 'wl', node_name: 'WL-2', management_mode: 'agentless' });
  Object.assign(overview, { now: stamp, abuse: true, can_check: true, can_authorize_recovery: true, nodes });
  await go('nodes', '.sc-filters');
  assert.equal(await page.locator('.sc-node').count(), 24);
  await btn('Показать ещё · 2').click();
  assert.equal(await page.locator('.sc-node').count(), 26);
  assert.equal(await page.locator('.sc-node[data-node-id=wl]').count(), 0);
  await locate('.sc-filters select').selectOption('blocked');
  await locate('.sc-filters input').fill('EDGE');
  assert.equal(await page.locator('.sc-node').count(), 1);
  const root = locate('.sc-node[data-node-id=edge]');
  await root.locator('.sp-limit time').waitFor();
  assert.match(await root.locator('.sp-advice').innerText(), /24 часа/);
  await layout('recovery', '.sc-nodes', '.sp-repair');
  await locate('.sc-filters input').fill('WL-2');
  await page.getByText('Подходящих нод нет.', { exact: true }).waitFor();
  await btn('Сбросить фильтры').click();
  await locate('.sc-filters select').selectOption('ssh');
  await root.locator('.sp-repair summary').click();
  assert.equal(await root.locator('.sp-body time').count(), 3);
  await layout('filters', '.sc-nodes', '.sc-filters');
  Object.assign(overview, original);

  const first = availability.nodes.find(n => n.signal.status === 'ok');
  const total = 26;
  assert.ok(first && availability.nodes.length < total);
  availability.nodes.push(...Array.from({ length: total - availability.nodes.length }, (_, i) =>
    ({ ...first, id: 'm' + i, name: 'Edge-' + i })));
  await go('health', '.av-more-nodes');
  assert.equal(await page.locator('.av-node').count(), 24);
  await locate('.av-more-nodes').click();
  assert.equal(await page.locator('.av-node').count(), total);
  await locate('.av-scope').selectOption('relay');
  await locate('.av-node[data-node-id=fi]').waitFor();
  assert.equal(await page.locator('.av-node').count(), 1);
  await locate('.av-scope').selectOption('xray');
  await locate('.av-order').selectOption('attention');
  await locate('.av-node[data-node-id=wl] .av-reason').waitFor();
  assert.equal(await page.locator('.av-node').count(), 1);
  await layout('availability', '.av-root', '.av-filters');

  const sample = structuredClone(readiness.nodes[0]);
  sample.node.state.sources.core.http = 403;
  sample.node.state.sources.core.at = Math.floor(Date.now()/1000);
  sample.node.state.signal = { status: 'pending' };
  readiness.nodes = ['edge','hub','cdn'].map(id => ({
    ...sample, node: { ...sample.node, id, name: id + '-NL', host: id + '.example.org' },
  }));
  await go('readiness', '.sr-search input');
  await locate('.sr-search input').fill('edge');
  await locate('.sr-node[data-signal=pending] [data-source=core]').getByText('Есть ответ').waitFor();
  assert.equal(await page.locator('.sr-node').count(), 1);
  await layout('readiness', '[data-readiness]', '.sr-node header');

  const signal = fixtures['/api/v1/abuse/signals'].items[0];
  await go('signals', '[data-event-id="' + signal.id + '"] [data-delta=above]');
  assert.match(await locate('[data-delta=above]').innerText(), /22[,.]5/);
  await layout('signals', '[data-kind=signals]', '[data-delta=above]');
  overview.nodes.push({ ...clean, node_name: 'Central', node_id: 'central' });
  await go('egress', '.eg-counts [data-difference=changed]');
  await locate('.sg-filter input').fill('edge');
  assert.equal(await page.locator('.eg-node').count(), 1);
  await layout('egress', '[data-guard]', '.eg-counts');
  await go('infra', '.if-node[data-alerts="1"]');
  await layout('infra', '[data-infrastructure]', '.if-node[data-alerts="1"]');

  await require('./security-fleet.cjs').securityFleet(page, fixtures, go, layout);

  const savedPolicy = structuredClone(policy);
  policy.ssh = { partial: false, failed: 31, sources: 7, peak: 12, accepted: 2, fail2ban: true, crowdsec: false };
  for (const guard of ['unknown', 'external', 'optin_error']) {
    policy.at = Math.floor(Date.now()/1000);
    policy.ssh.at = policy.at - (guard === 'external' ? 151 : 0);
    policy.ssh_guard = guard;
    await go('server', '[data-ssh-guard=' + guard + ']');
    const status = guard === 'external' ? 'stale' : 'fresh';
    await locate('[data-ssh-sample=' + status + ']').waitFor();
    if (guard === 'optin_error') await layout('ssh', '[data-ssh-sample]', '[data-ssh-guard]');
    if (guard === 'external') assert.equal(await page.getByText('Отказы ниже порога').count(), 0);
  }
  policy.settings.protection_paused = false;
  policy.settings.fail2ban_enabled = true;
  policy.ssh_guard = 'optin_off';
  for (const [notification, enabled, state] of [
    ['unconfigured', false, 'unconfigured'],
    ['ready', false, 'disabled'],
    ['failed', true, 'failed'],
  ]) {
    policy.at = policy.ssh.at = Math.floor(Date.now() / 1000);
    policy.notification = notification;
    policy.settings.telegram = enabled;
    await go('server', '[data-ssh-guard=optin_off][data-rule-state=pending]');
    await locate('[data-defense] summary').click();
    const channel = locate('[data-defense-alerts][data-channel=' + state + ']');
    await channel.waitFor();
    const toggle = channel.getByRole('checkbox');
    assert.equal(await toggle.isChecked(), enabled);
    assert.equal(await toggle.isDisabled(), state === 'unconfigured');
    if (state !== 'failed') continue;
    await layout('ssh-waiting', '[data-ssh-sample]', '[data-ssh-guard]');
    await layout('owner-alerts', '[data-defense-draft]', '[data-defense-alerts]');
    await toggle.uncheck();
    await locate('[data-defense-draft=true]').waitFor();
    assert.equal(await channel.count(), 1, 'draft must not replace the live channel status');
    await layout('thresholds', '[data-defense-draft]', '[data-defense-thresholds]');
  }
  Object.assign(policy, savedPolicy);

  // Keep the five-minute median stable at every second of the current minute.
  traffic.trend = traffic.trend.map((row, i) => i >= 8 && i <= 13 ? { ...row, requests: 560 } : row);
  traffic.signals = ['limited'];
  traffic.last_minute.limited = 126;
  traffic.since = Math.floor(Date.now()/1000) - 3600;
  await go('traffic', '[data-traffic-comparison=ready]');
  const delta = Number(await locate('[data-traffic-delta]').getAttribute('data-traffic-delta'));
  assert.equal(delta, 208);
  await layout('comparison', '[data-panel-traffic]', '[data-traffic-delta]');
  await layout('limits', '[data-panel-traffic]', '[data-traffic-breakdown=ready]');
  await locate('[data-traffic-metric=received_bytes]').click();
  await layout('inbound', '[data-panel-traffic]', '[data-traffic-chart=received_bytes]');
  await layout('groups', '[data-panel-traffic]', '[data-traffic-group=api]');
  traffic.since = Math.floor(Date.now()/1000) - 12;
  await go('traffic', '[data-traffic-comparison=warming]');
  assert.equal(await page.locator('[data-traffic-delta]').count(), 0);
}
module.exports = { managementScenarios };
