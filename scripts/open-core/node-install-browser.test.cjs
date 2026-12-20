const fs = require('fs'),
  p = require('path'),
  assert = require('node:assert/strict');
const { test } = require('node:test');
const { migrate } = require('./node-install.cjs');
const os = require('node:os');
const fixture = process.env.AXOTTLE_UI_147_FIXTURE;
test(
  'guided setup: recheck manual DNS, confirm SSH identity and submit once',
  { skip: !fixture || !process.env.AXOTTLE_TEST_BROWSER },
  async (t) => {
    const { chromium } = require('playwright');
    const root = fs.mkdtempSync(p.join(os.tmpdir(), 'axo-browser-'));
    t.after(() => fs.rmSync(root, { recursive: true, force: true }));
    const ui = p.join(root, 'ui');
    migrate(fixture, ui);
    let b = await chromium.launch({ headless: true }),
      page = await b.newPage({ locale: 'ru-RU', viewport: { width: 1360, height: 940 } });
    page.setDefaultTimeout(6000);
    const op = {
      username: 'root',
      id: 'u',
      is_admin: true,
      is_bootstrap_superuser: true,
      global_projects: true,
      permissions: ['global.admin', '*'],
      project_ids: ['p'],
      role: 'admin',
      language: 'ru',
      status: 'active',
    };
    const projects = [{ id: 'p', name: 'Sandbox', is_default: true, enabled: true }];
    const seen = [],
      err = [];
    let ready = false,
      sent,
      resumed, registered;
    page.on('pageerror', (e) => {
      err.push(e.message);
    });
    await page.context().addCookies([{ url: 'https://test.invalid/', name: 'axo_authed', value: '1' }]);
    await page.route('**/*', async (r) => {
      const u = new URL(r.request().url()),
        k = u.pathname;
      if (u.hostname !== 'test.invalid') return r.abort();
      if (k.startsWith('/api/')) {
        seen.push(k);
        if (k.includes('/nodes/install/') && !k.endsWith('/start'))
          assert(!JSON.stringify(r.request().postDataJSON()).includes('dummy'));
        const fixtures = {
          '/api/v1/auth/me': { ...op, user: op, admin: op, authenticated: true },
          '/api/v1/projects': { projects, items: projects, current_project_id: 'p' },
          '/api/v1/nodes': { nodes: [], items: [] },
          '/api/v1/remnawave/connections': { connections: [{ name: 'Mock', id: 'c' }] },
          '/api/v1/remnawave/config-profiles': {
            config_profiles: [
              { name: 'Another profile', uuid: 'profile', inbounds: [{ uuid: 'in', tag: 'Shadowsocks_12345', type: 'shadowsocks', port: 1234 }] },
            ],
          },
          '/api/v1/nodes/install/resume': { id: 'existing', recipe_id: 'nr_failed' },
          '/api/v1/nodes/install/standby': {
            resumable: [{id:'existing',recipe_id:'nr_failed',failed_task_id:'tk_failed',name:'Retry-test',
              ip:'192.0.2.45',node_port:3000,domain:'retry.example.org',use_primary:true,publish_inkdown:true,online:true}],
            nodes: [
              {
                id: 'standby',
                name: 'RU-test',
                ip: '1.2.3.4',
                node_port: 3000,
                connection_id: 'c',
                config_profile_uuid: 'profile',
                online: true,
              },
            ],
          },
          '/api/v1/nodes/install/register': { id: 'standby', recipe_id: 'next' },
          '/api/v1/nodes/install/dns': {
            dns_ready: ready,
            dns_addresses: [ready ? '192.0.2.1' : '1.1.1.1'],
            message: ready ? '' : 'DNS mismatch',
          },
          '/api/v1/nodes/install/relay-targets':{targets:[{id:'bridge',ip:'192.0.2.3',name:'RU-bridge',domain:'bridge.example.org'}]},
          '/api/v1/nodes/install/sources':{api_sources:['192.0.2.9']},
          '/api/v1/nodes/install/host-key': { fingerprint: 'SHA256:' + 'x'.repeat(43) },
          '/api/v1/nodes/install/start': { id: 'checked', recipe_id: 'ok' },
          '/api/v1/setup/status': {
            setup_complete: true,
            admin_created: true,
            has_admin: true,
            sealed: true,
            needs_setup: false,
            initialized: true,
            completed: true,
            setup_required: false,
          },
          '/api/v1/core/status': { status: 'ok', native_engine: true },
        };
        if (k.endsWith('/install/resume')) resumed = r.request().postDataJSON();
        if (k.endsWith('/install/register')) registered = r.request().postDataJSON();
        if (k.endsWith('/install/start')) sent = r.request().postDataJSON();
        return r.fulfill({ json: fixtures[k] || {} });
      }
      let f = p.join(ui, k);
      if (!fs.existsSync(f) || fs.statSync(f).isDirectory()) f += '.html';
      if (fs.existsSync(f)) return r.fulfill({ path: f });
      return r.fulfill({ status: 404, body: '' });
    });
    try {
      await page.goto('https://test.invalid/new/nodes');

      const click = (s) => page.getByText(s, { exact: true }).last().click();
      const next = () => click('Продолжить');
      await click('Добавить ноду');
      await page.fill('#node-name', 'test-6');
      await next();
      await page.fill('#node-ip', '192.0.2.1');
      await click('Пароль');
      await page.fill('#node-ssh-password', 'dummy');
      await next();
      await next();
      await page.fill('#node-domain', 'node.example.org');
      await next();
      await click('Нет, пропишу сам');
      await page.getByText('DNS mismatch').waitFor();
      assert(await page.getByText('Продолжить', { exact: true }).last().isDisabled());
      ready = true;
      await click('Проверить DNS ещё раз');
      await next();
      const activate = page.getByLabel('Зарегистрировать ноду в Remnawave сразу');
      assert(await activate.isChecked());
      await activate.uncheck();
      await page.getByText('Нода останется в резерве AxottleV2.',{exact:false}).waitFor();
      await activate.check();
      await next();
      await click('Проверить ключ SSH');
      await click('Отпечаток совпадает');
      await next();
      assert(await page.getByLabel('Настроить UFW при установке').isChecked());
      await page.getByText('Затем Xray получит TCP/443', { exact: false }).waitFor();
      await click('Опубликовать Inkdown по HTTPS на TCP/443');
      await Promise.all([
        page.waitForRequest((r) => r.url().endsWith('/install/start')),
        click('Запустить установку'),
      ]);
      await page.waitForLoadState('domcontentloaded');
      assert.equal(sent.setup_ufw, true);
      assert.deepEqual(sent.api_sources, ['192.0.2.9']);
      assert.equal(sent.publish_inkdown, true);
      assert.equal(sent.dns_mode, 'manual');
      assert.equal(sent.cert_mode, 'auto_issue');
      assert.equal(sent.ssh_password, 'dummy');
      assert.equal(sent.ssh_auth_mode, 'password');
      assert.equal(sent.use_primary,true);
      assert.equal(sent.standby,false);
      assert(!('config_profile_uuid' in sent || 'active_inbounds' in sent));
      assert.equal(sent.domain, 'node.example.org');
      assert.equal(sent.ssh_port, 22);
      assert.equal(sent.node_port, 3000);
      assert.equal(err.length, 0);
      assert.deepEqual(
        seen.filter((x) => x.startsWith('/api/v1/nodes/install/')).map((x) => x.split('/').pop()),
        ['standby', 'sources', 'dns', 'dns', 'host-key', 'start'],
      );
      await page.goto('https://test.invalid/new/nodes');
      await page.setViewportSize({ width: 390, height: 844 });
      await click('Добавить ноду');
      await click('RU-test · 1.2.3.4');
      await page.getByText('Панель проверит Primary config',{exact:false}).waitFor();
      assert(await page.getByText('Продолжить', {exact:true}).last().isEnabled());
      await next();
      await Promise.all([
        page.waitForRequest((r) => r.url().endsWith('/install/register')),
        click('Зарегистрировать ноду'),
      ]);
      assert.deepEqual(registered, {
        id: 'standby',
        use_primary: true,
      });
      assert.equal(seen.filter((x) => x.endsWith('/host-key')).length, 1);
      assert.equal(seen.filter((x) => x.endsWith('/register')).length, 1);
      await page.goto('https://test.invalid/new/nodes');
      await click('Добавить ноду');
      await click('Retry-test · 192.0.2.45');
      await page.getByText('Inkdown · retry.example.org', {exact:false}).waitFor();
      assert.equal(resumed, undefined);
      await Promise.all([
        page.waitForRequest((r) => r.url().endsWith('/install/resume')),
        click('Продолжить установку'),
      ]);
      assert.deepEqual(resumed, {recipe_id:'nr_failed',failed_task_id:'tk_failed'});
      assert.equal(seen.filter((x) => x.endsWith('/host-key')).length, 1);
      await page.goto('https://test.invalid/new/nodes');
      await click('Добавить ноду');
      await page.fill('#node-name','Relay-1');
      await click('TCP-ретранслятор');
      await next();
      await page.fill('#node-ip','192.0.2.2');
      await click('Пароль');
      await page.fill('#node-ssh-password','dummy');
      await next();
      await click('systemd-socket-proxyd');
      await click('Nginx Stream');
      await click('RU-bridge');
      await page.getByLabel('Входной порт TCP').fill('22');
      assert(await page.getByText('Продолжить',{exact:true}).last().isDisabled());
      await page.getByLabel('Входной порт TCP').fill('8443');
      await next();
      await click('Проверить ключ SSH');
      await click('Отпечаток совпадает');
      await next();
      await page.getByText('192.0.2.2:8443',{exact:true}).waitFor();
      const [req]=await Promise.all([page.waitForRequest(r=>r.url().endsWith('/install/start')),click('Запустить установку')]);
      const body=req.postDataJSON();
      assert.equal(body.remnawave_attach_mode,'relay');
      assert.equal(body.relay_target_id,'bridge');
      assert.equal(body.node_port,8443);
      assert.equal(body.relay_limit,256);
      assert.equal(body.relay_backend,'nginx');
      assert.equal(body.cert_mode,'none');
      assert(!('use_primary' in body || 'config_profile_uuid' in body || 'setup_ufw' in body || 'active_inbounds' in body));
      assert.equal(err.length, 0);
    } finally {
      await b.close();
    }
  },
);
