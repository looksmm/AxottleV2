'use strict';

const assert = require('node:assert/strict');
const { checkActions } = require('./action-layout.cjs');

function routingSnapshot() {
  const routes = {
    domains: ['domain:example.org'], ips: [], torrent: false,
    direct_dns: 'yandex', proxy_dns: 'cloudflare', fallback_dns: 'google',
  };
  return {
    project_id: 'p', version: 3, manage: true, assign: true, all_flows: true,
    profile: {name: 'Северная Европа', domain_strategy: 'IPIfNonMatch'},
    policy: {...routes, tag: 'inline'},
    settings: {routes_enabled: true, geo_enabled: false, tag: '', routes, groups: []},
    available: [], routing: {allowed: true, connections: [{id: 'rw', name: 'Основное подключение'}]},
    templates: {current: true, total: 3, changed: 0}, recommended: {...routes, torrent: true},
    russian_zones: String.raw`regexp:(?i)(^|\.)(ru|su|xn--p1ai)\.?$`,
  };
}

function statusSnapshot() {
  return {
    project_id: 'p', version: 1, slug: 'a'.repeat(24), origin: '',
    draft: {brand: 'Север', description: 'Состояние сервисов и сообщения о работах', countries: ['NL','DE'],
      period: 30, alerts: true, subscription: false, incident: '', maintenance: ''},
    published: null, published_at: null,
    options: {countries: ['NL','DE','FR','EE','PL'], subscription: true, detailed: true},
    access: {edit: true, incidents: true, maintenance: true, deploy: true, publish: true},
  };
}

function subscriptionSnapshot() {
  const title = {ru: 'Установка', en: 'Installation'};
  const description = {ru: 'Выберите приложение.', en: 'Choose an app.'};
  const blocks = [{title, description, buttons: []}];
  return {
    project_id: 'p', deploy: true, connection_id: 'rw', page_id: 'main', name: 'Основная', revision: 'v1',
    settings: {brand: 'Север', title: 'Ваша подписка', description: 'Подключение на устройствах',
      support: 'https://support.example.test', logo: '', info: 'cards', guide: 'timeline', hide_link: false,
      show_keys: false, apps: {ios: [{index: 0, name: 'Happ', featured: true, blocks},
        {index: 1, name: 'Stash', featured: false, blocks}], android: [{index: 0, name: 'Happ', featured: true, blocks}]}},
  };
}

