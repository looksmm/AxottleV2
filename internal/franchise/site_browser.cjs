'use strict';
const assert = require('node:assert/strict');
const { chromium } = require('playwright');
(async () => {
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage({
      viewport: { width: 390, height: 844 },
    });
    page.setDefaultTimeout(4000);
    const errors = [];
    page.on('pageerror', (e) => errors.push(e.message));
    await page.route('**/*', async (r) => {
      const url = new URL(r.request().url());
      if (!['one.example', 'two.example'].includes(url.host)) {
        errors.push('unexpected external request');
        return r.abort();
      }
      const response = await r.fetch({
        url: process.argv[2] + url.pathname,
        headers: {
          ...r.request().headers(),
          'X-Example-Host': url.host,
          accept: r.request().resourceType() === 'document' ? 'text/html' : '*/*',
        },
      });
      if (url.pathname === '/shop' && response.status() !== 200)
        console.error(response.status(), r.request().headers().origin);
      await r.fulfill({ response });
    });
    const capture = async (name) => {
      if (process.env.AXOTTLE_CAPTURE)
        await page.screenshot({
          path: process.env.AXOTTLE_CAPTURE + '/' + name + '.png',
          fullPage: true,
        });
    };
    for (const [host, key, brand] of [
      ['one.example', 'alpha', 'Nordline'],
      ['two.example', 'beta', 'Orbit'],
    ]) {
      if (host === 'two.example') await page.setViewportSize({ width: 1320, height: 940 });
      const url = 'https://' + host + '/' + key;
      assert.equal((await page.goto(url)).status(), 200);
      await page.locator('#horizon[aria-busy=false]').waitFor();
      assert.equal(await page.title(), brand + ' · Моя подписка');
      assert.equal(await page.locator('header .network').count(), 0);
      assert.match(await page.locator('[data-action=app-0]').innerText(), /INCY/);
      await page.locator('.qr svg').first().waitFor({ state: 'attached' });
      await capture(brand);
      await page.locator('[data-action=app-1]').click();
      assert.equal(await page.locator('[data-action=app-1]').getAttribute('aria-pressed'), 'true');
      assert(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth));
      assert.equal(await page.locator('a[href="#renew"]').count(), 0);
      await page.locator('button[type=button][data-action=renew]').first().click();
      await page.locator('select[name=provider]').waitFor();
      const shop = 'https://' + host + '/shop';
      const opened = page.waitForRequest(
        (r) => r.method() === 'POST' && r.postData()?.includes('action=open'),
      );
      await page.goto(shop + '#code=' + 'A'.repeat(80));
      await opened;
      await page.locator('select[name=provider]').waitFor();
      assert.equal(page.url(), shop);
      assert.equal(await page.locator('select[name=provider] option').count(), 3);
      assert.equal(await page.locator('input[name=code]:visible').count(), 0);
      assert.match(await page.locator('body').innerText(), /Для работы и поездок/);
      assert(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth));
      assert(
        await page
          .locator('.pay-help')
          .evaluate((a) => a.scrollWidth <= a.clientWidth && a.getBoundingClientRect().right <= innerWidth),
      );
      if (host === 'two.example') {
        await page.locator('[name=plan]').last().check();
        assert.equal(await page.locator('[name=plan]:checked').inputValue(), 'year');
      }
      await capture(brand + '-shop');
      await page.goto(url);
      await page.goto(shop + '#code=' + 'A'.repeat(80));
      await page.locator('select[name=provider]').waitFor();
      assert.equal(page.url(), shop);
    }
    assert.equal((await page.goto('https://one.example/beta')).status(), 404);
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
})().catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
