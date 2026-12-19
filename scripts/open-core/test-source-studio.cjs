/* Only for a disposable database. Never calls Apply or any agent operations. */
const { chromium } = require('playwright');
const fs = require('node:fs'),
  assert = require('node:assert/strict');
const baseURL = process.env.AXOTTLE_TEST_ORIGIN;
assert(/^http:\/\/127\.0\.0\.1:\d+$/.test(baseURL));
const dir = process.env.AXOTTLE_TEST_SHOTS;
async function test() {
  const b = await chromium.launch();
  try {
    const c = await b.newContext({ baseURL, viewport: { width: 1440, height: 940 } });
    const headers = { Origin: baseURL, Referer: baseURL + '/' };
    const call = async (path, data, method = data ? 'POST' : 'GET') =>
      c.request.fetch('/api/v1/' + path, { method, headers, data });
    const api = async (...args) => {
      const r = await call(...args);
      assert.ok(r.ok(), args[0] + r.status());
      return r.json();
    };
    await api('auth/login', {
      username: process.env.AXOTTLE_TEST_USER,
      password: fs.readFileSync(process.env.AXOTTLE_TEST_PASSWORD_FILE, 'utf8').trim(),
    });
    await c.route('**/*', (r) => (new URL(r.request().url()).origin === baseURL ? r.continue() : r.abort()));
    const id = (await api('projects')).projects[0].id;
    headers['X-Axottle-Project'] = id;
    await c.addInitScript((id) => sessionStorage.setItem('axo.workspace', id), id);
    const flow =
      'connection-units/' +
      (await api('connection-units', { name: 'Browser ' + Date.now(), mode: 'standalone' })).id;
    const pool =
      'node-groups/' + (await api('node-groups', { name: 'Pool ' + Date.now(), type: 'transit_pool' })).id;
    const a = await c.newPage(),
      errors = [];
    a.setDefaultTimeout(4500);
    a.on('pageerror', (e) => {
      errors.push(e.message);
      console.error(e.message.slice(0, 160));
    });
    a.on('response', (r) => {
      if (r.status() >= 400) errors.push([r.status(), new URL(r.url()).pathname]);
    });
    const button = (name) => a.getByRole('button', { name, exact: true }).first();
    const block = (key) => a.locator('[data-onboarding="canvas.palette.' + key + '"]');
    const visit = async (n) => {
      await a.goto('/new/' + n);
      await a.locator('main').waitFor();
      await a.waitForTimeout(500);
    };
    async function tabs(names) {
      for (const name of names) {
        await button(name).click();
        await a.waitForTimeout(550);
        const d = a.getByRole('dialog').last();
        const body = (await d.innerText()).replaceAll('\n', ' ');
        console.log(name, body.slice(0, 127));
        assert.ok(body.length > name.length + 3);
        await a.keyboard.press('Escape');
        await d.waitFor({ state: 'hidden' });
      }
    }
    // The theme token root is shared by the shell, menus, dialogs and toasts.
    // Place the trigger near the lower edge so the menu has to open upward.
    for (const [width, height] of [
      [1280, 720],
      [390, 844],
    ]) {
      await a.setViewportSize({ width, height });
      await visit('settings');
      if (width === 390) {
        const drawer = button('Открыть меню');
        await drawer.click();
        await a.locator('#core-navigation').waitFor();
        assert.equal(await a.locator('main').evaluate((m) => !!m.closest('[inert]')), true);
        await a.keyboard.press('Escape');
        await a.locator('#core-navigation').waitFor({ state: 'hidden' });
        await a.waitForFunction(
          () => document.activeElement?.getAttribute('aria-controls') === 'core-navigation',
        );
      }
      const general = a.getByRole('tab', { name: 'Общие', exact: true });
      await general.press('ArrowRight');
      const scheduler = a.getByRole('switch', { name: 'Автоматические проверки' });
      await scheduler.waitFor();
      assert.equal(new URL(a.url()).searchParams.get('tab'), 'health');
      assert.equal(await a.locator('#panel-name').count(), 0);
      const wasEnabled = await scheduler.isChecked();
      await scheduler.press('Space');
      assert.equal(await scheduler.isChecked(), !wasEnabled);
      assert.ok(await button('Сохранить').isEnabled());
      await button('Отменить').click();
      assert.equal(await scheduler.isChecked(), wasEnabled);
      assert.ok(await button('Сохранить').isDisabled());
      const interval = a.getByRole('button', { name: 'Связь с агентами', exact: true });
      const selected = (await interval.innerText()).trim();
      const next = selected === '30 сек.' ? '1 мин.' : '30 сек.';
      await interval.evaluate((b) => b.scrollIntoView({ block: 'end', behavior: 'instant' }));
      await interval.click();
      const menu = a.getByRole('listbox');
      await menu.waitFor();
      await a.waitForTimeout(300);
      const rect = await menu.boundingBox();
      assert.ok(
        rect && rect.y >= 0 && rect.y + rect.height <= height,
        'interval options outside the viewport',
      );
      await a.getByRole('option', { name: next, exact: true }).click();
      const saved = a.waitForResponse(
        (r) => r.request().method() !== 'GET' && r.url().endsWith('/api/v1/health/settings'),
      );
      await button('Сохранить').click();
      assert.ok((await saved).ok(), 'health save failed');
      await visit('settings?tab=health');
      assert.equal((await interval.innerText()).trim(), next);
      console.log('Health interval and menu bounds OK', width);
    }
    await a.setViewportSize({ width: 1440, height: 940 });
    await visit(flow);
    await tabs(['Настройки', 'Версии', 'Выдача', 'IPv6']);
    await block('tcp_relay_nginx').click();
    const nodes = a.locator('.react-flow__node');
    assert.equal(await nodes.count(), 3);
    const relay = nodes.nth(2);
    await relay.click({ button: 'right' });
    await button('Копировать').click();
    assert.equal(await nodes.count(), 4);
    await nodes.nth(3).click({ button: 'right' });
    await button('Удалить').click();
    assert.equal(await nodes.count(), 3);
    await relay.dblclick();
    await a.getByRole('dialog').locator('input').first().fill('Studio relay');
    await button('Готово').click();
    const point = async (loc) => {
      const r = await loc.boundingBox();
      return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
    };
    await a.waitForTimeout(300);
    const s = await point(nodes.filter({ hasText: 'Browser ' }).locator('.source')),
      t = await point(relay.locator('.target'));
    await a.mouse.move(s.x, s.y);
    await a.mouse.down();
    await a.mouse.move(t.x, t.y, { steps: 20 });
    await a.mouse.up();
    await a.locator('.react-flow__edge').first().waitFor();
    const save = async (method) => {
      const resp = a.waitForResponse((r) => r.request().method() === method && r.url().includes('/api/v1/'));
      await button('Сохранить').click();
      const r = await resp;
      if (!r.ok()) throw Error('save ' + r.status() + ' ' + (await r.text()).slice(0, 183));
      await a
        .getByText(/Черновик сохранён|Точка сохранена/)
        .first()
        .waitFor();
    };
    const saveAfter = async (editConfig) => {
      await button('Настройки').click();
      const settings = a.getByRole('dialog').last();
      if (editConfig) {
        const mode = settings.locator('button[data-mode][aria-pressed=false]').first();
        const changed = a.waitForResponse(
          (r) => r.request().method() === 'PUT' && r.url().endsWith('/configurator'),
        );
        await mode.click();
        assert.equal((await changed).status(), 200);
        await settings.locator('[data-flow-panel="configurator"][aria-busy="false"]').waitFor();
      }
      const result = a.waitForResponse((r) => r.request().method() === 'PATCH' && r.url().endsWith(flow));
      await settings.getByRole('button', { name: 'Сохранить параметры Flow', exact: true }).click();
      assert.equal((await result).status(), 200);
      await settings.waitFor({ state: 'hidden' });
    };
    await save('PUT');
    await saveAfter(false);
    await visit(flow);
    await button('Настройки').click();
    const flowSettings = a.getByRole('dialog').last();
    const xhttpSummary = flowSettings.getByText('XHTTP и XMUX', { exact: true });
    const connections = flowSettings.getByLabel('Соединений', { exact: true });
    const streams = flowSettings.getByLabel('Потоков на соединение', { exact: true });
    await xhttpSummary.click();
    const pickLimit = async (dialog, name) => {
      const selector = dialog.getByRole('group', { name: 'Лимит XMUX' });
      const limit = selector.getByRole('button', { name, exact: true });
      await limit.click();
      assert.equal(await limit.getAttribute('aria-pressed'), 'true');
    };
    await pickLimit(flowSettings, 'Потоки');
    await streams.fill('32-16');
    await flowSettings.getByRole('button', { name: 'Сохранить параметры Flow', exact: true }).click();
    const rangeAlert = flowSettings.getByRole('alert').filter({ hasText: 'Потоков на соединение' });
    await rangeAlert.waitFor();
    await streams.fill('16-32');
    await rangeAlert.waitFor({ state: 'hidden' });
    await pickLimit(flowSettings, 'Соединения');
    await connections.fill('4');
    assert.equal(await streams.inputValue(), '16-32');
    assert.equal(await streams.isDisabled(), true);
    await pickLimit(flowSettings, 'По умолчанию');
    assert.equal(await connections.isDisabled(), true);
    assert.equal(await streams.isDisabled(), true);
    await pickLimit(flowSettings, 'Соединения');
    await flowSettings.getByLabel('Повторных использований', { exact: true }).fill('250-400');
    a.once('dialog', (d) => d.dismiss());
    await a.keyboard.press('Escape');
    assert.equal(await connections.inputValue(), '4');
    const flowPatch = a.waitForResponse((r) => r.request().method() === 'PATCH' && r.url().endsWith(flow));
    await flowSettings.getByRole('button', { name: 'Сохранить параметры Flow', exact: true }).click();
    assert.equal((await flowPatch).status(), 200);
    await flowSettings.waitFor({ state: 'hidden' });
    const shared = { managed: true, maxConnections: '4', cMaxReuseTimes: '250-400' };
    assert.deepEqual((await api(flow + '/configurator')).xhttp, shared);
    await visit(flow);
    await button('Настройки').click();
    await xhttpSummary.click();
    assert.equal(await connections.inputValue(), '4');
    await pickLimit(flowSettings, 'Потоки');
    assert.equal(await streams.inputValue(), '16-32');
    assert.equal(await connections.inputValue(), '4');
    assert.equal(await connections.isDisabled(), true);
    const transportPut = a.waitForResponse(
      (r) => r.request().method() === 'PUT' && r.url().endsWith('/configurator'),
    );
    await flowSettings.getByRole('button', { name: 'Сохранить XHTTP', exact: true }).click();
    assert.equal((await transportPut).status(), 200);
    await flowSettings.locator('[data-flow-panel="configurator"][aria-busy="false"]').waitFor();
    await a.keyboard.press('Escape');
    await flowSettings.waitFor({ state: 'hidden' });
    await saveAfter(true);
    assert.deepEqual((await api(flow + '/configurator')).xhttp, {
      managed: true,
      maxConcurrency: '16-32',
      cMaxReuseTimes: '250-400',
    });
    console.log('Both Flow save buttons, limit switching and unrelated settings OK');
    await visit(flow);
    await saveAfter(true);
    console.log('Flow versions after graph and configurator changes OK');
    await visit(flow);
    await a.getByText('Studio relay', { exact: true }).waitFor();
    const graph = await api(flow + '/graph');
    await button('Проверить план').click();
    await a.getByRole('dialog').waitFor();
    await a.keyboard.press('Escape');
    await a.getByRole('dialog').waitFor({ state: 'hidden' });
    assert.equal(graph.blocks.find((v) => v.type === 'tcp_relay').data.backend, 'nginx');
    assert.equal(graph.edges.length, 1);
    if (dir) await a.screenshot({ path: dir + '/editor.png' });
    const cdnNode = await api('nodes', {
      name: 'Lab CDN ' + Date.now(),
      ip: '192.0.2.19',
      management_mode: 'axottle_managed',
      country_code: 'DE',
    });
    const seNode = await api('nodes', {
      name: 'Lab SE ' + Date.now(),
      ip: '192.0.2.20',
      management_mode: 'axottle_managed',
      country_code: 'SE',
    });
    const nodeList = /\/api\/v1\/nodes(?:\?.*)?$/;
    await a.route(nodeList, (r) =>
      r.fulfill({
        json: {
          items: [
            {
              id: seNode.id,
              name: 'Lab SE',
              domain: 'se.example.org',
            },
            {
              id: cdnNode.id,
              name: 'Lab CDN',
              domain_config: { yandex_cdn: { address: 'edge.example.org', origin: 'origin.example.org' } },
            },
          ],
        },
      }),
    );
    const cdnFlow =
      'connection-units/' +
      (
        await api('connection-units', {
          name: 'CDN ' + Date.now(),
          mode: 'standalone',
        })
      ).id;
    const leg = 'pool/pool/block@exit';
    const cascades = '**/' + cdnFlow + '/ipv6-cascades*';
    await a.route(cascades, (r) =>
      r.fulfill({
        json: {
          bridges: [
            {
              key: leg,
              node_name: 'Exit',
              group_name: 'Pool',
              sources: [{ name: 'Lab' }],
              selected_ipv6: '2001:db8::1',
              cdn: { default: 'ipv4', ipv4: '1.2.3.4', pool_ipv6: true },
            },
          ],
        },
      }),
    );
    await visit(cdnFlow);
    await block('entry_node').click();
    await a.getByText('Lab CDN · Yandex CDN').click();
    await button('От входа до выходов').click();
    await a.getByRole('option', { name: 'IPv4', exact: true }).click();
    await button('Готово').click();
    await save('PUT');
    await visit(cdnFlow);
    await button('Каскады IPv4/IPv6').click();
    await a.getByText('1.2.3.4', { exact: true }).waitFor();
    await button('Lab → Exit').click();
    await a.getByRole('option', { name: 'IPv6', exact: true }).click();
    await a.getByText('2001:db8::1', { exact: true }).waitFor();
    await button('Сохранить в черновик').click();
    await a.getByRole('dialog').waitFor({ state: 'hidden' });
    const data = (await api(cdnFlow + '/graph')).blocks.find((v) => v.type === 'entry_node').data;
    assert.equal(data.cdn_family, 'ipv4');
    assert.deepEqual(data.cdn_routes, { [leg]: 'ipv6' });
    await a.unroute(cascades);
    console.log('CDN address family and draft overrides OK');
    await visit(flow);
    await block('entry_node').click();
    const wsDialog = a.getByRole('dialog').last();
    const cdn = wsDialog.getByText('Lab CDN · Yandex CDN');
    await cdn.click();
    await wsDialog.getByText('edge.example.org → origin.example.org → 127.0.0.1:9003').waitFor();
    assert.equal(await wsDialog.getByRole('button', { name: 'Транспорт', exact: true }).count(), 0);
    const family = wsDialog.getByRole('button', { name: 'От входа до выходов', exact: true });
    for (const name of ['IPv4', 'IPv6', 'Как в пуле']) {
      await family.click();
      await a.getByRole('option', { name, exact: true }).click();
      assert.match(await family.innerText(), new RegExp(name));
    }
    await cdn.click();
    assert.equal(await family.count(), 0);
    console.log('CDN entry and reset OK');
    const transport = async (name) => {
      await wsDialog.getByRole('button', { name: 'Транспорт', exact: true }).click();
      await a.getByRole('option', { name, exact: true }).click();
    };
    await wsDialog.getByText('Lab SE', { exact: true }).click();
    await transport('xhttp');
    await wsDialog.getByRole('button', { name: 'Защита', exact: true }).click();
    await a.getByRole('option', { name: 'tls', exact: true }).click();
    await wsDialog.getByText(/Host и SNI берутся из домена se\.example\.org/).waitFor();
    await wsDialog.getByLabel('Путь', { exact: true }).fill('/sweden');
    await button('Готово').click();
    await save('PUT');
    await visit(flow);
    const entryBlock = (await api(flow + '/graph')).blocks.find((v) => v.type === 'entry_node');
    const se = entryBlock.data;
    assert.equal(se.transport, 'xhttp');
    assert.equal(se.security, 'tls');
    assert.equal(se.reality, undefined);
    assert.deepEqual(se.assigned_node_ids, [seNode.id]);
    assert.deepEqual(se.transport_settings, { mode: 'auto', path: '/sweden' });
    console.log('Direct XHTTP TLS draft round trip OK');
    await a.locator('.react-flow__node[data-id="' + entryBlock.id + '"]').dblclick();
    await wsDialog.getByRole('button', { name: 'Версии TLS', exact: true }).click();
    await a.getByRole('option', { name: 'Только TLS 1.3', exact: true }).click();
    await wsDialog.getByRole('button', { name: 'XHTTP · extra', exact: true }).click();
    await a.getByRole('option', { name: 'Задать для этого входа', exact: true }).click();
    await pickLimit(wsDialog, 'Соединения');
    assert.equal(await wsDialog.getByLabel('maxConcurrency', { exact: true }).inputValue(), '');
    const xmux = {
      maxConnections: '2-5',
      cMaxReuseTimes: '200-350',
      hMaxRequestTimes: '1000',
      hMaxReusableSecs: '1800',
      hKeepAlivePeriod: 300,
    };
    const extra = { xPaddingBytes: '100-600', xmux };
    for (const [k, v] of Object.entries({ ...xmux, xPaddingBytes: extra.xPaddingBytes })) {
      await wsDialog.getByLabel(k, { exact: true }).fill(String(v));
    }
    await button('Готово').click();
    await save('PUT');
    await visit(flow);
    const savedDirectTest = (await api(flow + '/graph')).blocks.find((v) => v.type === 'entry_node').data;
    assert.equal(savedDirectTest.tls.minVersion, '1.3');
    assert.deepEqual(savedDirectTest.transport_settings.extra, extra);
    await a.locator('.react-flow__node[data-id="' + entryBlock.id + '"]').dblclick();
    assert.equal(await wsDialog.getByLabel('maxConnections', { exact: true }).inputValue(), '2-5');
    const muxField = (key) => wsDialog.getByLabel(key, { exact: true });
    await pickLimit(wsDialog, 'Потоки');
    await muxField('maxConcurrency').fill('32-16');
    await button('Готово').click();
    await wsDialog.getByRole('alert').waitFor();
    await muxField('maxConcurrency').fill('16-32');
    assert.equal(await wsDialog.getByRole('alert').count(), 0);
    for (const [field, value, other] of [
      ['maxConcurrency', '16-32', 'maxConnections'],
      ['maxConnections', '4', 'maxConcurrency'],
    ]) {
      await pickLimit(wsDialog, field === 'maxConnections' ? 'Соединения' : 'Потоки');
      const inactive = field === 'maxConnections' ? '16-32' : '2-5';
      assert.equal(await muxField(field).inputValue(), field === 'maxConnections' ? '2-5' : value);
      await muxField(field).fill(value);
      assert.equal(await muxField(other).inputValue(), inactive);
      assert.equal(await muxField(other).isDisabled(), true);
      await wsDialog.getByRole('button', { name: 'XHTTP · extra', exact: true }).click();
      await a.getByRole('option', { name: 'Из настроек Flow', exact: true }).click();
      await wsDialog.getByRole('button', { name: 'XHTTP · extra', exact: true }).click();
      await a.getByRole('option', { name: 'Задать для этого входа', exact: true }).click();
      assert.equal(await muxField(field).inputValue(), value);
      await button('Готово').click();
      await save('PUT');
      await visit(flow);
      const entry = (await api(flow + '/graph')).blocks.find((v) => v.type === 'entry_node');
      const adjusted = { ...xmux, [field]: value };
      delete adjusted[other];
      assert.deepEqual(entry.data.transport_settings.extra, { ...extra, xmux: adjusted });
      await a.locator('.react-flow__node[data-id="' + entry.id + '"]').dblclick();
      assert.equal(await muxField(field).inputValue(), value);
      assert.equal(await muxField(other).inputValue(), inactive);
      assert.equal(await muxField(other).isDisabled(), true);
    }
    if (dir) await wsDialog.getByRole('group', { name: 'Лимит XMUX' }).locator('..').screenshot({ path: dir + '/xmux.png' });
    console.log('Entry TLS and XHTTP extra.xmux actual edit, save and reload OK');
    await wsDialog.getByText('Lab SE', { exact: true }).click();
    await a.unroute(nodeList);
    await transport('WebSocket');
    const wsPath = wsDialog.getByLabel('Путь WebSocket', { exact: true });
    await wsPath.fill('/events');
    await wsDialog.getByLabel('Host', { exact: true }).fill('edge.example.org');
    await wsDialog.getByLabel('SNI', { exact: true }).fill('edge.example.org');
    await transport('xhttp');
    await transport('WebSocket');
    assert.equal(await wsPath.inputValue(), '/events');
    await button('Готово').click();
    await save('PUT');
    await visit(flow);
    const ws = (await api(flow + '/graph')).blocks.find((v) => v.type === 'entry_node').data;
    assert.equal(ws.transport, 'ws');
    assert.equal(ws.security, 'tls');
    assert.equal(ws.tls.serverName, 'edge.example.org');
    assert.deepEqual(ws.transport_settings, { path: '/events', host: 'edge.example.org' });
    assert.equal(ws.reality, undefined);
    console.log('WebSocket draft round trip OK');
    await block('transit_node').click();
    const choosePoolOption = async (label, name) => {
      await wsDialog.getByRole('button', { name: label, exact: true }).click();
      await a.getByRole('option', { name, exact: true }).click();
    };
    await choosePoolOption('Назначение', 'Внутренняя точка');
    await choosePoolOption('Транспорт в этом Flow', 'WebSocket + TLS');
    await wsDialog.getByLabel('Префикс пути', { exact: true }).fill('/test');
    await choosePoolOption('Приём на выходной ноде', 'От Cloudflare · TCP/2087');
    await wsDialog.getByLabel('Зона Cloudflare', { exact: true }).fill('edge.example.org');
    await button('Готово').click();
    await save('PUT');
    await visit(flow);
    const ref = (await api(flow + '/graph')).blocks.find((v) => v.type === 'transit_node').data;
    assert.equal(ref.pool_transport, 'ws_tls');
    assert.equal(ref.ws_prefix, '/test');
    assert.equal(ref.ws_port, 2087);
    assert.equal(ref.ws_listener, 'cloudflare');
    assert.equal(ref.ws_zone, 'edge.example.org');
    assert.ok(ref.node_group_id);
    console.log('Flow WebSocket pool override round trip OK');
    await block('external_ingress').click();
    await wsDialog.getByLabel('Адрес', { exact: true }).fill('edge.example.org');
    await choosePoolOption('Проверка внешнего входа', 'Cloudflare · WebSocket + TLS');
    await wsDialog.getByLabel('Домен за внешним входом', { exact: true }).fill('origin.example.org');
    await button('Готово').click();
    await save('PUT');
    await visit(flow);
    const external = (await api(flow + '/graph')).blocks.find((v) => v.type === 'external_ingress').data;
    assert.equal(external.cloudflare_origin, 'origin.example.org');
    console.log('WebSocket origin round trip OK');
    await visit(pool);
    await tabs(['Балансировка', 'Связанные Flow', 'Гео']);
    const old = await api(pool);
    await block('blackhole').click();
    await save('PATCH');
    const fresh = await api(pool);
    assert.notEqual(fresh.revision, old.revision);
    assert.equal((await call(pool, { revision: old.revision, graph: old.graph }, 'PATCH')).status(), 409);
    assert.deepEqual((await api(pool)).graph, fresh.graph);
    await visit('haproxy');
    const itemName = 'Park ' + Date.now();
    const details = a.getByRole('region', { name: 'Сведения о ресурсе' });
    const resourceDialog = a.getByRole('dialog');
    await button('Добавить · Внешний прокси').click();
    await resourceDialog.getByLabel('Название', { exact: true }).fill(itemName);
    await resourceDialog.getByLabel('Адрес', { exact: true }).fill('proxy-' + Date.now() + '.example.org');
    await button('Новая группа').click();
    await resourceDialog.getByLabel('Название группы').fill(itemName);
    await button('Создать группу').click();
    const toggle = resourceDialog.getByRole('checkbox', { name: 'Включён' });
    await toggle.click();
    await button('Сохранить').click();
    await details.getByRole('heading', { name: itemName, exact: true }).waitFor();
    await details.getByText('Отключён').waitFor();
    await a.reload();
    await details.getByText('Группа · ' + itemName).waitFor();
    assert.equal(await button('Проверить с панели').count(), 0);
    await button('Изменить').click();
    await toggle.click();
    await button('Сохранить').click();
    await resourceDialog.waitFor({ state: 'hidden' });
    await details.getByText('Нет замера').waitFor();
    await button('Проверить с панели').waitFor();
    console.log('Proxy group, disabled state, reload and re-enable OK');
    await visit('geo-assets');
    const manual = a.getByRole('switch', { name: 'Применять маршруты', exact: true });
    const geodata = a.getByRole('switch', { name: 'Применять GeoAssets', exact: true });
    const wasOn = await manual.isChecked();
    await manual.click();
    await button('GeoAssets').click();
    const beforeGeo = await geodata.isChecked();
    await geodata.click();
    await button('Маршруты').click();
    assert.equal(await manual.isChecked(), !wasOn);
    await button('GeoAssets').click();
    assert.equal(await geodata.isChecked(), !beforeGeo);
    await button('Отменить правки').click();
    assert.equal(await geodata.isChecked(), beforeGeo);
    await button('Маршруты').click();
    assert.equal(await manual.isChecked(), wasOn);
    assert.equal(await a.locator('axottle-geo-assets').count(), 0);
    console.log('Independent routing tabs and discard OK');

    await a.setViewportSize({ width: 390, height: 844 });
    for (const path of [
      flow,
      pool,
      'haproxy',
      'agent-updates',
      'franchises',
      'statuspage',
      'subscription-page',
      'geo-assets',
      'settings?tab=health',
      'security',
      'health',
      'connection-units/verification',
      'nodes',
      'connections',
    ]) {
      await visit(path);
      if (path === 'agent-updates') {
        const check = a.getByText(/^Последняя проверка ·/);
        const empty = a.getByText('Обновлений пока нет.', { exact: true });
        await check.waitFor();
        await empty.waitFor();
        const time = await check.boundingBox();
        assert.ok((await empty.boundingBox()).y >= time.y + time.height, 'Agent history overlaps check time');
        assert.ok(await a.getByText('Агент отсутствует', { exact: true }).count());
        assert.equal(await a.getByText(/not_installed/).count(), 0);
      }
      const width = await a.evaluate(() => document.documentElement.scrollWidth);
      console.log(path.split('/')[0], width);
      assert.ok(width <= 391);
      if (dir) await a.screenshot({ path: dir + '/' + path.split('/')[0] + '-mobile.png' });
    }

    await a.setViewportSize({ width: 1440, height: 940 });
    const removalName = 'Browser ' + Date.now();
    const node = (
      await api('nodes', {
        name: removalName,
        ip:
          '2001:db8::' +
          Date.now()
            .toString(16)
            .match(/.{1,4}/g)
            .join(':'),
        management_mode: 'axottle_managed',
        country_code: 'DE',
      })
    ).id;
    for (const tab of [
      'overview',
      'metrics',
      'availability',
      'agent',
      'tasks',
      'domains',
      'network',
      'services',
      'site',
      'events',
      'monitoring',
      'warp',
    ]) {
      await visit('nodes/' + node + '?tab=' + tab);
      assert.ok((await a.getByRole('tab', { selected: true }).count()) > 0, tab);
      if (tab === 'availability') {
        assert.equal((await a.getByRole('tab', { selected: true }).innerText()).trim(), 'Доступность');
      }
    }
    await button('Удалить ноду').click();
    const confirmNode = a.getByLabel('Название ноды для подтверждения');
    await confirmNode.waitFor();
    assert.ok(await button('Удалить карточку').isDisabled());
    await button('Отмена').click();
    await a.setViewportSize({ width: 390, height: 844 });
    await visit('nodes');
    await a
      .getByRole('button', { name: new RegExp(removalName) })
      .first()
      .click();
    await button('Удалить ноду').click();
    await confirmNode.fill(removalName + 'X');
    assert.ok(await button('Удалить карточку').isDisabled());
    await confirmNode.fill(removalName);
    assert.ok((await a.evaluate(() => document.documentElement.scrollWidth)) <= 391);
    if (dir) await a.screenshot({ path: dir + '/remove-node-mobile.png' });
    await button('Удалить карточку').click();
    await a.waitForURL('**/new/nodes?from=node');
    assert.ok(!(await api('nodes')).items.some((n) => n.id === node));
    await a.setViewportSize({ width: 1440, height: 940 });
    console.log('Node card cancellation and confirmed local removal OK');
    await a.route('**/api/v1/engine/capabilities', async (r) => {
      const response = await r.fetch();
      await r.fulfill({ response, json: { ...(await response.json()), node_wizard: true } });
    });
    await a.route('**/api/v1/remnawave/**', (r) =>
      r.fulfill({ json: { connections: [{ id: 'local', name: 'Lab' }], profiles: [] } }),
    );
    let sourceReply = 'known';
    await a.route('**/api/v1/nodes/install/**', (r) => {
      const action = new URL(r.request().url()).pathname.split('/').pop();
      if (action === 'dns') return r.fulfill({ json: { dns_ready: true, dns_addresses: ['192.0.2.220'] } });
      if (action === 'host-key') return r.fulfill({ json: { fingerprint: 'SHA256:fixture' } });
      if (action === 'sources') {
        if (sourceReply === 'failed') return r.fulfill({ status: 503, json: { error: 'fixture' } });
        return r.fulfill({ json: { api_sources: sourceReply === 'empty' ? [] : ['192.0.2.221'] } });
      }
      if (!['standby', 'sources', 'unfinished', 'relay-targets', 'resume', 'incomplete'].includes(action))
        errors.push('unexpected setup request ' + action);
      return r.fulfill({ json: { items: [], nodes: [], targets: [] } });
    });
    await visit('nodes');
    await button('Установить по SSH').click();
    const dialog = a.getByRole('dialog').last();
    const next = () => dialog.getByRole('button', { name: 'Продолжить', exact: true }).click();
    await dialog.locator('input').first().fill('LabSetup');
    await next();
    await dialog.getByLabel('IP-адрес', { exact: true }).fill('192.0.2.220');
    await dialog.locator('input[type=password]').fill('fixture');
    await next();
    await dialog
      .getByText(/Primary config/)
      .first()
      .waitFor();
    await next();
    await dialog.locator('input[type=checkbox]').first().uncheck();
    await next();
    await a.keyboard.press('Escape');
    console.log('Node cards and SSH wizard OK');
    sourceReply = 'failed';
    await button('Установить по SSH').click();
    await dialog.locator('input').first().fill('LabCDN');
    await dialog.getByRole('button', { name: /Yandex Cloud CDN/ }).click();
    await next();
    await dialog.getByLabel('IP-адрес', { exact: true }).fill('192.0.2.220');
    await dialog.locator('input[type=password]').fill('fixture');
    await next();
    assert.equal(await dialog.getByLabel('Порт Remnanode').inputValue(), '2222');
    await next();
    await dialog.getByLabel('Домен источника (A на IP ноды)').fill('origin.example.org');
    const edge = dialog.getByLabel('Публичный домен CDN для клиентов');
    const site = dialog.getByLabel('Шаблон сайта', { exact: true }).first();
    await dialog.getByText('HueLab', { exact: true }).first().waitFor();
    await site.click();
    await a.getByRole('option', { name: 'TextBench', exact: true }).click();
    await edge.fill('origin.example.org');
    assert.ok(await dialog.getByRole('button', { name: 'Продолжить' }).isDisabled());
    await edge.fill('edge.example.org');
    await next();
    await next();
    await next();
    await dialog.getByText('Проверить ключ SSH', { exact: true }).click();
    await dialog.getByText('Отпечаток совпадает').click();
    await next();
    await dialog.getByText('edge.example.org', { exact: true }).waitFor();
    await dialog.getByText(/Не удалось получить подсказку адресов API/).waitFor();
    const retrySources = dialog.getByText('Проверить адреса повторно', { exact: true });
    sourceReply = 'empty';
    await retrySources.click();
    await dialog.getByText(/Единого подтверждённого списка IP нет/).waitFor();
    const apiInput = dialog.getByLabel('Remnanode API', { exact: true });
    await apiInput.fill('192.0.2.233');
    sourceReply = 'known';
    await retrySources.click();
    await dialog.getByText(/Ищем подтверждённые адреса API/).waitFor({ state: 'hidden' });
    await retrySources.waitFor({ state: 'hidden' });
    await dialog
      .getByText(/Remnanode API · 192.0.2.233/)
      .first()
      .waitFor();
    assert.equal(await apiInput.inputValue(), '192.0.2.233');
    const expectedErrors = errors.splice(0);
    assert.ok(
      expectedErrors.length > 0 &&
        expectedErrors.every((e) => e[0] === 503 && e[1].endsWith('/nodes/install/sources')),
      JSON.stringify(expectedErrors),
    );
    console.log('Source lookup 503, empty, retry and manual input OK');
    await dialog.getByText('TextBench', { exact: true }).waitFor();
    await dialog.getByText(/packet-up · 127.0.0.1:9003/).waitFor();
    assert.equal(await dialog.getByText(/Опубликовать Inkdown/).count(), 0);
    await a.keyboard.press('Escape');
    console.log('Yandex Cloud CDN wizard review OK');
    assert.deepEqual(errors, []);
    console.log('Source studio OK');
  } finally {
    await b.close();
  }
}
test().catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
