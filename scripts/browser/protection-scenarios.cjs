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
    node.recovery = {
      ...node.recovery, revision, service, state: service ? 'armed' : 'off',
      unit_state: service ? 'healthy' : undefined,
    };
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
    const previous = { ...overview };
    const at = Date.now();
    const stamp = (delta) => new Date(at + delta).toISOString();
    overview.now = stamp(0);
    overview.can_authorize_recovery = true;
    overview.nodes = [
      {
        node_id: 'edge',
        node_name: 'Edge-NL',
        online: true,
        check_status: 'ok',
        issues: [],
        egress: 'applied',
        checked_at: stamp(0),
        egress_at: stamp(0),
        fail2ban_unit: 'healthy',
        crowdsec_unit: 'healthy',
        fail2ban: true,
        crowdsec: true,
        fail2ban_present: true,
        crowdsec_present: true,
        recovery: { state: 'off', revision: 'initial', supported: true, eligible: ['fail2ban', 'crowdsec'] },
      },
    ];
    const root = page.locator('.sp-repair');
    const node = overview.nodes[0];
    const button = (name) => page.getByRole('button', { name, exact: true });
    const update = () => button('Обновить').click();
    const consent = root.locator('input[type=checkbox]');
    const pick = (name) => root.locator('input[value=' + name + ']').check();
    const english = async (label) => {
      await button('Switch to English').click();
      await root.getByText('Service recovery', { exact: false }).first().waitFor();
      await widths('protection-' + label + '-en', '.sp-repair');
      await button('Toggle theme').click();
      await widths('protection-' + label + '-en-dark', '.sp-repair');
      await button('Toggle theme').click();
      await button('Переключить на русский').click();
      await root.getByText('Восстановление службы', { exact: false }).first().waitFor();
    };
    const open = async () => {
      if (!(await root.evaluate((n) => n.open))) await root.locator('summary').click();
    };
    await navigate();
    await root.waitFor();
    await open();
    await pick('crowdsec');
    const grant = root.getByRole('button', { name: 'Разрешить восстановление' });
    assert(await grant.isDisabled());
    await consent.check();
    await pick('fail2ban');
    assert(!(await consent.isChecked()));
    await consent.check();
    node.checked_at = overview.now = stamp(10000);
    await update();
    await root.locator('input[value=fail2ban]:not(:checked)').waitFor();
    assert(!(await consent.isChecked()));
    await pick('fail2ban');
    await consent.check();
    await themes('repair', '.sp-repair', widths);
    await english('repair');
    assert(await consent.isChecked());
    await grant.click();
    await page.locator('[data-recovery=armed]').waitFor();
    await navigate();
    await open();
    await root.getByRole('button', { name: 'Отозвать разрешение' }).click();
    await page.locator('[data-recovery=off]').waitFor();
    assert.deepEqual(grants, ['fail2ban', '']);
    await pick('fail2ban');
    await consent.check();
    overview.now = stamp(130000);
    await update();
    await root.locator('[data-stale=true]').waitFor();
    assert.equal(await root.locator('input, button').count(), 0);
    assert.equal(await root.locator('[data-state=healthy]').count(), 0);
    await widths('protection-repair-expired', '.sp-repair');
    node.checked_at = overview.now = stamp(140000);
    node.fail2ban_unit = 'failed';
    node.fail2ban = false;
    node.recovery = {
      state: 'blocked',
      revision: 'hold',
      service: 'fail2ban',
      supported: true,
      eligible: ['crowdsec'],
      reason: 'cooldown',
      unit_state: 'failed',
      changed_at: stamp(140000),
      last_attempt_at: stamp(-3600000),
      cooldown_until: stamp(23 * 3600000),
    };
    await update();
    await root.locator('.sp-limit time').waitFor();
    assert.equal(await root.locator('.sp-body time').count(), 3);
    assert.equal(await root.locator('input').count(), 0);
    await themes('repair-blocked', '.sp-repair', widths);
    node.recovery = { ...node.recovery, revision: 'revoked', reason: 'revoked' };
    overview.can_authorize_recovery = false;
    await update();
    await root.getByText(/Разрешение больше не действует/).waitFor();
    assert.equal(await root.locator('input, button').count(), 0);
    assert.deepEqual(grants, ['fail2ban', '']);
    Object.assign(overview, previous);
    await navigate();
    await page.locator('.sc-node[data-node-id="good"]').waitFor();
  }
  async function checkTraffic(navigate, widths) {
    const root = page.locator('[data-panel-traffic]');
    fixtures[trafficPath] = initialTraffic;
    await navigate();
    await root.locator('[data-traffic-state=alert]').waitFor();
    const count = async (selector) => Number(await root.locator(selector).getAttribute('data-count'));
    for (const [key, total] of Object.entries({by_source: 72, by_rate: 24, by_concurrency: 20, by_handler: 10})) {
      assert.equal(await count('[data-traffic-reason=' + key + ']'), total, key);
    }
    for (const [key, total] of Object.entries({requests: 96, denied: 14, limited: 32})) {
      assert.equal(await count('[data-traffic-group=login] [data-traffic-counter=' + key + ']'), total, key);
    }
    const minute = root.getByRole('combobox');
    const older = await minute.selectOption({ index: 3 });
    assert.notEqual(older[0], '0');
    for (const key of ['limited', 'received_bytes', 'requests']) {
      const control = root.locator('[data-traffic-metric=' + key + ']');
      await control.click();
      assert.equal(await control.getAttribute('aria-pressed'), 'true');
      assert.equal(await root.locator('[data-traffic-chart=' + key + ']').getByRole('img').count(), 15);
      assert.equal(await root.locator('[data-traffic-minute]').getAttribute('data-traffic-minute'), older[0]);
    }
    await themes('traffic', '[data-panel-traffic]', widths);
    assert.deepEqual([await minute.inputValue()], older);
    const refresh = async (data, state) => {
      fixtures[trafficPath] = { ...initialTraffic, ...data };
      await root.getByRole('button', { name: 'Обновить трафик' }).click();
      await root.locator('[data-traffic-state=' + state + ']').waitFor();
    };
    await refresh({ protection_paused: true }, 'paused');
    assert.equal(await minute.inputValue(), older[0]);
    await refresh({ partial: true, signals: ['partial'] }, 'partial');
    const legacy = initialTraffic.groups.map(({last_minute, ...group}) => group);
    await refresh({ groups: legacy }, 'alert');
    await root.locator('[data-traffic-breakdown=legacy]').waitFor();
    assert.equal(await root.locator('[data-traffic-reason]').count(), 0);
    await refresh({ groups: [initialTraffic.groups[0], ...legacy.slice(1)] }, 'invalid');
    assert.equal(await root.locator('[data-traffic-group]').count(), 0);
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
      const repair = n.matches('.sp-repair');
      const focus = repair && innerWidth <= 390 && n.querySelector('.sp-decision:not(:empty)');
      (focus || n).scrollIntoView({ block: 'start' });
      const problems = [];
      const items = [...n.querySelectorAll('button, input, select, a, summary')].filter(el =>
        el.offsetWidth && el.offsetHeight && (el.matches('summary') || !el.closest('details:not([open])')));
      if (n.scrollWidth > n.clientWidth + 2) problems.push('overflow');
      if (repair) {
        const get = (selector) => n.querySelector(selector)?.getBoundingClientRect();
        const report = get('.sp-report'),
          decision = get('.sp-decision:not(:empty)');
        const card = n.closest('.sc-node');
        const cardStyle = getComputedStyle(card);
        const cardWidth = card.clientWidth - parseFloat(cardStyle.paddingLeft) - parseFloat(cardStyle.paddingRight);
        for (const list of n.querySelectorAll(
          '.sp-body,.sp-report,.sp-units,.sp-dates,.sp-decision:not(:empty),.sp-actions',
        )) {
          if (getComputedStyle(list).display !== 'grid') problems.push('missing grid ' + list.className);
          const parts = [...list.children].filter((el) => el.offsetHeight).map((el) => el.getBoundingClientRect());
          for (const [i, a] of parts.entries()) {
            for (const b of parts.slice(i + 1)) {
              const distance = Math.max(a.left - b.right, b.left - a.right, a.top - b.bottom, b.top - a.bottom);
              if (distance < 11.9) problems.push([list.className, i, distance]);
            }
          }
        }
        // The layout depends on the node card width, not the viewport.
        if (decision) {
          const dx = Math.max(decision.left - report.right, report.left - decision.right);
          const dy = Math.max(decision.top - report.bottom, report.top - decision.bottom);
          if ((cardWidth >= 720 ? dx : dy) < 11.9)
            problems.push('reading and decision too close (' + dx + 'px horizontal, ' + dy + 'px vertical)');
        }
        const label = get('.sp-confirm strong');
        if (label && getComputedStyle(n.querySelector('.sp-confirm strong')).display !== 'block')
          problems.push('backup access label overlaps the acknowledgement');
        for (const el of n.querySelectorAll('time, label, dd, dt, strong, .sp-state')) {
          if (el.clientWidth && el.scrollWidth > el.clientWidth + 1) problems.push('clipped ' + el.localName);
        }
        items.push(...n.querySelectorAll('.sp-confirm,.sp-choice'));
      }
      for (const [i, el] of items.entries()) {
        const a = el.getBoundingClientRect();
        if (el.scrollWidth > el.clientWidth + 2 && el.matches('button, summary')) problems.push(el.textContent);
        for (const other of items.slice(i + 1)) {
          if (el.contains(other) || other.contains(el)) continue;
          const b = other.getBoundingClientRect();
          const gap = Math.max(a.left-b.right, b.left-a.right, a.top-b.bottom, b.top-a.bottom);
          if (gap < (repair ? 11.9 : 7.9)) problems.push([el.textContent || el.tagName, other.textContent || other.tagName, gap]);
        }
      }
      return problems;
    });
    assert.deepEqual(defects, [], label + ' at ' + width + ' px ' + JSON.stringify(defects));
  }
  return { readiness, traffic, inspect, save, checkRepair, checkTraffic, checkReadiness, layout };
}
module.exports = { protectionScenarios };
