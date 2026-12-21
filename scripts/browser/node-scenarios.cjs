'use strict';
const assert = require('node:assert/strict');
const { checkActions, checkSheet } = require('./action-layout.cjs');

function nodeScenarios(page, fixtures, node) {
  const modeRequests = [];
  let busy = false;
  const btn = (name, scope = page) => scope.getByRole('button', { name, exact: true });
  const modal = page.getByRole('dialog').first();
  const observedAt = new Date().toISOString();
  const oldSample = new Date(Date.now() - 86400000).toISOString();
  const report = {
    online: true,
    check_status: 'review',
    checked_at: observedAt,
    egress: 'no_reference',
    password_auth: 'yes',
    permit_root_login: 'prohibit-password',
    ufw: 'active',
    fail2ban: true,
    crowdsec: false,
  };
  const offlineNode = {
    ...node,
    name: 'WL-2',
    management_mode: 'axottle_managed',
    agent_status: 'offline',
    directory: {
      has_agent: true,
      as_of: observedAt,
      heartbeat_at: oldSample,
      metrics: { measured_at: oldSample, received_at: oldSample },
    },
  };
  const longFields = {
    display_name: 'WL-2 · Amsterdam-West-Availability-Cluster',
    domain: 'long-node-identifier-for-regional-availability-checks.amsterdam.example.org',
    ip: '2001:db8:aa01:ab02:3003:4004:5005:6006',
    country_code: 'NL',
    city: 'Amsterdam',
    location: { provider: 'ExampleNetworkInfrastructureAmsterdamWest' },
  };
  let savedNodes;
  const sampleNodes = [offlineNode];

  function prepare() {
    Object.assign(fixtures['/api/v1/security/overview'], {
      abuse: true,
      can_check: true,
      nodes: [
        {
          ...report,
          node_id: 'bot',
          node_name: 'BOT-1',
          permit_root_login: 'yes',
          fail2ban: false,
          fail2ban_present: true,
          crowdsec_present: false,
          issues: ['password', 'root', 'ids_inactive'],
        },
        { ...report, node_id: 'cdn', node_name: 'CDN-1', issues: ['password'] },
        {
          ...report,
          node_id: 'good',
          node_name: 'NL-1',
          password_auth: 'no',
          issues: [],
          check_status: 'ok',
          egress: 'applied',
          egress_at: observedAt,
        },
        {
          node_id: 'late',
          node_name: 'NL-2',
          online: true,
          check_status: 'stale',
          checked_at: oldSample,
          egress: 'stale',
          egress_at: oldSample,
          issues: [],
        },
        {
          node_id: 'down',
          node_name: 'NL-3',
          online: false,
          check_status: 'offline',
          egress: 'offline',
          issues: [],
        },
      ],
    });
    savedNodes = fixtures['/api/v1/nodes'];
    fixtures['/api/v1/nodes'] = { nodes: sampleNodes, items: sampleNodes };
  }

  function changeMode(r) {
    assert.equal(r.request().method(), 'POST');
    assert.equal(r.request().headers()['x-axottle-project'], 'p');
    const mode = sampleNodes[0].management_mode === 'agentless' ? 'axottle_managed' : 'agentless';
    assert.deepEqual(r.request().postDataJSON(), { management_mode: mode });
    modeRequests.push(mode);
    if (busy) {
      return r.fulfill({ status: 409, json: { error: 'Дождитесь завершения задачи агента.' } });
    }
    sampleNodes[0].management_mode = mode;
    return r.fulfill({ json: { ok: true, management_mode: mode } });
  }

  async function longValues(checkWidths, label, selector) {
    const theme = btn('Переключить тему');
    await checkWidths(label, selector);
    await theme.click();
    await page.locator('html[data-axo-mode=dark]').waitFor({ state: 'attached' });
    await checkWidths(label + '-dark', selector);
    await btn('Switch to English').click();
    await page.locator('html[lang=en]').waitFor({ state: 'attached' });
    await checkWidths(label + '-en-dark', selector);
    await btn('Toggle theme').click();
    await page.locator('html[data-axo-mode=light]').waitFor({ state: 'attached' });
    await checkWidths(label + '-en-light', selector);
    await btn('Переключить на русский').click();
    await page.locator('html[data-axo-mode=light][lang=ru]').waitFor({ state: 'attached' });
  }

  async function checkReturn(navigate, detail) {
    const path = '/api/v1/nodes' + (detail ? '/wl' : '');
    const target = detail ? '[data-node-section]' : '[data-node-directory] button[data-agentless=false]';
    const match = (url) => url.pathname === path && url.searchParams.get('view') === 'directory';
    let reads = 0;
    const pending = Promise.withResolvers();
    const wait = 240000;
    const route = async (r) => {
      const first = ++reads === 1;
      if (!first) await pending.promise;
      const now = Date.now() + (first ? 0 : wait);
      const stamp = new Date(now).toISOString();
      const item = {
        ...offlineNode,
        agent_status: 'online',
        directory: {
          as_of: stamp,
          has_agent: true,
          heartbeat_at: new Date(now - (first ? 60000 : 1000)).toISOString(),
          metrics: { measured_at: stamp, received_at: stamp, cpu: 22, memory: 31, disk: 46 },
        },
      };
      return r.fulfill({ json: detail ? item : { items: [item], nodes: [item] } });
    };
    await page.route(match, route);
    try {
      await navigate();
      const state = (tone) => page.locator(target + '[data-agent-state=' + tone + ']');
      await state('good').waitFor();
      if (detail) {
        for (const [tab, title] of [
          ['metrics', 'Нагрузка'],
          ['events', 'События'],
        ]) {
          await btn('Все разделы').click();
          await btn(title, modal).click();
          await page.locator('[data-node-section=' + tab + ']').waitFor();
          await modal.waitFor({ state: 'hidden' });
        }
        for (const tab of ['metrics', 'overview']) {
          await page.goBack();
          await page.locator('[data-node-section=' + tab + ']').waitFor();
        }
      }
      await page.evaluate(
        () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))),
      );
      assert.equal(reads, 1, path + ' duplicate directory GET');
      // Start a real read, hold its response, then simulate a suspended tab.
      // The visible status must expire even with the network poll still busy.
      const request = page.waitForRequest((req) => match(new URL(req.url())));
      await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
      await request;
      await page.evaluate((ms) => {
        const now = Date.now;
        const old = Object.getOwnPropertyDescriptor(document, 'hidden');
        const visibility = (hidden) => {
          Object.defineProperty(document, 'hidden', { value: hidden, configurable: true });
          document.dispatchEvent(new Event('visibilitychange'));
        };
        try {
          visibility(true);
          Date.now = () => now() + ms;
          visibility(false);
        } finally {
          Date.now = now;
          if (old) Object.defineProperty(document, 'hidden', old);
          else delete document.hidden;
        }
      }, wait);
      const stale = state('muted');
      await stale.waitFor();
      assert.match(await stale.innerText(), /Данные устарели/);
      assert.doesNotMatch(await stale.innerText(), /Нет связи/);
      pending.resolve();
      await state('good').waitFor();
      assert.equal(reads, 2, path + ' duplicate read on return');
    } finally {
      pending.resolve();
      await page.unroute(match, route);
    }
  }

  async function checkIndependentRetry(navigate) {
    const match = (url) =>
      url.pathname === '/api/v1/health/availability' && url.searchParams.get('node_id') === 'wl';
    let reads = 0;
    const route = (r) => {
      if (++reads === 1) return r.fulfill({ status: 503, json: { error: 'Unavailable' } });
      const now = new Date().toISOString();
      return r.fulfill({
        json: {
          now,
          project: 'p',
          nodes: [
            {
              id: 'wl',
              management_mode: 'agentless',
              updated_at: now,
              incident_sources: ['xray'],
              signal: { status: 'incident' },
              sources: {
                xray: {
                  at: Math.floor(Date.parse(now) / 1000),
                  code: 'failed',
                  total: 1,
                  ok: 0,
                  alarm: true,
                },
              },
            },
          ],
        },
      });
    };
    const forbidden = [];
    const watch = (req) => {
      const path = new URL(req.url()).pathname;
      if (/^\/api\/v1\/nodes\/wl\/(?:agent\/|recipes\/)/.test(path)) forbidden.push(path);
    };
    page.on('request', watch);
    await page.route(match, route);
    try {
      await navigate();
      const error = page.getByText('Не удалось получить результаты мониторинга', { exact: true });
      await error.waitFor();
      assert.equal(await page.locator('[data-node-source=xray]').count(), 0);
      await btn('Обновить ноду').click();
      await page.locator('[data-node-source=xray][data-tone=bad]').waitFor();
      await error.waitFor({ state: 'hidden' });
      assert.equal(reads, 2);
      assert.deepEqual(forbidden, []);
    } finally {
      page.off('request', watch);
      await page.unroute(match, route);
    }
  }

  async function checkLayout(label, selector, width) {
    if (selector === '#node-details') {
      const details = page.locator(selector);
      const remove = details.locator('[data-node-delete]');
      await remove.evaluate((el) => el.scrollIntoView({ block: 'center' }));
      const spacing = await remove.evaluate((el) => {
        const rect = el.getBoundingClientRect();
        const group = el.closest('#node-details').firstElementChild;
        const visible = [...group.querySelectorAll('p, button, a')].filter(
          (other) => other !== el && other.offsetWidth && other.offsetHeight,
        );
        return Math.min(
          ...visible.map((other) => {
            const r = other.getBoundingClientRect();
            return Math.max(
              rect.top - r.bottom,
              r.top - rect.bottom,
              rect.left - r.right,
              r.left - rect.right,
            );
          }),
        );
      });
      assert(spacing >= 12, label + ' at ' + width + 'px, delete spacing ' + spacing);
      const issues = await details.evaluate((root) => {
        const [info, services, routes] = [...root.children].map((child) => child.getBoundingClientRect());
        const bad = [];
        if (innerWidth === 1440) {
          if (info.width < root.clientWidth / 2) bad.push('warnings squeezed into a narrow column');
          if (Math.abs(services.left - routes.left) > 1 || routes.top < services.bottom - 1)
            bad.push('services and routes not stacked');
          const actions = [...root.firstElementChild.querySelectorAll('button')];
          if (actions.length === 2 && Math.abs(actions[1].offsetTop - actions[0].offsetTop) > 1)
            bad.push('management actions wrapped at desktop width');
        } else if (services.top < info.bottom - 1 || routes.top < services.bottom - 1) {
          bad.push('sections not stacked on mobile');
        }
        const warnings = [...root.querySelectorAll('p[data-tone]')];
        for (const [i, warning] of warnings.entries()) {
          if (
            i &&
            warning.getBoundingClientRect().top - warnings[i - 1].getBoundingClientRect().bottom < 11.9
          )
            bad.push('warnings too close');
        }
        for (const el of root.querySelectorAll('p, dt, dd, a, button, span')) {
          if (el.clientWidth && el.scrollWidth > el.clientWidth + 1) bad.push('clipped ' + el.localName);
        }
        return bad;
      });
      assert.deepEqual(issues, [], label + ' details at ' + width);
    }
    if (label.startsWith('node-long-directory')) {
      const name = page.locator('[data-node-directory] button[aria-expanded=true] strong');
      const bounds = await name.evaluate((el) => {
        const box = el.parentElement;
        return { width: box.clientWidth, overflow: box.scrollWidth - box.clientWidth };
      });
      assert(bounds.width >= 150, label + ' cramped identity at ' + width + ': ' + JSON.stringify(bounds));
      assert(bounds.overflow <= 1, label + ' clipped identity at ' + width);
    }
    if (label.startsWith('node-long-card')) {
      const root = page.locator('[data-node-section] [data-section-art]');
      const issues = await root.evaluate((el, fields) => {
        const bad = [];
        for (const field of ['display_name', 'domain', 'ip']) {
          const title = [...el.querySelectorAll('button span[title]')].find((t) => t.title === fields[field]);
          if (
            !title ||
            !title.clientWidth ||
            title.textContent !== fields[field] ||
            title.scrollWidth > title.clientWidth + 1 ||
            title.scrollHeight > title.clientHeight + 1
          ) {
            bad.push(field + ' missing or ellipsized');
            continue;
          }
          const button = title.closest('button');
          if (field !== 'display_name') {
            const css = getComputedStyle(button);
            const start = title.getBoundingClientRect().left - button.getBoundingClientRect().left;
            if (start - parseFloat(css.paddingLeft) - button.clientLeft > 1)
              bad.push(field + ' has a leading separator on a wrapped line');
          }
        }
        return bad;
      }, longFields);
      assert.deepEqual(issues, [], label + ' header at ' + width);
    }
    if (label === 'node-offline') {
      const box = await page.locator('[data-node-install=running]').evaluate((el) => {
        const rect = (selector) => el.querySelector(selector).getBoundingClientRect();
        const heading = rect('header'),
          step = rect('[data-install-step]'),
          note = rect('[data-install-note]');
        return {
          stepGap: Math.min(step.top, note.top) - heading.bottom,
          noteGap: Math.max(note.left - step.right, note.top - step.bottom),
          stacked: note.top >= step.bottom,
        };
      });
      assert(box.stepGap >= 12 && box.noteGap >= 12, 'Installation spacing ' + JSON.stringify(box));
      assert.equal(box.stacked, width < 768, 'Installation note layout at ' + width);
    }
    if (selector === '.sc-nodes') {
      const layout = await page.locator('.sc-node').evaluateAll(([first, second]) => {
        const a = first.getBoundingClientRect();
        const b = second.getBoundingClientRect();
        const [ssh, root] = [...first.querySelectorAll('[data-issue]')].map((n) => n.getBoundingClientRect());
        return {
          columnGap: b.left - a.right,
          rowGap: b.top - a.bottom,
          inset: ssh.left - a.left,
          issueGap: root.top - ssh.bottom,
        };
      });
      assert(layout.inset >= 12 && layout.issueGap >= 8, label + ' has unstyled findings at ' + width);
      assert((width === 1440 ? layout.columnGap : layout.rowGap) >= 12, label + ' card gap at ' + width);
      await page
        .locator('.sc-node')
        .first()
        .evaluate((el) => el.scrollIntoView({ block: 'start' }));
    }
  }

  async function checkList(navigate, checkWidths) {
    const row = page.getByRole('button', { name: /WL-2/ }).first();
    const details = page.locator('#node-details');
    const expand = async () => {
      await row.waitFor();
      if ((await row.getAttribute('aria-expanded')) !== 'true') await row.click();
      await details.waitFor();
    };
    await expand();
    assert.equal(await details.locator('p[data-tone]').count(), 3);
    await checkWidths('node-warnings', '#node-details');
    const disable = btn('Перейти в режим «Без агента»', details);
    await disable.click();
    await checkSheet(page, 'node-agent-mode');
    await btn('Отмена', modal).click();
    assert.deepEqual(modeRequests, []);
    await disable.click();
    await btn('Подтвердить', modal).click();
    await page.locator('button[data-agentless="true"]').waitFor();
    await navigate();
    await expand();
    await details.getByText('Без агента по выбору владельца').first().waitFor();
    assert.equal(await details.locator('p[data-tone]').count(), 0);
    assert.doesNotMatch(await details.innerText(), /Нет связи|нагрузки устарел|нет свежей проверки моста/i);
    await checkWidths('node-agentless', '#node-details');
    await btn('Вернуть режим с агентом', details).click();
    await btn('Подтвердить', modal).click();
    await page.locator('button[data-agentless="false"]').waitFor();
    assert.deepEqual(modeRequests, ['agentless', 'axottle_managed']);
    sampleNodes[0] = { ...offlineNode, node_type: 'worker', directory: { has_agent: true } };
    await navigate();
    await expand();
    assert.equal(await details.locator('p[data-tone]').count(), 1);
    await checkWidths('node-one-warning', '#node-details');
    busy = true;
    await page.setViewportSize({ width: 320, height: 830 });
    await disable.click();
    await btn('Подтвердить', modal).click();
    await modal.getByRole('alert').waitFor();
    await checkActions(page, 'node-agent-mode-busy', '[role=dialog]');
    assert.match(await modal.innerText(), /Дождитесь завершения задачи агента/);
    assert(await modal.evaluate((el) => el.scrollWidth <= el.clientWidth + 1));
    await btn('Обновить список', modal).click();
    await modal.waitFor({ state: 'hidden' });
    await page.locator('button[data-agentless="false"]').waitFor();
    assert.deepEqual(modeRequests, ['agentless', 'axottle_managed', 'agentless']);
    await page.setViewportSize({ width: 1440, height: 960 });
    sampleNodes[0] = { ...offlineNode, ...longFields };
    await navigate();
    await expand();
    await details.getByText(longFields.domain, { exact: true }).waitFor();
    await longValues(checkWidths, 'node-long-directory', '#node-details');
    fixtures['/api/v1/nodes'] = savedNodes;
    await checkReturn(navigate, false);
  }

  async function checkDetail(key, navigate, checkWidths) {
    await checkReturn(navigate, true);
    const reportPath = '/api/v1/health/availability';
    const original = fixtures[reportPath];
    fixtures[reportPath] = {
      ...original,
      nodes: [
        {
          id: offlineNode.id,
          sources: { xray: { code: 'failed', total: 1, ok: 0, at: Math.floor(Date.now() / 1000) } },
        },
      ],
    };
    fixtures[key] = { ...offlineNode, status: 'active', management_mode: 'agentless' };
    const originalNode = fixtures[key];
    fixtures[key] = { ...originalNode, ...longFields };
    await navigate();
    await page.locator('[data-section-art]').getByText(longFields.domain, { exact: true }).waitFor();
    await longValues(checkWidths, 'node-long-card', '[data-node-section] [data-section-art]');
    fixtures[key] = originalNode;
    await checkIndependentRetry(navigate);
    await navigate();
    await page.getByText('Без агента по выбору владельца').first().waitFor();
    assert.doesNotMatch(
      await page.locator('main').innerText(),
      /Агент · Нет связи|нагрузки устарел|нет свежей проверки моста/i,
    );
    await page.getByText('Туннели Xray', { exact: true }).first().waitFor();
    await checkWidths('node-agentless-card');
    fixtures[reportPath] = original;
  }

  async function checkSecurity(checkWidths) {
    const bot = page.locator('.sc-node[data-node-id="bot"]');
    await bot.waitFor();
    assert.deepEqual(
      await bot.locator('[data-issue]').evaluateAll((els) => els.map((el) => el.dataset.issue)),
      ['password', 'root', 'ids_inactive'],
    );
    assert.equal(await page.locator('.sc-node[data-node-id="cdn"] [data-issue]').count(), 1);
    assert.equal(await page.locator('.sc-node[data-node-id="good"] [data-issue]').count(), 0);
    assert.equal(await bot.locator('[data-state="no_reference"]').count(), 1);
    assert.equal(await page.locator('.sc-node[data-node-id="late"] [data-state="stale"]').count(), 2);
    assert(await btn('Проверить ноду NL-3').isDisabled());
    await checkWidths('security-nodes', '.sc-nodes');
    await bot.locator('summary').click();
    assert(await bot.locator('details[open]').isVisible());
    await btn('Переключить тему').click();
    await btn('Мятная палитра').click();
    await checkWidths('security-details', '.sc-nodes');
    await btn('Мятная палитра').click();
    await btn('Переключить тему').click();
  }

  return { prepare, changeMode, checkLayout, checkList, checkDetail, checkSecurity };
}

module.exports = { nodeScenarios };
