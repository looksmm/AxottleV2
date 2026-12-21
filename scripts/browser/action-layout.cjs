'use strict';
const assert = require('node:assert/strict');

// Each Playwright page runs several independent scenarios. Report the full set
// of bad breakpoints in one run, even when AXOTTLE_CAPTURE is not set.
const reports = new WeakMap();

// Password reveal and similar controls can sit in the input's reserved
// padding. The entire button must fit there, clear of the editable text.
function insidePadding(field, button) {
  if (!field.padding || !button.icon || button.inset !== field.parent) return false;
  return (
    button.top >= field.top &&
    button.bottom <= field.bottom &&
    button.left >= field.left &&
    button.right <= field.right &&
    (button.right <= field.left + field.padding.left || button.left >= field.right - field.padding.right)
  );
}

function pairIssues(boxes) {
  const issues = [];
  const ordered = [...boxes].sort((a, b) => a.top - b.top);
  for (const [i, a] of ordered.entries()) {
    for (let j = i + 1; j < ordered.length; ++j) {
      const b = ordered[j];
      if (b.top - a.bottom >= 12) break;
      // Separate scroll panes can paint controls at the same document
      // coordinates. Only their visible parts compete for the same space.
      const x = a.pane === b.pane ? a : a.visible;
      const y = a.pane === b.pane ? b : b.visible;
      if (!x || !y) continue;
      const gap = Math.max(x.left - y.right, y.left - x.right, x.top - y.bottom, y.top - x.bottom);
      if (gap >= 12) continue;
      if (insidePadding(a, b) || insidePadding(b, a)) continue;
      // Tabs, picker options, graph samples and segments in a single control
      // may share an edge. Still check their hit boxes for real overlap.
      const segmented = a.strip && a.strip === b.strip;
      const pairedIcons = a.icon && b.icon && a.parent === b.parent;
      const minimum = segmented ? 0 : pairedIcons ? 8 : a.action || b.action ? 12 : 0;
      if (gap < minimum - 0.1)
        issues.push(a.name + ' / ' + b.name + ': ' + gap.toFixed(2) + 'px < ' + minimum + 'px');
    }
  }
  return issues;
}

