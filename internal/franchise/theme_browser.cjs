'use strict';
const assert = require('node:assert/strict');
const { chromium } = require('playwright');

(async () => {
  const browser = await chromium.launch();
  try {
    const origin = process.argv[2];
    const page = await browser.newPage({ viewport: { width: 390, height: 844 } });
    page.setDefaultTimeout(6000);
    const errors = [];
    page.on('pageerror', e => errors.push(e.message));
    await page.route('**/*', route =>
      new URL(route.request().url()).origin === origin ? route.continue() : route.abort(),
    );
    // The preview has an opaque origin. Compare a downsampled canvas from
    // inside each document without relaxing its sandbox or script policy.
    const picture = async locator => locator.evaluate(canvas => {
      const small = document.createElement('canvas');
      small.width = 118;
      small.height = 53;
      small.getContext('2d').drawImage(canvas, 0, 0, small.width, small.height);
      return small.toDataURL();
    });
    const check = async (container, expected) => {
      const sky = container.locator('canvas#sky[width="3040"][height="1212"]');
      assert.equal(await sky.evaluate(el => getComputedStyle(el).filter), 'none');
      assert.ok(await picture(sky) === expected, 'background differs from editor');
    };
    const seen = new Set();
    for (const theme of ['horizon', 'north', 'forma', 'orbit']) {
      await page.goto(origin + '/cabinet?theme=' + theme);
      await page.getByText('Активна до', { exact: false }).waitFor();
      const reference = await page.evaluate(async key => {
        const { themes, landscape } = await import('/assets/franchise/renderer.js');
        const image = landscape(themes[key], 6);
        const small = document.createElement('canvas');
        small.width = 118;
        small.height = 53;
        small.getContext('2d').drawImage(image, 0, 0, small.width, small.height);
        return small.toDataURL();
      }, theme);
      seen.add(reference);
      await check(page, reference);
      assert.equal(await page.locator('body').evaluate(el => el.style.getPropertyValue('--blue')), '#ff0000');
      if (process.env.AXOTTLE_CAPTURE)
        await page.screenshot({path: process.env.AXOTTLE_CAPTURE + '/' + theme + '.png'});
      if (theme === 'orbit') {
        for (const path of ['/sample?theme=orbit', '/shop?theme=orbit']) {
          await page.goto(origin + path);
          await check(page, reference);
        }
        await page.goto(origin + '/preview');
        await check(page.frameLocator('iframe'), reference);
      }
    }
    assert.equal(seen.size, 4);
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
})().catch(err => { console.error(err); process.exitCode = 1; });
