'use strict';
const assert = require('node:assert/strict');
const { checkActions } = require('./action-layout.cjs');

async function franchiseScenarios(page, fixtures, navigate, base, capture, controlGap, unavailable) {
  const prefix = '/api/v1/franchises';
  const hub = base + '/new/franchises';
  const button = (name, root = page) => root.getByRole('button', { name, exact: true });
  const section = page.locator('[data-franchises]');
  const payouts = section.locator('[data-payouts]');
  const tabs = {
    overview: 'Обзор',
    plans: 'Тарифы',
    merchants: 'Кассы',
    payouts: 'Выплаты',
    domain: 'Домен и сайт',
    telegram: 'Telegram',
    nodes: 'Ноды',
    history: 'История',
    design: 'Оформление',
  };

  await button('Оплачено', payouts).waitFor();
  await capture('payout-queue');
  unavailable('/api/v1/franchises/payouts');
  await button('Обновить заявки', payouts).click();
  await payouts.getByRole('alert').waitFor();
  assert.equal(await button('Оплачено', payouts).count(), 0);
  unavailable('');
  await button('Обновить заявки', payouts).click();
  await button('Оплачено', payouts).click();
  await button('Назад', payouts).click();
  assert.equal(fixtures['/api/v1/franchises/payouts'].State, 'reserved');
  await page.setViewportSize({ width: 320, height: 800 });
  await button('Оплачено', payouts).click();
  await button('Подтвердить оплату', payouts).scrollIntoViewIfNeeded();
  await payouts.evaluate((el) => el.scrollIntoView({ block: 'center' }));
  assert(await payouts.evaluate((n) => n.scrollWidth <= n.clientWidth + 1), 'payout confirmation at 320px');
  await controlGap(
    payouts.getByRole('group', { name: 'Статус выплаты' }).locator('button'),
    8,
    'Payout tabs',
  );
  await capture('payout-queue-mobile');
  await button('Подтвердить оплату', payouts).click();
  await payouts.getByText('Нет заявок на рассмотрении').waitFor();
  await button('Оплаченные', payouts).click();
  await payouts.getByText('@example_user').waitFor();
  await page.setViewportSize({ width: 1440, height: 960 });
  await section.locator('[data-service=studio]').waitFor();
  assert.equal(await button('Заявки на вывод').count(), 0);
  const next = { ...fixtures[prefix + '/payouts'], ID: 'p2', State: 'reserved', Reference: 'tg-second' };
  fixtures[prefix + '/payouts'] = next;
  const summary = fixtures[prefix + '/business'].summary;
  summary.Payouts = [next];
  summary.Balances[0] = { ...summary.Balances[0], Earned: 330500, Paid: 40000, Reserved: 40000 };
  await navigate();
  await button('Заявки на вывод').click();
  await button('Оплачено').waitFor();
  await page.waitForURL(/section=payouts/);
  await navigate();
  await button('Оплачено').waitFor();
  assert.equal(
    await page.getByRole('link', { name: '@example_user' }).getAttribute('href'),
    'https://t.me/example_user',
  );
  await page.setViewportSize({ width: 390, height: 844 });
  await button('Оплачено').scrollIntoViewIfNeeded();
  await capture('mobile-payout');
  await page.setViewportSize({ width: 1440, height: 960 });
  await button('Тарифы').click();
  await page.waitForURL(/section=plans/);
  await navigate();
  await page.locator('button[aria-pressed=true]').filter({ hasText: 'Тарифы' }).waitFor();
  await checkDiscount(section, capture);
  const cabinet = section.locator('[data-customer-cabinet]');
  const enabled = cabinet.getByRole('checkbox', { name: 'Единый кабинет на сайте' });
  await enabled.check();
  const packs = cabinet.getByRole('button', { name: 'Удалить пакет' });
  const initial = await packs.count();
  await button('Добавить пакет').click();
  await enabled.uncheck();
  await cabinet.locator('[aria-invalid=true]').first().waitFor();
  await checkActions(page, 'franchise-cabinet-invalid', '[data-customer-cabinet]');
  assert.equal(await packs.count(), initial + 1);
  await packs.last().click();
  assert.equal(await packs.count(), initial);
  // At the configured 400 ₽ floor five default packs and the seat price
  // are also invalid. Keep them editable while the cabinet is switched off.
  assert.equal(await cabinet.locator('[aria-invalid=true]').count(), 6);
  const floor = section.getByLabel('Мин. цена, ₽');
  await floor.fill('20');
  await floor.blur();
  assert.equal(await cabinet.locator('[aria-invalid=true]').count(), 0);
  assert.equal(await packs.count(), initial);
  page.once('dialog', (d) => d.accept());
  await button('Все франшизы').click();
  await button('Открыть').waitFor();
  await page.waitForURL((url) => !url.searchParams.has('franchise'));
  await navigate();
  await button('Открыть').waitFor();
  assert(!new URL(page.url()).searchParams.has('franchise'));
  const original = fixtures['/api/v1/franchises'];
  fixtures['/api/v1/franchises'] = { ...original, items: [] };
  await navigate(base + '/new/franchises?franchise=studio&section=payouts');
  await page.waitForURL((url) => !url.searchParams.has('franchise'));
  assert.equal(await button('Оплачено').count(), 0);
  fixtures['/api/v1/franchises'] = original;
  await navigate();
  await button('Открыть').waitFor();
  await checkDirectory(page, fixtures, navigate, hub, capture);
  await checkRecovery(page, fixtures, navigate, hub, capture, unavailable);
  await checkConnections(page, fixtures, navigate, hub, capture);
  for (const theme of ['light', 'dark']) {
    await page.evaluate((m) => localStorage.setItem('axo-new-mode', m), theme);
    fixtures[prefix].now = fixtures[prefix].items[0].Last = new Date().toISOString();
    // In-flight reads are aborted on permission loss and tab changes.
    // Wait for the new directory's controls instead of a network idle event
    // on the previous document.
    await page.goto(hub);
    await page.locator('html[data-axo-mode=' + theme + ']').waitFor({ state: 'attached' });
    await button('Оплачено', payouts).waitFor();
    await button('Заявки на вывод').waitFor();
    for (const [key, label] of Object.entries({ directory: '', queue: '', ...tabs })) {
      if (key === 'queue') await button('Оплачено', payouts).click();
      if (key === 'overview') {
        await button('Назад', payouts).click();
        await button('Открыть').click();
      }
      if (label) {
        await button(label).click();
        await page.waitForURL(new RegExp('section=' + key));
      }
      if (key === 'domain') {
        const iframe = section.locator('iframe[title="Предпросмотр страницы подписки"]');
        assert.equal(await iframe.getAttribute('sandbox'), 'allow-scripts');
        const preview = iframe.contentFrame();
        await preview.locator('#horizon[aria-busy=false]').waitFor();
        assert.equal(await preview.locator('#brand').textContent(), 'Nordline');
      }
      if (label)
        await section.locator('button[aria-pressed=true]').filter({ hasText: label }).first().waitFor();
      for (const width of [1440, 1088, 768, 390, 320]) {
        await page.setViewportSize({ width, height: width === 1440 ? 960 : 844 });
        await page.evaluate(async () => {
          await document.fonts.ready;
          window.scrollTo(0, 0);
        });
        if (key === 'queue')
          await button('Подтвердить оплату', payouts).evaluate((n) =>
            n.scrollIntoView({ block: 'center' }),
          );
        if (label) await button(label).evaluate((n) => n.scrollIntoView({ block: 'start' }));
        const tag = key + '-' + theme + '-' + width;
        await checkLayout(section, tag);
        if ([1440, 390, 320].includes(width)) await capture(tag);
        if (width === 320 || width === 768) {
          if (width === 320 && key === 'design')
            await controlGap(
              section.locator(
                '[aria-label="Увеличить · Главное меню"], [aria-label="Скачать · Главное меню"]',
              ),
              8,
              'Preview and download',
            );
          await button('Switch to English').click();
          await page.locator('html[lang=en]').waitFor({ state: 'attached' });
          await checkLayout(section, tag + '-en');
          await button('Переключить на русский').click();
          await page.locator('html[lang=ru]').waitFor({ state: 'attached' });
        }
      }
    }
  }
  await page.setViewportSize({ width: 1440, height: 960 });
  await checkBrandFonts(page, section, capture);
  page.once('dialog', (d) => d.accept());
  await button('Все франшизы').click();
  await button('Открыть').waitFor();
  await page.evaluate(() => localStorage.setItem('axo-new-mode', 'light'));
  await page.goto(hub);
  await button('Заявки на вывод').waitFor();
}

