'use strict';

const assert = require('node:assert/strict');

// Exercise controls which are hidden when a project has just one or two nodes.
// All fixtures live in the browser. The role selection is never submitted.
async function securityFleet(page, fixtures, go, layout) {
  const overview = fixtures['/api/v1/security/overview'];
  const readiness = fixtures['/api/v1/security/readiness'];
  const runtime = fixtures['/api/v1/abuse/runtime'];
  const accounts = fixtures['/api/v1/abuse/service-identities'];
  const limits = fixtures['/api/v1/abuse/qos-overrides'];
  const saved = [overview, readiness, runtime, accounts, limits].map(v => structuredClone(v));
  const records = (count, create) => Array.from({ length: count }, (_, i) => create(i + 1));
  const now = () => Math.floor(Date.now() / 1000);
  try {
    const sample = readiness.nodes[0];
    Object.assign(readiness, {
      now: now(), can_check: true, iw_available: true, edit: true,
      nodes: records(10, i => ({
        ...sample, region: { state: 'idle' }, bad: i === 1 ? 100 : 0, total: 500,
        node: { ...sample.node, id: 'entry-' + i, name: 'Entry ' + i,
          paused: i === 3, host: 'entry-' + i + '.example.org',
          state: { ...sample.node.state, project: 'p', signal: { status: i === 1 ? 'incident' : 'pending' } },
        },
      })),
    });
    readiness.nodes.push({ ...sample, node: { ...sample.node, id: 'wl', name: 'WL-2', management_mode: 'agentless' } });
    await go('readiness', '.sr-page [data-page=next]');
    const root = page.locator('[data-readiness]');
    assert.equal(await root.locator('.sr-node').count(), 8);
    await root.locator('[data-page=next]').click();
    assert.equal(await root.locator('.sr-node').count(), 2);
    await root.locator('[data-filter=paused]').click();
    assert.equal(await root.locator('.sr-node[data-state=paused]').count(), 1);
    await root.locator('[data-filter=all]').click();
    const search = root.locator('.sr-search input');
    await search.fill('entry-10.example.org');
    const chosen = root.locator('.sr-node[data-node-id=entry-10]');
    await chosen.locator('details summary').click();
    await chosen.locator('details select').selectOption('standby');
    await search.fill('');
    await root.locator('[data-filter=drafts]').click();
    assert.equal(await root.locator('.sr-node').count(), 1);
    await chosen.locator('.sr-role-draft').waitFor();
    await layout('role-draft', '[data-readiness]', '.sr-role-draft');
    assert.equal(await chosen.locator('details select').inputValue(), 'standby');
    await root.locator('[data-filter=all]').click();
    await layout('readiness-pages', '[data-readiness]', '.sr-page');

    const ref = overview.nodes.find(n => n.egress === 'drift');
    const stamp = new Date().toISOString();
    overview.now = stamp;
    overview.nodes = [
      { ...ref, egress_at: stamp, egress_measured_at: new Date(Date.now() - 76000).toISOString() },
      { ...ref, node_id: 'gone', node_name: 'Offline', online: false, egress: 'offline', observed: undefined },
      { ...ref, node_id: 'old', node_name: 'Old', egress: 'stale', observed: undefined },
      ...records(11, i => ({ ...ref, node_id: 'pop-' + i, node_name: 'Pop ' + i,
        egress: 'applied', observed: undefined, egress_at: stamp })),
    ];
    const longPolicy = overview.nodes.at(-1);
    longPolicy.rules = records(6, i => ({ ...ref.rules[0], id: 'route-' + i }));
    await go('egress', '[data-eg-more]');
    const guard = page.locator('[data-guard]');
    assert.equal(await guard.locator('.eg-node').count(), 12);
    await guard.locator('[data-eg-more]').click();
    assert.equal(await guard.locator('.eg-node').count(), 14);
    await guard.locator('.eg-filter select').selectOption('offline');
    assert.equal(await guard.locator('.eg-node[data-node-id=gone]').count(), 1);
    await guard.locator('[data-eg-scope=drift]').click();
    assert.equal(await guard.locator('.eg-node').count(), 1);
    assert.equal(await guard.locator('[data-eg-delta=removed] dd').innerText(), '465');
    const measurement = guard.locator('[data-eg-time=measurement] [data-eg-age]');
    assert.ok(Number(await measurement.getAttribute('data-eg-age')) >= 75);
    await layout('rule-changes', '[data-guard]', '[data-eg-delta=removed]');

    await guard.locator('.eg-filter select').selectOption('all');
    await guard.locator('.eg-filter input').fill('route-6');
    await guard.locator('.eg-node > ul.eg-rules > [data-rule="route-6"]').waitFor();
    assert.equal(await guard.locator('.eg-node').count(), 1);

    const at = new Date().toISOString();
    overview.now = at;
    const edge = runtime.nodes[0];
    Object.assign(runtime, { at, now: at, project: 'p', nodes: [
      edge, ...records(13, i => ({ ...edge, id: 'pop-' + i, name: 'Pop ' + i,
        peak_mbps: 77, online: i !== 2, paused: i === 3,
        snapshot: i === 1 ? 'udp_only' : 'ok',
        counts: i === 1 ? { udp_dest_fanout: 7 } : edge.counts,
      })),
    ] });
    Object.assign(accounts, { project: 'p', total: 115, items: records(100, i => ({
      ...accounts.items[0], id: 'u-' + i, username: 'service-' + i,
      internal_squad_name: i === 99 ? 'Netherlands edges' : 'Local pool',
    })) });
    const qos = limits.overrides[0];
    Object.assign(limits, { project: 'p', total: 14, items: records(14, i => ({
      ...qos, id: 'q-' + i, user_username: 'client-' + i, node_id: 'pop-' + i, node_name: 'South ' + i,
    })) });
    delete limits.overrides;
    await go('infra', '[data-more=nodes]');
    const infra = page.locator('[data-infrastructure]');
    assert.equal(await infra.locator('.if-node').count(), 12);
    await infra.locator('[data-more=nodes]').click();
    assert.equal(await infra.locator('.if-node').count(), 14);
    for (const [filter, id] of [['offline', 'pop-2'], ['threshold', 'edge'], ['partial', 'pop-1']]) {
      await infra.locator('[data-filter=' + filter + ']').click();
      await infra.locator('.if-node[data-node-id=' + id + ']').waitFor();
      assert.equal(await infra.locator('.if-node').count(), 1);
    }
    await layout('incomplete', '[data-infrastructure]', '.if-node[data-quality=partial]');
    for (const [key, needle, id] of [['accounts', 'Netherlands', 'u-99'], ['qos', 'South 14', 'q-14']]) {
      await infra.locator('[data-jump=' + key + ']').click();
      const panel = infra.locator('[data-registry=' + key + ']');
      assert.ok(await panel.locator('h2').evaluate(h => h === document.activeElement));
      assert.equal(await panel.locator('[data-record]').count(), 12);
      await panel.locator('input[type=search]').fill(needle);
      assert.equal(await panel.locator('[data-record]').count(), 1);
      await panel.locator('[data-record=' + id + ']').waitFor();
    }
    await layout('registries', '[data-infrastructure]', '[data-registry=accounts] .if-scope');
  } finally {
    [overview, readiness, runtime, accounts, limits].forEach((value, i) => {
      for (const key of Object.keys(value)) delete value[key];
      Object.assign(value, saved[i]);
    });
  }
}

module.exports = { securityFleet };
