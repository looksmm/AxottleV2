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
    await c.addInitScript((id) => sessionStorage.setItem('axo.workspace', id), pid);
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
          await btn('Массовая установка').click();
          await a.getByText(/Укажите публичный HTTPS/).waitFor();
          continue;
        }
        if (path === 'node-groups') {
          await btn('Переименовать ' + name).click();
          name += ' edit';
          await field('Название').fill(name);
          await btn('Сохранить').click();
        } else {
          await field('Поиск').fill(name);
          await btn('Проверить план').click();
          await a.getByText(/В черновике пока нет маршрута/).waitFor();
        }
        const del = btn('Удалить ' + label + ' ' + name);
        await del.click();
        await btn('Удалить').click();
        await del.waitFor({ state: 'detached' });
      }
      assert.deepEqual(errors, []);
      console.log('directory', width, 'create, rename, plan, delete, agent picker passed');
    }
  } finally {
    await b.close();
  }
})().catch((e) => {
  console.error(e.message);
  process.exitCode = 1;
});
