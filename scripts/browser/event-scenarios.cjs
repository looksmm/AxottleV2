'use strict';

const assert = require('node:assert/strict');

function eventScenarios(page, fixtures) {
  const overview = fixtures['/api/v1/security/overview'];
  const path = '/api/v1/abuse/';
  const reason = 'Проверили лимиты в проекте';
  const decisions = [];
  const edge = { node_id: 'edge', node_name: 'Edge-NL', user_username: 'operations' };
  const at = new Date().toISOString();
  const metrics = { value: 245, threshold: 200 };
  const common = {
    ...edge, severity: 'high', trigger_type: 'bandwidth_spike', detected_by: 'axottle-abuse',
    evidence: metrics, opened_at: at, title: 'Пик скорости, Мбит/с',
    summary: 'Пик скорости, Мбит/с · 245 при пороге 200. Общий показатель ноды. Требуется проверка.',
  };
  const incidents = [
    { ...common, id: 'case-1', status: 'open' },
    { ...common, id: 'case-2', status: 'false_positive', node_name: 'CDN-1', closed_reason: 'Регламентные работы',
      resolved_at: at, closed_by: 'operator', severity: 'medium' },
  ];
  const signals = [
    { ...edge, id: 121, detected_at: at, source: 'axottle-abuse', signal_type: 'bandwidth_spike',
      metric: { value: 245 }, threshold: { threshold: 200 }, incident_id: 'case-1', severity: 'high' },
    { ...edge, id: 120, detected_at: at, source: 'axottle-abuse', signal_type: 'connection_count',
      metric: { value: 51840 }, threshold: { threshold: 50000 }, severity: 'medium', incident_id:'historic-case' },
  ];
  function prepare() {
    const rule = { id: 'smtp', protocol: 'tcp', action: 'reject', enabled: true };
    const egress = { ...edge, online: true, check_status: 'ok', issues: [], egress_at: at };
    overview.nodes = [
      { ...egress, egress: 'drift', rules: [{ ...rule, ports: [25, 465, 587] }],
        observed: [{ ...rule, ports: [25, 587] }] },
      { ...egress, node_id: 'cdn', node_name: 'CDN-1', egress: 'no_reference', egress_at: undefined },
    ];
    const group = items => ({ project: 'p', total: items.length, items, can_manage: true });
    fixtures[path + 'incidents'] = group(incidents);
    fixtures[path + 'signals'] = group(signals);
    fixtures[path + 'summary'] = { open_incidents: 1, signals_24h: 2 };
    fixtures[path + 'policy'] = { revision: 'r1', can_manage: true, mode: 'report_only',
      monitor: { enabled: true, detector_interval_sec: 60, connections_enabled: true, peak_mbps: 200,
        sustained_mbps: 100, connection_count: 50000, unique_ports: 500, udp_dest_fanout: 1000, smtp_count: 50 } };
    // Historical events keep their original timestamps. A fresh runtime sample
    // belongs to this scenario, which can start minutes after the suite loads.
    const sample = new Date().toISOString();
    overview.now = sample;
    fixtures[path + 'runtime'] = { at: sample, now: sample, revision: 'r1', nodes: [
      { id: 'edge', project: 'p', name: 'Edge-NL', online: true, rates: true, window: true,
        peak_mbps: 245, mean_mbps: 45, snapshot: 'ok',
        counts: { tcp_udp_count: 200, udp_dest_fanout: 42, smtp_count: 3, unique_ports: 21 } },
      { id: 'cdn', project: '', name: 'CDN-1', snapshot: 'waiting' },
    ] };
    fixtures[path + 'service-identities'] = { items: [
      { id: 'acct', username: 'backup', service_role: 'backup', identity_class: 'service',
        status: 'active', protected_from_auto_actions: true, internal_squad_name: 'Production' },
    ] };
    fixtures[path + 'qos-overrides'] = { overrides: [
      { id: 'q-1', node_id: 'edge', user_username: 'demo', rate_kbps: 8000, expires_at: null, state: 'active' },
    ] };
  }
  function close(route) {
    const req = route.request();
    assert.equal(req.method(), 'POST');
    assert.equal(req.headers()['x-axottle-project'], 'p');
    const body = req.postDataJSON();
    assert.deepEqual(body, { status: 'resolved', reason });
    decisions.push(body);
    if (decisions.length === 1) return route.fulfill({ status: 503, json: { error: 'Unavailable' } });
    assert.equal(decisions.length, 2);
    Object.assign(incidents[0], { status: body.status, closed_reason: body.reason, resolved_at: new Date().toISOString() });
    fixtures[path + 'summary'].open_incidents = 0;
    return route.fulfill({ json: { ok: true, id: incidents[0].id, status: body.status } });
  }
  async function linkedSignal(root, widths) {
    const match = '**/api/v1/abuse/incidents/historic-case*';
    const original = {
      ...common,
      id: 'historic-case',
      status: 'open',
      trigger_type: 'connection_count',
      title: 'Соединения',
      updated_at: at,
      evidence: { value: 50001, threshold: 50000 },
    };
    const item = {
      ...original,
      status: 'resolved',
      closed_reason: 'Проверили соединения',
      closed_by: 'operator',
      resolved_at: at,
      notes: ['hidden-test-note'],
      suggested_actions: ['hidden-action'],
    };
    let response = { status: 503, json: { error: 'hidden-provider-error' } };
    const paths = [];
    const handler = (route) => {
      const request = route.request();
      const url = new URL(request.url());
      assert.equal(request.method(), 'GET');
      assert.equal(request.headers()['x-axottle-project'], 'p');
      assert.equal(url.search, '?view=items');
      paths.push(url.pathname);
      return route.fulfill(response);
    };
    const button = (name) => root.getByRole('button', { name, exact: true });
    const switchLanguage = (name) => page.getByRole('button', { name, exact: true }).click();
    const expand = button('Открыть инцидент');
    const refresh = button('Обновить инцидент');
    const related = root.locator('.se-linked');
    await page.route(match, handler);
    try {
      const search = root.locator('input[type=search]');
      await search.fill('historic-case');
      assert.equal(paths.length, 0);
      assert(!incidents.some((i) => i.id === original.id));
      await expand.click();
      await root.locator('.se-linked[data-state=error]').waitFor();
      assert(!(await root.innerText()).includes('hidden-provider-error'));
      response = { json: { project: 'p', can_manage: false, item } };
      await refresh.click();
      await related.getByText(item.closed_reason, { exact: true }).waitFor();
      assert.match(await related.locator('.se-evidence').innerText(), /50\s001.*50\s000/s);
      assert.equal(await root.locator('textarea').count(), 0);
      assert.doesNotMatch(await root.innerText(), /hidden-test-note|hidden-action/);
      await widths('events-linked', '.se-related');
      await switchLanguage('Переключить тему');
      await widths('events-linked-dark', '.se-related');
      await switchLanguage('Switch to English');
      await related.getByText('Resolved', { exact: true }).waitFor();
      await widths('events-linked-en-dark', '.se-related');
      await switchLanguage('Toggle theme');
      await widths('events-linked-en', '.se-related');
      await switchLanguage('Переключить на русский');
      await button('Скрыть инцидент').click();
      assert.equal(await related.count(), 0);
      assert.equal(await search.inputValue(), 'historic-case');
      response = { json: original };
      await expand.click();
      await related.getByText('Открыт', { exact: true }).waitFor();
      assert(!(await related.innerText()).includes(item.closed_reason));
      response = { status: 404, json: { error: 'missing' } };
      await refresh.click();
      await root.locator('.se-linked[data-state=missing]').waitFor();
      assert.equal(await related.locator('.se-result').count(), 0);
      response = { status: 403, json: { error: 'private' } };
      await refresh.click();
      await root.getByText('Доступ к событиям проекта закрыт.', { exact: true }).waitFor();
      assert.equal(await root.locator('.se-event').count(), 0);
      await button('Повторить').click();
      await root.locator('.se-event').nth(1).waitFor();
      assert.equal(await related.count(), 0);
    } finally {
      await page.unroute(match, handler);
    }
  }
  async function check(tab, widths, navigate) {
    const selector = {
      egress: '[data-guard]', infra: '[data-infrastructure]',
      cases: '[data-kind=incidents]', signals: '[data-kind=signals]',
    }[tab];
    if (!selector) return;
    const root = page.locator(selector);
    const button = name => root.getByRole('button', { name, exact: true });
    const theme = page.getByRole('button', { name: 'Переключить тему', exact: true });
    if (tab === 'egress') {
      await root.locator('.eg-rule[data-rule=smtp][data-diff=changed]').waitFor();
      await root.locator('.eg-node[data-state=no_reference]').waitFor();
    } else if (tab === 'infra') {
      await root.locator('[data-coverage=current] [data-threshold=true]').first().waitFor();
      await root.locator('.if-node[data-node-id=cdn][data-snapshot=waiting]').waitFor();
      await root.locator('[data-registry=accounts]').getByRole('heading', { name: 'backup', exact: true }).waitFor();
      await root.locator('[data-registry=qos]').getByRole('heading', { name: 'demo', exact: true }).waitFor();
    } else {
      await root.locator('.se-event').nth(1).waitFor();
      assert.equal(await root.locator('[data-measure=value]').count(), 2);
    }
    await widths('events-' + tab, selector);
    await theme.click();
    await widths('events-' + tab + '-dark', selector);
    await theme.click();
    if (tab === 'egress') await widths('events-rules', '.eg-rule[data-rule=smtp]');
    if (tab === 'infra') await widths('events-accounts', '[data-registry=accounts]');
    if (tab === 'cases') {
      const field = root.locator('textarea');
      const status = root.locator('select');
      await status.selectOption('open');
      assert.equal(await root.locator('.se-event').count(), 1);
      await button('Решён').click();
      const save = button('Подтвердить · Решён');
      assert(await save.isDisabled());
      await field.fill(reason);
      await save.click();
      await root.locator('.se-decision [role=alert]').waitFor();
      assert.equal(await field.inputValue(), reason);
      await widths('events-decision', '.se-decision');
      await page.getByRole('button',{name:'Switch to English',exact:true}).click();
      await button('Confirm · Resolved').waitFor();
      await widths('events-decision-en', '.se-decision');
      await page.getByRole('button',{name:'Toggle theme',exact:true}).click();
      await widths('events-decision-en-dark', '.se-decision');
      await page.getByRole('button',{name:'Toggle theme',exact:true}).click();
      await page.getByRole('button',{name:'Переключить на русский',exact:true}).click();
      assert.equal(await field.inputValue(), reason);
      await save.click();
      await root.locator('[data-state=filtered]').waitFor();
      await status.selectOption('');
      await root.getByText(reason, { exact: true }).waitFor();
      assert.equal(decisions.length, 2);
      fixtures[path + 'incidents'].can_manage = false;
      incidents.unshift({ ...common, id: 'case-3', status: 'open' });
      fixtures[path + 'incidents'].total = incidents.length;
      fixtures[path + 'summary'].open_incidents = 1;
      await navigate();
      await root.getByText('Только просмотр', { exact: true }).waitFor();
      await root.locator('[data-event-id=case-3]').waitFor();
      assert.equal(await root.locator('textarea, .se-actions button').count(), 0);
    }
    if (tab === 'signals') {
      const search = root.locator('input[type=search]');
      await search.fill('case-1');
      assert.equal(await root.locator('.se-event').count(), 1);
      await search.fill('nonexistent');
      await root.locator('[data-state=filtered]').waitFor();
      await search.fill('');
      assert.equal(await root.locator('.se-event').count(), 2);
      await linkedSignal(root, widths);
    }
    if (tab === 'infra') {
      const runtime = fixtures[path + 'runtime'];
      // The simulated server clock stays fixed even during a long browser run.
      runtime.at = new Date(Date.parse(runtime.now) - 300000).toISOString();
      await navigate();
      await root.locator('[data-coverage=stale]').waitFor();
      assert.equal(await root.locator('.if-node').count(), 0);
      runtime.at = runtime.now;
    }
  }

  async function layout(label, selector, width) {
    if (!label.startsWith('events-')) return;
    const issues = await page.locator(selector).first().evaluate(root => {
      root.scrollIntoView({ block: 'start' });
      const problems = [];
      if (root.scrollWidth > root.clientWidth + 1) problems.push('overflow');
      const events = !!root.closest('.se-root');
      if (events) {
        for (const el of root.querySelectorAll('h3,h4,.se-overview,.se-closed,.se-linked,.se-result,.se-meta,dt,dd')) {
          if (el.clientWidth && el.scrollWidth > el.clientWidth + 1) problems.push(el.className || el.localName);
        }
        for (const box of [
          root,
          ...root.querySelectorAll('.se-event,.se-related,.se-linked,.se-decision,.se-result'),
        ]) {
          if (!box.matches('.se-event,.se-related,.se-linked,.se-decision,.se-result')) continue;
          const parts = [...box.children].filter((el) => el.offsetHeight).map((el) => el.getBoundingClientRect());
          for (let i = 1; i < parts.length; i++)
            if (parts[i].top - parts[i - 1].bottom < 11.9)
              problems.push([box.className, i, parts[i].top - parts[i - 1].bottom]);
        }
      }
      const controls = [...root.querySelectorAll('button, a, input, select, summary, textarea')]
        .filter(el => el.offsetWidth && el.offsetHeight && (el.matches('summary') || !el.closest('details:not([open])')));
      for (const [i, el] of controls.entries()) {
        const a = el.getBoundingClientRect();
        if (el.matches('button, summary') && el.scrollWidth > el.clientWidth + 1) problems.push(el.textContent);
        for (const other of controls.slice(i + 1)) {
          if (el.contains(other) || other.contains(el)) continue;
          const b = other.getBoundingClientRect();
          const gap = Math.max(a.left - b.right, b.left - a.right, a.top - b.bottom, b.top - a.bottom);
          if (gap < (events ? 11.9 : 7.9)) problems.push([el.tagName, other.tagName, gap]);
        }
      }
      return problems;
    });
    assert.deepEqual(issues, [], label + ' at ' + width);
  }
  return { prepare, close, check, layout };
}

module.exports = { eventScenarios };
