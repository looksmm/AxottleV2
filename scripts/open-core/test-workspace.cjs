// Run only on a throwaway loopback installation with an empty test account.
// The suite creates and revokes its own temporary keys.
const { chromium } = require('playwright'),
  fs = require('fs'),
  assert = require('node:assert/strict');
(async () => {
  const b = await chromium.launch();
  try {
    const origin = process.env.AXOTTLE_TEST_ORIGIN;
    assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/);
    const password = fs.readFileSync(process.env.AXOTTLE_TEST_PASSWORD_FILE, 'utf8').trim();
    for (const width of [1440, 390]) {
      const c = await b.newContext({ baseURL: origin, viewport: { width, height: 900 } });
      await c.route('**/*', (r) => (new URL(r.request().url()).origin === origin ? r.continue() : r.abort()));
      const a = await c.newPage(),
        out = new Set();
      a.setDefaultTimeout(5800);
      a.on('pageerror', (e) => out.add('JS ' + new URL(a.url()).pathname + ' ' + e.message.slice(0, 70)));
      a.on('response', (r) => {
        if (r.status() >= 400 && !r.url().includes('auth/me'))
          out.add(r.status() + ' ' + new URL(r.url()).pathname);
      });
      await a.goto('/login');
      await a.waitForTimeout(500);
      assert(!(await a.getByText('Войти через Telegram', { exact: true }).isVisible()));
      const login = await c.request.post('/api/v1/auth/login', {
        headers: { Origin: origin, Referer: origin + '/' },
        data: { username: process.env.AXOTTLE_TEST_USER, password },
      });
      if (!login.ok()) throw Error('login ' + login.status());
      const pid = (await (await c.request.get('/api/v1/projects')).json()).projects[0].id;
      await c.addInitScript((id) => sessionStorage.setItem('axo.workspace', id), pid);
      const btn = (name) => a.getByRole('button', { name, exact: true }).first();
      const view = async (path, target) => {
        await a.goto('/new' + path);
        await a
          .locator('[data-engine-screen="' + target + '"]')
          .first()
          .waitFor();
        await a.waitForTimeout(450);
        assert(
          await a.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 2),
          path + ' overflow',
        );
        if (out.size) throw Error([...out].join(' , '));
        console.log(width, path || 'overview', 'OK');
      };
      await view('', 'checklist');
      await a.locator('[data-engine-screen="checklist"] summary').click();
      await btn('Проверить заново').click();
      await view('/settings?tab=auth', 'auth');
      await view('/backups', 'backup-history');
      await view('/mcp', 'mcp');
      await a.getByText('Мои ключи · 0', { exact: true }).waitFor();
      await a
        .locator('[data-engine-screen="mcp"] input')
        .first()
        .fill('Studio ' + width);
      await btn('Создать ключ').click();
      await a.locator('[role="dialog"] input[type="password"]').fill(password);
      await btn('Подтвердить').click();
      await a.getByText('Ключ виден только сейчас.', { exact: false }).waitFor();
      assert(
        await a.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 2),
        'token overflow',
      );
      await btn('Скрыть').click();
      await btn('Отозвать').click();
      await btn('Подтвердить').click();
      await a.getByText('Мои ключи · 0', { exact: true }).waitFor();
      await a.goto('/new/nodes');
      const embedded=await a.locator('meta[name="axottle-studio"]').count()
      if (embedded && width === 390) await btn('Установка и обновления').click();
      await btn(embedded?'Массовая установка':'Массовые операции').click();
      await a.locator('[data-engine-screen="nodes"]').waitFor();
      await a.waitForTimeout(430);
      if (out.size) throw Error([...out].join(' , '));
      assert(
        await a.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 2),
        'fleet overflow',
      );
      console.log(width, 'MCP issue-revoke + fleet OK');
      await c.close();
    }
  } finally {
    await b.close();
  }
})().catch((e) => {
  console.error(e.message.slice(0, 600));
  process.exit(1);
});
