'use strict';
const assert = require('node:assert/strict');
const { checkActions, checkSheet } = require('./action-layout.cjs');

function workspaces() {
  const title = ['Северная Европа', 'Команда поддержки', 'Тестовое окружение', 'Западный регион', 'Восточная Европа',
    'Личный кабинет', 'Нидерланды', 'Финляндия', 'Казахстан', 'Германия', 'Резервная площадка', 'ДлинноеНазваниеБезПробелов'.repeat(4)];
  const description = ['Управление подключениями и узлами в Хельсинки и Амстердаме.',
    'Отдельный проект для работы с обращениями клиентов.', 'Проверяем новые версии панели перед выпуском.', ''];
  const projects = title.map((name, i) => ({
    id: i === 0 ? 'p' : 'p' + i,
    name,
    description: description[i] || '',
    versioned: true,
    created_at: '2026-11-03T11:00:00Z',
    updated_at: '2026-12-20T14:43:15.135029Z',
    node_count: i === 0 ? 8 : i % 4,
  }));
  return {
    '/api/v1/projects': { projects },
    '/api/v1/workspace/checklist': { steps: [
      { id: 'connections', done: true }, { id: 'nodes', done: false },
      { id: 'flows', done: true }, { id: 'totp', done: false },
    ] },
  };
}