async function checkBrandFonts(page, section, capture) {
  const editor = section.locator('[data-franchise-art]');
  const initial = editor.getByLabel('Буква', { exact: true });
  const links = editor.getByRole('button', { name: 'Скачать · Значок', exact: true });
  const fonts = ['', 'rubik', 'unbounded', 'lobster'];
  const icons = new Set();
  for (const letter of ['H', 'Ж']) {
    await initial.fill(letter);
    const previews = new Set();
    for (const font of fonts) {
      const sample = editor.locator('button[data-mark-font="' + font + '"]');
      await sample.click();
      await editor.locator('button[data-mark-font="' + font + '"][aria-pressed=true]').waitFor();
      const preview = await editor.locator('canvas[data-art=icon]').evaluate(async (canvas) => {
        await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
        return canvas.toDataURL();
      });
      previews.add(preview);
      if (letter !== 'H') continue;
      const [download] = await Promise.all([page.waitForEvent('download'), links.click()]);
      assert.equal(download.suggestedFilename(), 'icon.ico');
      const ico = await require('node:fs/promises').readFile(await download.path());
      assert.deepEqual([...ico.subarray(0, 6)], [0, 0, 1, 0, 4, 0]);
      let end = 6 + 4 * 16;
      for (const [i, size] of [16, 32, 48, 256].entries()) {
        const entry = 6 + 16 * i;
        const offset = ico.readUInt32LE(entry + 12);
        assert.equal(offset, end);
        assert.equal(ico[entry] || 256, size);
        assert.equal(ico[entry + 1] || 256, size);
        assert.equal(ico.readUInt32BE(offset), 0x89504e47);
        assert.equal(ico.readUInt32BE(offset + 16), size);
        assert.equal(ico.readUInt32BE(offset + 20), size);
        end += ico.readUInt32LE(entry + 8);
        if (size === 256) icons.add(ico.subarray(offset, end).toString('base64'));
      }
      assert.equal(end, ico.length);
    }
    assert.equal(previews.size, fonts.length, letter + ' must change with the selected typeface');
  }
  assert.equal(icons.size, fonts.length, 'ICO exports must use the chosen H outline');
  await editor.getByRole('group', { name: 'Шрифт значка' }).evaluate((e) =>
    e.scrollIntoView({ block: 'center' }),
  );
  await capture('brand-fonts');
}

