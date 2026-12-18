const fs = require('fs'),
  path = require('path'),
  assert = require('node:assert/strict');
const { test } = require('node:test');
const os = require('node:os');
const { migrate } = require('./flow-relay.cjs');

const {
  blocks,
  visibleBlocks,
  addBlock,
  relayLinkAllowed,
} = require('../../web/admin/components/new/flow-studio/blocks.ts');
const scope = {
  pool: false,
  poolTypes: new Set(['transit_node', 'route_rule']),
  standalone: false,
  readOnly: false,
  canSelectRelay: true,
};
const make = {
  id: () => 'new-id',
  edge: (source, target) => ({ id: source + '>' + target, source, target }),
};
const node = (id, blockType, payload = {}) => ({
  id,
  position: { x: 0, y: 0 },
  data: { blockType, payload },
});
const sample = {
  nodes: [
    node('root', 'gateway_root'),
    node('e', 'entry_node', { assigned_node_ids: ['ru'] }),
    node('z', 'internet'),
  ],
  edges: [make.edge('root', 'e'), make.edge('e', 'z')],
};
const insert = (key, options = {}, graph = sample) =>
  addBlock(graph, { ...scope, ...options }, key, { x: 300, y: 0 }, make, (k) => k);

test('The catalog defines all Flow presets and creates fresh data and appropriate links', () => {
  const keys = visibleBlocks(scope).map((b) => b.key);
  assert.deepEqual(keys, [
    'entry_node',
    'transit_node',
    'external_ingress',
    'l4_relay',
    'tcp_relay_nginx',
    'tcp_relay_systemd',
    'external_transit_node',
    'warp',
    'external_proxy',
    'blackhole',
    'openflux',
  ]);
  const before = structuredClone(sample);
  for (const item of blocks.filter((b) => !b.poolOnly)) {
    const a = insert(item.key),
      b = insert(item.key);
    assert.equal(a.node.data.blockType, item.type || item.key);
    assert.equal(a.graph.nodes.length, 4);
    assert.notEqual(a.node.data.payload, b.node.data.payload);
    assert.equal(a.openEditor, !!item.openEditor);
    if (item.connect === 'internet') assert.equal(a.graph.edges.at(-1).target, 'z');
    if (item.connect === 'gateway') assert.equal(a.graph.edges.at(-1).source, 'root');
  }
  assert.deepEqual(insert('l4_relay').node.data.payload, { haproxy_resource_id: '' });
  assert.deepEqual(sample, before);
});

test('Neither a click nor forged drag data can add protected blocks or bypass scope', () => {
  for (const key of [
    '__proto__',
    'internet',
    'gateway',
    'gateway_root',
    'pool_output',
    'route_rule',
    'tcp_relay',
  ])
    assert.equal(insert(key), null);
  for (const item of blocks) assert.equal(insert(item.key, { readOnly: true }), null);
  assert.equal(insert('entry_node', { standalone: true }), null);
  assert.equal(insert('tcp_relay_nginx', { canSelectRelay: false }), null);
  assert.equal(insert('tcp_relay_nginx', { readOnly: true }), null);
  assert.equal(insert('tcp_relay_nginx', { pool: true, poolTypes: new Set(['tcp_relay_nginx']) }), null);
  const pool = { pool: true };
  assert.deepEqual(
    visibleBlocks({ ...scope, ...pool }).map((b) => b.key),
    ['transit_node', 'route_rule'],
  );
  const g = { nodes: [node('root', 'gateway_root'), node('out', 'pool_output')], edges: [] };
  const transit = insert('transit_node', pool, g);
  assert.deepEqual(
    transit.graph.edges.map((e) => e.id),
    ['root>new-id', 'new-id>out'],
  );
  assert.equal(insert('route_rule', pool, g).node.data.payload.priority, 100);
});

