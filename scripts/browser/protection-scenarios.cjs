'use strict';

const assert = require('node:assert/strict');

function protectionScenarios(page, fixtures, initialTraffic) {
  const overview = fixtures['/api/v1/security/overview'];
  const trafficPath = '/api/v1/panel/traffic';
  const inspectPath = '/api/v1/security/readiness';
  const grants = [];
  let inspections = 0;
  let age = 0;
  const readiness = {
    project: 'p', edit: true, nodes: [{
      node: {
        id: 'edge', name: 'Edge-NL', ip: '192.0.2.21', host: 'edge.example.org',
        live: true, paused: false, state: { sources: {
          core: { at: initialTraffic.at, ok: 1, total: 1, code: 'ok' },
          xray: { at: initialTraffic.at, ok: 0, total: 1, code: 'failed' },
        } },
      },
      front_available: false, ipv6_available: false,
      settings: { role: 'entry', country: 'NL', api_port: 2222, ssh_port: 22, used: true },
      history: true, bad: 2, total: 24,
      region: { state: 'done', codes: { Google: 'DE' }, mismatch: true, at: new Date().toISOString() },
    }],
  };
  function traffic() {
    const data = fixtures[trafficPath];
    const at = Math.floor(Date.now() / 1000) - age;
    const trend = data.trend.map((p, i) => ({ ...p, at: at - at % 60 - (14 - i) * 60 }));
    return { ...data, at, trend };
  }
  function inspect(route) {
    const req = route.request();
    assert.equal(req.method(), 'POST');
    assert.deepEqual(req.postDataJSON(), { project: 'p', node_id: 'edge', action: 'inspect' });
    inspections++;
    return route.fulfill({ json: {
      active: true, api_peers: ['192.0.2.1'], open_rules: ['22/tcp', '2222/tcp'],
      allowed_api: null, free_1234: false,
    } });
  }
  function save(route) {
    const req = route.request();
    const node = overview.nodes[0];
    assert.equal(req.method(), 'PATCH');
    assert.equal(req.headers()['x-axottle-project'], 'p');
    assert(overview.can_authorize_recovery);
    const service = grants.length ? '' : 'fail2ban';
    assert.deepEqual(req.postDataJSON(), {
      project: 'p', revision: node.recovery.revision, node_id: node.node_id, service, confirmed: true,
    });
    grants.push(service);
    const revision = 'r' + grants.length;
    node.recovery = { ...node.recovery, revision, service, state: service ? 'armed' : 'off' };
    return route.fulfill({ json: { ok: true, revision } });
  }
  async function themes(label, root, widths) {
    const toggle = page.getByRole('button', { name: 'Переключить тему', exact: true });
    await widths('protection-' + label, root);
    await toggle.click();
    await widths('protection-' + label + '-dark', root);
    await toggle.click();
  }
  async function checkRepair(navigate, widths) {
    const previous = overview.nodes;
    overview.now = new Date().toISOString();
    overview.can_authorize_recovery = true;
    overview.nodes = [{
      node_id: 'edge', node_name: 'Edge-NL', online: true, check_status: 'ok',
      issues: [], egress: 'applied', checked_at: new Date().toISOString(),
      fail2ban_unit: 'healthy', crowdsec_unit: 'absent', fail2ban: true, crowdsec: false,
      recovery: { state: 'off', revision: 'initial', supported: true, eligible: ['fail2ban'] },
    }];
    const root = page.locator('.sp-repair');
    const open = async () => {
      if (!(await root.evaluate(n => n.open))) await root.locator('summary').click();
    };
    await navigate();
    await root.waitFor();
    await open();
    await root.locator('input[value=fail2ban]').check();
    const grant = root.getByRole('button', { name: 'Разрешить восстановление' });
    assert(await grant.isDisabled());
    await root.locator('input[type=checkbox]').check();
    await themes('repair', '.sp-repair', widths);
    await grant.click();
    await page.locator('[data-recovery=armed]').waitFor();
    await navigate();
    await open();
    await root.getByRole('button', { name: 'Отозвать разрешение' }).click();
    await page.locator('[data-recovery=off]').waitFor();
    assert.deepEqual(grants, ['fail2ban', '']);
    overview.can_authorize_recovery = false;
    await navigate();
    await open();
    assert.equal(await root.locator('input, button').count(), 0);
    overview.nodes = previous;
    await navigate();
    await page.locator('.sc-node[data-node-id="good"]').waitFor();
  }
  async function checkTraffic(navigate, widths) {
    const root = page.locator('[data-panel-traffic]');
    fixtures[trafficPath] = initialTraffic;
    await navigate();
    await root.locator('[data-traffic-state=alert]').waitFor();
    const minute = root.getByRole('combobox');
    const older = await minute.selectOption({ index: 3 });
    assert.notEqual(older[0], '0');
    await themes('traffic', '[data-panel-traffic]', widths);
    assert.deepEqual([await minute.inputValue()], older);
    const refresh = async (data, state) => {
      fixtures[trafficPath] = { ...initialTraffic, ...data };
      await root.getByRole('button', { name: 'Обновить трафик' }).click();
      await root.locator('[data-traffic-state=' + state + ']').waitFor();
    };
    await refresh({ protection_paused: true }, 'paused');
    await refresh({ partial: true, signals: ['partial'] }, 'partial');
    age = 120;
    await refresh({}, 'stale');
    assert.equal(await root.locator('[data-traffic-source]').count(), 0);
    age = 0;
    await refresh({}, 'alert');
  }
  async function checkReadiness(widths) {
    const root = page.locator('[data-readiness]');
    await root.locator('.sr-node[data-node-id=edge]').waitFor();
    await themes('readiness', '[data-readiness]', widths);
    await root.getByRole('button', { name: 'Проверить доступы', exact: true }).click();
    await root.locator('.sr-inspection').waitFor();
    await root.getByRole('button', { name: 'Ограничить SSH', exact: true }).click();
    await widths('protection-confirm', '.sr-confirm');
    await root.getByRole('button', { name: 'Отмена', exact: true }).click();
    assert.equal(await root.locator('.sr-confirm').count(), 0);
    assert.equal(inspections, 1);
  }
  async function layout(label, selector, width) {
    if (!label.startsWith('protection-')) return;
    const root = page.locator(selector).first();
    const defects = await root.evaluate(n => {
      n.scrollIntoView({ block: 'start' });
      const problems = [];
      const items = [...n.querySelectorAll('button, input, select, a, summary')].filter(el =>
        el.offsetWidth && el.offsetHeight && (el.matches('summary') || !el.closest('details:not([open])')));
      if (n.scrollWidth > n.clientWidth + 2) problems.push('overflow');
      for (const [i, el] of items.entries()) {
        const a = el.getBoundingClientRect();
        if (el.scrollWidth > el.clientWidth + 2 && el.matches('button, summary')) problems.push(el.textContent);
        for (const other of items.slice(i + 1)) {
          if (el.contains(other) || other.contains(el)) continue;
          const b = other.getBoundingClientRect();
          const gap = Math.max(a.left-b.right, b.left-a.right, a.top-b.bottom, b.top-a.bottom);
          if (gap < 7.9) problems.push([el.textContent || el.tagName, other.textContent || other.tagName, gap]);
        }
      }
      return problems;
    });
    assert.deepEqual(defects, [], label + ' at ' + width + ' px ' + JSON.stringify(defects));
  }
  return { readiness, traffic, inspect, save, checkRepair, checkTraffic, checkReadiness, layout };
}
module.exports = { protectionScenarios };
