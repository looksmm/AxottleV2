const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const asset = (file) => fs.readFileSync(path.join(__dirname, 'web', file));
const when = '2026-12-15T22:32:00Z';
const day = (date, ok, failed, missing) => ({ date, ok, failed, missing });
const sample = {
  updated: when,
  since: '2026-12-12T22:32:00Z',
  detailed: true,
  settings: { period: 30 },
  items: [
    {
      key: 'NL',
      state: 'up',
      days: [
        day('2026-12-13', 1348, 0, 0),
        day('2026-12-14', 1433, 0, 7),
        day('2026-12-15', 1438, 0, 2),
        day('2026-12-16', 87, 0, 6),
      ],
    },
    {
      key: 'DE',
      state: 'up',
      days: [
        day('2026-12-13', 1348, 0, 0),
        day('2026-12-14', 1438, 0, 2),
        day('2026-12-15', 1084, 354, 2),
        day('2026-12-16', 87, 0, 6),
      ],
    },
    { key: 'PL', state: 'unknown', days: [day('2026-12-15', 50, 0, 50), day('2026-12-16', 0, 0, 93)] },
  ],
};

test(
  'Horizon reports current state separately from missing minutes and pre-launch dates',
  { skip: !process.env.AXOTTLE_TEST_BROWSER },
  async (t) => {
    const browser = await require('playwright').chromium.launch({ headless: true });
    t.after(() => browser.close());
    for (const width of [390, 1280]) {
      const page = await browser.newPage({
        viewport: { width, height: 900 },
        timezoneId: 'America/New_York',
      });
      const errors = [];
      page.on('pageerror', (e) => errors.push(e.message));
      let feed = sample;
      await page.route('https://status.invalid/**', (route) => {
        const name = new URL(route.request().url()).pathname.slice(1) || 'index.html';
        if (name === 'api/status')
          return route.fulfill({ json: feed, headers: { Date: new Date(when).toUTCString() } });
        if (name === 'style.css')
          return route.fulfill({
            contentType: 'text/css',
            body: Buffer.concat([asset('horizon.css'), Buffer.from('\n'), asset('style.css')]),
          });
        return route.fulfill({ path: path.join(__dirname, 'web', name) });
      });
      await page.goto('https://status.invalid/');
      const nl = page.locator('.line[data-pop="NL"]'),
        pl = page.locator('.line[data-pop="PL"]');
      await nl.waitFor({ timeout: 5000 });
      for (const period of [7, 30, 90]) {
        await page.locator('[data-period="' + period + '"]').click();
        assert.equal(await nl.locator('i').count(), 4);
        assert.equal(await nl.locator('.missing').count(), 0);
        assert.equal(await nl.locator('strong').innerText(), '100%');
        assert.equal(await nl.locator('.badge').innerText(), 'Работает');
        assert.equal(await page.locator('.line[data-pop="DE"] i.fail').count(), 1);
        assert.equal(await pl.locator('.before').count(), 2);
        assert.equal(await pl.locator('.missing').count(), 1);
        assert.equal(await pl.locator('rect').getAttribute('height'), '50%');
        assert.equal(await pl.locator('strong').innerText(), '—');
        assert.equal(await pl.locator('.badge').innerText(), 'Нет данных');
        assert.match(await page.locator('#range').innerText(), new RegExp('4 из ' + period));
        assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
      }
      await nl.click();
      assert.match(await page.locator('dialog').innerText(), /Пропущено — 15/);
      assert.match(await page.locator('dialog').innerText(), /Пропуски 2/);
      assert.ok(await page.locator('dialog').evaluate((n) => n.scrollWidth <= n.clientWidth));
      await page.keyboard.press('Escape');
      feed = {
        ...sample,
        items: [
          {
            key: 'NL',
            state: 'up',
            days: Array.from({ length: 90 }, (_, i) =>
              day(new Date(Date.UTC(2026, 11, 16 - i)).toISOString().slice(0, 10), 1100, 0, 0),
            ).reverse(),
          },
        ],
      };
      await page.reload();
      await nl.waitFor({ timeout: 5000 });
      for (const period of [7, 30, 90]) {
        await page.locator('[data-period="' + period + '"]').click();
        assert.equal(await nl.locator('i').count(), period);
        assert.equal(await page.locator('#range').isVisible(), false);
      }
      assert.deepEqual(errors, []);
      await page.close();
    }
  },
);
