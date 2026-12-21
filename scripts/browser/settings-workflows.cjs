'use strict';

const assert = require('node:assert/strict');
const { panelLayout } = require('./panel-layout.cjs');
const { checkActions, checkSheet } = require('./action-layout.cjs');

// The only installation request in this suite is intercepted locally.
async function settingsWorkflows(page, fixtures, navigate, base, capture) {
  const layout = panelLayout(page, capture, 'settings');
  const locate = selector => page.locator(selector);
  const tab = name => page.getByRole('tab', { name, exact: true }).click();
  const btn = (name, root = page) => root.getByRole('button', { name, exact: true });
  const modal = locate('[data-settings-leave]');
  async function leave(name, stay = false) {
    await locate('[data-settings-dirty=true]').first().waitFor();
    await tab(name);
    await modal.waitFor();
    if (stay) await checkSheet(page, 'settings-leave', '[data-settings-leave]');
    await btn(stay ? 'Остаться' : 'Перейти без сохранения', modal).click();
    await modal.waitFor({ state: 'detached' });
  }

  await navigate(base + '/new/settings?tab=general');
  await locate('#panel-name').waitFor();
  assert.match(await locate('[data-timezone-preview]').innerText(), /GMT\+03:00/);
  await layout('defaults', '[data-general-panel]');
  await locate('#panel-name').fill('Рабочая панель');
  await tab('Health');
  await tab('Общие');
  await locate('[data-general-panel][data-state=draft]').waitFor();
  assert.equal(await locate('#panel-name').inputValue(), 'Рабочая панель');
  const general = fixtures['/api/v1/settings/general'];
  fixtures['/api/v1/settings/general'] = { ...general, can_manage: false };
  await btn('Обновить', locate('[data-general-panel]')).click();
  await locate('[data-general-panel][data-state=readonly]').waitFor();
  assert.equal(await locate('#panel-name').inputValue(), general.settings['panel.name']);
  fixtures['/api/v1/settings/general'] = general;

  await tab('Health');
  const scheduler = locate('.hp-field[data-field=scheduler_enabled] [role=switch]');
  await scheduler.click();
  const change = '.hp-changes button[data-change=scheduler_enabled]';
  await layout('health', '.hp-form', change);
  await locate(change).click();
  await scheduler.evaluate(n => { if (!n.matches(':focus')) throw Error('Missing focus'); });
  await leave('Anti Abuse', true);
  await locate(change).waitFor();
  await leave('Anti Abuse');

  const filter = value => locate('.aa-filter [data-filter=' + value + ']').click();
  await filter('offline');
  await locate('.aa-node[data-node-id=b]').waitFor();
  assert.equal(await locate('.aa-node[data-node-id=a]').count(), 0);
  await filter('hit');
  await locate('.aa-form [data-field=peak_mbps] input').fill('321');
  const hit = '.aa-node[data-node-id=a] [data-hit=true] [data-threshold="200"]';
  await locate(hit).waitFor();
  assert.equal(await locate('.aa-node[data-node-id=b]').count(), 0);
  await layout('abuse', '.aa-form', hit);
  await leave('Probe-провайдеры');

  const source = title => btn(title, locate('.pr-tabs')).click();
  await source('LatencyLab');
  const lab = locate('[data-kind=latencylab]');
  await lab.locator('.pr-targets-toggle').click();
  assert.equal(await lab.locator('.pr-node').count(), 1);
  await locate('.pr-budget meter').waitFor({ state: 'attached' });
  await lab.getByLabel('Интервал, мин', { exact: true }).fill('180');
  await layout('probes', '.pr-form', '[data-kind=latencylab] .pr-plan');
  await source('IWTSY');
  await locate('.pr-tabs [data-draft=true]').waitFor();
  await leave('Telegram', true);
  await source('LatencyLab');
  assert.equal(await lab.getByLabel('Интервал, мин', { exact: true }).inputValue(), '180');
  await leave('Telegram');

  await locate('.tg-history-filter').selectOption('issues');
  await locate('.tg-history [data-result=chat_rejected]').waitFor();
  await locate('.tg-form [data-source=health] [role=switch]').click();
  await layout('telegram', '.tg-form', '.tg-plan');
  await locate('.tg-recipient input').first().fill('invalid');
  await locate('.tg-recipient[data-valid=false]').first().waitFor();
  assert(await btn('Сохранить', locate('.tg-save')).isDisabled());
  await leave('Вход');

  await locate('[data-signin-method=password]').waitFor();
  await locate('#signin-client').fill('987654321');
  await locate('[data-provider-draft=dirty]').waitFor();
  const provider = fixtures['/api/v1/workspace/telegram'];
  fixtures['/api/v1/workspace/telegram'] = { ...provider, client_id: '99887766' };
  await btn('Обновить', locate('[data-engine-screen=auth]')).click();
  await layout('auth', '[data-engine-screen=auth]', '[data-provider-draft=conflict]');
  assert.equal(await locate('#signin-client').inputValue(), '987654321');
  await leave('Обновления', true);
  await btn('Сбросить', locate('[data-provider-draft=conflict]')).click();
  assert.equal(await locate('#signin-client').inputValue(), '99887766');
  fixtures['/api/v1/workspace/telegram'] = provider;

  const version = '/api/v1/panel/version', status = '/api/v1/panel/upgrade/status';
  const original = { [version]: fixtures[version], [status]: fixtures[status] };
  const writes = [];
  const target = '1.2.0';
  const route = '**/api/v1/panel/upgrade';
  const fakeUpgrade = r => {
    writes.push([r.request().method(), r.request().postDataJSON()]);
    return r.fulfill({ status: 202, json: { status: 'running', target_version: target } });
  };
  await page.route(route, fakeUpgrade);
  try {
    fixtures[version] = { current: { current_version: '1.1.0', latest_version: target, stamped: true,
      update_available: true, can_apply: true }, build: { dist: 'linux-amd64' } };
    fixtures[status] = { can_trigger: true, status: '', target_version: target };
    await tab('Обновления');
    await layout('updates', '[data-updates]');
    await btn('Установить').click();
    const dialog = locate('[data-upgrade-confirm]');
    await dialog.waitFor();
    await page.setViewportSize({ width: 320, height: 840 });
    await checkActions(page, 'settings-install', '[data-upgrade-confirm]');
    await btn('Установить и перезапустить', dialog).click();
    await dialog.waitFor({ state: 'detached' });
    await page.getByText('Обновление выполняется').waitFor();
    fixtures[status] = { can_trigger: false, status: 'running', phase: 'queued', target_version: target };
    await btn('Обновить статус').click();
    await page.getByText('Обновление в очереди').waitFor();
    fixtures[status] = { can_trigger: false, status: 'succeeded', target_version: target };
    await btn('Обновить статус').click();
    await page.getByText('Установка не подтверждена').waitFor();
    assert(await btn('Установить').isDisabled());
    fixtures[version].current = { ...fixtures[version].current, current_version: target,
      update_available: false, can_apply: false };
    await btn('Обновить статус').click();
    await page.getByText('Установлена последняя версия').waitFor();
    assert.deepEqual(writes, [['POST', { target_version: target }]]);
  } finally {
    await page.unroute(route, fakeUpgrade);
    Object.assign(fixtures, original);
    await page.setViewportSize({ width: 1440, height: 960 });
  }
}
module.exports = { settingsWorkflows };
