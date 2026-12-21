'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { pairIssues, checkActions, checkSheet, verifyActions } = require('./action-layout.cjs');

const box = (name, left, top, extra) => {
  const rect = { left, top, right: left + 52, bottom: top + 40 };
  return { name, action: true, visible: rect, ...rect, ...extra };
};

test('12px is required for separate actions in either axis, including a wrapped row', () => {
  const save = box('Save', 0, 0, { parent: 1 });
  for (const [left, top] of [
    [64, 0],
    [0, 52],
    [64, 52],
  ]) {
    assert.deepEqual(pairIssues([box('Cancel', left, top), save]), []);
  }
  for (const [left, top] of [
    [63, 0],
    [0, 51],
    [60, 48],
    [52, 0],
    [0, 0],
  ]) {
    const cancel = box('Cancel', left, top, { parent: 2 });
    const issues = pairIssues([cancel, box('Unrelated', 200, 200), save]);
    assert.equal(issues.length, 1);
    assert.match(issues[0], /< 12px/);
  }
});

test('individual segments and small tools still detect overlapping hit boxes', () => {
  const tab = (x, y) => box('Tab', x, y, { action: false, strip: 1 });
  assert.deepEqual(pairIssues([tab(0, 0), tab(52, 0)]), []);
  assert.match(pairIssues([tab(0, 0), tab(51, 0)])[0], /< 0px/);
  assert.match(pairIssues([tab(0, 0), box('Save', 0, 48)])[0], /< 12px/);
  const icon = x => box('Expand', x, 0, { action: false, icon: true, parent: 1 });
  assert.deepEqual(pairIssues([icon(0), icon(60)]), []);
  assert.match(pairIssues([icon(0), icon(59)])[0], /< 8px/);
});

test('scrolling does not create invisible collisions or mask a gap inside a long list', () => {
  const first = box('Reset', 0, 640, { pane: 1, visible: null });
  const next = box('Save', 0, 688, { pane: 1, visible: null });
  const footer = box('Footer', 0, 640);
  assert.deepEqual(pairIssues([first, footer]), []);
  assert.match(pairIssues([first, next, footer])[0], /8.00px < 12px/);
  const clipped = box('Item', 0, 620, { pane: 1, visible: { left: 0, top: 620, right: 52, bottom: 635 } });
  assert.match(pairIssues([clipped, footer])[0], /5.00px < 12px/);
});

test('a reveal button must stay inside the matching input padding', () => {
  const field = box('Password', 0, 0, {
    right: 200,
    parent: 14,
    action: false,
    padding: { left: 4, right: 56 },
  });
  const icon = box('Reveal', 145, 0, { action: false, icon: true, inset: 14 });
  assert.deepEqual(pairIssues([field, icon]), []);
  assert.deepEqual(pairIssues([icon, field]), []);
  for (const change of [{ left: 143 }, { right: 201 }, { bottom: 41 }, { inset: 30 }, { icon: false }]) {
    assert.match(pairIssues([field, { ...icon, ...change }])[0], /< 0px/);
  }
});

test('reports combine breakpoints, keep the page isolated and restore a dialog viewport', async () => {
  const original = { width: 390, height: 830 };
  let viewport = original;
  const page = {
    viewportSize: () => viewport,
    setViewportSize: async size => {
      viewport = size;
    },
    locator: () => ({ first: () => ({ waitFor: async () => {} }) }),
    evaluate: async () => ({
      context: 'en dark ' + viewport.width + 'px',
      issues: ['form overflow'],
      boxes: [box('Create', 0, 0), box('Cancel', 60, 0)],
    }),
  };
  await checkSheet(page, 'Account');
  assert.deepEqual(viewport, original);
  assert.doesNotThrow(() => verifyActions({}));
  assert.throws(
    () => verifyActions(page),
    error => {
      for (const sample of ['form overflow', 'Create / Cancel', 'Account en dark 320px', '768px', '1440px'])
        assert(error.message.includes(sample));
      return true;
    },
  );
  page.evaluate = async () => {
    if (viewport.width === 320) throw Error('missing target');
    return { issues: [], boxes: [] };
  };
  await assert.rejects(checkSheet(page, 'removed'), /missing target/);
  assert.deepEqual(viewport, original);
});

test('a late overflow still fails verification when the last screen is clean', async () => {
  const page = {
    evaluate: async () => ({ context: 'ru light 320px', issues: ['footer clipped'], boxes: [] }),
  };
  await checkActions(page, 'editor');
  page.evaluate = async () => ({ context: 'en dark 1440px', issues: [], boxes: [] });
  await checkActions(page, 'last');
  assert.throws(() => verifyActions(page), /footer clipped at editor ru light 320px/);
});