async function checkDiscount(section, capture) {
  const box = section.locator('[data-promo-example]');
  const field = box.locator('input');
  const check = async (customer, partner) => {
    for (const [key, expected] of Object.entries({ paid: customer, partner, platform: 500 })) {
      const value = await box.locator('[data-share=' + key + '] b').innerText();
      assert.equal(Number(value.replace(/[^\d]/g, '')), expected, key + ' · ' + value);
    }
  };
  await check(900, 400);
  await box.evaluate((el) => el.scrollIntoView({ block: 'center' }));
  await capture('commission');
  await field.fill('15');
  await check(850, 350);
  await field.fill('16');
  await box.getByText('Скидка выше установленного потолка.').waitFor();
  assert.equal(await box.locator('[data-share]').count(), 0);
  await capture('discount-limit');
  await box.getByRole('button', { name: 'Вернуть условия промокода' }).click();
  await check(900, 400);
  assert.equal(await section.getAttribute('data-franchise-dirty'), 'false');
}

async function checkDirectory(page, fixtures, navigate, hub, capture) {
  const root = '/api/v1/franchises';
  const original = fixtures[root];
  const sample = original.items[0];
  const delay = Date.now() - 600000;
  const items = Array.from({ length: 24 }, (_, i) => ({
    ...sample,
    ID: i ? 'test' + i : sample.ID,
    Username: i ? 'studio_' + i : sample.Username,
    Last: new Date(delay - (i === 1 ? 150000 : 0)).toISOString(),
    Draft: { ...sample.Draft, Name: i ? 'Магазин ' + i : sample.Draft.Name },
  }));
  const requests = [];
  const count = (request) => {
    const path = new URL(request.url()).pathname;
    if (path.startsWith(root + '/')) requests.push(path.slice(root.length + 1));
  };
  // Don't attribute a late read from the previous directory to the new one.
  await page.waitForLoadState('networkidle');
  page.on('request', count);
  try {
    fixtures[root] = { ...original, items, now: new Date(delay).toISOString() };
    await navigate(hub);
    const rows = page.locator('[data-service]');
    const search = page.getByRole('textbox', { name: 'Поиск по франшизам' });
    await page.locator('[data-service=studio] [data-bot-state=online]').waitFor();
    await page.locator('[data-service=test1] [data-bot-state=stale]').waitFor();
    await page.getByRole('button', { name: 'Заявки на вывод', exact: true }).waitFor();
    assert.equal(await rows.count(), 24);
    await search.fill('@studio_23');
    assert.equal(await rows.count(), 1);
    assert.equal(await rows.first().getAttribute('data-service'), 'test23');
    await search.fill('неизвестный бот');
    await page.getByRole('button', { name: 'Сбросить поиск' }).click();
    assert.equal(await rows.count(), 24);
    await capture('services');
    assert.equal(requests.filter((path) => path === 'overview').length, 1);
    assert.equal(requests.filter((path) => path === 'business').length, 0);
    requests.length = 0;
    fixtures[root] = { ...original, canBill: false };
    await navigate(hub + '?franchise=studio&section=payouts');
    await page.locator('[data-franchise-section=overview]').waitFor();
    await page.waitForURL(/section=overview/);
    await page.waitForLoadState('networkidle');
    assert.equal(await page.locator('[data-payouts],[data-franchise-finance]').count(), 0);
    assert(!requests.some((r) => ['business', 'payouts', 'overview'].includes(r)), requests.join(', '));
  } finally {
    fixtures[root] = original;
    page.off('request', count);
  }
}

