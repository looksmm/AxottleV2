'use strict';
const assert = require('node:assert/strict');
const { checkActions, checkSheet } = require('./action-layout.cjs');

function nodeScenarios(page, fixtures, node) {
  const modeRequests = [];
  let busy = false;
  const btn = (name, scope = page) => scope.getByRole('button', { name, exact: true });
  const modal = page.getByRole('dialog').first();
  const observedAt = new Date().toISOString();
  const oldSample = new Date(Date.now() - 86400000).toISOString();
  const report = {
    online: true,
    check_status: 'review',
    checked_at: observedAt,
    egress: 'no_reference',
    password_auth: 'yes',
    permit_root_login: 'prohibit-password',
    ufw: 'active',
    fail2ban: true,
    crowdsec: false,
  };
  const offlineNode = {
    ...node,
    name: 'WL-2',
    management_mode: 'axottle_managed',
    agent_status: 'offline',
    directory: {
      has_agent: true,
      as_of: observedAt,
      heartbeat_at: oldSample,
      metrics: { measured_at: oldSample, received_at: oldSample },
    },
  };
  let savedNodes;
  const sampleNodes = [offlineNode];

  function prepare() {
    Object.assign(fixtures['/api/v1/security/overview'], {
      abuse: true,
      can_check: true,
      nodes: [
        {
          ...report,
          node_id: 'bot',
          node_name: 'BOT-1',
          permit_root_login: 'yes',
          fail2ban: false,
          fail2ban_present: true,
          crowdsec_present: false,
          issues: ['password', 'root', 'ids_inactive'],
        },
        { ...report, node_id: 'cdn', node_name: 'CDN-1', issues: ['password'] },
        {
          ...report,
          node_id: 'good',
          node_name: 'NL-1',
          password_auth: 'no',
          issues: [],
          check_status: 'ok',
          egress: 'applied',
          egress_at: observedAt,
        },
        {
          node_id: 'late',
          node_name: 'NL-2',
          online: true,
          check_status: 'stale',
          checked_at: oldSample,
          egress: 'stale',
          egress_at: oldSample,
          issues: [],
        },
        {
          node_id: 'down',
          node_name: 'NL-3',
          online: false,
          check_status: 'offline',
          egress: 'offline',
          issues: [],
        },
      ],
    });
    savedNodes = fixtures['/api/v1/nodes'];
    fixtures['/api/v1/nodes'] = { nodes: sampleNodes, items: sampleNodes };
  }

  function changeMode(r) {
    assert.equal(r.request().method(), 'POST');
    assert.equal(r.request().headers()['x-axottle-project'], 'p');
    const mode = sampleNodes[0].management_mode === 'agentless' ? 'axottle_managed' : 'agentless';
    assert.deepEqual(r.request().postDataJSON(), { management_mode: mode });
    modeRequests.push(mode);
    if (busy) {
      return r.fulfill({ status: 409, json: { error: 'Дождитесь завершения задачи агента.' } });
    }
    sampleNodes[0].management_mode = mode;
    return r.fulfill({ json: { ok: true, management_mode: mode } });
  }

  async function checkLayout(label, selector, width) {
    if (selector === '#node-details') {
      const remove = btn('Удалить ноду', page.locator(selector));
      await remove.evaluate((el) => el.scrollIntoView({ block: 'center' }));
      const spacing = await remove.evaluate((el) => {
        const rect = el.getBoundingClientRect();
        const group = el.closest('#node-details').firstElementChild;
        const visible = [...group.querySelectorAll('p, button, a')].filter(
          (other) => other !== el && other.offsetWidth && other.offsetHeight,
        );
        return Math.min(
          ...visible.map((other) => {
            const r = other.getBoundingClientRect();
            return Math.max(
              rect.top - r.bottom,
              r.top - rect.bottom,
              rect.left - r.right,
              r.left - rect.right,
            );
          }),
        );
      });
      assert(spacing >= 12, label + ' at ' + width + 'px, delete spacing ' + spacing);
    }
    if (selector === '.sc-nodes') {
      const layout = await page.locator('.sc-node').evaluateAll(([first, second]) => {
        const a = first.getBoundingClientRect();
        const b = second.getBoundingClientRect();
        const [ssh, root] = [...first.querySelectorAll('[data-issue]')].map((n) => n.getBoundingClientRect());
        return {
          columnGap: b.left - a.right,
          rowGap: b.top - a.bottom,
          inset: ssh.left - a.left,
          issueGap: root.top - ssh.bottom,
        };
      });
      assert(layout.inset >= 12 && layout.issueGap >= 8, label + ' has unstyled findings at ' + width);
      assert((width === 1440 ? layout.columnGap : layout.rowGap) >= 12, label + ' card gap at ' + width);
      await page
        .locator('.sc-node')
        .first()
        .evaluate((el) => el.scrollIntoView({ block: 'start' }));
    }
  }

  async function checkList(navigate, checkWidths) {
    const row = page.getByRole('button', { name: /WL-2/ }).first();
    const details = page.locator('#node-details');
    const expand = async () => {
      await row.waitFor();
      if ((await row.getAttribute('aria-expanded')) !== 'true') await row.click();
      await details.waitFor();
    };
    await expand();
    assert.equal(await details.locator('p[data-tone]').count(), 3);
    await checkWidths('node-warnings', '#node-details');
    const disable = btn('Перейти в режим «Без агента»', details);
    await disable.click();
    await checkSheet(page, 'node-agent-mode');
    await btn('Отмена', modal).click();
    assert.deepEqual(modeRequests, []);
    await disable.click();
    await btn('Подтвердить', modal).click();
    await page.locator('button[data-agentless="true"]').waitFor();
    await navigate();
    await expand();
    await details.getByText('Без агента по выбору владельца').first().waitFor();
    assert.equal(await details.locator('p[data-tone]').count(), 0);
    assert.doesNotMatch(await details.innerText(), /Нет связи|нагрузки устарел|нет свежей проверки моста/i);
    await checkWidths('node-agentless', '#node-details');
    await btn('Вернуть режим с агентом', details).click();
    await btn('Подтвердить', modal).click();
    await page.locator('button[data-agentless="false"]').waitFor();
    assert.deepEqual(modeRequests, ['agentless', 'axottle_managed']);
    sampleNodes[0] = { ...offlineNode, node_type: 'worker', directory: { has_agent: true } };
    await navigate();
    await expand();
    assert.equal(await details.locator('p[data-tone]').count(), 1);
    await checkWidths('node-one-warning', '#node-details');
    busy = true;
    await page.setViewportSize({ width: 320, height: 830 });
    await disable.click();
    await btn('Подтвердить', modal).click();
    await modal.getByRole('alert').waitFor();
    await checkActions(page, 'node-agent-mode-busy', '[role=dialog]');
    assert.match(await modal.innerText(), /Дождитесь завершения задачи агента/);
    assert(await modal.evaluate((el) => el.scrollWidth <= el.clientWidth + 1));
    await btn('Обновить список', modal).click();
    await modal.waitFor({ state: 'hidden' });
    await page.locator('button[data-agentless="false"]').waitFor();
    assert.deepEqual(modeRequests, ['agentless', 'axottle_managed', 'agentless']);
    await page.setViewportSize({ width: 1440, height: 960 });
    fixtures['/api/v1/nodes'] = savedNodes;
  }

  async function checkDetail(key, navigate, checkWidths) {
    const reportPath = '/api/v1/health/availability';
    const original = fixtures[reportPath];
    fixtures[reportPath] = {
      ...original,
      nodes: [{ id: offlineNode.id, sources: { xray: { code: 'failed', total: 1, ok: 0, at: Math.floor(Date.now() / 1000) } } }],
    };
    fixtures[key] = { ...offlineNode, status: 'active', management_mode: 'agentless' };
    await navigate();
    await page.getByText('Без агента по выбору владельца').first().waitFor();
    assert.doesNotMatch(
      await page.locator('main').innerText(),
      /Агент · Нет связи|нагрузки устарел|нет свежей проверки моста/i,
    );
    await page.getByText('Туннели Xray', { exact: true }).first().waitFor();
    await checkWidths('node-agentless-card');
    fixtures[reportPath] = original;
  }

  async function checkSecurity(checkWidths) {
    const bot = page.locator('.sc-node[data-node-id="bot"]');
    await bot.waitFor();
    assert.deepEqual(
      await bot.locator('[data-issue]').evaluateAll((els) => els.map((el) => el.dataset.issue)),
      ['password', 'root', 'ids_inactive'],
    );
    assert.equal(await page.locator('.sc-node[data-node-id="cdn"] [data-issue]').count(), 1);
    assert.equal(await page.locator('.sc-node[data-node-id="good"] [data-issue]').count(), 0);
    assert.equal(await bot.locator('[data-state="no_reference"]').count(), 1);
    assert.equal(await page.locator('.sc-node[data-node-id="late"] [data-state="stale"]').count(), 2);
    assert(await btn('Проверить ноду NL-3').isDisabled());
    await checkWidths('security-nodes', '.sc-nodes');
    await bot.locator('summary').click();
    assert(await bot.locator('details[open]').isVisible());
    await btn('Переключить тему').click();
    await btn('Мятная палитра').click();
    await checkWidths('security-details', '.sc-nodes');
    await btn('Мятная палитра').click();
    await btn('Переключить тему').click();
  }

  return { prepare, changeMode, checkLayout, checkList, checkDetail, checkSecurity };
}

module.exports = { nodeScenarios };
