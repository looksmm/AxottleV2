'use strict';
const assert = require('node:assert/strict');
const { checkActions } = require('./action-layout.cjs');

// Start in the short "Add node" sheet. All responses come from the panel
// fixture. Stop before the SSH key check, never submit an installation.
async function subscriptionWizard(page, fixtures, capture) {
  const connections = '/api/v1/remnawave/connections';
  const server = '/api/v1/subscription-page/server';
  const saved = [fixtures[connections], fixtures[server]];
  const original = page.viewportSize();
  const short = page.locator('[data-node-create]');
  const sheet = page.getByRole('dialog').filter({ has: page.locator('[data-axo-wizard]') });
  const next = sheet.getByRole('button', { name: 'Продолжить', exact: true });
  const ip = sheet.locator('input[name=ip]');
  const domain = 'sub.example.org';
  const current = '8.8.8.8';
  const requests = [];
  const watch = (req) => {
    const url = new URL(req.url());
    if (url.pathname === server || url.pathname.startsWith('/api/v1/nodes/install/'))
      requests.push([req.method(), url.pathname + url.search]);
  };
  fixtures[connections] = { connections: [{ id: 'testing', name: 'Remnawave Demo' }] };
  fixtures[server] = {
    project_id: 'p', connection_id: 'testing', active: true, available: true,
    origin: '1.1.1.1', target: current, domain, prefix: 'sub',
  };
  page.on('request', watch);
  const check = async (label) => {
    for (const width of [320, 390, 1440]) {
      await page.setViewportSize({ width, height: width === 1440 ? 960 : 844 });
      await sheet.waitFor();
      await page.evaluate(() => document.fonts.ready);
      await sheet.evaluate((el) => Promise.allSettled(el.getAnimations({ subtree: true })
        .filter((a) => Number.isFinite(a.effect?.getComputedTiming().endTime))
        .map((a) => a.finished)));
      await checkActions(page, 'sub-' + label, '[data-axo-wizard]');
      assert(await sheet.evaluate((el) => el.scrollWidth <= el.clientWidth + 1), 'SUB overflow ' + width);
      await capture('sub-' + label + '-' + width);
    }
  };
  try {
    await short.locator('input[name=name]').fill('SUB-1');
    await short.locator('input[name=ip]').fill(current);
    await short.locator('input[name=domain]').fill(domain);
    await short.getByRole('button', { name: 'Сервер подписок (SUB)' }).click();
    await sheet.locator('[data-install-mode=subscription][aria-pressed=true]').waitFor();
    assert.equal(await sheet.locator('input[name=name]').inputValue(), 'SUB-1');
    await next.click();
    const link = sheet.getByRole('link', { name: 'Открыть действующую выдачу' });
    await link.waitFor();
    assert.equal(await link.getAttribute('href'), '/new/subscription-page/?pane=server&connection_id=testing');
    assert.equal(await sheet.locator('input[name=domain]').inputValue(), domain);
    assert.equal(await sheet.locator('input[name=node_port]').count(), 0);
    await check('delivery');
    await next.click();
    assert.equal(await ip.inputValue(), current);
    await sheet.locator('input[name=ssh_password]').fill('fixture-only');
    await sheet.getByText('Этот адрес уже используется', { exact: false }).waitFor();
    assert(await next.isDisabled());
    await check('occupied');
    await ip.fill('9.9.9.9');
    await sheet.getByText('Этот адрес уже используется', { exact: false }).waitFor({ state: 'hidden' });
    assert(await next.isEnabled());
    await check('new');
    await next.click();
    await sheet.getByRole('button', { name: 'Проверить ключ SSH' }).waitFor();
    assert.deepEqual(requests.filter(([, path]) => !path.endsWith('/standby')), [
      ['GET', server + '?view=setup&connection_id=testing'],
    ]);
    await page.keyboard.press('Escape');
    await sheet.waitFor({ state: 'hidden' });
  } finally {
    page.off('request', watch);
    [fixtures[connections], fixtures[server]] = saved;
    await page.setViewportSize(original);
  }
  await page.getByRole('button', { name: 'Добавить ноду', exact: true }).click();
  await short.waitFor();
}

module.exports = { subscriptionWizard };