async function snapshot(selector) {
  await document.fonts.ready;
  await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
  const dialog = '[role=dialog], [role=alertdialog], dialog[open]';
  const modal = [...document.querySelectorAll(dialog)].filter(el => el.getClientRects().length).at(-1);
  const anchor = selector ? document.querySelector(selector) : null;
  if (selector && !anchor) throw Error('Missing layout target ' + selector);
  const root = anchor?.closest(dialog) || anchor || modal || document.querySelector('main') || document.body;
  if (root.matches(dialog)) {
    // Bound the wait because WebKit may pause transitions on a sheet resize.
    const pending = root
      .getAnimations({ subtree: true })
      .filter(a => a.playState === 'running' && Number.isFinite(a.effect?.getComputedTiming().endTime));
    if (pending.length)
      await Promise.race([
        Promise.allSettled(pending.map(a => a.finished)),
        new Promise(resolve => setTimeout(resolve, 600)),
      ]);
  }
  const issues = [],
    boxes = [],
    ids = new Map();
  const id = el => {
    if (!ids.has(el)) ids.set(el, ids.size + 1);
    return ids.get(el);
  };
  const html = document.documentElement;
  if (html.scrollWidth > innerWidth + 1) issues.push('document +' + (html.scrollWidth - innerWidth) + 'px');
  const controls =
    'button, a[href], [role=button], [role=switch], [role=option], summary, input, select, textarea';
  const cards = 'article, form, fieldset, section, [role=group], header, footer, h1, h2, h3';
  const strips = 'nav, [role=tablist], [role=menu], [role=listbox], [role=radiogroup]';
  const scroll = v => v === 'auto' || v === 'scroll';
  function clippedBackdrop(el, r, excess) {
    // The blurred sign-in picture is deliberately scaled past its container.
    // Require a matching decorative image and independently verify the
    // bounds of every foreground child before discounting its extension.
    const pictures = el.querySelectorAll(':scope > picture > img[aria-hidden=true][alt=""]');
    return (
      Array.from(pictures).some(
        img =>
          getComputedStyle(img).position === 'absolute' &&
          Math.abs(img.getBoundingClientRect().right - r.right - excess) <= 1,
      ) &&
      Array.from(el.children).every(child => {
        if (child.matches('picture')) return true;
        const bounds = child.getBoundingClientRect();
        return (
          bounds.left >= r.left - 1 &&
          bounds.right <= r.right + 1 &&
          child.scrollWidth <= child.clientWidth + 1
        );
      })
    );
  }
  for (const el of [root, ...root.querySelectorAll(controls + ', ' + cards)]) {
    const r = el.getBoundingClientRect();
    if (!r.width || !r.height || !el.checkVisibility({ opacityProperty: true, visibilityProperty: true }))
      continue;
    if (el.closest('details:not([open])') && !el.closest('summary')) continue;
    const css = getComputedStyle(el);
    const field = el.matches('input, select, textarea');
    const control = el.matches(controls);
    // Do not log form values, URLs or card contents.
    const text = control && !field ? (el.getAttribute('aria-label') || el.innerText || '').trim() : '';
    const name =
      el.localName + '#' + id(el) + ' ' + (text.replace(/\s+/g, ' ').slice(0, 40) || el.id || el.name || '');
    const excess = el.scrollWidth - el.clientWidth;
    if (
      !field &&
      el.clientWidth &&
      excess > 1 &&
      !scroll(css.overflowX) &&
      !(css.overflowX === 'clip' && clippedBackdrop(el, r, excess))
    )
      issues.push(name + ' horizontal overflow +' + excess + 'px');
    if (!control || el.parentElement?.closest(controls)) continue;
    // A clipped visually-hidden file/checkbox input delegates its hitbox to
    // its visible label. Native text fields can scroll their value internally.
    if (field && r.width <= 1 && r.height <= 1 && css.overflow === 'hidden') continue;
    if (!field && el.clientHeight && el.scrollHeight > el.clientHeight + 1 && !scroll(css.overflowY))
      issues.push(name + ' vertical overflow +' + (el.scrollHeight - el.clientHeight) + 'px');

    let pane = null,
      scrolled = false;
    const visible = { left: r.left, right: r.right, top: r.top, bottom: r.bottom };
    for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
      const style = getComputedStyle(p);
      const horizontal = scroll(style.overflowX) && p.scrollWidth > p.clientWidth + 1;
      const vertical = scroll(style.overflowY) && p.scrollHeight > p.clientHeight + 1;
      if (!horizontal && !vertical) continue;
      pane ||= p;
      const bounds = p.getBoundingClientRect();
      if (horizontal) {
        const start = r.left - bounds.left - p.clientLeft + p.scrollLeft;
        if (start < -1 || start + r.width > p.scrollWidth + 1 || r.width > p.clientWidth + 1)
          issues.push(name + ' unreachable in scroll area');
        visible.left = Math.max(visible.left, bounds.left);
        visible.right = Math.min(visible.right, bounds.right);
        scrolled = true;
      }
      if (vertical) {
        visible.top = Math.max(visible.top, bounds.top);
        visible.bottom = Math.min(visible.bottom, bounds.bottom);
      }
    }
    if (!scrolled && (r.left < -1 || r.right > innerWidth + 1)) issues.push(name + ' outside viewport');
    const icon = !field && !el.innerText?.trim() && !!el.querySelector('svg');
    const inset =
      icon &&
      (css.position === 'absolute'
        ? el.parentElement
        : getComputedStyle(el.parentElement).position === 'absolute' && el.parentElement.parentElement);
    // The overview's quick actions are standalone cards even inside a nav.
    const group = el.hasAttribute('data-overview-action') ? null : el.closest(strips);
    const toggle = el.matches('[aria-pressed], [role=radio], [role=tab], [role=option], [aria-selected]');
    const strip = group || (toggle && el.parentElement);
    const inline = el.matches('a, summary') && css.display === 'inline';
    const action = !field && !inline && !el.matches('summary, [role=switch]') && !strip && !icon;
    boxes.push({
      name,
      action,
      icon,
      inset: inset && id(inset),
      padding: el.matches('input') && {
        left: parseFloat(css.paddingLeft),
        right: parseFloat(css.paddingRight),
      },
      strip: strip && id(strip),
      parent: id(el.parentElement),
      pane: pane && id(pane),
      left: r.left,
      right: r.right,
      top: r.top,
      bottom: r.bottom,
      visible: visible.left < visible.right && visible.top < visible.bottom ? visible : null,
    });
  }
  return { issues, boxes, context: [html.lang, html.dataset.axoMode, innerWidth + 'px'].join(' ') };
}

async function checkActions(page, label, selector) {
  const { issues, boxes, context } = await page.evaluate(snapshot, selector);
  issues.push(...pairIssues(boxes));
  if (!issues.length) return;
  if (!reports.has(page)) reports.set(page, new Map());
  for (const issue of issues) {
    const report = reports.get(page);
    if (!report.has(issue)) report.set(issue, new Set());
    report.get(issue).add(label + ' ' + context);
  }
}

// Exercise the existing filled draft in the same dialog, without submitting,
// reopening or losing the caller's viewport.
async function checkSheet(page, label, selector = '[role=dialog]') {
  const original = page.viewportSize();
  await page.locator(selector).first().waitFor();
  try {
    for (const width of new Set([original.width, 320, 768, 1440])) {
      if (width !== original.width) await page.setViewportSize({ width, height: width === 1440 ? 960 : 830 });
      await checkActions(page, label, selector);
    }
  } finally {
    await page.setViewportSize(original);
  }
}

function verifyActions(page) {
  const failures = reports.get(page);
  if (!failures) return;
  const lines = [...failures].map(([issue, locations]) => issue + ' at ' + [...locations].join(', '));
  assert.fail('Action layout\n' + lines.join('\n'));
}

module.exports = { checkActions, checkSheet, verifyActions, pairIssues };
