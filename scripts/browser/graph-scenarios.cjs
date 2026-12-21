'use strict';
const assert = require('node:assert/strict');
const { checkSheet } = require('./action-layout.cjs');

async function graphScenarios(page, fixtures, navigate, base, capture) {
  const saved = { ...fixtures };
  const pool = '/api/v1/node-groups/central';
  const unit = '/api/v1/connection-units/studio';
  const catalog = '/api/v1/remnawave/internal-squads';
  const geo = pool + '/geo';
  const template = unit + '/xray-json';
  const sample = 'Sample';
  const members = [
    {
      node_id: 'a',
      name: 'NL-3',
      enabled: true,
      agent_status: 'online',
      can_check: true,
      region_check: {
        state: 'done',
        agent_id: 'a1',
        finished_at: new Date().toISOString(),
        rows: [
          {
            mode: 'direct',
            ip: '192.0.2.1',
            google: 'Netherlands',
            youtube: 'NL',
            cloudflare: 'NL',
            gemini: { state: 'ok', code: 'NL', label: 'NL' },
          },
        ],
      },
    },
    {
      node_id: 'b',
      name: 'WL-2',
      enabled: true,
      agent_status: 'agentless',
      can_check: false,
      region_check: { state: 'no_agent' },
    },
  ];
  fixtures[geo] = {
    pool_id: 'central',
    pool_name: 'Central',
    can_check: true,
    summary: { active_members: 2, checked_members: 1 },
    members,
  };
  fixtures[pool + '/rollout'] = {
    pool_id: 'central',
    can_apply: false,
    flows: [{ id: 'f', name: sample, state: 'draft' }],
  };
  fixtures[template] = { points: [{ id: 'p1', name: sample }] };
  fixtures[template + '/p1'] = {
    owned: 't1',
    pinned: 't1',
    actual: 't1',
    source: 't1',
    templates: [{ uuid: 't1', name: 'Own' }],
    revision: 'r1',
    document: { routing: { rules: [] } },
    hosts: [],
    groups: [],
  };
  fixtures[unit + '/resources'] = { can_edit: true, block_types: ['entry_node'] };
  fixtures[unit + '/graph'] = {
    version_id: 'v1',
    blocks: [
      {
        id: 'entry',
        type: 'entry_node',
        data: { label: 'North', protocol: 'vless', transport: 'ws', transport_settings: { path: '/test' } },
      },
    ],
    edges: [],
  };
  const at = (selector) => page.locator(selector);
  const click = (selector) => at(selector).click();
  const button = (name) => page.getByRole('button', { name, exact: true });
  const old = await page.evaluate(() =>
    ['axottle-lang', 'axo-new-mode'].map((k) => [k, localStorage.getItem(k)]),
  );
  try {
    for (const en of [false, true]) {
      const t = (ru, eng) => (en ? eng : ru);
      const lang = t('ru', 'en');
      await page.evaluate(
        ([lang, mode]) => {
          localStorage.setItem('axottle-lang', lang);
          localStorage.setItem('axo-new-mode', mode);
        },
        [lang, t('light', 'dark')],
      );
      await navigate(base + '/new/node-groups/central');
      await button(t('Гео', 'Geo')).click();
      await at('[data-geo-check="a"]').waitFor();
      assert(await at('[data-geo-check="a"]').isEnabled());
      assert(await at('[data-geo-check-all]').isEnabled());
      assert(await at('[data-geo-check="b"]').isDisabled());
      const rollout = at('[data-pool-rollout]');
      await checkSheet(page, 'pool-region', '[data-flow-panel=geo]');
      await rollout.click();
      const dlg = 'dialog[data-pool-review]';
      await at(dlg).getByText(sample, { exact: false }).first().waitFor();
      await checkSheet(page, 'linked-flows', dlg);
      await capture('pool-linked-' + lang);
      await page.keyboard.press('Escape');
      await at(dlg).waitFor({ state: 'hidden' });
      fixtures[geo] = { ...fixtures[geo], can_check: false };
      await click('[data-geo-refresh]');
      await at('[data-geo-check="a"]:disabled').waitFor();
      await at('[data-geo-refresh]:enabled').waitFor();
      assert(await at('[data-geo-check="a"]').isDisabled());
      assert(await at('[data-geo-check-all]').isDisabled());
      fixtures[geo] = { ...fixtures[geo], can_check: true };
      // A malformed catalog used to crash the entire editor on squads.map.
      fixtures[catalog] = en ? {} : { squads: [{ uuid: 'sq', name: 'North' }] };
      await navigate(base + '/new/connection-units/studio');
      await at('.react-flow__node[data-id=entry]').dblclick();
      const prop = at('[role=dialog]').last();
      await prop.getByText(t('Входная нода', 'Entry node'), { exact: true }).first().waitFor();
      await prop.getByLabel(t('Путь WebSocket', 'WebSocket path'), { exact: true }).waitFor();
      if (en) assert(!/[а-яё]/i.test(await prop.innerText()), 'Untranslated entry form');
      await checkSheet(page, 'entry-properties', '[role=dialog]');
      await capture('entry-properties-' + lang);
      await prop
        .getByRole('button', { name: t('Закрыть', 'Close'), exact: true })
        .last()
        .click();
      await prop.waitFor({ state: 'hidden' });
      await button(t('Настройки', 'Settings')).click();
      if (en) await page.getByText('Could not load the list of squads.', { exact: true }).waitFor();
      await click('[data-xj-toggle]');
      await checkSheet(page, 'host-template', '[data-flow-panel=xrayjson]');
      await click('[data-xj-release]');
      const confirm = 'dialog.axo-confirm';
      await at(confirm)
        .getByText(t('Вернуть шаблон по умолчанию', 'Restore the default template'), { exact: true })
        .waitFor();
      await checkSheet(page, 'reset-template', confirm);
      await click('[data-flow-cancel]');
      await click('[data-xj-tab=json]');
      const draft = JSON.stringify({ routing: { rules: [] }, log: { loglevel: 'warning' } });
      await at('.xj-code').fill(draft);
      await click('[data-xj-refresh]');
      await at(confirm).getByText(t('Сбросить правки', 'Discard changes'), { exact: true }).waitFor();
      await checkSheet(page, 'discard-json', confirm);
      await page.keyboard.press('Escape');
      await at(confirm).waitFor({ state: 'hidden' });
      assert.equal(await at('.xj-code').inputValue(), draft);
    }
  } finally {
    for (const key of Object.keys(fixtures)) if (!Object.hasOwn(saved, key)) delete fixtures[key];
    Object.assign(fixtures, saved);
    await page.evaluate(
      (entries) =>
        entries.forEach(([k, v]) => (v === null ? localStorage.removeItem(k) : localStorage.setItem(k, v))),
      old,
    );
  }
}
module.exports = { graphScenarios };
