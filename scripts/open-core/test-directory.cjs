// Run only against the embedded UI of a disposable loopback installation.
const { chromium } = require('playwright');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const { randomUUID } = require('node:crypto');
(async () => {
  const origin = process.env.AXOTTLE_TEST_ORIGIN;
  assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/);
  const b = await chromium.launch();
  try {
    const c = await b.newContext({ baseURL: origin });
    await c.route('**/*', (r) => (new URL(r.request().url()).origin === origin ? r.continue() : r.abort()));
    const headers = { Origin: origin, Referer: origin + '/' };
    const login = await c.request.post('/api/v1/auth/login', {
      headers,
      data: {
        username: process.env.AXOTTLE_TEST_USER,
        password: fs.readFileSync(process.env.AXOTTLE_TEST_PASSWORD_FILE, 'utf8').trim(),
      },
    });
    assert.equal(login.status(), 200);
    const pid = (await (await c.request.get('/api/v1/projects')).json()).projects[0].id;
    await c.addInitScript((id) => {
      if (!sessionStorage.getItem('axo.workspace')) sessionStorage.setItem('axo.workspace', id);
    }, pid);
    const a = await c.newPage(),
      errors = [];
    a.setDefaultTimeout(7500);
    a.on('pageerror', (e) => errors.push(e.message));
    a.on('response', (r) => {
      if (r.status() === 422 && new URL(r.url()).pathname.endsWith('/compile')) return;
      if (r.status() >= 400) errors.push([r.status(), new URL(r.url()).pathname]);
    });
    const btn = (name) => a.getByRole('button', { name, exact: true });
    const field = (name) => a.getByLabel(name, { exact: true });
    for (const width of [1440, 390]) {
      const tag = randomUUID().slice(-9);
      await a.setViewportSize({ width, height: 900 });
      for (const [path, action, label] of [
        ['node-groups', 'Создать пул', 'внутреннюю точку'],
        ['connection-units', 'Создать Flow', 'Flow'],
        ['nodes', 'Добавить ноду', 'Нода'],
      ]) {
        await a.goto('/new/' + path);
        await btn(action).click();
        let name = label + ' ' + tag;
        await field('Название').fill(name);
        if (path === 'nodes') {
          await field('IP').fill('192.0.2.' + (width === 390 ? '4' : '5'));
          await field('Код страны').fill('DE');
        }
        await btn('Сохранить').click();
        await a.getByText(name, { exact: true }).waitFor();
        assert(await a.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1));
        if (path === 'nodes') {
          const item = a
            .getByRole('list', { name: 'Список нод' })
            .getByRole('button')
            .filter({ hasText: name });
          await item.click();
          await a.getByRole('link', { name: 'Карточка ноды' }).waitFor();
          await item.locator('img').evaluate((img) => img.decode());
          if (width === 390) await btn('Установка и обновления').click();
          await btn('Массовая установка').click();
          await a.getByText(/Укажите публичный HTTPS/).waitFor();
          continue;
        }
        const tabs = a.getByRole('navigation', { name: 'Конфиги' });
        assert.equal(await tabs.getByRole('link').count(), 4);
        if (path === 'node-groups') {
          await a.getByText(name, { exact: true }).click();
          await btn('Переименовать ' + name).click();
          name += ' edit';
          await field('Название').fill(name);
          await btn('Сохранить').click();
        } else {
          await tabs.getByRole('link', { name: 'Обзор' }).click();
          await tabs.locator('a[aria-current=page]').filter({ hasText: 'Обзор' }).waitFor();
          // The second pass restores the search for the Flow deleted in the first.
          if (width === 390) await btn('Сбросить фильтры').click();
          await a.locator('[data-tab=overview]').waitFor();
          await field('Поиск').fill(name);
          await a.getByText(name, { exact: true }).click();
          await a.getByRole('link', { name: 'Открыть схему' }).click();
          await btn('К списку').click();
          await a.locator('[data-tab=overview] [aria-expanded=true]').waitFor();
          assert.equal(await field('Поиск').inputValue(), name);
          assert.equal((await a.locator('aside a[aria-current=page]').textContent()).trim(), 'Конфиги');
          await tabs.getByRole('link', { name: /^Flow/ }).click();
          await a.locator('[data-tab=flows]').waitFor();
          await field('Поиск').fill(name);
          await a.getByText(name, { exact: true }).click();
          await btn('Проверить план').click();
          await a.getByText(/В черновике пока нет маршрута/).waitFor();
          const compile = /\/api\/v1\/connection-units\/[^/]+\/compile$/;
          const script = '# installer fixture\n';
          await a.route(compile, (r) =>
            r.fulfill({
              json: {
                status: 'compiled',
                issues: [],
                nginx_log_installers: [
                  {
                    host: 'logs.example.org',
                    paths: ['/events', '/second'],
                    port: 443,
                    script,
                    sha256: 'a'.repeat(64),
                  },
                ],
              },
            }),
          );
          await btn('Проверить план').click();
          const dlg = a.getByRole('dialog');
          await dlg.getByText('Внешний Nginx · WebSocket').click();
          assert.deepEqual(
            await dlg.getByRole('list', { name: 'Пути WebSocket' }).getByRole('listitem').allTextContents(),
            ['/events', '/second'],
          );
          await dlg.getByText('sudo /usr/bin/python3 -I nginx-ws-logs.example.org.py').waitFor();
          assert(await dlg.evaluate((d) => d.scrollWidth <= d.clientWidth + 1));
          const pending = a.waitForEvent('download');
          await btn('Скачать установщик').click();
          const file = await pending;
          assert.equal(file.suggestedFilename(), 'nginx-ws-logs.example.org.py');
          assert.equal(fs.readFileSync(await file.path(), 'utf8'), script);
          await a.keyboard.press('Escape');
          await dlg.waitFor({ state: 'hidden' });
          await a.unroute(compile);
          console.log('Nginx download', width, 'OK');
        }
        const del = btn('Удалить ' + label + ' ' + name);
        await del.click();
        await btn('Удалить').click();
        await del.waitFor({ state: 'detached' });
        await a.getByText(name, { exact: true }).waitFor({ state: 'detached' });
      }
      assert.deepEqual(errors, []);
      console.log('directory', width, 'create, rename, plan, delete, agent picker passed');
    }
    // Keep the tab (including its storage) alive across project and account switches.
    // Health evidence belongs to the applied revision. Keep a working website
    // and a failed WebSocket path visible at the same time.
    const demo = {
      id: randomUUID(),
      project_id: pid,
      name: 'WS test',
      status: 'applied',
      work_state: 'applied',
      active_version_id: randomUUID(),
    };
    const list = /\/api\/v1\/connection-units\/?(?:\?.*)?$/;
    const health = /\/api\/v1\/health\/connection-units\/analytics\/?(?:\?.*)?$/;
    await a.route(list, (r) => r.fulfill({ json: { items: [demo] } }));
    await a.route(health, (r) =>
      r.fulfill({
        json: {
          items: [
            {
              flow_id: demo.id,
              active_version_id: demo.active_version_id,
              tunnel: {
                status: 'warning',
                code: 'tunnel_partial',
                freshness: 'fresh',
                successful: 1,
                failed: 1,
                checks: [
                  { name: 'r_alpha', status: 'ok', latency_ms: 741 },
                  { name: 'ai_r_beta', status: 'failed', code: 'ws_response_timeout', site_http: 200 },
                ],
              },
            },
          ],
        },
      }),
    );
    for (const width of [1440, 390]) {
      await a.setViewportSize({ width, height: 900 });
      await a.goto('/new/connection-units');
      if (await btn('Сбросить фильтры').isVisible()) await btn('Сбросить фильтры').click();
      await field('Поиск').fill(demo.name);
      const testRow = a.getByText(demo.name, { exact: true });
      await testRow.waitFor();
      const timings = a.getByText('Время HTTPS-запроса по маршрутам');
      if (!(await timings.isVisible())) await testRow.click();
      await a.getByText(/TLS установлен/).waitFor();
      await a.getByText('Главная страница · HEAD / · HTTP 200').waitFor();
      await timings.click();
      await a.getByText('741 мс', { exact: true }).waitFor();
      assert(await a.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1));
      await timings.click();
      await testRow.click();
      await field('Поиск').fill('');
    }
    await a.unroute(list);
    await a.unroute(health);
    const tag = randomUUID().slice(-9);
    const post = async (path, data, status = 200) => {
      const res = await c.request.post('/api/v1/' + path, { headers, data });
      assert.equal(res.status(), status, path);
      return res.json();
    };
    const project = await post('projects', { name: 'Empty ' + tag });
    const flow = await c.request.post('/api/v1/connection-units', {
      headers: { ...headers, 'X-Axottle-Project': pid },
      data: { name: 'Discard test ' + tag },
    });
    assert.equal(flow.status(), 201);
    await a.setViewportSize({ width: 1440, height: 900 });
    const editor = '/new/connection-units/' + (await flow.json()).id;
    await a.goto(editor);
    await a.locator('[data-onboarding="canvas.palette.tcp_relay_nginx"]').click();
    const dirty = a.getByText('Есть изменения', { exact: true });
    await dirty.waitFor();
    const changeProject = async () => {
      await btn('Текущий проект').click();
      await a.getByRole('option', { name: project.name, exact: true }).click();
    };
    const stay = a.waitForEvent('dialog').then(async (dialog) => {
      assert.equal(dialog.type(), 'beforeunload');
      await dialog.dismiss();
    });
    await Promise.all([stay, changeProject()]);
    assert.equal(new URL(a.url()).pathname, editor);
    assert.equal(await a.evaluate(() => sessionStorage.getItem('axo.workspace')), pid);
    assert(await dirty.isVisible());
    a.once('dialog', (dialog) => dialog.accept());
    await a.goto('/new/nodes');
    await a.getByRole('list', { name: 'Список нод' }).getByRole('button').first().press('Enter');
    await a.getByRole('link', { name: 'Карточка ноды' }).click();
    await btn('О ноде').waitFor();
    await changeProject();
    await a.getByText('В этом проекте пока нет нод.').waitFor();
    assert.match(new URL(a.url()).pathname, /^\/new\/nodes\/?$/);
    assert.equal(new URL(a.url()).hash, '');
    assert.equal(await a.evaluate(() => sessionStorage.getItem('axo.workspace')), project.id);
    await a.goto('/new/connection-units');
    await field('Поиск').fill(tag);
    await a.reload();
    await a.waitForFunction((q) => document.querySelector('[aria-label="Поиск"]')?.value === q, tag);
    const user = {
      username: 'viewer' + tag.replaceAll('-', ''),
      password: fs.readFileSync(process.env.AXOTTLE_TEST_PASSWORD_FILE, 'utf8').trim(),
    };
    await post(
      'auth/accounts',
      {
        ...user,
        display_name: 'Viewer',
        permissions: ['connection_units.view'],
        project_ids: [project.id],
      },
      201,
    );
    await c.clearCookies();
    await post('auth/login', user);
    await a.reload();
    await a.getByText('В этом проекте пока нет Flow.').waitFor();
    assert.equal(await field('Поиск').inputValue(), '');
    assert.equal(await btn('Создать Flow').count(), 0);
    assert.deepEqual(errors, []);
    console.log('directory project switch, empty state and isolated read-only search passed');
  } finally {
    await b.close();
  }
})().catch((e) => {
  console.error(e.stack);
  process.exitCode = 1;
});