async function checkLayout(section, label) {
  await checkActions(section.page(), 'franchise-' + label, '[data-franchises]');
  const issues = await section.evaluate(async (root) => {
    await document.fonts.ready;
    await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    const results = [];
    if (document.documentElement.scrollWidth > innerWidth + 1)
      results.push('document ' + document.documentElement.scrollWidth);
    const buttons = Array.from(
      root.querySelectorAll('button,a[href],input:not([type=hidden]),textarea,select'),
    )
      .filter(
        (el) =>
          el.offsetWidth && el.offsetHeight && el.checkVisibility() && getComputedStyle(el).opacity !== '0',
      )
      .map((el) => ({
        el,
        box: el.getBoundingClientRect(),
        name: el.innerText?.trim().slice(0, 30) || el.getAttribute('aria-label') || el.tagName,
      }));
    for (let i = 0; i < buttons.length; i++) {
      const { el, box, name } = buttons[i];
      if (
        el.tagName === 'BUTTON' &&
        el.scrollWidth > el.clientWidth + 2 &&
        getComputedStyle(el).overflowX === 'visible'
      )
        results.push(name + ' overflows');
      if (box.left < -1 || box.right > innerWidth + 1) results.push(name + ' outside viewport');
      for (const b of buttons.slice(i + 1)) {
        const dx = Math.max(box.left - b.box.right, b.box.left - box.right);
        const dy = Math.max(box.top - b.box.bottom, b.box.top - box.bottom);
        if (dx < -1 && dy < -1 && !el.contains(b.el) && !b.el.contains(el))
          results.push(name + ' overlaps ' + b.name);
        if (
          dx < 7.9 &&
          dy < 7.9 &&
          el.parentElement === b.el.parentElement &&
          el.tagName === 'BUTTON' &&
          b.el.tagName === 'BUTTON'
        )
          results.push(name + ' too close to ' + b.name + ' ' + Math.max(dx, dy));
      }
    }
    return results.slice(0, 10);
  });
  assert.deepEqual(issues, [], label);
}