async function editorScenarios(page, fixtures, op, navigate, base, capture) {
  const geo = '/api/v1/geo-assets/direct';
  const status = '/api/v1/statuspage/page';
  const sub = '/api/v1/subscription-page/remnawave';
  const server = '/api/v1/subscription-page/server';
  const original = {...fixtures};
  fixtures['/api/v1/auth/me'] = {...op, user: op, admin: op, authenticated: true};
  fixtures['/api/v1/projects'] = {projects: [{id:'p', name:'Sandbox'}, {id:'p2', name:'Второй проект'}]};
  const locate = selector => page.locator(selector);
  const show = selector => locate(selector).first().waitFor();
  const click = selector => locate(selector).click();
  const button = name => page.getByRole('button', {name, exact: true});
  let subscription = subscriptionSnapshot();
  let subNodes = [];
  let enablePool = false;
  const revisions = [];
  fixtures[geo] = routingSnapshot();
  fixtures[status] = statusSnapshot();
  fixtures[server] = {project_id: 'p', connection_id: 'rw', manage: false, server: null};
  const subRequest = async r => {
    const params = new URL(r.request().url()).searchParams;
    const init = {project_id: 'p', deploy: true};
    assert.equal(r.request().headers()['x-axottle-project'], 'p');
    if (r.request().method() === 'PUT') {
      const {revision, settings} = r.request().postDataJSON();
      assert.equal(params.get('page_id'), 'main');
      assert.equal(params.get('connection_id'), 'rw');
      revisions.push(revision);
      if (revision !== subscription.revision) return r.fulfill({status: 409, json: {}});
      subscription = {...subscription, revision:'v3', settings};
      return r.fulfill({json:subscription});
    }
    assert.equal(r.request().method(), 'GET');
    if (!params.has('connection_id'))
      return r.fulfill({json: {...init, pool: enablePool, sub_nodes: subNodes, agent_connection_id: 'rw', connections: [{id: 'rw', name: 'Основное подключение'}]}});
    if (!params.has('page_id'))
      return r.fulfill({json: {...init, connection_id: 'rw', pages: [{uuid: 'main', name: 'Основная'}]}});
    return r.fulfill({json: subscription});
  };
  await page.route(base + sub + '**', subRequest);
  let scheduled = false;
  const draftWrites = [];
  const probeWrites = [];
  const probeConfig = {source:'none',revision:'d'.repeat(64)};
  const probeEndpoint = base + server + '**view=probe';
  const probeRequest = r => {
    const req = r.request();
    assert.equal(req.method(), 'POST');
    assert.equal(req.headers()['x-axottle-project'], 'p');
    assert.equal(req.url(), base + server + '?connection_id=rw&view=probe');
    const assign = probeConfig.source === 'none';
    const action = assign ? 'assign' : 'clear';
    assert.deepEqual(req.postDataJSON(), {
      id:'one', version:'b'.repeat(64), revision:probeConfig.revision, action,
      ...(assign ? {username:'fixture_probe',dedicated:true} : {}),
    });
    probeWrites.push(action);
    probeConfig.source = assign ? 'panel' : 'none';
    probeConfig.revision = (assign ? 'e' : 'f').repeat(64);
    return r.fulfill({json:{ok:true}});
  };
  await page.route(probeEndpoint, probeRequest);
  const deliveryAgent = r => {
    if (r.request().method() === 'POST') {
      const { action, id, version } = r.request().postDataJSON();
      assert.equal(action,scheduled?'cancel':'schedule');
      assert.equal(id,'two');
      assert.equal(version,'c'.repeat(64));
      draftWrites.push(action);
      scheduled = action === 'schedule';
      return r.fulfill({json:{project_id:'p',connection_id:'rw',id,action}});
    }
    const checked = Math.floor(Date.now()/1000);
    const domain = 'partner.' + 'x'.repeat(48) + '.example.org';
    const inspection = {domain, probe:'unset', gateway:true, settings:{version:'3.4.5',pages:2}};
    const sample = {checked, inspection, link:'linked'};
    return r.fulfill({json:{project_id:'p', connection_id:'rw', ttl:660, period:300, targets:[
      {kind:'main', domain:'main.example.org', id:'', version:'a'.repeat(64), sample:{checked,inspection:{...inspection,domain:'main.example.org'}},
        probe_config:{source:'file',revision:'a'.repeat(64)}},
      {kind:'published', domain, id:'one', managed:true, version:'b'.repeat(64), sample, probe_config:probeConfig},
      {kind:'draft', domain:'second.example.org', id:'two', managed:true, version:'c'.repeat(64),
        txt:'axottle='+'z'.repeat(32), ip:'192.0.2.3',can_schedule:true,scheduled,sample:{checked,dns:false}},
    ]}});
  };
  await page.route(base + server + '**view=agent', deliveryAgent);
  const paths = {routes: 'geo-assets', geo: 'geo-assets', subscription: 'subscription-page', status: 'statuspage'};
  const screens = ['status', 'subscription', 'delivery-agent', 'delivery-role', 'delivery-binding', 'delivery-role-agent',
    'delivery-ready', 'delivery-active', 'routes', 'geo', 'delivery'];
  const roleEndpoint = base + server + '?connection_id=rw';
  const stagedServer = () => ({domain:'sub.example.org', target:'192.0.2.2', origin:'192.0.2.1', current:'192.0.2.1',
    revision:'installation-v1', prefix:'sub', installed:false, ready:false, https:false, synced:false,
    healthy:false, origin_ready:true, installation:'staged'});
  let target = stagedServer();
  const installed = () => {
    const checked = Math.floor(Date.now()/1000) - 30;
    delete target.installation;
    Object.assign(target, {installed:true, ready:true, healthy:true, https:true, days:15, synced:true, pages:1,
      checked, evaluated_at:checked+30, checked_until:checked+660});
  };
  let installs = 0, adoption;
  const roleRequest = r => {
    if (r.request().method() === 'POST') {
      assert.deepEqual(r.request().postDataJSON(), {action:'install',domain:target.domain,revision:target.revision});
      installs++;
      target.installation = 'running';
    }
    return r.fulfill({json:{project_id:'p', connection_id:'rw', manage:true, server:target, adoption,
      can_bind:true,can_inspect:true,delivery:{domain:target.domain,prefix:target.prefix,check_only:false}}});
  };
  await page.route(roleEndpoint, roleRequest);
  const bindingEndpoint = base + server + '**view=binding';
  const bindingWrites = [];
  const bindingRequest = r => {
    assert.equal(r.request().headers()['x-axottle-project'], 'p');
    assert.equal(new URL(r.request().url()).searchParams.get('connection_id'), 'rw');
    const node = {id:'node-1', name:'SUB-1 <Партнёр>'};
    const {domain,origin,current,target:ip} = target;
    const revision = 'r'.repeat(64);
    if (r.request().method() === 'POST') {
      const { action, token, ...scope } = r.request().postDataJSON();
      assert.equal(current,origin);
      if (action === 'bind') {
        assert.deepEqual(scope,{domain,revision,node_id:node.id});
        assert.ok(token === 'page-test-fixture');
        target.agent = {name:node.name, state:'ready'};
      } else {
        assert.equal(action,'unbind');
        assert.equal(token,undefined);
        assert.deepEqual(scope,{domain,revision});
        delete target.agent;
      }
      bindingWrites.push(action);
      return r.fulfill({json:{ok:true}});
    }
    return r.fulfill({json:{project_id:'p',connection_id:'rw',binding:{
      domain,origin,current,target:ip,revision,node,panel_url:'https://panel.example.org',
      has_token:!!target.agent,mode:target.agent?'agent':'ssh',state:current===ip?'active':'ready',
    }}});
  };
  await page.route(bindingEndpoint,bindingRequest);
  const go = key => navigate(base + '/new/' + paths[key]);
  const layout = async key => {
    await checkActions(page, key);
    const problems = await page.evaluate(() => {
      const issues = [];
      const main = document.querySelector('.core-content');
      if (document.documentElement.scrollWidth > innerWidth + 1 || main.scrollWidth > main.clientWidth + 1)
        issues.push('horizontal overflow');
      for (const host of main.querySelectorAll('.axo-panel-editor,[data-routing=ready]'))
        if (host.offsetWidth < Math.min(280, main.clientWidth - 48)) issues.push('collapsed editor');
      for (const heading of main.querySelectorAll('h1,h2,h3')) {
        const height = parseFloat(getComputedStyle(heading).lineHeight);
        if (heading.offsetHeight > 3 * height + 1) issues.push('heading: ' + heading.textContent);
      }
      const hit = [...main.querySelectorAll('button,a,input:not([type=hidden]),summary,select,textarea')]
        .filter(el => el.offsetWidth && el.offsetHeight && el.getClientRects().length && getComputedStyle(el).visibility !== 'hidden')
        .filter(el => el.matches('summary') || !el.closest('details:not([open])'));
      for (const [i, el] of hit.entries()) {
        const left = el.getBoundingClientRect();
        const label = a => (a.getAttribute('aria-label') || a.name || a.textContent || a.tagName).trim().slice(0,40);
        if (el.matches('button,a') && el.scrollWidth > el.clientWidth + 2 && el.clientWidth)
          issues.push('clipped ' + label(el));
        if (left.right > innerWidth + 1 || left.left < -1) issues.push('outside ' + label(el));
        for (const other of hit.slice(i+1)) {
          if (el.contains(other) || other.contains(el)) continue;
          const right = other.getBoundingClientRect();
          const gap = Math.max(left.left - right.right, right.left - left.right, left.top - right.bottom, right.top - left.bottom);
          if (gap < 7.8) issues.push([label(el),label(other),Math.round(gap)]);
        }
      }
      return issues;
    });
    assert.deepEqual(problems, [], key + ' layout ' + JSON.stringify(problems.slice(0,6)));
  };
  for (const theme of ['light','dark']) {
    await page.evaluate(m => localStorage.setItem('axo-new-mode', m), theme);
    for (const key of screens) {
      if (paths[key] && key !== 'geo') await go(key);
      if (key === 'status') await show('axottle-statuspage [name=brand]');
      if (key === 'subscription') await show('axottle-subpage [name=brand]');
      if (key === 'delivery-agent') {
        await click('[data-pane-button=agent]');
        await show('[data-agent-action=prepare]');
        await show('[data-agent-action=schedule]');
        await show('[data-agent-action=enable]');
        assert.equal(await locate('axottle-subpage input[name=brand]').isVisible(), false);
      }
      if (key === 'delivery-role') {
        target = stagedServer();
        await click('[data-pane-button=server]');
        await show('[data-installation=staged]');
      }
      if (key === 'delivery-binding') {
        await click('[data-binding-open]');
        await show('[data-binding-token]');
        assert.equal(await locate('[data-binding-save]').isDisabled(), true);
        assert.equal(await locate('[data-server-action=install]').isDisabled(), true);
        assert.equal(await locate('[data-binding-token]').getAttribute('type'), 'password');
      }
      if (key === 'delivery-role-agent') {
        await click('[data-binding-close]');
        delete target.installation;
        target.agent = {name:'EU-1 <Партнёр> & ' + 'x'.repeat(48), state:'prerequisite'};
        await click('[data-server-action=""]');
        await show('[data-role-agent=prerequisite]');
        assert.equal(await locate('[data-role-agent] bdi').textContent(), target.agent.name);
        assert.match(await locate('[data-role-agent]').textContent(), /Docker Compose 2\.17\+ и Python 3\.11\+.*80 и 443/);
        assert.equal(await locate('[data-server-action=install],[data-server-action=move],[data-server-action=update]').count(), 0);
      }
      if (key === 'delivery-ready') {
        installed();
        target.agent = {name:'SUB-1', state:'ready'};
        await click('[data-server-action=""]');
        await show('[data-server-action=move]');
        assert.equal(await locate('[data-server-checks] li[data-state=ok]').count(),5);
        assert.equal(await locate('[data-check=external] time').getAttribute('datetime'), new Date(target.checked*1000).toISOString());
        assert.match(await locate('[data-delivery-inspect=main] + p').textContent(), /браузера и Happ/);
      }
      if (key === 'delivery-active') {
        Object.assign(target, {current:target.target, ready:false, healthy:false, checked:target.evaluated_at-660, checked_until:0});
        await click('[data-server-action=""]');
        await show('[data-server-checks][data-monitor=stale]');
        assert.match(await locate('[data-server-status]').textContent(), /Выдача активна/);
        assert.equal(await locate('[data-server-action=move]').count(),0);
        assert.equal(await locate('[data-server-action=rollback]').isEnabled(),true);
      }
      if (key === 'routes') await show('[data-routing-tab=manual]');
      if (key === 'geo') await click('[data-routing-tab=geo]');
      if (key === 'delivery') await click('[data-routing-tab=subscriptions]');
      await locate('html[data-axo-mode=' + theme + ']').waitFor({state: 'attached'});
      for (const width of [1440,1088,768,390,320]) {
        await page.setViewportSize({width, height: width === 1440 ? 960 : 830});
        await page.evaluate(async () => {await document.fonts.ready; window.scrollTo(0,0);});
        if (key === 'delivery-ready' || key === 'delivery-active')
          await locate('[data-server-checks]').evaluate(el => el.scrollIntoView({block:'center'}));
        await page.waitForTimeout(220);
        const label = key + '-' + theme + '-' + width;
        if ([1440,390,320].includes(width)) await capture(label);
        await layout(label);
        if (width === 320) {
          await button('Switch to English').click();
          await button('Переключить на русский').waitFor();
          await page.locator('html[lang=en]').waitFor({state:'attached'});
          await layout(label + '-en');
          await button('Переключить на русский').click();
          await button('Switch to English').waitFor();
        }
      }
    }
  }
  await page.setViewportSize({width: 1440, height: 960});
  await page.evaluate(() => localStorage.setItem('axo-new-mode','light'));
  const prompt = page.getByRole('dialog');
  const confirm = async name => {
    await prompt.getByRole('button', {name, exact:true}).click();
    await prompt.waitFor({state:'hidden'});
  };
  const active = () => page.evaluate(() => sessionStorage.getItem('axo.workspace'));
  const chooseOther = async () => {
    await click('[data-workspace-switch] button');
    await page.getByRole('option').filter({hasText:'Второй проект'}).click();
  };
  const dirty = () => page.evaluate(() =>
    !window.dispatchEvent(new Event('beforeunload', {cancelable: true})));
  const projectLink = '.core-nav nav a[href="/new/projects"]';
  async function stay(field, value) {
    assert.equal(await dirty(), true);
    await chooseOther();
    await confirm('Остаться');
    assert.equal(await active(), 'p');
    assert.equal(await field.inputValue(), value);
    await button('Switch to English').click();
    await button('Переключить на русский').waitFor();
    await click(projectLink);
    await confirm('Stay');
    await button('Переключить на русский').click();
    assert.equal(await field.inputValue(), value);
    assert.equal(await dirty(), true);
  }

  // The domain editor is a React form. Switching tabs should keep the same
  // draft and preview must submit exactly the values later confirmed.
  await go('routes');
  const domains = locate('textarea[aria-label="Direct домены"]');
  await click('details[data-kind=direct] summary');
  const example = 'domain:news.example.org';
  await domains.fill(example);
  await stay(domains, example);
  await click('[data-routing-tab=subscriptions]');
  await show('[data-delivery=off]');
  await click('[data-routing-tab=manual]');
  if (!await domains.isVisible()) await click('details[data-kind=direct] summary');
  assert.equal(await domains.inputValue(), example);
  const sent = [];
  const direct = async r => {
    const req = r.request(), path = new URL(req.url()).pathname;
    assert.equal(req.headers()['x-axottle-project'], 'p');
    if (path === geo + '/check') {
      const file = name => ({name, size:1024, sha256:'a'.repeat(64), codes:['ru','nl']});
      return r.fulfill({json:{tag:'202612010100', site:file('geosite.dat'), ip:file('geoip.dat')}});
    }
    if (req.method() === 'GET') return r.fulfill({json:fixtures[geo]});
    const body = req.postDataJSON();
    sent.push({method:req.method(),path,body});
    const current = fixtures[geo];
    const draft = {...current, settings:body.settings, profile:body.profile,
      policy:{...current.policy, ...body.settings.routes}};
    if (path === geo + '/preview')
      return r.fulfill({json:{...draft, templates:{current:false, total:3, changed:2}}});
    if (body.version !== current.version) return r.fulfill({status:409, json:{}});
    fixtures[geo] = {...draft, version:current.version + 1};
    return r.fulfill({json:fixtures[geo]});
  };
  await page.route(base + geo + '**', direct);
  await button('Предпросмотр').click();
  await prompt.waitFor();
  assert.equal(sent.length, 1);
  assert.deepEqual(sent[0].body.settings.routes.domains, [example]);
  assert.equal(sent[0].path, geo + '/preview');
  assert.equal(sent[0].method, 'POST');
  await confirm('Сохранить');
  await show('[data-routing][data-dirty=false]');
  assert.equal(await dirty(), false);
  assert.deepEqual(sent[1], {method:'PUT',path:geo,body:sent[0].body});
  await click('[data-routing-tab=geo]');
  await button('Проверить файлы').click();
  await show('[data-routing][data-dirty=true]');
  await capture('checked-release');
  await button('Отменить правки').click();
  await confirm('Сбросить');
  assert.equal(await dirty(), false);
  assert.equal(sent.length, 2);
  await click('[data-routing-tab=manual]');
  if (!await domains.isVisible()) await click('details[data-kind=direct] summary');
  await domains.fill('domain:draft.example.org');
  await button('Предпросмотр').click();
  await prompt.waitFor();
  fixtures[geo].version++;
  await confirm('Сохранить');
  await show('[data-routing-blocked=true]');
  await button('Сверить с сервером').click();
  await button('Загрузить с сервера').waitFor();
  assert.equal(await domains.inputValue(), 'domain:draft.example.org');
  assert.equal(await dirty(), true);
  await button('Загрузить с сервера').click();
  await confirm('Отмена');
  assert.equal(await dirty(), true);
  await button('Загрузить с сервера').click();
  await confirm('Сбросить');
  await show('[data-routing][data-dirty=false]');
  assert.equal(sent.length, 4);
  assert.deepEqual(sent[2].body, sent[3].body);
  await page.unroute(base + geo + '**', direct);
  const readOnly = {...fixtures[geo], manage:false};
  await page.route(base + geo, r => r.fulfill({json:readOnly}), {times:1});
  await go('routes');
  await show('[data-routing=readonly]');
  assert.equal(await button('Предпросмотр').count(),0);
  await page.route(base + geo, r => r.fulfill({status:403,json:{}}), {times:1});
  await go('routes');
  await show('[data-routing=denied]');
  assert.equal(await domains.count(),0);

  // Keep the original SSH installation path and switch to agent delivery without losing the draft.
  target = stagedServer();
  await go('subscription');
  const brand = locate('axottle-subpage input[name=brand]');
  const updated = 'Север — новый проект';
  await brand.fill(updated);
  const sample = locate('[data-primary-preview] iframe').contentFrame();
  await sample.getByText(updated, {exact:true}).first().waitFor();
  await click('axottle-subpage [data-block="0"] summary');
  await locate('axottle-subpage [data-accent] input[type=color]').fill('#ffcc77');
  await locate('axottle-subpage [data-block="0"] input[type=text]').first().fill('Установите приложение');
  await sample.locator('.guide-steps h3').filter({hasText:'Установите приложение'}).waitFor();
  assert.equal(await sample.locator('.connect .primary').evaluate(el=>getComputedStyle(el).backgroundColor), 'rgb(255, 204, 119)');
  await locate('axottle-subpage [name=lang]').selectOption('en');
  await sample.locator('.guide-steps h3').filter({hasText:'Installation'}).waitFor();
  await click('[data-pane-button=agent]');
  await show('[data-agent-kind=draft]');
  assert.equal(await locate('[data-probe-source=file] button').count(),0);
  await click('[data-probe-action=assign]');
  await show('[data-probe-name]');
  const probeName = locate('[data-probe-name]');
  const probeSave = locate('[data-probe-save]');
  assert.match(await prompt.textContent(), /AXOTTLE_PROBE.*hwidDeviceLimit = 0.*External Squad/s);
  for (const width of [320,1440]) {
    await page.setViewportSize({width,height:width===320 ? 830 : 960});
    const label = 'delivery-probe-' + width;
    await checkActions(page, label, 'dialog.probe-dialog');
    await capture(label);
  }
  await probeName.fill('fixture_probe');
  assert.ok(await probeSave.isDisabled());
  await locate('[data-probe-dedicated]').check();
  assert.ok(await probeSave.isEnabled());
  // Simulate the periodic refresh while the native dialog is on top.
  const originalField = await probeName.elementHandle();
  await locate('axottle-subpage').evaluate(el => el.loadAgent());
  assert.ok(await originalField.evaluate(el => el.isConnected && document.querySelector('[data-probe-name]') === el));
  assert.equal(await probeName.inputValue(), 'fixture_probe');
  assert.ok(await probeSave.isEnabled());
  await probeSave.click();
  await show('[data-probe-action=clear]');
  assert.equal(await probeName.count(), 0);
  assert.doesNotMatch(await locate('axottle-subpage').innerHTML(), /fixture_probe/);
  await click('[data-probe-action=clear]');
  await prompt.waitFor();
  assert.match(await prompt.textContent(), /Отключить проверку ссылки.*подписка сохранятся/s);
  await confirm('Отключить проверку');
  await show('[data-probe-action=assign]');
  assert.deepEqual(probeWrites, ['assign','clear']);
  assert.equal(await locate('[data-agent-action=enable]').count(),1);
  await click('[data-agent-action=schedule]');
  await prompt.waitFor();
  assert.match(await prompt.textContent(),/second\.example\.org.*A и TXT.*один раз.*DNS и публикация/);
  await confirm('Подтвердить');
  await show('[data-agent-action=cancel]');
  assert.equal(await locate('[data-agent-action=prepare],[data-agent-action=schedule]').count(),0);
  assert.match(await locate('[data-agent-kind=draft]').textContent(),/Ожидаем DNS/);
  await layout('subscription-draft-scheduled');
  await capture('subscription-draft-scheduled');
  await click('[data-agent-action=cancel]');
  await confirm('Подтвердить');
  await show('[data-agent-action=schedule]');
  assert.deepEqual(draftWrites,['schedule','cancel']);
  await click('[data-pane-button=server]');
  await show('[data-installation=staged]');
  await click('[data-server-action=install]');
  await confirm('Запустить');
  await show('[data-installation=running]');
  assert.equal(await locate('[data-server-action=move],[data-server-action=install]').count(),0);
  await layout('subscription-install');
  await capture('subscription-install');
  await click('[data-pane-button=edit]');
  assert.equal(await brand.inputValue(),updated);
  target.installation = 'failed';
  await click('[data-pane-button=server]');
  await show('[data-installation=failed]');
  assert.equal(installs, 1);
  assert.equal(await locate('[data-server-action=move]').count(),0);
  target.installation = 'staged';
  await click('[data-server-action=""]');
  await show('[data-installation=staged]');
  const bindNode = async () => {
    await click('[data-binding-open]');
    await locate('[data-binding-token]').fill('page-test-fixture');
    await click('[data-binding-save=bind]');
    await prompt.waitFor();
    assert.equal(await prompt.getByRole('button',{name:'Привязать',exact:true}).isDisabled(),true);
    assert.ok(!(await prompt.textContent()).includes('page-test-fixture'));
    await prompt.locator('input').fill(target.domain);
    await confirm('Привязать');
    await show('[data-role-agent=ready]');
    assert.equal(await locate('[data-binding-token]').count(),0);
    assert.equal(installs,1);
  };
  await bindNode();
  await click('[data-binding-open]');
  await click('[data-binding-save=unbind]');
  await prompt.locator('input').fill(target.domain);
  await confirm('Отвязать');
  await show('[data-binding=closed]');
  assert.equal(await locate('[data-role-agent]').count(),0);
  await bindNode();
  assert.deepEqual(bindingWrites,['bind','unbind','bind']);
  await show('[data-role-agent=ready]');
  assert.equal(await locate('[data-server-action=install]').isEnabled(), true);
  await layout('subscription-agent-ready');
  await capture('subscription-agent-ready');
  await click('[data-server-action=install]');
  await prompt.waitFor();
  assert.match(await prompt.textContent(), /SUB-1 <Партнёр>.*192\.0\.2\.2.*DNS не изменится/);
  await confirm('Запустить');
  await show('[data-installation=running]');
  assert.equal(await locate('[data-server-action=install],[data-server-action=move]').count(),0);
  installed();
  await click('[data-server-action=""]');
  await show('[data-server-action=move]');
  assert.equal(await locate('[data-server-action=move]').isEnabled(), true);
  assert.equal(await locate('[data-server-action=update]').count(),0);
  // Expiry must not redraw or clear a binding form while its owner is typing.
  const agent = target.agent;
  delete target.agent;
  target.evaluated_at = target.checked_until - 3;
  await click('[data-server-action=""]');
  await show('[data-server-action=update]');
  assert.equal(await locate('[data-server-action=move]').isEnabled(), true);
  await click('[data-binding-open]');
  const credential = locate('[data-binding-token]');
  await credential.fill('page-test-fixture');
  await show('[data-server-checks][data-monitor=stale]');
  assert.equal(await locate('[data-server-action=move]').count(),0);
  assert.equal(await credential.evaluate(el => document.activeElement === el), true);
  assert.equal(await credential.inputValue(), 'page-test-fixture');
  assert.deepEqual(bindingWrites,['bind','unbind','bind']);
  await click('[data-binding-close]');
  assert.equal(await locate('[data-server-action=move]').count(),0);
  target.agent = agent;
  target.current = target.target;
  target.agent.state = 'offline';
  target.ready = false;
  await click('[data-server-action=""]');
  await show('[data-role-agent=offline]');
  assert.equal(await locate('[data-server-action=rollback]').isEnabled(), true);
  await click('[data-binding-open]');
  await show('[data-binding=active]');
  assert.equal(await locate('[data-binding-save],[data-binding-token]').count(),0);
  await click('[data-binding-close]');
  assert.equal(await locate('[data-server-action=rollback]').isEnabled(), true);
  // An existing SSH site can join Nodes without another role install or DNS switch.
  delete target.agent;
  installed();
  adoption = {state:'ready', name:'SUB-1', revision:'a'.repeat(64)};
  const adoptURL = base + server + '?view=adopt&connection_id=rw';
  let adoptions = 0;
  const adoptRequest = route => {
    const req = route.request();
    assert.equal(req.method(),'POST');
    assert.equal(req.headers()['x-axottle-project'],'p');
    assert.deepEqual(req.postDataJSON(), {
      revision:'a'.repeat(64), name:'SUB-1', ssh_user:'root', ssh_auth_mode:'key',
      ssh_password:'', ssh_private_key:'key-fixture',
    });
    adoptions++;
    adoption = {state:'incomplete', name:'SUB-1', node_id:'node-1', online:true, verify_revision:'b'.repeat(64)};
    return route.fulfill({status:202, json:{id:'node-1',recipe_id:'recipe-1',status:'running'}});
  };
  await page.route(adoptURL, adoptRequest);
  await click('[data-server-action=""]');
  await show('[data-adoption=ready] [data-adopt-open]');
  await page.setViewportSize({width:320,height:830});
  await layout('subscription-adopt-ready');
  await click('[data-adopt-open]');
  await show('dialog[data-adopt-dialog]');
  assert.equal(await locate('[data-adopt-name]').inputValue(),'SUB-1');
  assert.equal(await locate('[data-adopt-user]').inputValue(),'root');
  assert.equal(await locate('[data-adopt-mode]').inputValue(),'password');
  await locate('[data-adopt-password]').fill('discard-fixture');
  await locate('[data-adopt-mode]').selectOption('key');
  assert.equal(await locate('[data-adopt-password]').inputValue(),'');
  assert.ok(await locate('[data-adopt-submit]').isDisabled());
  await checkActions(page, 'subscription-adopt-key', 'dialog[data-adopt-dialog]');
  assert.ok(await prompt.evaluate(el => el.scrollWidth <= el.clientWidth + 1));
  await capture('subscription-adopt-key-320');
  await locate('[data-adopt-key]').fill('key-fixture');
  await click('[data-adopt-submit]');
  await show('[data-adoption=incomplete] [data-adopt-verify]');
  assert.equal(await locate('[data-adopt-dialog],[data-adopt-open]').count(),0);
  await layout('subscription-adopt-recheck');
  const verifyURL = base + server + '?view=verify&connection_id=rw';
  let verified = 0;
  await page.route(verifyURL, route => {
    const req = route.request();
    assert.equal(req.method(),'POST');
    assert.equal(req.headers()['x-axottle-project'],'p');
    assert.deepEqual(req.postDataJSON(), {revision:'b'.repeat(64)});
    verified++;
    adoption = {state:'linked', name:'SUB-1', node_id:'node-1', online:true};
    return route.fulfill({json:{ok:true}});
  });
  await click('[data-adopt-verify]');
  await show('[data-adoption=linked] a[data-adopt-link]');
  await page.unroute(verifyURL);
  assert.equal(verified,1);
  assert.equal(await locate('[data-adopt-dialog],[data-adopt-open]').count(),0);
  assert.match(await locate('[data-adoption=linked]').textContent(), /Агент на связи.*по SSH/s);
  assert.equal(adoptions,1);
  assert.equal(installs, 2);
  await layout('subscription-adopt-linked');
  const cardURL = base + '/new/nodes/node-1';
  assert.equal(await locate('[data-adopt-link]').getAttribute('href'), '/new/nodes/node-1');
  const card = route => route.fulfill({contentType:'text/html', body:'<h1>SUB-1</h1>'});
  await page.context().route(cardURL, card);
  const [nodeTab] = await Promise.all([page.context().waitForEvent('page', {timeout:5000}), click('[data-adopt-link]')]);
  assert.equal(await nodeTab.locator('h1').textContent(),'SUB-1');
  assert.equal(nodeTab.url(),cardURL);
  await nodeTab.close();
  await page.context().unroute(cardURL, card);
  await page.unroute(adoptURL, adoptRequest);
  await page.setViewportSize({width:1440,height:960});
  await page.unroute(bindingEndpoint,bindingRequest);
  await page.unroute(roleEndpoint, roleRequest);
  await click('[data-pane-button=edit]');
  assert.equal(await brand.inputValue(),updated);
  // A concurrent edit must not cause a second automatic write to Remnawave.
  await stay(brand, updated);
  await click('axottle-subpage [data-preview]');
  const frame = locate('axottle-subpage dialog[open] iframe');
  await frame.waitFor();
  assert.equal(await frame.getAttribute('sandbox'), 'allow-scripts');
  assert.equal(await frame.getAttribute('src'), '/axottle-assets/subscription-preview.html');
  assert.equal(await frame.getAttribute('srcdoc'), null);
  const preview = frame.contentFrame();
  await preview.locator('#horizon[aria-busy=false]').waitFor();
  assert.equal(await preview.locator('#brand').textContent(), updated);
  await click('axottle-subpage [data-width]');
  await capture('subscription-preview');
  await click('axottle-subpage [data-close]');
  assert.equal(await brand.inputValue(), updated);
  subscription = {...subscription, revision:'v2', settings:{...subscription.settings, title:'Версия с сервера'}};
  const save = async () => {
    await click('axottle-subpage [data-save]');
    await confirm('Сохранить страницу');
  };
  await save();
  await click('[data-check-version]');
  await show('[data-rebase]');
  await checkActions(page, 'subscription-conflict');
  await capture('subscription-conflict');
  await click('[data-rebase]');
  assert.equal(await brand.inputValue(), updated);
  assert.equal(await locate('axottle-subpage [name=title]').inputValue(), 'Версия с сервера');
  assert.deepEqual(revisions, ['v1']);
  await save();
  await show('axottle-subpage [data-changes][data-dirty=false]');
  assert.equal(await dirty(), false);
  assert.deepEqual(revisions, ['v1','v2']);
  assert.equal(subscription.settings.brand, updated);
  assert.equal(subscription.settings.apps.ios[0].blocks[0].color, '#ffcc77');

  // Follow the wizard handoff with the primary still active. The new site
  // has no DNS authority, even after it starts answering HTTPS.
  subNodes = [{connection_id:'rw',id:'sub1',name:'SUB-2'}];
  const siteURL = base + server + '**node_id=sub1';
  let bound = false, started = false;
  const site = async r => {
    const url = new URL(r.request().url());
    const response = {project_id:'p',connection_id:'rw',setup_node:'sub1'};
    const domain = 'standby.example.org';
    const scope = {domain,origin:bound?'11.22.33.44':'',target:'11.22.33.45',current:'',revision:'site-v1'};
    if (url.searchParams.get('view')==='binding') {
      if (r.request().method()==='POST') {
        assert.deepEqual(r.request().postDataJSON(), {domain,revision:'site-v1',action:'bind',node_id:'sub1',
          origin:'11.22.33.44',prefix:'sub',token:'page-test-fixture'});
        bound=true;
        return r.fulfill({json:{ok:true}});
      }
      return r.fulfill({json:{...response,binding:{...scope,setup_node:'sub1',node:subNodes[0],state:'ready',
        mode:'pending',has_token:false,panel_url:'https://panel.example.org'}}});
    }
    if (r.request().method()==='POST') {
      assert.deepEqual(r.request().postDataJSON(), {domain,revision:'site-v1',action:'install'});
      assert.ok(bound && !started);
      started=true;
    }
    return r.fulfill({json:{...response,can_bind:true,manage:bound,can_inspect:false,delivery:{domain,prefix:bound?'sub':'',check_only:false},
      server:bound?{...stagedServer(),...scope,origin_ready:false,agent:{name:'SUB-2',state:'ready'},installation:started?'running':'staged'}:null}});
  };
  await page.route(siteURL,site);
  await navigate(base + '/new/subscription-page/?pane=server&connection_id=rw&node_id=sub1');
  await show('[data-binding-open]');
  assert.equal(await locate('[data-sub-node]').inputValue(),'sub1');
  await click('[data-binding-open]');
  await show('[data-sub-origin]');
  for (const width of [320,390,1440]) {
    await page.setViewportSize({width,height:width===1440?960:844});
    await layout('subscription-handoff-'+width);
    await capture('subscription-handoff-'+width);
  }
  await locate('[data-sub-origin]').fill('11.22.33.44');
  await locate('[data-sub-prefix]').fill('sub');
  await locate('[data-binding-token]').fill('page-test-fixture');
  await click('[data-binding-save=bind]');
  await prompt.locator('input').fill('standby.example.org');
  await confirm('Привязать');
  await show('[data-server-action=install]');
  await click('[data-server-action=install]');
  await confirm('Запустить');
  await show('[data-installation=running]');
  assert.ok(started);
  assert.equal(await locate('[data-server-action=move],[data-server-action=rollback]').count(),0);
  await page.unroute(siteURL,site);
  subNodes = [];

  // Visual contract for owners. Keep the legacy checks above for projects
  // without the pool and verify geometry independently of the API mutations.
  const poolEndpoint = base + server + '?view=pool&connection_id=rw';
  let staged = false;
  const poolReply = async route => {
    if (route.request().method() === 'POST') {
      assert.deepEqual(route.request().postDataJSON(), {
        action:staged?'cancel_transfer':'move',domain:'test1.example.org',node_id:'sub1',revision:'7'.repeat(64),
      });
      staged = !staged;
      return route.fulfill({ json:{ ok:true } });
    }
    assert.equal(route.request().method(), 'GET');
    const stamp = new Date().toISOString();
    await route.fulfill({ json: {
      project_id:'p', connection_id:'rw', revision:'7'.repeat(64), gateway_ip:'192.0.2.9',
      nodes:[{id:'sub1',name:'SUB-1',ip:'192.0.2.1',domain:'main.example.org',online:true,ready:true,configured:true,
        services:{agent:'online',heartbeat_at:stamp,checked_at:stamp,subpage:'running',caddy:'running',gateway:'separate'}}],
      domains:[
        {domain:'main.example.org',ip:'192.0.2.1',kind:'main',node_id:'sub1',state:'ready'},
        {domain:'spare.example.org',ip:'192.0.2.1',kind:'free',node_id:'sub1',state:'ready',can_primary:true},
        {domain:'client.example.org',ip:'192.0.2.9',kind:'free',node_id:'gateway',state:'ready',can_partner:true,can_move:true},
        {domain:'test1.example.org',ip:'',kind:'legacy',node_id:'',state:'unknown',name:'Север',franchise_id:'zone',can_move:true,
          ...(staged ? {transferring:true,ip:'192.0.2.1',node_id:'sub1',state:'dns',txt:'axottle=fixture'} : {})},
      ],
    }});
  };
  await page.route(poolEndpoint, poolReply);
  enablePool = true;
  await page.evaluate(() => localStorage.setItem('axo-new-mode','dark'));
  await navigate(base + '/new/subscription-page/?pane=server&connection_id=rw');
  await show('[data-pool-servers]');
  const ownerPanel = locate('axottle-subpage');
  for (const width of [1440,320]) {
    await page.setViewportSize({width,height:960});
    for (const [pane,view] of [['server','servers'],['agent','domains'],['edit','editor']]) {
      await click('[data-pane-button='+pane+']');
      await show('[data-pool-'+view+']');
      await checkActions(page,'owner-'+view+'-'+width,'axottle-subpage [data-subpage]');
      const tabs = ownerPanel.locator('[data-pane-button] svg');
      assert.equal(await tabs.count(),3);
      if (pane==='edit') {
        await brand.fill('Север <live> & Co');
        await locate('[name=pool-primary]').selectOption('spare.example.org');
        assert.equal(await ownerPanel.locator('[name=brand]').count(),1);
        assert.equal(await ownerPanel.locator('[data-primary-sample]').innerText(),'Север <live> & Co');
        assert.equal(await ownerPanel.locator('.primary-address').innerText(),'spare.example.org');
        assert.equal(await ownerPanel.locator('[data-save]').isEnabled(),true);
        await sample.locator('#brand').filter({hasText:'Север <live> & Co'}).waitFor();
        const left=await ownerPanel.locator('.primary-config').boundingBox();
        const right=await ownerPanel.locator('[data-primary-preview]').boundingBox();
        assert.ok(width===320 ? right.y>=left.y+left.height+12 : right.x>=left.x+left.width+12,
          'The domain form and live subscription preview must have separate space');
        await checkActions(page,'owner-draft-'+width,'[data-pool-editor]');
      }
      await capture('owner-'+view+'-'+width);
    }
    await click('[data-pane-button=agent]');
    await click('[data-pane-button=edit]');
    assert.equal(await brand.inputValue(),'Север <live> & Co');
    await click('axottle-subpage [data-reset]');
    await confirm('Сбросить');
    assert.equal(await brand.inputValue(),updated);
    await sample.locator('#brand').filter({hasText:updated}).waitFor();
    await capture('owner-saved-'+width);
    await click('[data-pane-button=agent]');
    await click('[data-pool-command=transfer][data-value="test1.example.org"]');
    await show('[data-pool-form=move]');
    await show('[data-pool-setup-hint]');
    await locate('[name=pool-node]').selectOption('gateway');
    assert.equal(await locate('[data-pool-setup-hint]').isVisible(), false);
    await locate('[name=pool-node]').selectOption('sub1');
    await show('[data-pool-setup-hint]');
    await checkActions(page,'owner-move-'+width,'[data-pool-form=move]');
    await capture('owner-move-'+width);
    await click('[data-pool-form=move] [data-pool-command=domain]');
    await click('[data-pool-command=domains]');
    await click('[data-pool-command=domain][data-value="test1.example.org"]');
    const card = locate('[data-pool-domain="test1.example.org"]');
    await card.waitFor();
    assert.match(await card.innerText(),/Север/);
    assert.equal(await card.locator('[name=pool-node]').inputValue(),'sub1');
    assert.equal(await card.locator('[data-pool-command=move]').isEnabled(),true);
    await checkActions(page,'franchise-domain-'+width,'[data-pool-domain]');
    await capture('franchise-domain-'+width);
    await click('[data-pool-command=move]');
    await confirm('Подготовить перенос');
    await show('[data-pool-command=verify_txt]');
    assert.match(await card.innerText(),/_axottle.test1.example.org/);
    await click('[data-pool-command=cancel_transfer]');
    await confirm('Отменить перенос');
    await show('[data-pool-form=move]');
    assert.equal(staged,false);
    await click('[data-pool-command=domains]');
  }
  await page.evaluate(() => localStorage.setItem('axo-new-mode','light'));
  assert.deepEqual(revisions,['v1','v2']);
  await page.setViewportSize({width:1440,height:960});
  await page.unroute(poolEndpoint,poolReply);
  enablePool = false;

  // Check immediate revocation, conflict reconciliation and a delayed write.
  await go('status');
  const statusBrand = locate('axottle-statuspage [name=brand]');
  await statusBrand.fill(updated);
  await stay(statusBrand, updated);
  const edits = [];
  let release;
  const hold = new Promise(resolve => { release = resolve; });
  const onEdit = async r => {
    const req = r.request(), body = req.postDataJSON();
    assert.equal(req.method(),'PUT');
    assert.equal(req.headers()['x-axottle-project'],'p');
    edits.push(body.version);
    if (body.version !== fixtures[status].version) return r.fulfill({status:409,json:{}});
    await hold;
    fixtures[status] = {...fixtures[status], draft:body.draft, version:body.version + 1};
    return r.fulfill({json:fixtures[status]});
  };
  await page.route(base + '/api/v1/statuspage/draft', onEdit);
  fixtures[status].draft.brand = 'Изменено в другом окне';
  fixtures[status].version++;
  const submit = () => click('axottle-statuspage [data-form=draft] [type=submit]');
  await submit();
  await click('[data-action=check]');
  await show('[data-status-conflict]');
  await checkActions(page, 'status-conflict');
  await capture('status-conflict');
  await click('[data-action=keep]');
  assert.equal(await statusBrand.inputValue(), updated);
  assert.deepEqual(edits,[1]);
  await submit();
  await page.waitForFunction(() => document.querySelector('axottle-statuspage').saving);
  await click(projectLink);
  await prompt.waitFor();
  assert.equal(await prompt.getByRole('button',{name:'Уйти без сохранения'}).count(),0);
  await confirm('Остаться');
  release();
  await page.waitForFunction(() => !document.querySelector('axottle-statuspage').saving);
  assert.equal(await dirty(),false);
  assert.deepEqual(edits,[1,2]);
  await page.unroute(base + '/api/v1/statuspage/draft', onEdit);
  await page.route(base + status, r => r.fulfill({status:403, json:{}}), {times:1});
  await click('[data-action=reload]');
  await show('[data-status-editor=denied]');
  assert.equal(await statusBrand.count(), 0);
  await go('status');
  await statusBrand.fill('Локальный черновик');
  await chooseOther();
  await confirm('Уйти без сохранения');
  await show('axottle-statuspage[data-project=p2]');
  assert.equal(await active(), 'p2');
  assert.equal(await statusBrand.count(), 0);
  await page.unroute(base + server + '**view=agent',deliveryAgent);
  await page.unroute(probeEndpoint,probeRequest);
  await page.unroute(base + sub + '**', subRequest);
  Object.assign(fixtures, original);
}

module.exports = {editorScenarios, routingSnapshot, statusSnapshot};
