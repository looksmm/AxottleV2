'use strict';

const assert = require('node:assert/strict');

function securityScenarios(page, fixtures) {
  const overview = fixtures['/api/v1/security/overview'];
  const editor = page.locator('.sc-schedule-editor');
  const button = name => editor.getByRole('button', { name, exact: true });
  const updates = [];

  async function save(route) {
    const req = route.request();
    assert.equal(req.method(), 'PATCH');
    assert.equal(req.headers()['x-axottle-project'], overview.project);
    const { minutes, revision } = req.postDataJSON();
    assert.deepEqual(req.postDataJSON(), { project: overview.project, minutes, revision });
    assert.equal(revision, overview.schedule.revision);
    assert(overview.can_check);
    updates.push(minutes);
    // Another operator saved the schedule before the first write.
    if (updates.length === 1) {
      overview.schedule = { revision: 'sc2', minutes: 60 };
      return route.fulfill({ status: 409, json: { error: 'security schedule changed' } });
    }
    overview.schedule = { revision: 'sc3', minutes };
    return route.fulfill({ json: { schedule: overview.schedule, queued: 0 } });
  }

  async function checkRecovery(navigate, checkWidths) {
    const before = overview.nodes;
    const previous = { checked_at: new Date(Date.now() - 600000).toISOString(), issues: ['password', 'root'] };
    overview.nodes = ['queued', 'exhausted'].map((status, i) => ({
      node_id: 'check' + i,
      node_name: i ? 'Казань-' + 'оченьдлинноеимя'.repeat(4) : 'Edge-1',
      online: true,
      check_status: i ? 'failed' : 'pending',
      egress: 'no_reference', issues: [], last_report: previous, retry_status: status,
    }));
    await navigate();
    const queued = page.locator('[data-node-id="check0"]');
    const ended = page.locator('[data-node-id="check1"]');
    await queued.locator('[data-retry-status="queued"]').waitFor();
    await ended.locator('[data-retry-status="exhausted"]').waitFor();
    assert.equal(await queued.locator('.sc-last-report li').count(), 2);
    assert.equal(await ended.locator('.sc-last-report li').count(), 2);
    assert.equal(await queued.locator('[data-issue]').count(), 0);
    assert(await queued.locator('button').first().isDisabled());
    await checkWidths('security-retry', '.sc-retry');
    overview.nodes = before;
    await navigate();
    await page.locator('.sc-node[data-node-id="good"]').waitFor();
    assert.equal(await page.locator('.sc-retry').count(), 0);
  }

  async function checkPolicy(navigate, checkWidths) {
    await button('30 мин').waitFor();
    assert.equal(await button('30 мин').getAttribute('aria-pressed'), 'true');
    await button('15 мин').click();
    await editor.locator('.sc-schedule-draft').waitFor();
    await button('Сохранить').click();
    await editor.locator('[role="alert"]').waitFor();
    assert(await button('Сохранить').isDisabled());
    await page.getByRole('button', { name: 'Переключить тему', exact: true }).click();
    await checkWidths('security-conflict', '.sc-schedule-editor');
    await page.getByRole('button', { name: 'Переключить тему', exact: true }).click();
    await button('Сбросить').click();
    assert.equal(await button('60 мин').getAttribute('aria-pressed'), 'true');
    await button('Вручную').click();
    await button('Сохранить').click();
    await page.getByText('Расписание сохранено', { exact: true }).waitFor();
    await navigate();
    await button('Вручную').waitFor();
    assert.equal(await button('Вручную').getAttribute('aria-pressed'), 'true');
    overview.can_check = false;
    await navigate();
    await editor.waitFor();
    assert.equal(await editor.getByRole('button').count(), 0);
    assert.deepEqual(updates, [15, 0]);
    overview.can_check = true;
  }

  async function checkPausedServer(navigate, checkWidths) {
    const path = '/api/v1/panel/security';
    const original = fixtures[path];
    fixtures[path] = {
      ...original, ssh_guard: 'paused', storage_ok: false,
      events: [...original.events, { ...original.events[0], kind: 'login' }],
      settings: { ...original.settings, protection_paused: true },
    };
    await navigate();
    const card = page.locator('[data-defense]');
    await card.getByText(/Автозащита на паузе/).waitFor();
    await card.getByText(/Частые отказы при входе в панель/).waitFor();
    await page.getByRole('button', { name: 'Переключить тему', exact: true }).click();
    await checkWidths('security-paused', '[data-defense]');
    await page.getByRole('button', { name: 'Switch to English', exact: true }).click();
    await card.getByText('Last Core sample').waitFor();
    await card.locator('summary').click();
    await card.getByRole('spinbutton').first().waitFor();
    await checkWidths('security-server-en', '[data-defense] form');
    await page.getByRole('button', { name: 'Переключить на русский', exact: true }).click();
    await card.getByText('Последний замер Core').waitFor();
    await page.getByRole('button', { name: 'Переключить тему', exact: true }).click();
    fixtures[path] = original;
    await navigate();
    await card.getByText('Последний замер Core').waitFor();
    assert.equal(await card.getByText(/Автозащита на паузе/).count(), 0);
  }

  async function checkLayout(label, width) {
    if (!label.startsWith('security-')) return;
    if (label === 'security-retry')
      await page.locator('.sc-node').first().evaluate(n => n.scrollIntoView({ block: 'start' }));
    else if (label === 'security-server-en')
      await page.locator('[data-defense] details').first().evaluate(n => n.scrollIntoView({ block: 'start' }));
    else if (['security-conflict', 'security-policy', 'security-server', 'security-paused'].includes(label))
      await page.locator('.sc-schedule-editor, [data-defense]').first().evaluate(n => n.scrollIntoView({ block: 'start' }));
    const issues = await page.evaluate(() => {
      const result = [];
      for (const root of document.querySelectorAll('.sc-schedule-editor, [data-defense], .sc-last-report, .sc-retry')) {
        const controls = [...root.querySelectorAll('button, a, input, select, summary')].filter(n =>
          n.offsetWidth && n.offsetHeight && (n.matches('summary') || !n.closest('details:not([open])')) &&
          !n.closest('[role="group"][aria-label="Динамика запросов"], [role="group"][aria-label="Request history"]')
        );
        for (const [i, el] of controls.entries()) {
          const a = el.getBoundingClientRect();
          for (const other of controls.slice(i + 1)) {
            if (el.contains(other) || other.contains(el)) continue;
            const b = other.getBoundingClientRect();
            const gap = Math.max(a.left - b.right, b.left - a.right, a.top - b.bottom, b.top - a.bottom);
            const minimum = root.matches('[data-defense]') ? 12 : 8;
            const name = n => (n.getAttribute('aria-label') || n.textContent || n.name || n.tagName).slice(0, 35);
            if (gap < minimum - 0.1) result.push([name(el), name(other), gap]);
          }
        }
        if (root.clientWidth && root.scrollWidth > root.clientWidth + 2) result.push(root.className + ' overflow');
      }
      return result;
    });
    assert.deepEqual(issues, [], label + ' at ' + width + 'px, touching controls or overflow ' + JSON.stringify(issues));
  }

  return { save, checkRecovery, checkPolicy, checkPausedServer, checkLayout };
}
module.exports = { securityScenarios };