async function checkConnections(page, fixtures, navigate, hub, capture) {
  const root = '/api/v1/franchises';
  const original = fixtures[root];
  const business = fixtures[root + '/business'];
  const item = original.items[0];
  const section = page.locator('[data-franchises]');
  const check = (name) => section.locator('[data-connection-check=' + name + ']');
  const result = (name, state) =>
    section.locator('[data-connection-result=' + name + '][data-result=' + state + ']');
  const merchant = section.locator('[data-register=rollypay]');
  const save = merchant.getByRole('button', { name: 'Сохранить кассу' });
  const test = '**' + root + '/*-check';
  const write = '**' + root + '/merchant';
  let response = 'ok', probes = 0, writes = 0;
  const onCheck = async (route) => {
    probes++;
    const req = route.request();
    const bot = req.url().endsWith('/bot-check');
    const provider = bot ? 'telegram' : 'rollypay';
    const current = fixtures[root].items[0];
    assert.equal(req.method(), 'POST');
    assert.equal(req.headers()['x-axottle-project'], 'p');
    const body = req.postDataJSON();
    assert(!('Token' in body));
    assert.deepEqual(body, {
      Project: 'p', ID: item.ID, Revision: current.Revision,
      ...(bot ? {} : { Provider: provider }),
    });
    if (response === 'denied') return route.fulfill({ status: 403, json: {} });
    if (response === 'error') {
      return route.fulfill({
        status: 422,
        json: { error: 'private-test-response', reason: bot ? 'bot_webhook' : 'merchant_denied' },
      });
    }
    return route.fulfill({
      json: {
        project: 'p', canBill: true, accepted: true, ID: item.ID,
        Revision: current.Revision, Provider: response === 'foreign' ? 'other' : provider,
        checked_at: new Date().toISOString(),
      },
    });
  };
  const onWrite = async (route) => {
    writes++;
    const { Provider, Shop, Enabled, Token, Revision } = route.request().postDataJSON();
    assert(Provider === 'rollypay' && Shop === '' && Enabled === false && Revision === item.Revision);
    assert(Token === 'dummy-sandbox-key');
    fixtures[root] = { ...original, items: [{...item, Revision: Revision + 1 }] };
    fixtures[root + '/business'] = {
      ...business, summary: { ...business.summary, Merchants: [{Provider, Shop, Enabled}] },
    };
    return route.fulfill({ json: { project: 'p', canBill: true, accepted: true } });
  };
  await page.route(test, onCheck);
  await page.route(write, onWrite);
  try {
    await navigate(hub + '?franchise=studio&section=merchants');
    await page.setViewportSize({ width: 320, height: 844 });
    const field = merchant.locator('input[name=token]');
    await field.fill('short');
    assert(await save.isDisabled());
    await field.fill('dummy-sandbox-key');
    await save.click();
    await check('rollypay').waitFor();
    assert.equal(writes, 1);
    assert.equal(await field.inputValue(), '');
    assert(!(await page.content()).includes('dummy-sandbox-key'));
    assert.equal(await merchant.getAttribute('data-key-state'), 'disabled');
    await check('rollypay').evaluate((button) => { button.click(); button.click(); });
    await result('rollypay', 'ok').waitFor();
    assert.equal(probes, 1);
    assert.equal(await merchant.getAttribute('data-key-state'), 'disabled');
    await checkLayout(section, 'provider-checked-320');
    await capture('provider-checked-320');
    await merchant.getByRole('checkbox').check();
    assert(await check('rollypay').isDisabled());
    assert.equal(await result('rollypay', 'ok').count(), 0);
    await merchant.getByRole('button', { name: 'Сбросить' }).click();
    response = 'error';
    await check('rollypay').click();
    const failed = result('rollypay', 'error');
    await failed.waitFor();
    assert.match(await failed.innerText(), /Касса не подтвердила доступ/);
    assert(!(await page.content()).includes('private-test-response'));
    await checkLayout(section, 'provider-denied-320');
    await section.getByRole('button', { name: 'Telegram', exact: true }).click();
    await check('telegram').click();
    const botError = result('telegram', 'error');
    await botError.waitFor();
    assert.match(await botError.innerText(), /webhook/);
    assert(!(await page.content()).includes('private-test-response'));
    await checkLayout(section, 'bot-webhook-320');
    await capture('bot-webhook-320');
    response = 'ok';
    await check('telegram').click();
    await result('telegram', 'ok').waitFor();
    response = 'foreign';
    await check('telegram').click();
    await botError.waitFor();
    assert.equal(await result('telegram', 'ok').count(), 0);
    response = 'denied';
    await check('telegram').click();
    await page.locator('[data-franchise-section=denied]').waitFor();
    assert.equal(await check('telegram').count(), 0);
    assert.equal(probes, 6);
  } finally {
    fixtures[root] = original;
    fixtures[root + '/business'] = business;
    await page.unroute(test, onCheck);
    await page.unroute(write, onWrite);
    await page.setViewportSize({ width: 1440, height: 960 });
  }
}

