'use strict';
const assert = require('node:assert/strict');
const { checkActions } = require('./action-layout.cjs');

function panelLayout(page, capture, prefix) {
  const locate = selector => page.locator(selector).first();
  const btn = name => page.getByRole('button', { name, exact: true });
  async function layout(label, selector, target = selector) {
    await locate(selector).waitFor();
    await page.evaluate(() => document.fonts.ready);
    async function measure(width, suffix) {
      await page.setViewportSize({ width, height: width === 1440 ? 960 : 840 });
      await locate(target).evaluate(async el => {
        el.scrollIntoView({ block: 'center' });
        await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      });
      const issues = await locate(selector).evaluate(el => {
        const bad = [];
        if (document.documentElement.scrollWidth > innerWidth + 1 || el.scrollWidth > el.clientWidth + 2)
          bad.push('horizontal overflow');
        const fields = [...el.querySelectorAll('button, input, select, summary')]
          .filter(c => c.offsetWidth && c.offsetHeight);
        for (const [i, field] of fields.entries()) {
          if (field.tagName === 'BUTTON' && field.scrollWidth > field.clientWidth + 2)
            bad.push(field.textContent + ' clipped');
          const a = field.getBoundingClientRect();
          for (const other of fields.slice(i + 1)) {
            if (field.contains(other)) continue;
            const b = other.getBoundingClientRect();
            if (Math.min(a.right, b.right) - Math.max(a.left, b.left) > 1 &&
                Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top) > 1)
              bad.push(field.textContent + ' and ' + other.textContent + ' overlap');
          }
        }
        const active = document.querySelector('.sc-tabs [aria-selected=true]');
        if (active) {
          const tab = active.getBoundingClientRect();
          const strip = active.closest('.sc-tabs').getBoundingClientRect();
          if (tab.left + 1 < strip.left || tab.right > strip.right + 1) bad.push('active tab clipped');
        }
        return bad;
      });
      // Settings may portal the primary actions into the section header.
      // Include the complete main area, not only the edited fields.
      await checkActions(page, prefix + '-' + label);
      if ([1440,390,320].includes(width)) await capture(prefix + '-' + label + suffix + '-' + width);
      assert.deepEqual(issues, [], label + suffix + ' @ ' + width);
    }
    const theme = async mode => {
      if (!(await page.locator('html[data-axo-mode=' + mode + ']').count())) await btn('Переключить тему').click();
      await page.locator('html[data-axo-mode=' + mode + ']').waitFor({ state: 'attached' });
    };
    await theme('light');
    for (const w of [1440,1088,768,390,320]) await measure(w, '');
    await theme('dark');
    for (const w of [1440,390,320]) await measure(w, '-dark');
    await btn('Switch to English').click();
    await btn('Переключить на русский').waitFor();
    for (const w of [1440,768,320]) await measure(w, '-en');
    await btn('Переключить на русский').click();
    await btn('Switch to English').waitFor();
    await theme('light');
    await page.setViewportSize({ width: 1440, height: 960 });
  }

  return layout;
}

module.exports = { panelLayout };
