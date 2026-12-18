// Disposable loopback projects only. Run against both admin builds.
const { chromium } = require('playwright');
const assert = require('node:assert/strict');
const fs = require('node:fs'),
  http = require('node:http');
const { randomUUID } = require('node:crypto');
(async () => {
  const origin = process.env.AXOTTLE_TEST_ORIGIN;
  assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/);
  const b = await chromium.launch();
  const fixture = process.env.AXOTTLE_TEST_REMNA_FIXTURE;
  const credential = fixture || randomUUID();
  const mock = http.createServer((req, res) => {
    if (req.headers.authorization !== 'Bearer ' + credential) {
      res.writeHead(401);
      res.end();
      return;
    }
    const routes = {
      '/api/internal-squads': { internalSquads: [] },
      '/api/config-profiles': { configProfiles: [] },
      '/api/nodes': [],
    };
    res.setHeader('content-type', 'application/json');
    res.end(JSON.stringify({ response: routes[req.url] }));
  });
  await new Promise((resolve) => mock.listen(0, '127.0.0.1', resolve));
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
    await c.addInitScript((id) => sessionStorage.setItem('axo.workspace', id), pid);
    const a = await c.newPage(),
      errors = [];
    a.setDefaultTimeout(7500);
    a.on('pageerror', (e) => errors.push(e.message));
    a.on('response', (r) => {
      if (r.status() >= 400) errors.push([r.status(), new URL(r.url()).pathname]);
    });
    const btn = (name) => a.getByRole('button', { name, exact: true });
    const field = (name) => a.getByLabel(name, { exact: true });
    for (const width of [1440, 390]) {
      await a.setViewportSize({ width, height: 900 });
      await a.goto('/new/connections');
      await btn('Подключить панель').click();
      await field('Название').fill('RemnaFixture');
      await field('URL API').fill('http://127.0.0.1:' + (fixture ? 19865 : mock.address().port));
      await field('Токен API').fill(credential);
      await btn('Сохранить').click();
      await a.getByText('Ожидает проверки', { exact: true }).waitFor();
      if (await a.locator('meta[name="axottle-studio"]').count()) {
        await btn('Инспектор Remnawave').click();
        await btn('Сохранить расписание').click();
        await btn('Подтвердить').click();
        await a.getByText('Операция завершена', {exact:true}).waitFor();
      }
      await btn('Проверить API').click();
      await a.getByText('Подключено', { exact: true }).waitFor();
      await btn('Синхронизировать').click();
      await a.getByText('Синхронизация завершена.', { exact: false }).waitFor();
      await btn('Изменить').click();
      assert.equal(await field('Токен API').inputValue(), '');
      await field('Название').fill('RemnaFixtureEdited');
      await btn('Сохранить').click();
      await a.getByText('RemnaFixtureEdited', { exact: true }).waitFor();
      await a.reload();
      await a.getByText('Подключено', { exact: true }).waitFor();
      assert(await a.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1));
      assert(!(await a.content()).includes(credential));
      if (process.env.AXOTTLE_CAPTURE)
        await a.screenshot({ path: process.env.AXOTTLE_CAPTURE + '/connections-' + width + '.png' });
      await btn('Удалить подключение').click();
      assert(await btn('Удалить').isDisabled());
      await field('Название подключения').fill('RemnaFixtureEdited');
      await btn('Удалить').click();
      await btn('Подключить панель').waitFor();
      assert.deepEqual(errors, []);
      console.log('connections', width, 'create, test, sync, edit, reload, delete passed');
    }
  } finally {
    mock.close();
    await b.close();
  }
})().catch((e) => {
  console.error(e.message);
  process.exitCode = 1;
});
