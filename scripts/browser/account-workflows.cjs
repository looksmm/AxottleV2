'use strict';

const assert = require('node:assert/strict');
const { panelLayout } = require('./panel-layout.cjs');
const { checkActions } = require('./action-layout.cjs');

async function accountWorkflows(page, fixtures, navigate, base, capture) {
  const panel = panelLayout(page, capture, 'people');
  const at = selector => page.locator(selector);
  const next = () => at('[data-next]').click();
  const btn = name => page.getByRole('button', { name, exact: true });
  const accountPath = '/api/v1/auth/accounts';
  const sessionPath = '/api/v1/auth/sessions';
  const accounts = fixtures[accountPath].accounts;
  const edited = accounts.find(row => row.id === 'm1');
  Object.assign(edited, { revision: 'r1', can_manage: true });
  accounts.push({ ...edited, id: 'm4', username: 'observer', display_name: 'Дежурный двух проектов',
    revision: undefined, can_manage: false, project_ids: ['p'] });
  const original = fixtures[sessionPath];
  const sent = [];
  const revoke = '**' + sessionPath + '/others';
  const path = '**' + accountPath + '/m1';
  const patch = async route => {
    const req = route.request();
    if (req.method() === 'GET') return route.fallback();
    assert.equal(req.method(), 'PATCH');
    const body = req.postDataJSON();
    sent.push(body);
    if (sent.length === 1) {
      Object.assign(edited, { revision: 'r2', permissions: ['nodes.view'] });
      return route.fulfill({ status: 409, json: { code: 'account_changed' } });
    }
    Object.assign(edited, { display_name: body.display_name, revision: 'r3' });
    return route.fulfill({ json: edited });
  };
  let deletes = 0;
  const refuse = r => { deletes++; return r.fulfill({ status: 409, json: {} }); };
  async function dialog(key, selector) {
    const root = at(selector);
    await root.waitFor();
    for (const width of [1440,390,320]) {
      await page.setViewportSize({ width, height: width === 1440 ? 960 : 840 });
      const issues = await root.evaluate(async el => {
        await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
        const issues = [];
        const outer = el.closest('[role=dialog]') || el;
        if (outer.scrollWidth > outer.clientWidth + 2 || el.scrollWidth > el.clientWidth + 2) issues.push('dialog');
        const buttons = [...outer.querySelectorAll('button')].filter(el => el.offsetHeight > 0);
        for (const [i, button] of buttons.entries()) {
          const r = button.getBoundingClientRect();
          if (button.scrollWidth > button.clientWidth + 2 || r.left < -1 || r.right > innerWidth + 1)
            issues.push(button.textContent + ' clipped');
          for (const other of buttons.slice(i + 1)) {
            const b = other.getBoundingClientRect();
            const gap = Math.max(b.left - r.right,r.left - b.right,b.top - r.bottom,r.top - b.bottom);
            if (gap < 7.8) issues.push(button.textContent + ' and ' + other.textContent + ' gap ' + gap);
          }
        }
        return issues;
      });
      assert.deepEqual(issues, [], key + ' ' + width);
      await checkActions(page, 'people-' + key, selector);
      await capture('people-' + key + '-' + width);
    }
    await page.setViewportSize({ width: 1440, height: 960 });
  }
  await page.route(path, patch);
  await page.route(revoke, refuse);
  try {
    await navigate(base + '/new/accounts');
    await at('[data-account-id=m4][data-account-access=readonly]').waitFor();
    assert.equal(await at('[data-account-id=m4] [data-action=edit]').count(), 0);
    assert.equal(await at('[data-account-id=m4] [data-action=delete]').count(), 0);
    const filter = value => at('[data-account-summary] [data-status=' + value + ']').click();
    await filter('disabled');
    assert.equal(await at('[data-account-id]').count(), 1);
    await filter('all');
    await panel('access', '[data-accounts=ready]', '[data-account-id=m4]');
    await at('[data-account-id=m1] [data-action=edit]').click();
    await at('#account-name').fill('Изменённое имя');
    await next();
    await at('[data-account-selected] input').check();
    await next();
    await next();
    await dialog('conflict', '[data-account-conflict]');
    assert.deepEqual(sent, [{ display_name: 'Изменённое имя', revision: 'r1' }]);
    await at('[data-account-resolution=name]').click();
    await next();
    assert.equal(await at('[data-grant="health.view"] input').isChecked(), false);
    await next();
    await next();
    await at('[data-account-dialog]').waitFor({ state: 'detached' });
    assert.equal(sent.length, 2);
    assert.deepEqual(sent[1], { display_name: 'Изменённое имя', revision: 'r2' });

    await navigate(base + '/new/profile');
    await at('[data-profile-jump=sessions]').click();
    const sessions = '[data-account-sessions]';
    const close = btn('Завершить другие сеансы');
    await close.click();
    await at('[data-session-count="1"]').waitFor();
    await dialog('terminate', '[data-session-revoke]');
    fixtures[sessionPath] = { total: 3, items: [...original.items,
      { ...original.items[1], started_at: new Date(Date.now() - 15000).toISOString() }] };
    await at('[data-session-revoke] [data-action=confirm]').click();
    await at('[data-session-revoke]').waitFor({ state: 'detached' });
    await page.getByText(/Список сеансов изменился/).waitFor();
    await at('[data-session-total="3"]').waitFor();
    assert.equal(deletes, 0);
    await close.click();
    await at('[data-session-count="2"]').waitFor();
    await at('[data-session-revoke] [data-action=cancel]').click();
    await at('[data-session-revoke]').waitFor({ state: 'detached' });
    await panel('sessions', sessions);
    assert.equal(deletes, 0);
    await at('#old-password').fill('local-example-current');
    await at('#new-password').fill('local-example-one');
    await at('#repeat-password').fill('local-example-two');
    await at('#password-match').waitFor();
    await panel('password', '[data-account-password]', '#password-match');
    await btn('Очистить поля').click();
    for (const id of ['old-password', 'new-password', 'repeat-password'])
      assert.equal(await at('#' + id).inputValue(), '');
  } finally {
    fixtures[sessionPath] = original;
    await page.unroute(revoke, refuse);
    await page.unroute(path, patch);
  }
}
module.exports = { accountWorkflows };
