'use strict';
const assert = require('node:assert/strict');
const { checkActions } = require('./action-layout.cjs');
const { routingSnapshot } = require('./editor-scenarios.cjs');

// Separate from the smoke tests for the pinned, pre-diagnostics Web build.
// The parent fixture denies egress and implements all API calls in memory.
async function transportScenarios(page, fixtures, navigate, base, capture) {
  const project = 'p';
  const geo = '/api/v1/geo-assets/direct';
  const apps = ['happ', 'incy', 'xray'];
  fixtures[geo] = {
    ...routingSnapshot(),
    clients: {
      link: 'publication-fixture', tag: 'inline', current: true, pending: false,
      options: { clients: apps, all: false, inline: true, detect: true, auto: true,
        updates: false, connection: 'rw', sources: {} },
    },
  };
  const route = {
    network: 'xhttp', security: 'reality', mode: 'auto', effective: 'stream-one',
    xmux: { source: 'extra', defaults: false, values: { hKeepAlivePeriod: 30, hMaxReusableSecs: '180-300' } },
  };
  const routes = Array.from({ length: 25 }, (_, i) => ({ index: i + 1, ...route }));
  routes[24] = { ...route, index: 25, differences: ['xmux'], legacy: true,
    xmux: { source: 'extra', defaults: true, values: {}, shadowed: true } };
  const probe = {
    http: 200, matched: false, detail: 'private-test-field',
    delivery: { checked: 25, matched: 24, legacy: 1, profiles: [
      { index: 1, expected: 25, routes, shared_entry: true, shared_target: true },
    ] },
  };
  const hold = Promise.withResolvers();
  const calls = [];
  await page.route(base + geo + '/clients', async r => {
    assert.equal(r.request().method(), 'POST');
    assert.equal(r.request().headers()['x-axottle-project'], project);
    calls.push(r.request().postDataJSON());
    await hold.promise;
    await r.fulfill({ json: { project_id: project, version: 3, probe } });
  });
  const button = name => page.getByRole('button', { name, exact: true });
  async function check(selector, key, english) {
    const pane = page.locator(selector);
    await pane.waitFor();
    for (const width of [1440, 390, 320]) {
      await page.setViewportSize({ width, height: width === 1440 ? 1050 : 875 });
      await page.evaluate(async () => { await document.fonts.ready; });
      await pane.evaluate(el => el.scrollIntoView({ block: 'center' }));
      await page.waitForTimeout(200);
      assert(await pane.evaluate(el => el.scrollWidth <= el.clientWidth + 1 &&
        document.documentElement.scrollWidth <= innerWidth + 1), key + ' overflow ' + width);
      await checkActions(page, key + width, selector);
      await capture(key + '-' + width);
      if (width === 390 || width === 1440) {
        const mode = await page.locator('html').getAttribute('data-axo-mode');
        assert(['dark', 'light'].includes(mode));
        const theme = button('Переключить тему');
        const other = mode === 'dark' ? 'light' : 'dark';
        for (const [step, expected] of [other, mode].entries()) {
          await theme.click();
          await page.locator('html[data-axo-mode=' + expected + ']').waitFor({ state: 'attached' });
          await pane.evaluate(el => el.scrollIntoView({ block: 'center' }));
          await checkActions(page, key + width + '-' + step, selector);
          if (process.env.AXOTTLE_CAPTURE) {
            await pane.screenshot({ animations: 'disabled',
              path: process.env.AXOTTLE_CAPTURE + '/' + key + '-' + width + '-' + expected + '.png' });
          }
        }
      }
      if (width === 320) {
        await button('Switch to English').click();
        await pane.getByText(english, { exact: true }).waitFor();
        await checkActions(page, key + '-en', selector);
        await capture(key + '-en');
        await button('Переключить на русский').click();
        await button('Switch to English').waitFor();
      }
    }
    await page.setViewportSize({ width: 1440, height: 960 });
  }
  await navigate(base + '/new/geo-assets');
  await page.locator('[data-routing-tab=subscriptions]').click();
  const root = page.locator('[data-issued-check]');
  const username = root.getByRole('textbox');
  const submit = button('Проверить выдачу');
  await username.fill('https://invalid.example/test');
  assert(await submit.isDisabled());
  await username.fill('delivery_test');
  await submit.click();
  await root.locator('button[aria-busy=true]').waitFor();
  assert(await username.isDisabled());
  assert(await submit.isDisabled());
  hold.resolve();
  await root.locator('summary').click();
  assert.deepEqual(calls, [{ action: 'verify', version: 3, link: 'publication-fixture',
    username: 'delivery_test', app: 'happ', os: 'android' }]);
  const text = await root.innerText();
  assert.match(text, /24\/25/);
  assert.match(text, /1–24/);
  assert.match(text, /общая внешняя цель REALITY/);
  assert.match(text, /180-300/);
  assert.match(text, /extra перекрывает/);
  assert.doesNotMatch(text, /private-test-field|publication-fixture/);
  await check('[data-issued-check]', 'issued', 'Delivery check');
  await username.fill('another_test');
  assert.equal(await root.locator('details').count(), 0);
  probe.matched = true;
  Object.assign(probe.delivery, { matched: 25, legacy: 25, flat_copy: true });
  probe.delivery.profiles[0].routes = Array.from({ length: 25 }, (_, i) => ({ index: i + 1, ...route, legacy: true }));
  await submit.click();
  await root.getByText(/преобразовать все выходы в памяти/).waitFor();
  assert.equal(calls.length, 2);
  assert.match(await root.innerText(), /25\/25/);
  assert.match(await root.innerText(), /Параметры совпали · старый формат/);
  assert.match(await root.innerText(), /не сохраняет копию/);
  assert.match(await root.innerText(), /axottle xray-copy/);
  assert.doesNotMatch(await root.innerText(), /private-test-field|publication-fixture/);
  await root.locator('summary').click();
  await check('[data-issued-check]', 'compatibility', 'Delivery check');

  const at = Date.now(), key = '/api/v1/nodes/test-site';
  const now = new Date(at).toISOString();
  const sample = { at: new Date(at - 10000), expires: new Date(at + 120000), status: 'ok' };
  fixtures[key] = { id: 'test-site', name: 'Edge', domain: 'edge.example.org', project_id: project,
    status: 'active', node_type: 'entry', ip: '192.0.2.7', management_mode: 'axottle_managed',
    updated_at: now, agent_status: 'online', directory: { as_of: now, heartbeat_at: now } };
  fixtures[key + '/selfsteal'] = {
    validation: { node_id: 'test-site', domain: 'edge.example.org', dns_resolves: true, ssl_valid: true },
    deployment: { node_id: 'test-site', deploy_status: 'deployed', template: { name: 'Demo' } },
    diagnostics: { watch_until: sample.expires, listeners: sample, proxy_header: true, local: { ...sample, status: 'index' },
      public: { ...sample, status: 'failed' }, routes: { ...sample, total: 4, ok: 4, failed: 0, retried: 1 } },
  };
  await navigate(base + '/new/nodes/test-site?tab=site');
  const site = page.locator('[data-site-signals]');
  await site.waitFor();
  assert.match(await site.innerText(), /Другая страница/);
  assert.match(await site.innerText(), /xver.*PROXY/);
  assert.match(await site.innerText(), /4\/4.*со второй попытки 1/);
  assert.match(await site.innerText(), /Проверенные маршруты Xray доступны/);
  await check('[data-site-signals]', 'site', 'Connection checks');
  console.log('Transport diagnostics checked at 1440, 390 and 320 px, both themes, Russian and English.');
}

module.exports = { transportScenarios };