test('All relay presets start disconnected and keep native deletion enabled', () => {
  for (const key of ['l4_relay', 'tcp_relay_nginx', 'tcp_relay_systemd']) {
    const { node, graph, openEditor } = insert(key);
    assert.equal(openEditor, false);
    assert.equal(node.data.status, 'incomplete');
    assert.equal(node.deletable ?? true, true);
    assert.deepEqual(node.position, { x: 300, y: 0 });
    assert.deepEqual(graph.nodes[0].position, sample.nodes[0].position);
    assert.deepEqual(
      graph.edges.map((e) => e.id),
      ['root>e', 'e>z'],
    );
    if (key !== 'l4_relay') assert.deepEqual(node.data.payload, { backend: key.slice(10) });
    assert.equal(insert(key, { readOnly: true }), null);
  }
});
test('Manual relay connections have one gateway and one entry, in either edit order', () => {
  const { nodes } = insert('tcp_relay_systemd').graph;
  const first = make.edge('root', 'new-id'),
    last = make.edge('new-id', 'e');
  for (const [a, b] of [
    [first, last],
    [last, first],
  ]) {
    assert(relayLinkAllowed(nodes, [], a));
    assert(relayLinkAllowed(nodes, [a], b));
    assert(!relayLinkAllowed(nodes, [a, b], a));
  }
  assert(!relayLinkAllowed(nodes, [], make.edge('new-id', 'z')));
  assert(!relayLinkAllowed(nodes, [], make.edge('e', 'new-id')));
});
test('All front blocks reject parallel paths, mixed chains and cycles before saving', () => {
  const nodes = [...sample.nodes, node('tr','transit_node'), node('x','external_ingress'),
    node('r','tcp_relay'), node('a','l4_relay'), node('b','l4_relay'), node('c','l4_relay')];
  const check = (s,t,...edges) => relayLinkAllowed(nodes,edges,make.edge(s,t));
  for (const id of ['r','x','a']) {
    assert(check('root',id));
    assert(check(id,'e'));
    assert(!check(id,'e',make.edge('root','e')));
    assert(!check('root','e',make.edge(id,'e')));
    assert(!check(id,'tr',make.edge(id,'e')));
    assert.equal(check(id,'tr'), id !== 'r');
    assert(!check(id,'r'));
    assert(!check(id,'x'));
  }
  assert(check('a','b'));
  assert(!check('c','a',make.edge('a','b'),make.edge('b','c')));
});
const fixture = process.env.AXOTTLE_UI_BASE || process.env.AXOTTLE_UI_185_FIXTURE;
const adapter = process.env.AXOTTLE_CLIENT_MODULE;
test(
  'Native Flow palette saves real nodes and edges, including roundtrip, conflict and removal',
  { skip: !fixture || !process.env.AXOTTLE_TEST_BROWSER },
  async (t) => {
    const { chromium } = require('playwright');
    const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'relay-'));
    t.after(() => fs.rmSync(temp, { recursive: true, force: true }));
    const ui = path.join(temp, 'ui');
    migrate(fixture, ui);
    const chunks = path.join(ui, '_next/static/chunks');
    const js = fs.readFileSync(
      path.join(
        chunks,
        fs.readdirSync(chunks).find((n) => n.startsWith('8944.')),
      ),
      'utf8',
    );
    assert.doesNotMatch(js, /relayStudio\.|_0x574f92|_0x23f35f|_0x850d6c/);
    assert.match(js, /data-flow-palette/);
    assert.doesNotMatch(js, /copyRelay|onNodesChange:_0x32e499,queue:|Дублировать|Удалить блок/);
    assert.match(js, /'onNodesChange':_0x32e499/);
    const op = {
      username: 'root',
      id: 'u',
      is_admin: true,
      is_bootstrap_superuser: true,
      global_projects: true,
      permissions: ['global.admin', '*'],
      project_ids: ['p'],
      role: 'admin',
      language: 'ru',
      status: 'active',
    };
    const projects = [{ id: 'p', name: 'Sandbox', is_default: true, enabled: true }];
    const unit = {
      id: 'one',
      project_id: 'p',
      name: 'Маршрут',
      mode: 'standalone',
      status: 'applied',
      work_state: 'applied',
      active_version_id: 'a',
      draft_version_id: 'd',
      node_count: 1,
    };
    const graph = {
      blocks: [
        { id: 'g', type: 'gateway_root', position_x: 0, position_y: 110, data: {} },
        {
          id: 'e',
          type: 'entry_node',
          position_x: 290,
          position_y: 110,
          data: { name: 'RU-5', assigned_node_ids: ['ru'] },
        },
        { id: 'z', type: 'internet', position_x: 620, position_y: 110, data: {} },
      ],
      edges: [
        { id: 'ge', source_block_id: 'g', target_block_id: 'e', condition: {} },
        { id: 'ez', source_block_id: 'e', target_block_id: 'z', condition: {} },
      ],
      layout: {},
    };
    graph.blocks.push({
      id: 'r',
      type: 'tcp_relay',
      position_x: 145,
      position_y: -40,
      data: { relay_id: 'wl', target_id: 'ru', backend: 'nginx' },
    });
    graph.edges[0].target_block_id = 'r';
    graph.edges.push({ id: 're', source_block_id: 'r', target_block_id: 'e', condition: {} });
    const cfg = {
      flow_id: 'one',
      mode: 'inject_hosts_relays',
      project_id: 'p',
      can_edit: true,
      block_types: ['gateway_root', 'entry_node', 'transit_node', 'internet', 'warp', 'tcp_relay'],
      listeners: [
        {
          id: 'wl',
          target_id: 'ru',
          name: 'WL-2',
          bridge: 'RU-5',
          backend: 'nginx',
          listen_ip: '192.0.2.4',
          client_address: 'relay.example.org',
          port: 443,
          server_name: 'test.example',
        },
        {
          id: 'wl3',
          target_id: 'ru',
          name: 'WL-3',
          bridge: 'RU-5',
          backend: 'systemd',
          listen_ip: '192.0.2.8',
          port: 443,
          server_name: 'test.example',
        },
      ],
    };
    const writes = [],
      errors = [],
      otherWrites = [];
    const settings = { mode: 'inject_hosts_relays', can_edit: true, fingerprints: ['chrome','firefox'],
      disable_xhttp_ping: false, fingerprint:'chrome', presets:[], xhttp:{mode:'auto'}, recommended:{mode:'inject_hosts'},
      modes:[{id:'inject_hosts', title:'Хосты'}, {id:'inject_hosts_relays', title:'Хосты с мостами'}]};
    const changes = [];
    let conflict = false;
    const site = {
      target_id: 'ru',
      port: 443,
      backend: 'nginx',
      domains: ['relay.example.org'],
      updated_at: '2026-01-01T00:00:00Z',
      can_site: true,
    };
    const siteChanges = [];
    const browser = await chromium.launch();
    try {
      const page = await browser.newPage({ locale: 'ru-RU', viewport: { width: 1440, height: 960 } });
      page.setDefaultTimeout(4500);
      page.on('pageerror', (e) => {
        errors.push(e.message);
      });
      await page.context().addCookies([{ url: 'https://test.invalid/', name: 'axo_authed', value: '1' }]);
      await page.addInitScript(() => sessionStorage.setItem('axo.workspace', 'p'));
      await page.route('**/*', async (r) => {
        const u = new URL(r.request().url()),
          k = u.pathname;
        if (u.host !== 'test.invalid') return r.abort();
        if (k === '/axottle-assets/flow-tools.js')
          return r.fulfill({
            contentType: 'text/javascript',
            body: adapter ? fs.readFileSync(adapter) : 'export const panelFetch = window.fetch.bind(window);',
          });
        if (k === '/api/v1/connection-units/one/subscription') throw Error('obsolete subscription endpoint');
        if (k === '/api/v1/connection-units/one/delivery') {
          assert.equal(r.request().headers()['x-axottle-project'],'p');
          return r.fulfill({json:{active:true,version:4,hosts:[{name:'Entry',address:'2001:db8::1',port:'443'}]}});
        }
        if (k === '/api/v1/connection-units/one/configurator') {
          if (r.request().method()==='PUT') {
            assert.equal(r.request().headers()['x-axottle-project'],'p');
            changes.push(r.request().postDataJSON());
            Object.assign(settings, changes.at(-1));
          }
          return r.fulfill({ json:settings });
        }
        if (k.startsWith('/api/')) {
          if (r.request().method() !== 'GET' && k.startsWith('/api/v1/connection-units/')) {
            if (!k.endsWith('/graph')) otherWrites.push(k);
            else {
              assert.equal(r.request().method(), 'PUT');
              if (adapter)
                assert.equal(r.request().headers()['x-axottle-graph-stamp'], 'revision-' + writes.length);
              const doc = r.request().postDataJSON();
              if (conflict) return r.fulfill({ status: 409, json: { error: 'Вход изменился' } });
              assert.equal(doc.relay_graph_version, 1);
              writes.push(doc);
              Object.assign(graph, doc);
            }
          }
          if (k.endsWith('/one/resources')) assert.equal(r.request().headers()['x-axottle-project'], 'p');
          if (k.endsWith('/install/relay-status')) return r.fulfill({ json: site });
          if (k.endsWith('/install/relay-site')) {
            const body = r.request().postDataJSON();
            siteChanges.push(body);
            site.site = body.page.site;
            return r.fulfill({ json: { ok: true } });
          }
          const fixtures = {
            '/api/v1/node-groups/p1': {
              id: 'p1',
              project_id: 'p',
              name: 'Pool',
              type: 'transit_pool',
              revision: 'a',
              policy: { strategy: 'leastPing' },
              members: [],
              graph: { blocks: [], edges: [], layout: {} },
              flow_usage_count: 2,
            },
            '/api/v1/node-groups/p1/graph': { blocks: [], edges: [], layout: {} },
            '/api/v1/node-groups': { groups: [] },
            '/api/v1/connection-units/one': unit,
            '/api/v1/connection-units/one/graph': graph,
            '/api/v1/connection-units/one/resources': cfg,
            '/api/v1/node-groups/p1/resources': {
              flow_id: 'p1',
              project_id: 'p',
              can_edit: true,
              block_types: ['transit_node', 'warp', 'external_proxy', 'external_transit_node', 'blackhole', 'route_rule'],
            },
            '/api/v1/node-groups/p1/rollout': {pool_id:'p1',can_apply:false,flows:[]},
            '/api/v1/node-groups/p1/geo': {members:[]},
            '/api/v1/connection-units': { units: [unit] },
            '/api/v1/auth/me': { ...op, user: op, admin: op, authenticated: true },
            '/api/v1/projects': { projects, items: projects, current_project_id: 'p' },
            '/api/v1/nodes': { nodes: [], items: [] },
            '/api/v1/setup/status': {
              setup_complete: true,
              admin_created: true,
              has_admin: true,
              sealed: false,
              needs_setup: false,
              initialized: true,
              completed: true,
              setup_required: false,
            },
            '/api/v1/core/status': { status: 'ok', native_engine: true },
          };
          return r.fulfill({
            headers: k.endsWith('/graph') ? { 'X-Axottle-Graph-Stamp': 'revision-' + writes.length } : {},
            json: fixtures[k] || {},
          });
        }
        const f = path.join(ui, k.startsWith('/new/connection-units/') ? '/new/connection-units/_.html' : k);
        if (fs.existsSync(f) && fs.statSync(f).isFile()) return r.fulfill({ path: f });
        return r.fulfill({ status: 404, body: '' });
      });
      const url = 'https://test.invalid/new/connection-units/one?tab=canvas';
      const button = (name, root = page) => root.getByRole('button', { name, exact: true });
      const card = page.locator('[data-axo-relay=ru]');
      const canvas = page.locator('.react-flow__pane').first();
      const palette = page.locator('[data-flow-palette="axottle"]');
      const modal = page.locator('[role="dialog"],dialog').first();
      const saved = async (action) => {
        const response = page.waitForResponse(
          (r) => r.request().method() === 'PUT' && r.url().endsWith('/graph'),
          {
            timeout: 6500,
          },
        );
        await Promise.all([response, action()]);
      };
      const node = (id) => page.locator('.react-flow__node[data-id="' + id + '"]');
      async function selectWithoutToolbar(id) {
        const block = node(id);
        await block.click();
        await page.locator('.react-flow__node.selected[data-id="' + id + '"]').waitFor();
        assert.equal(await button('Дублировать').count(), 0);
        assert.equal(await button('Удалить блок').count(), 0);
      }
      const links = () => graph.edges.map((e) => e.source_block_id + '>' + e.target_block_id).sort();
      const connect = async (a, b) => {
        const start = await node(a).locator('.react-flow__handle.source').first().boundingBox();
        const end = await node(b).locator('.react-flow__handle.target').first().boundingBox();
        assert(start && end);
        await page.mouse.move(start.x + start.width / 2, start.y + start.height / 2);
        await page.mouse.down();
        await page.mouse.move(end.x + end.width / 2, end.y + end.height / 2, { steps: 22 });
        await page.mouse.up();
      };
      await page.goto(url);
      await card.filter({ hasText: 'WL-2 → RU-5' }).waitFor();
      assert.equal(await page.evaluate(() => window.axottleRelayPalette), undefined);
      assert.equal(await palette.count(), 1);
      assert.equal(await palette.locator('button[data-onboarding]').count(), 5);
      assert.equal(await button('HAProxy', palette).count(), 0);
      assert.equal(await palette.locator('[data-onboarding="canvas.palette.entry_node"]').isDisabled(), true);
      assert.equal(await node('r').locator('.react-flow__handle').count(), 2);
      await card.dblclick();
      await modal.getByText('Nginx Stream', { exact: true }).first().waitFor();
      await modal.getByText('relay.example.org:443', { exact: true }).waitFor();
      await modal.getByText('test.example', { exact: true }).waitFor();
      assert.equal(
        await modal.getByRole('link', { name: /Сервисы ноды/ }).getAttribute('href'),
        '/new/nodes/wl?tab=services',
      );
      assert.equal(await modal.locator('summary').count(), 0);
      assert.deepEqual(siteChanges, []);
      await button('Отмена', modal).click();
      assert.deepEqual(writes, []);
      await selectWithoutToolbar('r');
      await saved(() => page.keyboard.press('Backspace'));
      assert.deepEqual(links(), ['e>z']);
      assert(!graph.blocks.some((n) => n.type === 'tcp_relay'));
      await saved(() =>
        button('Nginx Stream', palette).dragTo(canvas, { targetPosition: { x: 220, y: 108 } }),
      );
      assert.equal(await modal.count(), 0);
      assert.deepEqual(links(), ['e>z']);
      const draft = graph.blocks.find((n) => n.type === 'tcp_relay');
      assert.equal(draft.status, 'incomplete');
      assert.equal(draft.data.backend, 'nginx');
      assert.equal(draft.data.relay_id, undefined);
      const id = draft.id;
      await page.reload();
      await node(id).getByText('Сервер не выбран').waitFor();
      await node(id).dblclick();
      await modal.locator('[aria-label="Сервер и порт"]').first().click();
      await page.getByText('WL-2 · TCP/443', { exact: true }).last().click();
      await modal.locator('input[aria-label="Название"]').fill('Мой ретранслятор');
      await saved(() => button('Сохранить', modal).click());
      const configured = graph.blocks.find((n) => n.id === id);
      assert.deepEqual(configured.data, {
        name: 'Мой ретранслятор',
        backend: 'nginx',
        relay_id: 'wl',
        target_id: 'ru',
      });
      assert.deepEqual(links(), ['e>z']);
      await saved(() => connect('g', id));
      await saved(() => connect(id, 'e'));
      assert.deepEqual(links(), ['e>z', 'g>' + id, id + '>e'].sort());
      await page.reload();
      await card.filter({ hasText: 'WL-2 → RU-5' }).waitFor();
      await node(id).getByText('Мой ретранслятор').waitFor();
      await selectWithoutToolbar(id);
      const writesBeforeCopy = writes.length;
      await page.keyboard.press('Control+c');
      await page.keyboard.press('Control+v');
      assert.equal(await page.locator('[data-axo-relay]').count(), 1);
      assert.equal(writes.length, writesBeforeCopy);
      assert.deepEqual(links(), ['e>z', 'g>' + id, id + '>e'].sort());
      await saved(() => button('systemd', palette).click());
      const sys = graph.blocks.find((n) => n.data.backend === 'systemd');
      assert.equal(sys.status, 'incomplete');
      assert.equal(graph.edges.length, 3);
      await node(sys.id).dblclick();
      await modal.getByText('systemd', { exact: true }).first().waitFor();
      await modal.locator('[aria-label="Сервер и порт"]').first().click();
      await page.getByText('WL-3 · TCP/443', { exact: true }).last().click();
      await saved(() => button('Сохранить', modal).click());
      assert.equal(graph.blocks.find((n) => n.id === sys.id).data.relay_id, 'wl3');
      await selectWithoutToolbar(sys.id);
      await saved(() => page.keyboard.press('Backspace'));
      assert(!graph.blocks.some((n) => n.id === sys.id));
      conflict = true;
      const beforeConflict = JSON.stringify(graph);
      await saved(() => button('systemd', palette).click());
      assert.equal(JSON.stringify(graph), beforeConflict);
      conflict = false;
      cfg.listeners = [];
      await page.reload();
      await node(id).getByText('Ретранслятор недоступен').waitFor();
      await node(id).dblclick();
      await modal.getByText(/Нет проверенных серверов/).waitFor();
      await button('Отмена', modal).click();
      // The same canvas on an engine that supports HAProxy retains its native editor.
      cfg.block_types.push('l4_relay', 'blackhole', 'external_proxy', 'external_transit_node', 'external_ingress');
      await page.reload();
      await button('HAProxy', palette).waitFor();
      assert.equal(await palette.locator('button[data-onboarding]').count(), 10);
      assert.equal(await button('OpenFlux', palette).count(), 0);
      await saved(() => button('HAProxy', palette).dragTo(canvas, { targetPosition: { x: 225, y: 230 } }));
      const ha = graph.blocks.find((n) => n.type === 'l4_relay');
      assert.equal(ha.data.haproxy_resource_id, '');
      await selectWithoutToolbar(ha.id);
      await node(ha.id).dblclick();
      await modal.getByText('HAProxy на холсте').waitFor();
      await button('Отмена', modal).click();
      await saved(() => palette.locator('[data-onboarding="canvas.palette.blackhole"]').click());
      assert.equal(graph.blocks.find((b) => b.type === 'blackhole').data.response_type, 'none');
      for (const type of ['external_ingress', 'external_proxy', 'external_transit_node']) {
        await saved(() => palette.locator('[data-onboarding="canvas.palette.' + type + '"]').click());
        const added = graph.blocks.find((b) => b.type === type);
        assert(added, type);
        if (type === 'external_ingress') assert(links().includes('g>' + added.id));
        else assert(links().includes(added.id + '>z'));
        if (type === 'external_transit_node') {
          await modal.locator('textarea').first().waitFor();
          await page.reload();
          await node(added.id).waitFor();
        }
      }
      await page.setViewportSize({ width: 390, height: 844 });
      await page.reload();
      await button('systemd', palette).waitFor();
      await page.setViewportSize({ width: 1440, height: 960 });
      cfg.can_edit = false;
      await page.reload();
      await node(id).getByText('TCP-ретранслятор').waitFor();
      assert.equal(await palette.count(), 0);
      assert.equal(await button('HAProxy').count(), 0);
      assert.equal(await button('Nginx Stream').count(), 0);
      const sourceSettings = adapter && await page.locator('meta[name="axottle-studio"]').count();
      if (sourceSettings) {
        await page.setViewportSize({width:1250,height:910});
        await page.goto('https://test.invalid/new/connection-units/one?tab=settings');
        const panel = page.locator('[data-flow-panel="configurator"]');
        await panel.locator('[data-mode="inject_hosts"]').click();
        await panel.locator('[data-mode="inject_hosts"][aria-pressed=true]').waitFor();
        assert.deepEqual(changes,[{mode:'inject_hosts'}]);
        assert.equal(await page.locator('[data-ops-kind=configurator]').count(),0);
        await page.locator('[data-flow-panel=xrayjson]').waitFor();
        await page.getByRole('tab',{name:'Выдача подписки',exact:true}).click();
        const delivery = page.locator('[data-flow-panel=delivery]');
        await delivery.getByText('[2001:db8::1]:443',{exact:true}).waitFor();
        assert.equal(await panel.isVisible(),false);
        await page.getByRole('tab',{name:'Конфигурация',exact:true}).click();
        await panel.waitFor();
        assert.equal(await delivery.count(),0);
        await page.reload();
        await panel.locator('[data-mode="inject_hosts"][aria-pressed=true]').waitFor();
      }
      await page.goto('https://test.invalid/new/connection-units/p1?kind=transit_pool');
      await page.locator('[data-onboarding^="canvas.palette."]').first().waitFor();
      assert.equal(await button('systemd').count(), 0);
      assert.equal(await palette.locator('button[data-onboarding]').count(), 6);
      assert.equal(await palette.locator('[data-onboarding="canvas.palette.route_rule"]').count(), 1);
      if (sourceSettings) {
        await page.locator('[data-pool-rollout="p/p1"]').click();
        await page.locator('dialog[data-pool-review="p1"]').waitFor();
        await page.keyboard.press('Escape');
        await page.getByRole('tab',{name:'Гео',exact:true}).click();
        await page.locator('[data-axo-pool-geo-panel=p1]').waitFor();
        await page.getByRole('tab',{name:'Холст',exact:true}).click();
        await palette.waitFor();
        assert.equal(await page.locator('[data-axo-pool-geo-panel]').count(),0);
      }
      assert.deepEqual(errors, []);
      assert.deepEqual(otherWrites, []);
    } finally {
      await browser.close();
    }
  },
);