function workspaceScenarios(page, fixtures, owner) {
  const me = '/api/v1/auth/me';
  const directory = '/api/v1/projects';
  const checklist = '/api/v1/workspace/checklist';
  const locate = selector => page.locator(selector);
  const show = selector => locate(selector).waitFor();
  const click = selector => locate(selector).click();
  const trigger = '[data-workspace-switch] button';
  const picker = '[role=listbox]';
  const search = 'input[type=search][aria-label="Поиск проекта"]';
  const tile = id => '[data-projects] [data-project-id="' + id + '"]';
  const selected = id => tile(id) + '[data-current=true]';
  const action = id => '[data-action="' + id + '"]';
  const language = name => page.getByRole('button', { name, exact: true });
  const active = () => page.evaluate(() => sessionStorage.getItem('axo.workspace'));
  const closePicker = async () => {
    await page.keyboard.press('Escape');
    await locate(picker).waitFor({ state: 'hidden' });
    await page.waitForFunction(selector => document.activeElement === document.querySelector(selector), trigger);
  };

  function account(op) {
    fixtures[me] = { ...op, user: op, admin: op, authenticated: true };
  }

  async function layout(label, selector) {
    await checkActions(page, label, selector);
    const issues = await page.evaluate(selector => {
      const bad = [], buttons = [];
      const content = document.querySelector(selector);
      const root = content.matches('[role=listbox]') ? content.parentElement : content;
      if (document.documentElement.scrollWidth > innerWidth + 1) bad.push('page');
      const box = root.getBoundingClientRect();
      if (box.left < -1 || box.right > innerWidth + 1 || root.scrollWidth > root.clientWidth + 2)
        bad.push('container');
      if (content.matches('[role=listbox]') && (box.top < 0 || box.bottom > innerHeight + 1))
        bad.push('menu outside viewport');
      for (const text of root.querySelectorAll('nav [data-overview-action] > span')) {
        const height = text.getBoundingClientRect().height;
        if (height > parseFloat(getComputedStyle(text).lineHeight) + 1) bad.push('split shortcut ' + text.textContent);
      }
      for (const el of root.querySelectorAll('button,a,h1,h2,h3,p,dd,summary,[role=option]')) {
        const r = el.getBoundingClientRect();
        if (!r.width || !r.height || el.matches('[aria-hidden=true]')) continue;
        const id = (el.getAttribute('aria-label') || el.textContent).trim().slice(0,40);
        if (r.left < -1 || r.right > innerWidth + 1 || (el.clientWidth && el.scrollWidth > el.clientWidth + 2))
          bad.push(id + ' outside');
        if (el.matches('[role=option]') || !el.matches('button,a')) continue;
        for (const [other, rect] of buttons) {
          const gap = Math.max(r.left - rect.right, rect.left - r.right, r.top - rect.bottom, rect.top - r.bottom);
          if (gap < 7.8) bad.push([other, id, gap]);
        }
        buttons.push([id, r]);
      }
      return bad;
    }, selector);
    assert.deepEqual(issues, [], label);
  }

  async function screens(navigate, base, capture) {
    for (const [label, path, selector] of [
      ['overview', '/new/', '[data-overview-checklist=ready]'],
      ['projects', '/new/projects', '[data-projects=ready]'],
      ['picker', '/new/', '[data-overview-checklist=ready]'],
    ]) {
      for (const theme of ['light','dark']) {
        await page.evaluate(m => localStorage.setItem('axo-new-mode', m), theme);
        await navigate(base + path);
        await show(selector);
        await locate('html[data-axo-mode=' + theme + ']').waitFor({ state: 'attached' });
        await page.evaluate(() => document.fonts.ready);
        for (const width of [1440,390,320]) {
          const key = 'workspace-' + label + '-' + theme + '-' + width;
          const root = label === 'picker' ? picker : label === 'projects' ? '[data-projects]' : '[data-overview]';
          await page.setViewportSize({ width, height: width === 1440 ? 960 : 830 });
          await page.evaluate(() => window.scrollTo(0,0));
          if (label === 'picker') { await click(trigger); await show(picker); }
          await page.waitForTimeout(300);
          await layout(key, root);
          await capture(key);
          if (label === 'overview') {
            const speculative = await page.evaluate(() => performance.getEntriesByType('resource')
              .map(entry => new URL(entry.name))
              .filter(url => url.pathname.startsWith('/new/') && url.searchParams.has('_rsc'))
              .map(url => url.pathname));
            assert.deepEqual(speculative, [], key + ' fetched other sections before navigation');
          }
          if (label === 'overview' && width === 1440) {
            for (const sample of [1366,1280,1088,1024,768,600,540]) {
              await page.setViewportSize({ width: sample, height: 900 });
              await layout('overview ' + sample + ' ' + theme, root);
            }
          }
          if (label === 'picker') await closePicker();
          if (width !== 320) continue;
          await language('Switch to English').click();
          await language('Переключить на русский').waitFor();
          if (label === 'picker') {
            await click(trigger);
            await show('input[aria-label="Search projects"]');
            await page.waitForTimeout(300);
          }
          await layout(key + '-en', root);
          if (label === 'picker') await closePicker();
          await language('Переключить на русский').click();
          await language('Switch to English').waitFor();
        }
      }
    }
  }

  async function switchProject(capture) {
    const progress = () => locate('[data-overview-progress]').evaluate(el => [el.value,el.max]);
    assert.deepEqual(await progress(), [2,3]);
    await click(trigger);
    await locate(search).fill('нидерланды');
    await show('[role=option]:only-child');
    await page.keyboard.press('ArrowDown');
    await page.keyboard.press('Enter');
    await show('[data-overview][data-project-id=p6] [data-overview-checklist=ready]');
    assert.equal(await active(), 'p6');
    await click(trigger);
    await locate(search).fill('p1');
    const card = locate('[role=option]').filter({ hasText: 'Команда поддержки' });
    await card.click();
    await show('[data-overview][data-project-id=p1] [data-overview-step=nodes][data-exempt=true]');
    assert.equal(await active(), 'p1');
    assert.deepEqual(await progress(), [2,2]);
    await locate('[data-overview-checklist]').evaluate(el => el.scrollIntoView({ block: 'start' }));
    await capture('detail-overview');
    const project = fixtures[directory].projects[1];
    const reload = () => click('[data-overview-checklist] button');
    project.agentless_count = 0;
    await reload();
    await show('[data-overview-step=nodes][data-done=false]');
    assert.deepEqual(await progress(), [2,3]);
    project.agentless_count = 1;
    await reload();
    await show('[data-overview-step=nodes][data-exempt=true]');
    assert.deepEqual(await progress(), [2,2]);
  }

  async function editor(navigate, base, capture) {
    await navigate(base + '/new/projects');
    await show(selected('p'));
    const field = locate('[data-project-search]');
    await field.fill('поддержки');
    await show(tile('p1'));
    assert.equal(await locate('[data-projects] article').count(), 1);
    await click(action('clear'));
    await click(tile('p1') + ' ' + action('choose'));
    await show(selected('p1'));
    await click(tile('p') + ' ' + action('edit'));
    await locate('#project-name').fill('Новый Север');
    await click(action('cancel'));
    await checkSheet(page, 'project-discard');
    await click(action('resume'));
    assert.equal(await locate('#project-name').inputValue(), 'Новый Север');
    const original = fixtures[directory].projects[0];
    const current = { ...original, description: 'Коллега обновил описание проекта.', updated_at: '2026-12-20T15:00:00.680182Z' };
    const changes = [];
    let createCount = 0, failRead = false;
    const mock = async r => {
      const req = r.request();
      const path = new URL(req.url()).pathname;
      if (path === directory + '/p') {
        assert.equal(req.headers()['x-axottle-project'], 'p');
        if (req.method() === 'GET') return r.fulfill({ json: current });
        assert.equal(req.method(), 'PATCH');
        const body = req.postDataJSON();
        changes.push(body);
        if (body.expected_updated_at !== current.updated_at)
          return r.fulfill({ status: 409, json: { code: 'project.changed' } });
        const saved = { ...current, name: body.name, description: body.description, updated_at: '2026-12-20T16:30:00Z' };
        fixtures[directory].projects[0] = saved;
        return r.fulfill({ json: saved });
      }
      if (path !== directory) return r.fallback();
      if (req.method() === 'GET') {
        if (!failRead) return r.fallback();
        failRead = false;
        return r.fulfill({ status: 503, json: {} });
      }
      assert.equal(req.method(), 'POST');
      createCount++;
      const added = { ...original, ...req.postDataJSON(), id: 'new-id', node_count: 0 };
      fixtures[directory].projects.push(added);
      failRead = true;
      return r.fulfill({ json: added });
    };
    await page.route(base + directory + '**', mock);
    await click(action('save'));
    await show('[data-project-conflict]');
    await page.waitForTimeout(300);
    await layout('editor conflict 320', '[role=dialog]');
    await capture('detail-projects');
    assert.equal(await locate('#project-name').inputValue(), 'Новый Север');
    await click(action('rebase'));
    assert.equal(await locate('#project-description').inputValue(), current.description);
    await click(action('save'));
    await show('[data-project-notice=saved]');
    await show(selected('p1'));
    await locate(tile('p')).getByText('Новый Север', { exact: true }).waitFor();
    assert.deepEqual(changes.map(b => b.expected_updated_at), [original.updated_at, current.updated_at]);
    assert.equal(changes[1].description, current.description);
    await click(action('create'));
    await locate('#project-name').fill('Новый проект с проверкой');
    await page.waitForTimeout(300);
    await layout('editor creation 320', '[role=dialog]');
    await capture('detail-create');
    await click(action('save'));
    await show('[data-projects=error]');
    await click(action('retry'));
    await show(selected('new-id'));
    assert.equal(createCount, 1);
    await page.unroute(base + directory + '**', mock);
    await click(tile('p1') + ' ' + action('open'));
    await show('[data-overview=selected][data-project-id=p1] [data-overview-checklist=ready]');
  }

  async function states(navigate, base) {
    const saved = fixtures[directory];
    const member = { ...owner, is_bootstrap_superuser: false, permissions: ['settings.manage'] };
    account(member);
    await navigate(base + '/new/projects');
    await show('[data-projects=ready]');
    assert.equal(await locate(action('create')).count(), 0);
    await show(tile('p') + ' ' + action('edit'));
    account({ ...member, permissions: ['nodes.view'] });
    await click(action('refresh'));
    await locate(action('edit')).first().waitFor({ state: 'detached' });
    fixtures[directory] = { projects: [] };
    await navigate(base + '/new/projects');
    await show('[data-projects=denied]');
    account(owner);
    await navigate(base + '/new/');
    await show('[data-overview=empty]');
    await click('[data-overview-action=create]');
    await show('[data-projects=empty]');
    await click(action('create'));
    await locate('#project-name').fill('Черновик');
    await page.keyboard.press('Escape');
    await click(action('discard'));
    await locate('[data-project-dialog]').waitFor({ state: 'detached' });
    fixtures[directory] = saved;
    await page.route(base + checklist, r => r.fulfill({ status: 403, json: {} }), { times: 1 });
    await navigate(base + '/new/');
    await show('[data-overview-checklist=denied]');
    assert.equal(await locate('[data-overview-progress]').count(), 0);
    assert.equal(await locate('[data-overview-action=accounts]').count(), 0);
    await click('[data-overview-checklist] button');
    await show('[data-overview-checklist=ready]');
    // An updated assignment overrides an older directory response.
    account({ ...member, global_projects: false, project_ids: ['p1'], permissions: ['nodes.view'] });
    await navigate(base + '/new/projects');
    await show(selected('p1'));
    assert.equal(await locate('[data-projects] article').count(), 1);
    assert.equal(await active(), 'p1');

    // A project switch must leave a deep resource URL, even at mobile width.
    account(owner);
    await navigate(base + '/new/nodes/wl');
    await click(trigger);
    await locate(search).fill('Нидерланды');
    await click('[role=option]:only-child');
    await page.waitForURL(/\/new\/nodes\/?(#workspace-.*)?$/);
    await show('[data-workspace-switch][title="Нидерланды"]');
    assert.equal(await active(), 'p6');
    assert.equal(new URL(page.url()).hash, '');

    await page.route(base + directory, r => r.fulfill({ status: 503, json: {} }), { times: 1 });
    await navigate(base + '/new/projects');
    await show('[role=alert] button');
    assert.equal(await locate('[data-projects] article').count(), 0);
    await click('[role=alert] button');
    await show('[data-projects=ready]');
  }

  async function run(navigate, base, capture) {
    account(owner);
    Object.assign(fixtures, workspaces());
    fixtures[directory].projects[1].agentless_count = 1;
    const projectURL = base + directory + '/*';
    const readProject = r => {
      const id = new URL(r.request().url()).pathname.split('/').pop();
      assert.equal(r.request().method(), 'GET');
      assert.equal(r.request().headers()['x-axottle-project'], id);
      const project = fixtures[directory].projects.find(p => p.id === id);
      return r.fulfill({ status: project ? 200 : 403, json: project || {} });
    };
    await page.route(projectURL, readProject);
    await screens(navigate, base, capture);
    await switchProject(capture);
    await editor(navigate, base, capture);
    await states(navigate, base);
    await page.unroute(projectURL, readProject);
  }
  return { run };
}
module.exports = { workspaceScenarios };