async function checkRecovery(page, fixtures, navigate, hub, capture, unavailable) {
  const root = '/api/v1/franchises';
  const original = fixtures[root];
  const saved = fixtures[root + '/payouts'];
  const section = page.locator('[data-franchises]');
  const inbox = section.locator('[data-payouts]');
  const button = (name) => section.getByRole('button', { name, exact: true });
  const name = section.locator('input[name=franchiseName]');
  const save = '**/api/v1/franchises/save';
  const writes = [];
  const onSave = async (route) => {
    writes.push(route.request().postDataJSON());
    return route.fulfill({ status: 409, json: { error: 'Concurrent edit' } });
  };
  await page.route(save, onSave);
  try {
    unavailable(root + '/overview');
    await navigate(hub);
    await button('Повторить').waitFor();
    await inbox.locator('[data-action=settle]').waitFor();
    assert.equal(await button('Заявки на вывод').count(), 0);
    unavailable('');
    await button('Повторить').click();
    await button('Заявки на вывод').waitFor();

    // A changed Telegram contact invalidates the operator's confirmation.
    await inbox.locator('[data-action=settle]').click();
    fixtures[root + '/payouts'] = { ...saved, Contact: '@other_partner' };
    await inbox.locator('[data-action=confirm]').click();
    await inbox.locator('a[href="https://t.me/other_partner"]').waitFor();
    await inbox.getByRole('alert').waitFor();
    assert.equal(fixtures[root + '/payouts'].State, 'reserved');
    await checkActions(page, 'franchise-payout-changed', '[data-franchises]');
    await capture('payout-changed');
    fixtures[root + '/payouts'] = saved;
    await button('Открыть').click();
    await name.fill('Новый черновик');
    await button('Тарифы').click();
    await button('Обзор').click();
    assert.equal(await name.inputValue(), 'Новый черновик');

    const item = original.items[0];
    const changed = {
      ...item,
      Revision: item.Revision + 1,
      Draft: { ...item.Draft, Name: 'Другая редакция' },
    };
    fixtures[root] = { ...original, items: [changed] };
    const response = page.waitForResponse((r) => r.url().endsWith('/franchises/save'));
    await button('Сохранить черновик').click();
    assert.equal((await response).status(), 409);
    await section.getByRole('alert').first().waitFor();
    assert.equal(writes.length, 1);
    assert.equal(writes[0].Revision, item.Revision);
    assert.equal(writes[0].Draft.Name, 'Новый черновик');
    assert.equal(await name.inputValue(), 'Новый черновик');
    await checkActions(page, 'franchise-draft-changed', '[data-franchises]');
    await capture('draft-changed');
    const reload = async (accept) => {
      const handled = page.waitForEvent('dialog').then(async (d) => {
        assert.equal(d.type(), 'confirm');
        await (accept ? d.accept() : d.dismiss());
      });
      await Promise.all([handled, button('Обновить').click()]);
    };
    await reload(false);
    assert.equal(await name.inputValue(), 'Новый черновик');
    await reload(true);
    await page.waitForFunction(
      () => document.querySelector('[name=franchiseName]')?.value === 'Другая редакция',
    );
    assert.equal(writes.length, 1);

    // Polling must refresh bot metadata without fetching every draft,
    // replacing local changes or allowing edits after access was revoked.
    await name.fill('Локальные правки');
    await page.waitForLoadState('networkidle');
    const wake = async () => {
      const updated = page.waitForResponse((r) => r.url().endsWith('/franchises/status'), {
        timeout: 5000,
      });
      await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
      await updated;
    };
    fixtures[root] = { ...original, items: [{ ...changed, Fault: 'worker offline' }] };
    await wake();
    await section.locator('[data-bot-state=fault]').first().waitFor();
    assert.equal(await name.inputValue(), 'Локальные правки');
    fixtures[root] = { ...original, canBill: false, items: [changed] };
    await wake();
    await page.locator('[data-franchise-section=denied]').waitFor();
    assert.equal(await name.count(), 0);
    assert.equal(await button('Сохранить черновик').count(), 0);
    assert.equal(writes.length, 1);
  } finally {
    unavailable('');
    fixtures[root] = original;
    fixtures[root + '/payouts'] = saved;
    await page.unroute(save, onSave);
  }
}

module.exports = { franchiseScenarios };
