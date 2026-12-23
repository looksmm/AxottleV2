'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const source = ['./horizon/web/colors.js', './admin.js'].map(file => fs.readFileSync(require.resolve(file), 'utf8')).join('\n');
const tick = () => new Promise(setImmediate);
const page = () => ({
  project_id: 'p',
  connection_id: 'c',
  page_id: 'one',
  name: 'Sample',
  revision: 'v1',
  deploy: true,
  settings: {
    brand: 'Brand',
    title: 'Title',
    description: 'D',
    support: 'https://example.test',
    logo: '',
    info: 'cards',
    guide: 'timeline',
    hide_link: false,
    show_keys: false,
    apps: {
      ios: [
        {
          index: 0,
          name: 'One',
          featured: true,
          blocks: [
            {
              title: { ru: 'Тест', en: 'Test' },
              description: { ru: 'Текст', en: 'Body' },
              buttons: [{ type: 'external', url: 'https://example.test', text: { en: 'Open' } }],
            },
          ],
        },
        { index: 1, name: 'Two', featured: false, blocks: [] },
      ],
      linux: [],
    },
  },
});
const reply = (value, status = 200) => ({ ok: status === 200, status, json: async () => structuredClone(value) });
function fixture() {
  const calls = [],
    confirm = [],
    state = { workspace: 'p', next: () => reply(page()), answer: () => true };
  const request = (url, options) => {
    const call = { ...options, url, body: options.body && JSON.parse(options.body) };
    calls.push(call);
    return state.next(call);
  };
  const customElements = { get: () => undefined, define: () => {} };
  const document = Object.assign(new EventTarget(), { documentElement: { lang: 'ru' } });
  const runtime = new Function(
    'customElements',
    'HTMLElement',
    'sessionStorage',
    'document',
    'window',
    'fetch',
    'decoratePanel',
    source + '\nreturn {Editor,validate,validPage,normalized,rebase};',
  )(customElements, class {}, { getItem: () => state.workspace }, document, new EventTarget(), request, () => {});
  const editor = new runtime.Editor();
  Object.assign(editor, {
    project: 'p',
    isConnected: true,
    lang: 'en',
    draw() {},
    querySelector: () => null,
    delivery() {},
    notify(message) {
      this.message = message;
    },
    confirmAction(...args) {
      confirm.push(args);
      return state.answer();
    },
  });
  editor.clear('ready');
  editor.cid = 'c';
  editor.pid = 'one';
  editor.accept(page());
  function change() {
    editor.settings.brand = 'Draft';
    editor.dirty = true;
  }
  return { editor, calls, confirm, state, change, document, ...runtime };
}

test('GET validates the entire scope, then reads settings and the optional server independently', async () => {
  const { editor, calls, state } = fixture();
  const sequence = [
    { project_id: 'p', connections: [{ id: 'c', name: 'Primary' }] },
    { project_id: 'p', connection_id: 'c', pages: [{ uuid: 'one', name: 'First' }] },
    page(),
    { project_id: 'p', connection_id: 'c', server: null },
  ];
  state.next = () => reply(sequence.shift());
  await editor.load('', '');
  await tick();
  assert.equal(editor.state, 'ready');
  assert.equal(editor.settings.brand, 'Brand');
  assert.equal(calls.length, 4);
  assert.ok(calls.every((call) => call.method === 'GET' && call.headers['X-Axottle-Project'] === 'p'));
  assert.match(calls[2].url, /connection_id=c&page_id=one/);
  assert.match(calls[3].url, /server\?connection_id=c/);
});

test('empty, denied, malformed and stale list responses are distinct', async () => {
  for (const [response, expected] of [
    [reply({ project_id: 'p', connections: [] }), 'empty'],
    [reply({}, 403), 'denied'],
    [reply({ project_id: 'p', connections: {} }), 'error'],
    [reply({ project_id: 'another', connections: [] }), 'error'],
  ]) {
    const { editor, state } = fixture();
    state.next = () => response;
    await editor.load('', '');
    assert.equal(editor.state, expected);
    assert.equal(editor.data, null);
  }
  const { editor, state } = fixture();
  const pending = Promise.withResolvers();
  state.next = () => pending.promise;
  const slow = editor.load('', '');
  state.next = () => reply({}, 403);
  await editor.load('', '');
  pending.resolve(reply({ project_id: 'p', connections: [] }));
  await slow;
  assert.equal(editor.state, 'denied');
});

test('draft survives a 409 and subsequent 503, rebase is explicit and never writes by itself', async () => {
  const { editor, calls, change, state } = fixture();
  change();
  state.next = () => reply({}, 409);
  await editor.save();
  await editor.save();
  assert.equal(calls.length, 1);
  assert.equal(editor.problem, 'conflict');
  assert.equal(editor.settings.brand, 'Draft');
  assert.ok(editor.dirty);
  state.next = () => reply({}, 503);
  await editor.verify();
  assert.equal(editor.note, 'checkFailed');
  const remote = page();
  remote.settings.title = 'Updated';
  remote.revision = 'v2';
  state.next = () => reply(remote);
  await editor.verify();
  editor.merge();
  assert.equal(editor.settings.brand, 'Draft');
  assert.equal(editor.settings.title, 'Updated');
  assert.deepEqual(
    calls.map((c) => c.method),
    ['PUT', 'GET', 'GET'],
  );
  state.next = ({ body }) => reply({ ...remote, revision: 'v3', settings: body.settings });
  await editor.save();
  assert.equal(calls.at(-1).body.revision, 'v2');
  assert.equal(editor.dirty, false);
  assert.equal(editor.note, 'saved');
});

test('ambiguous writes require a read, even when the response had status 200', async () => {
  for (const response of [reply({}, 502), reply(page()), reply({ ...page(), page_id: 'wrong' }), reply({})]) {
    const { editor, calls, change, state } = fixture();
    change();
    state.next = () => response;
    await editor.save();
    assert.equal(editor.problem, 'unconfirmed');
    await editor.save();
    const saved = page();
    saved.settings.brand = 'Draft';
    saved.revision = 'v2';
    state.next = () => reply(saved);
    await editor.verify();
    assert.equal(editor.note, 'matched');
    assert.equal(editor.dirty, false);
    assert.deepEqual(
      calls.map((c) => c.method),
      ['PUT', 'GET'],
    );
  }
});

test('reordering sends original indexes and accepts fresh indexes returned by Remnawave', async () => {
  const { editor, calls, state, normalized } = fixture();
  editor.settings.apps.ios.reverse();
  editor.dirty = true;
  state.next = ({ body }) => reply({ ...page(), revision: 'v2', settings: normalized(body.settings) });
  await editor.save();
  assert.equal(calls[0].body.settings.apps.ios[0].index, 1);
  assert.equal(editor.settings.apps.ios[0].index, 0);
  assert.equal(editor.settings.apps.ios[0].name, 'Two');
  assert.equal(editor.note, 'saved');
});

test('two independent app edits never silently overwrite one another', () => {
  const { rebase } = fixture();
  const base = page().settings,
    draft = page().settings,
    remote = page().settings;
  draft.apps.ios.reverse();
  remote.apps.ios[0].featured = false;
  assert.equal(rebase(base, draft, remote), null);
});

test('validates changed links, Unicode lengths and non-visible instructions', async () => {
  for (const mutate of [
    (d) => {
      d.brand = '🐾'.repeat(129);
    },
    (d) => {
      d.support = 'http://example.test';
    },
    (d) => {
      d.logo = 'https://user@example.test';
    },
    (d) => {
      d.apps.ios[0].blocks[0].buttons[0].url = 'broken';
    },
    (d) => {
      d.apps.ios[0].blocks[0].description.ru = 'я'.repeat(8001);
    },
  ]) {
    const { editor, calls, confirm } = fixture();
    editor.platform = 'linux';
    editor.dirty = true;
    mutate(editor.settings);
    await editor.save();
    assert.ok(editor.message);
    assert.equal(confirm.length, 0);
    assert.equal(calls.length, 0);
  }
  const { editor, validate } = fixture();
  editor.settings.brand = '🐾'.repeat(128);
  assert.equal(validate(editor.settings, editor.data.settings, editor.t), '');
});

test('double submit, pending confirmation and project change cannot dispatch duplicate PUTs', async () => {
  const { editor, calls, change, state, confirm } = fixture();
  change();
  const prompt = Promise.withResolvers();
  state.answer = () => prompt.promise;
  const save = editor.save();
  await editor.save();
  assert.equal(confirm.length, 1);
  state.workspace = 'another';
  prompt.resolve(true);
  await save;
  assert.equal(calls.length, 0);
  state.workspace = 'p';
  const pending = Promise.withResolvers();
  state.next = () => pending.promise;
  const write = editor.save();
  await tick();
  assert.ok(editor.saving);
  assert.equal(await editor.leave(), false);
  await editor.save();
  await editor.reset();
  assert.equal(calls.length, 1);
  pending.resolve(reply({}, 403));
  await write;
  assert.equal(editor.state, 'denied');
  assert.equal(editor.settings, null);
});

test('read-only pages forbid saving and access loss during conflict verification clears data', async () => {
  const { editor, calls, change, state } = fixture();
  change();
  editor.data.deploy = false;
  await editor.save();
  assert.equal(calls.length, 0);
  editor.problem = 'conflict';
  state.next = () => reply({}, 401);
  await editor.verify();
  assert.equal(editor.state, 'denied');
  assert.equal(editor.data, null);
});

test('DNS action binds the exact domain and revision to the confirmed workspace, no automatic POST retries', async () => {
  const { editor, calls, state, confirm } = fixture();
  const server = { domain: 'example.test', revision: 'server-1', origin: 'origin', target: 'target',
    current: 'origin', ...installedRole, origin_ready: true };
  editor.server = { server, manage: true };
  state.next = () => reply({}, 502);
  await editor.serverStatus('move');
  assert.equal(confirm[0][2], server.domain);
  assert.equal(confirm[0][3], true);
  assert.deepEqual(calls[0].body, { action: 'move', domain: server.domain, revision: server.revision });
  assert.equal(editor.serverError, 'pending');
  assert.ok(!editor.saving);
  await editor.serverStatus('move');
  assert.equal(calls.length, 1);
});

test('project attribute and selected workspace must agree before reading or writing', async () => {
  const { editor, calls, change, confirm } = fixture();
  change();
  editor.dataset = { project: 'different' };
  await editor.save();
  assert.equal(calls.length, 0);
  assert.equal(confirm.length, 0);
});

test('changed content with a stale revision is not confirmed, even by a later read', async () => {
  const { editor, state, change } = fixture();
  change();
  const response = page();
  response.settings.brand = 'Draft';
  state.next = () => reply(response);
  await editor.save();
  assert.equal(editor.problem, 'unconfirmed');
  await editor.verify();
  assert.equal(editor.note, 'checkFailed');
  assert.equal(editor.dirty, true);
  response.revision = 'v2';
  await editor.verify();
  assert.equal(editor.note, 'matched');
  assert.equal(editor.dirty, false);
});

test('an explicit loss of deploy rights takes effect immediately, missing rights cannot confirm success', async () => {
  const { editor, state, change } = fixture();
  change();
  state.next = ({ body }) => reply({ ...page(), revision: 'v2', settings: body.settings, deploy: undefined });
  await editor.save();
  assert.equal(editor.problem, 'unconfirmed');
  state.next = () => reply({ ...page(), deploy: false });
  await editor.verify();
  assert.equal(editor.data.deploy, false);
  assert.equal(editor.note, 'readOnly');
  const lost = fixture();
  lost.change();
  lost.state.next = () => reply({ ...page(), deploy: false });
  await lost.editor.save();
  assert.equal(lost.editor.data.deploy, false);
  assert.equal(lost.editor.note, 'readOnly');
});

function openSample() {
  const { editor, state, change, document } = fixture();
  change();
  document.defaultView = new EventTarget();
  const button = {};
  const frame = { ownerDocument: document, contentWindow: {} };
  const dialog = {
    setAttribute() {},
    querySelector: (selector) => (selector === 'iframe' ? frame : {}),
    showModal() { this.open = true; },
    remove() { this.open = false; },
  };
  document.createElement = () => dialog;
  editor.querySelector = (selector) => (selector === '[data-preview]' ? button : {});
  editor.append = () => {};
  editor.settings.brand = '</script><em>$&</em>';
  const pending = editor.preview();
  const received = [];
  let closed = false;
  const port = {
    postMessage: (value) => received.push(value),
    close: () => { closed = true; },
  };
  const ready = (source = frame.contentWindow, origin = 'null') => {
    document.defaultView.dispatchEvent(Object.assign(new Event('message'), {
      data: 'axottle:subscription-preview', origin, source, ports: [port],
    }));
  };
  return { editor, state, frame, dialog, button, pending, received, port, ready, closed: () => closed };
}

test('only the current sandbox receives the sample and only once', async () => {
  const sample = openSample();
  const { editor, frame, dialog, ready, received, port } = sample;
  assert.equal(dialog.open, true);
  assert.match(dialog.innerHTML, /sandbox="allow-scripts"/);
  assert.equal(frame.src, '/axottle-assets/subscription-preview.html');
  assert.equal(frame.srcdoc, undefined);
  ready({});
  ready(frame.contentWindow, 'https://example.test');
  assert.equal(received.length, 0);
  ready();
  ready();
  assert.equal(received.length, 1);
  assert.equal(received[0].settings.brand, editor.settings.brand);
  port.onmessage({data:true});
  await sample.pending;
  assert(sample.closed());
  assert.equal(sample.button.disabled, false);
  assert.equal(editor.dirty, true);
});

test('closing a preview or changing projects detaches the listener before sending a sample', async () => {
  for (const stop of [s => s.dialog.onclose(), s => s.editor.cancel.abort(), s => { s.state.workspace = 'q'; }]) {
    const sample = openSample();
    stop(sample);
    sample.ready();
    await sample.pending;
    assert.equal(sample.received.length, 0);
    assert.equal(sample.editor.dirty, true);
  }
});

test('failed sandbox rendering leaves the draft ready for a retry', async () => {
  const sample = openSample();
  sample.ready();
  sample.port.onmessage({data:false});
  await sample.pending;
  assert.match(sample.editor.message, /Preview unavailable/);
  assert.equal(sample.button.disabled, false);
  assert.equal(sample.editor.dirty, true);
  assert(sample.closed());
});

test('an earlier server report cannot grant delivery actions after page deployment is revoked', async () => {
  const { editor, confirm, calls } = fixture();
  editor.server = { server: { domain: 'example.test', revision: 'r' }, manage: true };
  editor.accept({ ...page(), deploy: false });
  await editor.serverStatus('update');
  assert.equal(confirm.length, 0);
  assert.equal(calls.length, 0);
});

const noManagement = () => ({
  project_id: 'p',
  connection_id: 'c',
  can_inspect: true,
  manage: false,
  server: null,
  delivery: { domain: 'sub.example.org', prefix: 'sub', check_only: true },
  partners: [{ id: 'one', domain: 'partner.example.org' }],
});
const inspection = (partner = '') => ({
  project_id: 'p',
  connection_id: 'c',
  partner,
  inspection: {
    domain: partner ? 'partner.example.org' : 'sub.example.org',
    prefix: partner ? '' : 'sub',
    checked: 1893456000,
    certificate: '2031-01-01T00:00:00Z',
    settings: {
      version: '3.4.11',
      pages: 1,
      remarks: { EXPIRED: true, DISABLED: true, LIMITED: false },
      custom: true,
      squad: partner ? 'linked' : undefined,
    },
    gateway: partner ? true : undefined,
    probe: 'checked',
    status: 'EXPIRED',
    direct: partner ? { browser: 'html', client: 'remarks' } : undefined,
    public: { browser: 'html', client: 'remarks' },
  },
});
function deliveryView(editor) {
  const slot = {
    innerHTML: '',
    querySelector: () => null,
    querySelectorAll: () => [],
    insertAdjacentHTML(_, html) {
      this.innerHTML += html;
    },
  };
  editor.querySelector = (selector) => (selector === '[data-delivery]' ? slot : null);
  delete editor.delivery;
  editor.delivery();
  return slot;
}

function roleReport(state = 'ready', fields = {}) {
  return {
    project_id: 'p', connection_id: 'c', manage: true,
    server: {
      domain: 'sub.example.org', revision: 'v1', origin: 'origin', target: 'target', current: 'origin',
      installed: false, ready: false, https: false, synced: false, healthy: false, origin_ready: true,
      agent: { name: 'EU-1 <test> & "name"', state }, ...fields,
    },
  };
}
const installedRole = {
  installed: true, ready: true, healthy: true, https: true, synced: true, days: 12, pages: 4,
  checked: 1_800_000_000, evaluated_at: 1_800_000_010, checked_until: 1_800_000_660,
};

test('switch readiness separates service, certificate, sync, external report, rollback and link inspection', async () => {
  const { editor, state, calls, confirm } = fixture();
  const slot = deliveryView(editor);
  for (const [key, fields] of [
    ['role', { installed: false }],
    ['https', { days: 0 }],
    ['https', { https: false }],
    ['sync', { pages: 0 }],
    ['sync', { synced: false }],
    ['external', { healthy: false }],
    ['rollback', { origin_ready: false }],
  ]) {
    state.next = () => reply({ ...roleReport('ready', { ...installedRole, ...fields }), can_inspect: true });
    await editor.serverStatus();
    assert.ok(slot.innerHTML.includes(`data-check="${key}" data-state="warn"`), key);
    assert.match(slot.innerHTML, /Check browser and Happ responses for the service link separately/);
    assert.match(slot.innerHTML, /data-delivery-inspect="main"/);
    assert.match(slot.innerHTML, /<time datetime="/);
    assert.doesNotMatch(slot.innerHTML, /Ready to switch|data-server-action="(move|rollback)"/);
    await editor.serverStatus('move');
  }
  assert.equal(confirm.length, 0);
  assert.ok(calls.every(call => call.method === 'GET'));
});

test('missing, future and expired reports cannot offer a switch even with a positive ready flag', async t => {
  const now = 1_700_000_000;
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: now * 1000 });
  const { editor, state, calls, confirm } = fixture();
  const slot = deliveryView(editor);
  const legacy = { evaluated_at: undefined, checked_until: undefined };
  for (const [reason, fields] of [
    ['missing', { checked: 0 }],
    ['missing', { checked: null }],
    ['missing', { checked: 1e15 }],
    ['missing', { evaluated_at: undefined }],
    ['stale', { checked_until: 0 }],
    ['stale', { checked_until: undefined }],
    ['stale', { checked_until: installedRole.checked + 661 }],
    ['stale', { evaluated_at: installedRole.checked + 660 }],
    ['future', { checked: installedRole.evaluated_at + 1 }],
    ['future', { ...legacy, checked: now + 1 }],
    ['stale', { ...legacy, checked: now - 660 }],
  ]) {
    state.next = () => reply(roleReport('ready', { ...installedRole, ...fields }));
    await editor.serverStatus();
    assert.ok(slot.innerHTML.includes(`data-monitor="${reason}"`), JSON.stringify(fields));
    assert.doesNotMatch(slot.innerHTML, /Ready to switch|data-server-action="move"|Invalid Date/);
    await editor.serverStatus('move');
  }
  assert.equal(confirm.length, 0);
  assert.ok(calls.every(call => call.method === 'GET'));
  state.next = () => reply(roleReport('ready', { ...installedRole, ...legacy, checked: now - 659 }));
  await editor.serverStatus();
  assert.match(slot.innerHTML, /data-server-action="move"/);
  t.mock.timers.tick(1000);
  editor.delivery();
  assert.match(slot.innerHTML, /Report expired/);
  assert.doesNotMatch(slot.innerHTML, /data-server-action="move"/);
});

test('Core time governs expiry across slow reads, redraws and an idle tab without replacing the editor', async t => {
  // The device is years ahead of Core. Three seconds remain at evaluation.
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 2_000_000_000_000 });
  const { editor, state, calls, document, change } = fixture();
  change();
  const slot = deliveryView(editor);
  state.next = () => {
    t.mock.timers.tick(900);
    return reply(roleReport('ready', { ...installedRole, evaluated_at: installedRole.checked_until - 3 }));
  };
  await editor.serverStatus();
  assert.match(slot.innerHTML, /data-server-action="move"/);
  t.mock.timers.tick(1000);
  editor.lang = 'ru';
  editor.delivery();
  assert.match(slot.innerHTML, /Готов к переносу/);
  const checks = { dataset: { monitor: 'ok' } };
  const status = {};
  const move = { remove() { this.removed = true; } };
  const reload = { focus() { document.activeElement = this; } };
  document.activeElement = move;
  editor.querySelector = selector => ({
    '[data-server-checks]': checks,
    '[data-server-status]': status,
    '[data-server-action=move]': move,
    '[data-server-action=""]': reload,
  })[selector] || null;
  editor.delivery = () => assert.fail('must not replace editor content');
  // Return to a suspended tab before its throttled timeout fires.
  t.mock.timers.setTime(2_000_000_003_000);
  editor.refreshReadiness();
  assert.equal(checks.dataset.monitor, 'stale');
  assert.match(checks.innerHTML, /Отчёт устарел/);
  assert.match(status.textContent, /Перенос приостановлен/);
  assert.equal(move.removed, true);
  assert.equal(document.activeElement, reload);
  assert.equal(editor.settings.brand, 'Draft');
  assert.equal(editor.dirty, true);
  assert.equal(calls.length, 1);
  t.mock.timers.setTime(2_000_000_000_000);
  await editor.serverStatus('move');
  assert.equal(calls.length, 1);
});

test('expiry during DNS confirmation prevents the POST, and a fresh GET can re-enable it', async t => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 1_000_000_000_000 });
  const { editor, state, confirm, calls } = fixture();
  const slot = deliveryView(editor);
  const expiring = { ...installedRole, evaluated_at: installedRole.checked_until - 1 };
  state.next = () => reply(roleReport('ready', expiring));
  await editor.serverStatus();
  state.answer = () => {
    t.mock.timers.tick(1000);
    return true;
  };
  await editor.serverStatus('move');
  await editor.serverStatus('move');
  assert.equal(confirm.length, 1);
  assert.equal(calls.length, 1);
  state.next = () => reply(roleReport('ready', installedRole));
  await editor.serverStatus();
  assert.match(slot.innerHTML, /data-server-action="move"/);
  state.next = () => reply(roleReport('ready', {
    ...installedRole, current: 'target', checked_until: 0, healthy: false, ready: false,
  }));
  await editor.serverStatus('move');
  assert.deepEqual(calls.map(c => c.method), ['GET', 'GET', 'POST']);
  assert.match(slot.innerHTML, /DNS updated/);
  assert.match(slot.innerHTML, /Delivery active · check required/);
  assert.match(slot.innerHTML, /Report expired/);
  assert.match(slot.innerHTML, /data-server-action="rollback"/);
  assert.doesNotMatch(slot.innerHTML, /data-server-action="move"/);
});

test('agent installation names the selected node, preserves edits and requires a separate DNS confirmation', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const { editor, state, change, calls, confirm } = fixture();
  change();
  state.next = () => reply(roleReport('ready', { installation: 'staged' }));
  await editor.serverStatus();
  const slot = deliveryView(editor);
  assert.match(slot.innerHTML, /Node agent · <bdi>EU-1 &lt;test&gt; &amp; &quot;name&quot;<\/bdi>/);
  assert.match(slot.innerHTML, /subscription-page.md#установка-через-агента/);
  assert.match(slot.innerHTML, /Ready to install/);
  assert.doesNotMatch(slot.innerHTML, /<test>|Package staged|data-server-action="(update|move)"/);
  editor.lang = 'ru';
  editor.delivery();
  assert.match(slot.innerHTML, /Агент ноды/);
  assert.match(slot.innerHTML, /Агент сам подготовит файлы/);
  state.next = () => reply(roleReport('busy', { installation: 'running' }));
  await Promise.all([editor.serverStatus('install'), editor.serverStatus('install')]);
  assert.equal(confirm.length, 1);
  assert.match(confirm[0][0], /«EU-1 <test> & "name"» \(target\).*DNS не изменится/);
  assert.deepEqual(calls[1].body, {action:'install', domain:'sub.example.org', revision:'v1'});
  assert.match(slot.innerHTML, /Идёт установка/);
  assert.doesNotMatch(slot.innerHTML, /data-server-action="(update|move|install)"/);
  state.next = () => reply(roleReport('ready', { ...installedRole, revision:'v2' }));
  t.mock.timers.tick(10001);
  await tick();
  assert.match(slot.innerHTML, /Готов к переносу/);
  assert.doesNotMatch(slot.innerHTML, /data-server-action="(update|install)"/);
  await editor.serverStatus('update');
  await editor.serverStatus('install');
  assert.deepEqual(calls.map(c => c.method), ['GET','POST','GET']);
  state.next = () => reply(roleReport('ready', { ...installedRole, current:'target' }));
  await editor.serverStatus('move');
  assert.deepEqual(confirm[1].slice(2), ['sub.example.org', true]);
  assert.deepEqual(calls[3].body, {action:'move',domain:'sub.example.org',revision:'v2'});
  assert.equal(editor.settings.brand, 'Draft');
  assert.equal(editor.dirty, true);
});

test('agent problems explain the next step and disable installation and DNS without blocking rollback', async () => {
  for (const [status, hint] of Object.entries({
    offline: /axottle-agent/, unsupported: /flow-233/, busy: /текущего задания/,
    mismatch: /Сверьте ноду/, unavailable: /Core не получил/, prerequisite: /Docker Compose 2\.17\+ и Python 3\.11\+.*80 и 443/,
  })) {
    const { editor, state, calls, confirm } = fixture();
    editor.lang = 'ru';
    const read = async (fields) => {
      state.next = () => reply(roleReport(status, fields));
      await editor.serverStatus();
    };
    await read({installation:'staged'});
    const slot = deliveryView(editor);
    assert.match(slot.innerHTML, hint);
    assert.doesNotMatch(slot.innerHTML, /data-server-action="install"/);
    await editor.serverStatus('install');
    await read(installedRole);
    assert.doesNotMatch(slot.innerHTML, /Готов к переносу|data-server-action="update"/);
    assert.doesNotMatch(slot.innerHTML, /data-server-action="move"/);
    await editor.serverStatus('move');
    await read({ current: 'target', origin_ready: false });
    await editor.serverStatus('rollback');
    assert.doesNotMatch(slot.innerHTML, /data-server-action="rollback"/);
    assert.equal(confirm.length, 0);
    await read({ current:'target', agent:{name:'', state:status} });
    assert.match(slot.innerHTML, /Имя недоступно/);
    state.next = () => reply(roleReport('unavailable', {agent:{name:'',state:'unavailable'}}));
    await editor.serverStatus('rollback');
    await tick();
    assert.deepEqual(confirm[0].slice(2), ['sub.example.org', true]);
    assert.deepEqual(calls.filter(c => c.method === 'POST').map(c => c.body.action), ['rollback']);
    assert.equal(calls.at(-1).method, 'GET');
  }
});

test('agent mode requires a valid binding, deploy permission and fresh confirmation', async () => {
  const { editor, state, calls, confirm } = fixture();
  for (const agent of [null, {}, { name:'a', state:'constructor' }, { name:' ', state:'ready' }, { name:1, state:'offline' }]) {
    state.next = () => reply(roleReport('ready', { agent, installation:'staged' }));
    await editor.serverStatus();
    assert.equal(editor.server, null);
    await editor.serverStatus('install');
  }
  const report = roleReport('ready', {installation:'failed'});
  state.next = () => reply({ ...report, manage:false });
  await editor.serverStatus();
  const slot = deliveryView(editor);
  assert.doesNotMatch(slot.innerHTML, /data-server-action="install"/);
  assert.match(slot.innerHTML, /require owner access/);
  await editor.serverStatus('install');
  assert.equal(confirm.length, 0);
  state.next = () => reply(report);
  await editor.serverStatus();
  assert.match(slot.innerHTML, /Check the agent log/);
  state.answer = () => { editor.accept({ ...page(), deploy:false }); return true; };
  await editor.serverStatus('install');
  assert.equal(confirm.length, 1);
  assert.ok(calls.every(c => c.method === 'GET'));
});

test('agent role resumes after a lost response and temporary offline status using only reads', async (t) => {
  t.mock.timers.enable({apis:['setTimeout']});
  const { editor, state, calls } = fixture();
  state.next = () => reply(roleReport('ready', {installation:'staged'}));
  await editor.serverStatus();
  const slot = deliveryView(editor);
  state.next = () => reply({}, 503);
  await editor.serverStatus('install');
  assert.match(slot.innerHTML, /Installation status unavailable/);
  state.next = () => reply(roleReport('offline', {problem:'offline'}));
  t.mock.timers.tick(20001);
  await tick();
  assert.match(slot.innerHTML, /Offline/);
  await editor.serverStatus('install');
  state.next = () => reply(roleReport('ready', installedRole));
  t.mock.timers.tick(10001);
  await tick();
  assert.match(slot.innerHTML, /Ready to switch/);
  assert.equal(editor.waitForInstall, false);
  assert.deepEqual(calls.map(c => c.method), ['GET','POST','GET','GET']);
});

for (const outage of ['HTTP 503', 'unconfirmed target', 'lost install response']) {
  test('subscription role resumes read-only polling after ' + outage, async (t) => {
    t.mock.timers.enable({ apis: ['setTimeout'] });
    const { editor, state, calls, change } = fixture();
    const server = {
      domain: 'sub.example.org', revision: 'v1', origin: 'origin', target: 'target', current: 'origin',
      installed: false, ready: false, https: false, synced: false, healthy: false, origin_ready: true,
    };
    const status = (fields) => reply({ project_id: 'p', connection_id: 'c', manage: true, server: { ...server, ...fields } });
    editor.agentAllowed = true;
    editor.pane = 'server';
    change();
    state.next = () => status({ installation: 'staged' });
    await editor.serverStatus();
    const slot = deliveryView(editor);
    assert.match(slot.innerHTML, /Install role/);
    state.next = () => outage === 'lost install response' ? reply({}, 503) : status({ installation: 'running' });
    await editor.serverStatus('install');
    assert.deepEqual(calls[1].body, { action: 'install', domain: server.domain, revision: server.revision });
    if (outage !== 'lost install response') {
      assert.match(slot.innerHTML, /Installing/);
      state.next = () => outage === 'HTTP 503' ? reply({}, 503) : status({ problem: 'unavailable' });
      t.mock.timers.tick(10001);
      await tick();
    }
    assert.match(slot.innerHTML, /Installation status unavailable/);
    assert.doesNotMatch(slot.innerHTML, /data-server-action="(install|move|update)"/);
    state.next = () => status(installedRole);
    t.mock.timers.tick(20001);
    await tick();
    assert.match(slot.innerHTML, /Ready to switch/);
    const count = calls.length;
    t.mock.timers.tick(60000);
    await tick();
    assert.equal(calls.length, count);
    assert.equal(calls.filter((c) => c.method === 'POST').length, 1);
    assert.equal(editor.settings.brand, 'Draft');
  });
}

test('permission loss during role polling clears state and stops retries', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const { editor, calls, state } = fixture();
  editor.waitForInstall = true;
  state.next = () => reply({}, 403);
  editor.pollInstallation(editor.cancel.signal);
  t.mock.timers.tick(10001);
  await tick();
  assert.equal(editor.state, 'denied');
  assert.equal(editor.waitForInstall, false);
  t.mock.timers.tick(60000);
  await tick();
  assert.equal(calls.length, 1);
});
test('check-only inventory shows published partners separately and never enables SSH or DNS actions', async () => {
  const { editor, calls, state } = fixture();
  state.next = () => reply(noManagement());
  await editor.serverStatus();
  const slot = deliveryView(editor);
  assert.match(slot.innerHTML, /Check only/);
  assert.match(slot.innerHTML, /partner.example.org/);
  assert.match(slot.innerHTML, /data-delivery-inspect="main"/);
  assert.doesNotMatch(slot.innerHTML, /data-server-action="(move|rollback|install|update)"/);
  await editor.serverStatus('install');
  assert.equal(calls.length, 1);
  editor.lang = 'ru';
  state.next = () => reply(inspection('one'));
  await editor.inspect('partner');
  assert.match(calls[1].url, /connection_id=c&view=inspect&partner=one$/);
  assert.equal(calls[1].method, 'GET');
  assert.equal(calls[1].body, undefined);
  assert.doesNotMatch(calls[1].url, /example.org/);
  assert.match(slot.innerHTML, /Прямая выдача/);
  assert.match(slot.innerHTML, /Через шлюз/);
  assert.match(slot.innerHTML, /Сообщение совпало/);
  assert.match(slot.innerHTML, /Пустой текст/);
  editor.lang = 'en';
  editor.delivery();
  assert.match(slot.innerHTML, /Via gateway/);
});
test('read-only probes preserve the page draft, reject duplicates and forget stale results on refresh', async () => {
  const { editor, calls, state, change } = fixture();
  editor.server = noManagement();
  change();
  const wait = Promise.withResolvers();
  state.next = () => wait.promise;
  const checking = editor.inspect('main');
  await editor.inspect('main');
  await editor.serverStatus();
  assert.equal(calls.length, 1);
  wait.resolve(reply(inspection()));
  await checking;
  assert.match(editor.report('main'), /Message matches/);
  assert.ok(editor.dirty);
  assert.equal(editor.settings.brand, 'Draft');
  const late = Promise.withResolvers();
  state.next = () => late.promise;
  const previous = editor.inspect('main');
  editor.clear('empty');
  late.resolve(reply(inspection()));
  await previous;
  assert.equal(editor.report('main'), '');
  assert.equal(editor.inspecting, '');
});
test('limited permissions and changed domain, project or connection cannot confirm delivery', async () => {
  const { editor, calls, state } = fixture();
  editor.server = { ...noManagement(), can_inspect: false };
  await editor.inspect('main');
  assert.equal(calls.length, 0);
  editor.server = noManagement();
  for (const mutate of [
    (r) => (r.project_id = 'wrong'),
    (r) => (r.connection_id = 'wrong'),
    (r) => (r.partner = 'one'),
    (r) => (r.inspection.domain = 'foreign.example.org'),
    (r) => (r.inspection.prefix = 'wrong'),
    (r) => (r.inspection.status = 'unknown'),
    (r) => (r.inspection.public = null),
  ]) {
    const payload = inspection();
    mutate(payload);
    state.next = () => reply(payload);
    await editor.inspect('main');
    assert.equal(editor.results.main, false);
  }
  state.next = () => reply({}, 403);
  await editor.inspect('main');
  assert.equal(editor.state, 'denied');
  assert.equal(editor.server, null);
  assert.equal(editor.data, null);
});
test('diagnostics do not infer missing permissions or display raw upstream messages', async () => {
  const { editor, state } = fixture();
  editor.server = noManagement();
  const data = inspection();
  data.inspection.settings = { pages: 1, customRemarks: { expiredUsers: ['do-not-expose'] } };
  data.inspection.probe = 'unset';
  delete data.inspection.public;
  delete data.inspection.status;
  state.next = () => reply(data);
  await editor.inspect('main');
  assert.match(editor.report('main'), /Some data is unavailable/);
  assert.doesNotMatch(editor.report('main'), /do-not-expose|Text configured|Empty text/);
});
test('a missing page API does not hide delivery controls', async () => {
  const { editor, calls, state } = fixture();
  const inputs = [
    reply({ project_id: 'p', connections: [{ id: 'c', name: 'Primary' }] }),
    reply({}, 502),
    reply(noManagement()),
  ];
  state.next = () => inputs.shift();
  await editor.load('', '');
  await tick();
  assert.equal(editor.state, 'error');
  assert.equal(calls.length, 3);
  assert.match(deliveryView(editor).innerHTML, /Check only/);
});

test('an inactive subscription with endpoints is flagged and disappears after renewal on the same link', async () => {
  const { editor, state, calls } = fixture();
  editor.server = noManagement();
  const data = inspection();
  data.inspection.public = { browser: 'mismatch', client: 'endpoints' };
  state.next = () => reply(data);
  await editor.inspect('main');
  assert.match(editor.report('main'), /inactive subscription still lists/);
  assert.match(editor.report('main'), /Check API synchronization/);
  data.inspection.status = 'ACTIVE';
  data.inspection.public.browser = 'matched';
  await editor.inspect('main');
  assert.equal(calls[0].url, calls[1].url);
  assert.doesNotMatch(editor.report('main'), /inactive subscription still lists/);
  assert.match(editor.report('main'), /Status matches API/);
});

test('a late inspection cannot verify a new page revision or an unverified partner', async () => {
  const { editor, state } = fixture();
  editor.server = noManagement();
  const pending = Promise.withResolvers();
  state.next = () => pending.promise;
  const read = editor.inspect('main');
  editor.accept({ ...page(), revision: 'v2' });
  pending.resolve(reply(inspection()));
  await read;
  assert.equal(editor.results.main, false);
  editor.partner = 'one';
  const data = inspection('one');
  data.inspection.gateway = false;
  state.next = () => reply(data);
  await editor.inspect('partner');
  assert.equal(editor.results.partner, false);
});

async function summary(payload, lang = 'en') {
  const { editor, state, calls } = fixture();
  editor.lang = lang;
  editor.server = noManagement();
  editor.partner = payload.partner;
  const kind = payload.partner ? 'partner' : 'main';
  state.next = () => reply(payload);
  await editor.inspect(kind);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].method, 'GET');
  const html = editor.report(kind);
  const match = html.match(/data-delivery-state="([^"]+)"[\s\S]*?<\/div>/);
  assert.ok(match, 'missing delivery summary');
  return { state: match[1], text: match[0], html };
}

test('the summary checks both browser and client on each path for all four account states', async () => {
  for (const partner of ['', 'one']) {
    const payload = inspection(partner);
    const d = payload.inspection;
    d.settings.remarks.LIMITED = true;
    for (const status of ['ACTIVE', 'EXPIRED', 'LIMITED', 'DISABLED', 'ACTIVE']) {
      d.status = status;
      d.public = { browser: 'matched', client: status === 'ACTIVE' ? 'endpoints' : 'remarks' };
      if (partner) d.direct = { ...d.public };
      const r = await summary(payload);
      assert.equal(r.state, 'ok');
      assert.ok(r.text.includes(status));
      assert.ok(r.text.includes(partner ? 'Direct and gateway' : 'Current link'));
      assert.ok(r.text.includes(status === 'ACTIVE' ? 'endpoints' : 'message'));
      assert.ok(r.html.indexOf('data-delivery-state') < r.html.indexOf('data-response'));
    }
  }
});

test('delivery results identify the failing route and never hide inactive endpoints behind errors', async () => {
  const payload = inspection('one');
  const d = payload.inspection;
  d.direct = { browser: 'matched', client: 'remarks' };
  d.public = { ...d.direct };
  for (const [part, code, expected, message] of [
    ['browser', 'html', 'incomplete', /HTML/],
    ['browser', 'error', 'unavailable', /HTTPS/],
    ['browser', 'mismatch', 'mismatch', /status/],
    ['client', 'unknown', 'incomplete', /format/],
    ['client', 'redirect', 'incomplete', /redirect/],
    ['client', 'headers', 'incomplete', /header/],
    ['client', 'placeholder', 'incomplete', /message/],
    ['client', 'endpoints', 'mismatch', /inactive subscription still lists/],
  ]) {
    d.public = { ...d.direct, [part]: code };
    const r = await summary(payload);
    assert.equal(r.state, expected, code);
    assert.match(r.text, message);
    assert.match(r.text, /Via gateway/);
  }
  d.direct.client = 'endpoints';
  d.public = { browser: 'error', client: 'error' };
  const failed = await summary(payload, 'ru');
  assert.equal(failed.state, 'mismatch');
  assert.match(failed.text, /Прямая выдача/);
  assert.match(failed.text, /точки подключения/);
  d.status = 'ACTIVE';
  d.public = { browser: 'matched', client: 'placeholder' };
  assert.equal((await summary(payload)).state, 'mismatch');
});

test('status summaries distinguish missing data, disabled messages, certificate and squad issues', async () => {
  for (const [mutate, expected, message] of [
    [d => delete d.settings.pages, 'incomplete', /API/],
    [d => delete d.certificate, 'incomplete', /HTTPS/],
    [d => d.settings.squad = 'changed', 'mismatch', /External Squad/],
    [d => d.settings.squad = 'unknown', 'incomplete', /External Squad/],
    [d => d.settings.custom = false, 'mismatch', /isShowCustomRemarks/],
    [d => d.settings.remarks.EXPIRED = false, 'mismatch', /expiredUsers/],
    [d => d.public.client = 'do-not-display', 'incomplete', /format/],
    [d => delete d.direct.browser, 'incomplete', /format/],
  ]) {
    const payload = inspection('one');
    const d = payload.inspection;
    d.direct = { browser: 'matched', client: 'remarks' };
    d.public = { ...d.direct };
    mutate(d);
    const r = await summary(payload);
    assert.equal(r.state, expected);
    assert.match(r.text, message);
    assert.doesNotMatch(r.html, /do-not-display/);
  }
});

test('a configured page alone never verifies link delivery or subscriber status', async () => {
  const payload = inspection();
  const d = payload.inspection;
  delete d.public;
  delete d.status;
  for (const [probe, phrase] of [['unset', /service subscription/], ['denied', /permission/], ['unverified', /account/]]) {
    d.probe = probe;
    const r = await summary(payload);
    assert.equal(r.state, 'unchecked');
    assert.match(r.text, phrase);
    assert.doesNotMatch(r.text, /ACTIVE|EXPIRED/);
  }
});

test('a missing probe shows the effective status settings separately from the unchecked link', async () => {
  for (const partner of ['', 'one']) {
    const payload = inspection(partner);
    const d = payload.inspection;
    d.probe = 'unset';
    delete d.status;
    delete d.direct;
    delete d.public;
    const field = partner ? 'PartnerProbes' : 'ProbeUser';
    for (const lang of ['ru', 'en']) {
      const r = await summary(payload, lang);
      assert.equal(r.state, 'unchecked');
      assert.ok(r.text.includes(field));
      assert.match(r.text, /limitedUsers/);
      assert.doesNotMatch(r.text, /expiredUsers|disabledUsers/);
      assert.match(r.html, lang === 'ru' ? /Срок истёк/ : /Expired/);
    }
    d.settings.custom = false;
    assert.match((await summary(payload)).text, /isShowCustomRemarks/);
    d.settings.custom = true;
    delete d.settings.remarks;
    assert.match((await summary(payload)).text, /API/);
    d.settings.remarks = { EXPIRED: true, LIMITED: true, DISABLED: true };
    const ready = await summary(payload);
    assert.equal(ready.state, 'unchecked');
    assert.match(ready.text, /three status messages/);
    if (partner) {
      d.settings.squad = 'unknown';
      const uncertain = await summary(payload);
      assert.match(uncertain.text, /External Squad/);
      assert.doesNotMatch(uncertain.text, /three status messages/);
    }
  }
});

test('delivery agent uses a scoped command, preserves the editor draft and re-reads state',async () => {
  const {editor,calls,state,change}=fixture();
  change();
  editor.agentAllowed=true;
  const row={kind:'published',id:'partner',domain:'partner.example.org',managed:true,version:'a'.repeat(64)};
  const list={project_id:'p',connection_id:'c',targets:[{kind:'main',id:'',domain:'main.example.org',version:'b'.repeat(64)},row],ttl:660};
  state.next=()=>reply(list);
  await editor.loadAgent();
  assert.equal(calls[0].method,'GET');
  assert.match(calls[0].url,/connection_id=c&view=agent$/);
  const target=editor.agent[1];
  await editor.loadAgent('prepare',target);
  await editor.loadAgent('enable',row);
  assert.equal(calls.length,1);
  state.next=c=>c.method==='POST'?reply({project_id:'p',connection_id:'c',id:'partner',action:'enable'}):reply(list);
  await editor.loadAgent('enable',target);
  assert.deepEqual(calls.map(c=>c.method),['GET','POST','GET']);
  assert.deepEqual(calls[1].body,{action:'enable',id:'partner',version:row.version});
  assert.equal(calls[1].headers['X-Axottle-Project'],'p');
  assert.ok(editor.dirty);
  assert.equal(editor.settings.brand,'Draft');
  state.next=()=>reply({...list,project_id:'other'});
  await editor.loadAgent();
  assert.equal(editor.agent,null);
  assert.equal(editor.agentNotice,'error');
  state.next=()=>reply({},403);
  await editor.loadAgent();
  assert.equal(editor.state,'denied');
  assert.equal(editor.agentAllowed,false);
});

test('agent ignores a late response from a closed connection and never applies a draft automatically', async () => {
  const {editor,state,calls}=fixture();
  editor.agentAllowed=true;
  const wait=Promise.withResolvers();
  state.next=()=>wait.promise;
  const first=editor.loadAgent();
  await editor.loadAgent();
  editor.clear('empty');
  wait.resolve(reply({project_id:'p',connection_id:'c',ttl:660,targets:[{kind:'main',id:'',domain:'old.example.org',version:'a'.repeat(64)}]}));
  await first;
  assert.equal(editor.agent,null);
  assert.equal(calls.length,1);
});

test('invalid private settings stop installation without polling a nonexistent job', async (t) => {
  t.mock.timers.enable({apis:['setTimeout']});
  const { editor, state, calls } = fixture();
  state.next = () => reply(roleReport('ready', {installation:'staged'}));
  await editor.serverStatus();
  const slot = deliveryView(editor);
  state.next = () => reply({}, 422);
  await editor.serverStatus('install');
  assert.match(slot.innerHTML, /Installation did not start.*private Subscription Page file/);
  assert.equal(editor.waitForInstall, false);
  t.mock.timers.tick(25000);
  await tick();
  assert.deepEqual(calls.map(c => c.method), ['GET','POST']);
});

const bindingReport = (extra = {}) => ({
  project_id: 'p', connection_id: 'c', server: null, can_bind: true, manage: false,
  delivery: {domain:'sub.example.org', prefix:'sub', check_only:false},
  ...extra,
});
const bindingSnapshot = (fields = {}) => ({
  project_id: 'p', connection_id: 'c',
  binding: {
    domain: 'sub.example.org', target: 'target', origin: 'origin', current: 'origin', revision: 'r'.repeat(64),
    mode: 'pending', state: 'ready', node: {id:'node', name:'SUB-1 <A>'},
    panel_url: 'https://panel.example.org', has_token: false, ...fields,
  },
});
async function bindingFixture(report = bindingReport()) {
  const f = fixture();
  f.state.next = () => reply(report);
  await f.editor.serverStatus();
  const slot = deliveryView(f.editor);
  const input = {value:''};
  const query = f.editor.querySelector;
  f.editor.querySelector = s => s === '[data-binding-token]' && slot.innerHTML.includes('data-binding-token') ? input : query(s);
  f.state.next = () => reply(bindingSnapshot());
  return {...f, slot, input};
}

test('standby owner can bind the only matched node without installing, switching DNS or persisting input', async () => {
  const { editor, state, calls, confirm, change, slot, input } = await bindingFixture();
  assert.match(slot.innerHTML,/Binding required/);
  assert.match(slot.innerHTML,/data-binding-open/);
  assert.doesNotMatch(slot.innerHTML,/No domain configured|data-binding-token/);
  change();
  await editor.editBinding();
  assert.match(slot.innerHTML,/SUB-1 &lt;A&gt;/);
  assert.match(slot.innerHTML,/type="password" data-binding-token autocomplete="off"/);
  assert.match(slot.innerHTML,/data-binding-save="bind" disabled/);
  await editor.editBinding(true);
  assert.equal(confirm.length,0);
  input.value = 'page-test-fixture';
  state.answer = () => false;
  await editor.editBinding(true);
  assert.equal(calls.length,2);
  assert.equal(confirm[0][2],'sub.example.org');
  assert.match(confirm[0][0],/SUB-1 <A>.*target/);
  state.answer = () => true;
  const post = Promise.withResolvers();
  state.next = c => c.method==='POST' ? post.promise : reply(bindingReport({...roleReport('ready',{installation:'staged'})}));
  const saving = editor.editBinding(true);
  await tick();
  await editor.editBinding(true);
  assert.equal(input.value,'');
  assert.equal(editor.busy,'server');
  post.resolve(reply({ok:true}));
  await saving;
  assert.equal(editor.busy,'');
  assert.deepEqual(calls.map(c=>c.method),['GET','GET','POST','GET']);
  for (const q of calls.slice(1,3)) {
    assert.equal(q.headers['X-Axottle-Project'],'p');
    assert.equal(q.url,'/api/v1/subscription-page/server?connection_id=c&view=binding');
  }
  const { token, ...scope } = calls[2].body;
  assert.ok(token==='page-test-fixture');
  assert.deepEqual(scope,{action:'bind',domain:'sub.example.org',revision:'r'.repeat(64),node_id:'node'});
  assert.equal(editor.settings.brand,'Draft');
  assert.equal(editor.dirty,true);
  assert.match(slot.innerHTML,/Agent bound/);
  assert.match(slot.innerHTML,/data-installation="staged"/);
  assert.ok(!JSON.stringify([editor.settings,editor.server,slot.innerHTML,confirm]).includes(token));
});

test('the binding editor is owner-only and blocks conflicting server commands while open', async () => {
  for (const invalid of [{can_bind:false},{can_bind:'true'},{delivery:undefined},
    {delivery:{domain:'sub.example.org',prefix:'',check_only:true}}]) {
    const { editor, calls, slot } = await bindingFixture(bindingReport(invalid));
    await editor.editBinding();
    assert.equal(calls.length,1);
    assert.doesNotMatch(slot.innerHTML,/data-binding-open/);
  }
  const standby = roleReport('ready',{installation:'staged'});
  delete standby.server.agent;
  const {editor, calls, state, slot, input} = await bindingFixture(bindingReport({...standby,can_inspect:true}));
  const pending = Promise.withResolvers();
  state.next = () => pending.promise;
  const req = editor.editBinding();
  await editor.editBinding();
  await editor.serverStatus('install');
  await editor.inspect('main');
  assert.equal(calls.length,2);
  pending.resolve(reply(bindingSnapshot({mode:'ssh'})));
  await req;
  assert.match(slot.innerHTML,/data-binding-save="bind"/);
  input.value = 'page-test-fixture';
  editor.showPane('edit');
  assert.equal(input.value,'');
  assert.doesNotMatch(slot.innerHTML,/data-binding-token/);
});

test('binding permissions reflect live DNS, registration health and mode in both languages', async () => {
  for (const lang of ['ru','en']) {
    const {editor,state,slot,calls} = await bindingFixture();
    editor.lang = lang;
    for (const mode of ['agent','ssh','pending']) {
      for (const issue of ['missing','active','unavailable','busy','offline','unsupported','mismatch']) {
        const current = issue === 'active' ? 'target' : issue === 'unavailable' ? '' : 'origin';
        state.next = () => reply(bindingSnapshot({mode,current,state:issue,
          node:null, has_token:mode==='agent', panel_url:issue==='mismatch'?'':'https://panel.example.org'}));
        await editor.editBinding();
        assert.match(slot.innerHTML,new RegExp('data-binding="'+issue+'"'));
        assert.doesNotMatch(slot.innerHTML,/data-binding-token/);
        const unbind = mode === 'agent' && current === 'origin' && issue !== 'busy';
        assert.equal(slot.innerHTML.includes('data-binding-save="unbind"'),unbind);
        if (!unbind) await editor.editBinding(true);
      }
    }
    assert.ok(calls.every(c => c.method==='GET'));
  }
});

test('unbind confirms the domain and sends no node or token even when the previous agent is offline', async () => {
  const {editor,confirm,calls,state,slot} = await bindingFixture();
  state.next = () => reply(bindingSnapshot({mode:'agent',state:'offline',has_token:true}));
  await editor.editBinding();
  assert.match(slot.innerHTML,/original control mode.*saved token/);
  state.next = c => reply(c.method === 'POST' ? {ok:true} : bindingReport());
  await editor.editBinding(true);
  assert.equal(confirm[0][2],'sub.example.org');
  assert.deepEqual(calls[2].body,{action:'unbind',revision:'r'.repeat(64),domain:'sub.example.org'});
  assert.equal(editor.binding,null);
  assert.match(slot.innerHTML,/Binding removed/);
});

test('stale or malformed binding snapshots cannot authorize a command', async () => {
  const {editor,calls,state,slot} = await bindingFixture(bindingReport(roleReport()));
  for (const v of [
    {...bindingSnapshot(),project_id:'other'}, {...bindingSnapshot(),connection_id:'other'},
    ...[{domain:'other.org'},{target:'other'},{origin:'other'},{current:'target'},{revision:''},
      {mode:'file'},{state:'unknown'},{node:null},{panel_url:'http://panel.example.org'},{has_token:'yes'}].map(bindingSnapshot),
  ]) {
    state.next = () => reply(v);
    await editor.editBinding();
    await editor.editBinding(true);
    assert.doesNotMatch(slot.innerHTML,/data-binding-save|data-binding-token/);
  }
  assert.ok(calls.every(c => c.method==='GET'));
});

test('errors clear credentials, require new confirmation and never replay a binding change', async () => {
  for (const [status, message] of [[409,/Settings changed/],[422,/dedicated Subscription Page token/],[502,/not confirmed/],[403,null]]) {
    const {editor,calls,state,input,slot} = await bindingFixture();
    await editor.editBinding();
    input.value = 'page-test-fixture';
    state.next = () => reply({},status);
    await editor.editBinding(true);
    assert.equal(input.value,'');
    assert.equal(editor.busy,'');
    if (message) assert.match(slot.innerHTML,message);
    else assert.equal(editor.state,'denied');
    if (status !== 422) assert.ok(!editor.binding?.entry);
    await editor.editBinding(true);
    assert.equal(calls.filter(c=>c.method==='POST').length,1);
  }
});

test('late binding replies, confirmation and project changes do not cross contexts', async () => {
  const {editor,calls,state,slot,input} = await bindingFixture();
  const delayed = Promise.withResolvers();
  state.next = () => delayed.promise;
  const request = editor.editBinding();
  editor.closeBinding();
  assert.equal(calls.at(-1).signal.aborted, true);
  delayed.resolve(reply(bindingSnapshot()));
  await request;
  assert.doesNotMatch(slot.innerHTML,/data-binding-save/);
  const selection = Promise.withResolvers();
  state.next = () => reply(bindingSnapshot());
  state.answer = () => selection.promise;
  await editor.editBinding();
  input.value = 'page-test-fixture';
  const save = editor.editBinding(true);
  state.workspace = 'q';
  editor.clear('empty');
  selection.resolve(true);
  await save;
  assert.equal(input.value,'');
  assert.ok(calls.every(c=>c.method==='GET'));
  assert.equal(editor.binding,null);
});

test('a stale binding can be removed only when the origin is confirmed', async () => {
  const {editor,state,slot} = await bindingFixture(bindingReport({binding_error:true}));
  assert.match(slot.innerHTML,/Check required/);
  assert.match(slot.innerHTML,/Open agent binding.*DNS/);
  assert.doesNotMatch(slot.innerHTML,/Binding required|No domain configured/);
  state.next = () => reply(bindingSnapshot({mode:'agent',node:null,current:'',state:'unavailable'}));
  await editor.editBinding();
  assert.match(slot.innerHTML,/Delivery address unconfirmed/);
  assert.doesNotMatch(slot.innerHTML,/data-binding-save/);
  state.next = () => reply(bindingSnapshot({mode:'agent',node:null,state:'mismatch',panel_url:''}));
  await editor.editBinding();
  assert.match(slot.innerHTML,/data-binding-save="unbind"/);
  assert.match(slot.innerHTML,/no saved token/);
});

test('operators without binding rights see the configured delivery domain and owner guidance', async () => {
  const {slot} = await bindingFixture(bindingReport({can_bind:false}));
  assert.match(slot.innerHTML,/sub\.example\.org/);
  assert.match(slot.innerHTML,/panel owner needs to bind/);
  assert.doesNotMatch(slot.innerHTML,/No domain configured|data-binding-open|data-binding-token/);
});

function agentDraft(fields = {}) {
  const draft = {kind:'draft', id:'draft-1', version:'c'.repeat(64), domain:'sub.partner.example.org',
    managed:true, can_schedule:true, ip:'192.0.2.3', txt:'verification-record',
    sample:{checked:Math.floor(Date.now()/1000),dns:false}, ...fields};
  return {project_id:'p',connection_id:'c',ttl:660,period:300,targets:[
    {kind:'main',id:'',domain:'main.example.org',version:'a'.repeat(64)},draft,
  ]};
}
function agentFixture() {
  const f = fixture();
  f.editor.agentAllowed = true;
  const slot = {innerHTML:'',querySelector:()=>({}),querySelectorAll:()=>[]};
  f.editor.querySelector = s => s === '[data-delivery-agent]' ? slot : null;
  return {...f,slot};
}

test('partner DNS wait and cancellation apply only after explicit confirmation for the selected draft',async () => {
  const { editor, state, slot, calls, confirm, change } = agentFixture();
  const data = agentDraft();
  const draft = data.targets[1];
  change();
  state.next = c => {
    if (c.method==='GET') return reply(data);
    draft.scheduled = c.body.action==='schedule';
    return reply({project_id:'p',connection_id:'c',id:draft.id,action:c.body.action});
  };
  await editor.loadAgent();
  assert.match(slot.innerHTML,/Prepare after DNS updates/);
  assert.match(slot.innerHTML,/Check and prepare now/);
  const old = editor.agent[1];
  state.answer = () => false;
  await editor.loadAgent('schedule',old);
  assert.equal(calls.length,1);
  assert.match(confirm[0][0],/sub\.partner\.example\.org.*A and TXT.*once.*squad and page.*DNS and publication/);
  state.answer = () => true;
  await editor.loadAgent('schedule',old);
  assert.match(slot.innerHTML,/Waiting for DNS/);
  assert.match(slot.innerHTML,/Cancel waiting/);
  assert.doesNotMatch(slot.innerHTML,/data-agent-action="(schedule|prepare|enable|disable)"/);
  const waiting = editor.agent[1];
  for (const action of ['enable','disable','prepare','schedule']) await editor.loadAgent(action,waiting);
  await editor.loadAgent('cancel',old);
  assert.equal(calls.length,3);
  await editor.loadAgent('cancel',waiting);
  assert.match(slot.innerHTML,/DNS wait cancelled/);
  assert.match(slot.innerHTML,/data-agent-action="schedule"/);
  assert.deepEqual(calls.map(c=>c.method),['GET','POST','GET','POST','GET']);
  assert.deepEqual(calls.filter(c=>c.body).map(c=>c.body),
    ['schedule','cancel'].map(action=>({action,id:draft.id,version:draft.version})));
  assert.ok(calls.every(c=>c.url.endsWith('connection_id=c&view=agent') && c.headers['X-Axottle-Project']==='p'));
  assert.equal(editor.settings.brand,'Draft');
  assert.equal(editor.dirty,true);
});

test('one-time setup distinguishes DNS readiness, waiting, running, failure and ownership',async () => {
  const now = Math.floor(Date.now()/1000);
  for (const lang of ['ru','en']) {
    const { editor, state, slot, calls } = agentFixture();
    editor.lang = lang;
    for (const [fields, visible, hint] of [
      [{sample:{checked:now,dns:true}},['prepare'],/Обе записи подтверждены|Both DNS records confirmed/],
      [{sample:{checked:now-670,dns:true}},['schedule','prepare']],
      [{can_schedule:false},['prepare']],
      [{can_schedule:false,scheduled:true},['cancel'],/Ожидаем DNS|Waiting for DNS/],
      [{scheduled:true,preparing:true},[],/Подготовка домена выполняется|Domain setup in progress/],
      [{schedule_failed:true},['prepare'],/повторите подготовку вручную|retry setup manually/],
      [{bound:true},[],/Домен закреплён|Reserved/],
      [{managed:false},[]],
      [{ip:''},[]],
    ]) {
      state.next = () => reply(agentDraft(fields));
      await editor.loadAgent();
      assert.deepEqual([...slot.innerHTML.matchAll(/data-agent-action="(\w+)"/g)].map(m=>m[1]),visible);
      if (hint) assert.match(slot.innerHTML,hint);
      for (const action of ['prepare','schedule','cancel','enable','disable']) {
        if (!visible.includes(action)) await editor.loadAgent(action,editor.agent[1]);
      }
    }
    assert.ok(calls.every(c=>c.method==='GET'));
  }
});

test('a DNS wait does not retry after an ambiguous response or cross a version change',async () => {
  const { editor, state, calls } = agentFixture();
  state.next = () => reply(agentDraft());
  await editor.loadAgent();
  const row = editor.agent[1];
  const pending = Promise.withResolvers();
  state.next = () => pending.promise;
  const save = editor.loadAgent('schedule',row);
  await tick();
  await editor.loadAgent('schedule',row);
  pending.resolve(reply({},409));
  await save;
  assert.equal(editor.agentNotice,'conflict');
  assert.equal(editor.agent,null);
  state.next = () => reply(agentDraft({version:'d'.repeat(64)}));
  await editor.loadAgent();
  await editor.loadAgent('schedule',row);
  assert.deepEqual(calls.map(c=>c.method),['GET','POST','GET']);
});

async function probeFixture(t) {
  const f = agentFixture();
  const {editor, document, state} = f;
  t.after(() => editor.disconnectedCallback());
  const data = agentDraft();
  data.targets.push({kind:'published',id:'partner',domain:'partner.example.org',
    managed:true,version:'b'.repeat(64)});
  for (const row of data.targets) row.probe_config = {source:'none',revision:'e'.repeat(64)};
  document.createElement = tag => {
    assert.equal(tag,'dialog');
    const fields = {};
    return {
      setAttribute() {},
      querySelector: key => fields[key] ||= {setAttribute() {}},
      showModal() { this.open = true; },
      close() { this.open = false; },
      remove() { this.removed = true; },
    };
  };
  editor.append = () => {};
  editor.pane = 'agent';
  const open = (index = 0) => {
    editor.openProbe(editor.agent[index]);
    const dialog = editor.probeEditor.dialog;
    const input = dialog.querySelector('[data-probe-name]');
    const box = dialog.querySelector('[data-probe-dedicated]');
    const save = dialog.querySelector('[data-probe-save]');
    const enter = value => { input.value = value; input.oninput(); };
    const approve = () => { box.checked = true; box.onchange(); };
    enter('login_example-2');
    approve();
    return {dialog, input, box, save, enter, approve};
  };
  state.next = () => reply(data);
  await editor.loadAgent();
  return {...f, data, open};
}

test('probe controls require an explicit capability for a main or published domain', async t => {
  const {data,slot,editor,calls} = await probeFixture(t);
  assert.equal((slot.innerHTML.match(/data-probe-action="assign"/g)||[]).length,2);
  assert.match(slot.innerHTML,/data-agent-action="enable"/);
  for (const invalid of [null,undefined,{}, {source:'none',revision:'x'.repeat(64)},
      {source:'none',revision:['b'.repeat(64)]},{source:'other', revision:'a'.repeat(64)}]) {
    data.targets[0].probe_config = invalid;
    data.targets[2].probe_config = {source:'file',revision:'b'.repeat(64),username:'not_for_display'};
    await editor.loadAgent();
    assert.match(slot.innerHTML,/Configured in a file on Core/);
    assert.doesNotMatch(slot.innerHTML,/data-probe-action|not_for_display/);
    for (const row of editor.agent) {
      editor.openProbe(row);
      await editor.saveProbe(row);
    }
  }
  assert.ok(calls.every(c=>c.method==='GET'));
  assert.ok(!editor.probeEditor);
});

test('probe setup requires a dedicated account confirmation for each exact login before POST',async t=>{
  for (const index of [0,2]) {
    const {open, editor, calls, state, data, slot, change} = await probeFixture(t);
    change();
    const {dialog,input,box,save,enter,approve} = open(index);
    assert.match(dialog.innerHTML,/AXOTTLE_PROBE/);
    assert.match(dialog.innerHTML,/hwidDeviceLimit = 0/);
    assert.match(dialog.innerHTML,index ? /partner’s External Squad/ : /No external squad/);
    assert.match(dialog.innerHTML,/data-probe-name autocomplete="off"/);
    for (const bad of ['', ' probe', 'https://example.org/', 'x'.repeat(65), 'user@example.org']) {
      enter(bad);
      approve();
      assert.equal(save.disabled,true);
      await save.onclick();
    }
    enter('login_example-2');
    assert.equal(box.checked,false);
    await save.onclick();
    assert.equal(calls.length,1);
    approve();
    assert.equal(save.disabled,false);
    const pending = Promise.withResolvers();
    state.next = c => c.method==='POST' ? pending.promise : reply(data);
    const before = data.targets[index];
    const expected = {id:before.id, version:before.version, revision:before.probe_config.revision,
      action:'assign',username:'login_example-2',dedicated:true};
    editor.results = {main:{}, partner:{}};
    const saving = save.onclick();
    assert.equal(input.value,'');
    assert.equal(dialog.removed,true);
    assert.deepEqual(editor.results,{});
    assert.equal(editor.busy,'server');
    await save.onclick();
    assert.equal(calls.length,2);
    const sent = calls[1];
    assert.equal(sent.url,'/api/v1/subscription-page/server?connection_id=c&view=probe');
    assert.equal(sent.headers['X-Axottle-Project'],'p');
    assert.deepEqual(sent.body,expected);
    before.probe_config = {source:'panel',revision:'f'.repeat(64)};
    pending.resolve(reply({ok:true}));
    await saving;
    assert.deepEqual(calls.map(c=>c.method),['GET','POST','GET']);
    assert.ok(calls.at(-1).url.endsWith('view=agent'));
    assert.equal(editor.busy,'');
    assert.equal(editor.dirty,true);
    assert.equal(editor.settings.brand,'Draft');
    assert.match(slot.innerHTML,/data-probe-action="clear"/);
    assert.match(slot.innerHTML,/Service subscription assigned/);
    assert.doesNotMatch(slot.innerHTML,/login_example/);
  }
});

test('clearing a panel probe needs a fresh confirmation and preserves the account and repair settings', async t => {
  const {editor,data,slot,state,confirm,calls} = await probeFixture(t);
  editor.lang = 'ru';
  const partner = data.targets[2];
  const revision = partner.probe_config.revision;
  partner.auto = true;
  partner.probe_config.source = 'panel';
  await editor.loadAgent();
  assert.match(slot.innerHTML,/Назначена в панели/);
  assert.match(slot.innerHTML,/Отключить проверку ссылки/);
  state.answer = () => false;
  await editor.saveProbe(editor.agent[2]);
  assert.match(confirm[0][0],/partner\.example\.org.*подписка сохранятся/);
  assert.ok(calls.every(c=>c.method==='GET'));
  state.answer = () => true;
  state.next = c => {
    if (c.method==='GET') return reply(data);
    partner.probe_config.source = 'none';
    partner.probe_config.revision = 'f'.repeat(64);
    return reply({ok:true});
  };
  await editor.saveProbe(editor.agent[2]);
  assert.deepEqual(calls.at(-2).body,{id:'partner',version:partner.version,revision,action:'clear'});
  assert.match(slot.innerHTML,/Проверка ссылки отключена/);
  assert.match(slot.innerHTML,/data-agent-action="disable"/);
  assert.doesNotMatch(slot.innerHTML,/data-probe-action="clear"/);
});

test('probe success requires a new matching configuration from the owner view', async t => {
  const {open,state,data,slot,calls} = await probeFixture(t);
  state.next = c => reply(c.method==='GET' ? data : {ok:true});
  await open().save.onclick();
  assert.match(slot.innerHTML,/settings changed/);
  assert.doesNotMatch(slot.innerHTML,/Service subscription assigned/);
  assert.deepEqual(calls.map(c=>c.method),['GET','POST','GET']);
});

test('polling preserves the exact dialog until its scope, owner rights or configuration change', async t => {
  for (const reason of ['revision','version','source','domain','id','hidden','scope','denied']) {
    const {open, editor, data, state, calls} = await probeFixture(t);
    const {dialog,input,save} = open(2);
    const pending = Promise.withResolvers();
    state.next = () => pending.promise;
    const refresh = editor.loadAgent();
    assert.equal(save.disabled,true);
    await save.onclick();
    data.targets.push(data.targets.splice(1,1)[0]);
    pending.resolve(reply(data));
    await refresh;
    assert.equal(save.disabled,false);
    assert.equal(editor.probeEditor.dialog,dialog);
    assert.equal(editor.probeEditor.row,editor.agent[1]);
    assert.equal(input.value,'login_example-2');
    const row = data.targets[1];
    if (reason==='source') row.probe_config.source = 'file';
    if (reason==='revision') row.probe_config.revision = 'd'.repeat(64);
    if (reason==='version') row.version = 'd'.repeat(64);
    if (reason==='domain') row.domain = 'elsewhere.example.org';
    if (reason==='id') row.id = 'elsewhere';
    if (reason==='hidden') delete row.probe_config;
    if (reason==='scope') data.connection_id = 'other';
    state.next = () => reason==='denied' ? reply({},403) : reply(data);
    await editor.loadAgent();
    assert.equal(dialog.removed,true);
    assert.equal(input.value,'');
    if (reason==='denied') assert.equal(editor.state,'denied');
    await save.onclick();
    assert.ok(calls.every(c=>c.method==='GET'));
  }
});

test('probe changes forget input on every failure, forbid automatic replays and handle deleted access', async t => {
  for (const status of [401,403,409,422,503,200,0]) {
    const {open,editor,state,slot,calls,data} = await probeFixture(t);
    const {save,input} = open();
    state.next = () => status ? reply({error:'login_example-2'},status) : Promise.reject(Error());
    await save.onclick();
    assert.equal(input.value,'');
    assert.doesNotMatch(slot.innerHTML,/login_example-2/);
    if (status===401 || status===403) {
      assert.equal(editor.state,'denied');
      assert.equal(editor.agent,null);
      assert.equal(editor.agentAllowed,false);
    } else {
      assert.match(slot.innerHTML,status===409 ? /settings changed/ : status===422 ? /AXOTTLE_PROBE/ : /Change unconfirmed/);
      if (status!==422) assert.doesNotMatch(slot.innerHTML,/data-probe-action/);
    }
    state.next = () => reply(data);
    await editor.loadAgent();
    await save.onclick();
    assert.equal(calls.filter(c=>c.method==='POST').length,1);
  }
});

test('a transient poll failure keeps the login but blocks assignment until a successful re-read', async t => {
  const {open, editor, data, state, calls} = await probeFixture(t);
  const {dialog,input,save} = open();
  for (const fail of [() => reply({},503), () => Promise.reject(Error())]) {
    state.next = fail;
    await editor.loadAgent();
    assert.equal(dialog.querySelector('[data-probe-stale]').hidden,false);
    assert.equal(input.value,'login_example-2');
    assert.equal(save.disabled,true);
    await save.onclick();
    state.next = () => reply(data);
    await dialog.querySelector('[data-probe-retry]').onclick();
    assert.equal(dialog.querySelector('[data-probe-stale]').hidden,true);
    assert.equal(save.disabled,false);
  }
  assert.ok(calls.every(c=>c.method==='GET'));
});

test('closing the probe or switching workspace prevents late assignments and delayed replies', async t => {
  const {editor,open,calls,state} = await probeFixture(t);
  for (const stop of [() => editor.closeProbe(), () => editor.showPane('edit')]) {
    editor.pane = 'agent';
    const {save,input} = open();
    stop();
    assert.equal(input.value,'');
    await save.onclick();
    assert.equal(calls.length,1);
  }
  editor.pane = 'agent';
  const {save} = open();
  const pending = Promise.withResolvers();
  state.next = () => pending.promise;
  const saving = save.onclick();
  state.workspace = 'q';
  editor.clear('empty');
  pending.resolve(reply({ok:true}));
  await saving;
  assert.equal(calls.length,2);
  assert.equal(editor.agent,null);
  assert.equal(editor.state,'empty');
});

test('SUB handoff cannot silently switch to main after node removal', async () => {
  const {editor,state,calls}=fixture();
  state.next=()=>reply({project_id:'p',connections:[{id:'c',name:'RW'}],sub_nodes:[]});
  await editor.load('c','',true,'gone');
  await editor.serverStatus();
  assert.equal(editor.serverError,'node');
  assert.equal(calls.length,1);
});

test('a prepared SUB offers installation without moving DNS or updating the main site', async () => {
  const {editor,state,calls}=fixture();
  editor.setupNode='newsite';
  const replySite=roleReport('ready',{current:'',origin_ready:false,installation:'staged'});
  replySite.setup_node='newsite';
  state.next=()=>reply(replySite);
  await editor.serverStatus();
  assert.match(calls.at(-1).url,/node_id=newsite/);
  const slot=deliveryView(editor);
  assert.match(slot.innerHTML,/data-server-action="install"/);
  assert.doesNotMatch(slot.innerHTML,/data-server-action="(move|update|rollback)"/);
  for (const action of ['move','update','rollback']) await editor.serverStatus(action);
  assert.equal(calls.length,1);
  state.next=()=>reply({...replySite,setup_node:'wrong'});
  await editor.serverStatus();
  assert.equal(editor.server,null);
});

test('the configured partner gateway is distinct from live DNS and certificate checks',async()=>{
  for (const [edge_placement,label] of [['shared','On the SUB server'],['separate','On a different server'],['unknown','Unknown']]) {
    const {editor,state,slot}=agentFixture();
    state.next=()=>reply(agentDraft({edge_placement}));
    await editor.loadAgent();
    assert.ok(slot.innerHTML.includes(label));
    assert.match(slot.innerHTML,/Prepare after DNS updates/);
  }
});

function adoptionReport(state = 'ready', fields = {}) {
  return {
    ...roleReport('ready', { ...installedRole, agent: undefined, current: 'target' }),
    delivery: { domain: 'sub.example.org', prefix: 'sub', check_only: false },
    adoption: { state, name: 'SUB-1', revision: 'active-v2', ...fields },
  };
}

function adoptionView() {
  const view = fixture();
  const { editor, document, change } = view;
  change();
  editor.pane = 'server';
  editor.server = adoptionReport();
  const progress = {};
  const slot = deliveryView(editor);
  const fields = { name: { value: 'SUB-1' }, user: { value: 'root' }, mode: { value: 'password' } };
  const dialog = {
    setAttribute() {},
    querySelector(selector) {
      const field = selector.match(/^\[data-adopt-([\w-]+)\]$/)[1];
      return fields[field] ??= { value: '' };
    },
    showModal() { this.open = true; },
    close() { this.open = false; },
    remove() { this.removed = true; },
  };
  document.createElement = () => dialog;
  editor.append = () => {};
  editor.querySelector = selector => ({ '[data-progress]': progress, '[data-delivery]': slot })[selector] || null;
  return { ...view, dialog, fields, slot, progress };
}

const accepted = value => ({ ...reply(value, 202), ok: true });
const installing = { status: 'running', id: 'n_1', recipe_id: 'r' };

test('only an active SSH target with a fresh adoption revision offers agent installation', () => {
  const { editor, slot, dialog } = adoptionView();
  assert.match(slot.innerHTML, /data-adopt-open.*Connect node/);
  editor.lang = 'ru';
  editor.server = adoptionReport('failed', { message: 'Не удалось <b>проверить</b>' });
  editor.delivery();
  assert.match(slot.innerHTML, /data-adopt-open.*Подключить ноду/);
  assert.match(slot.innerHTML, /&lt;b&gt;проверить/);
  for (const fields of [
    { adoption: undefined }, { manage: false },
    { server: roleReport('ready', { current: 'target' }).server },
    { server: { ...adoptionReport().server, current: 'origin' } },
    { delivery: { check_only: true }, server: null },
    adoptionReport('failed', { revision: undefined }), adoptionReport('ready', { revision: '' }),
    adoptionReport('conflict'), adoptionReport('unavailable'), adoptionReport('running'),
  ]) {
    editor.server = { ...adoptionReport(), ...fields };
    editor.delivery();
    assert.doesNotMatch(slot.innerHTML, /data-adopt-open/);
    editor.openAdopt();
    assert.ok(!dialog.open);
  }
  editor.setupNode = 'other';
  editor.server = adoptionReport();
  editor.delivery();
  assert.doesNotMatch(slot.innerHTML, /data-adopt-open/);
  editor.setupNode = '';
  editor.server = adoptionReport('linked', { node_id: '../other', online: false });
  editor.delivery();
  assert.match(slot.innerHTML, /Агент не на связи/);
  assert.doesNotMatch(slot.innerHTML, /data-adopt-link/);
  editor.data.deploy = false;
  editor.server = adoptionReport();
  editor.delivery();
  assert.doesNotMatch(slot.innerHTML, /data-adoption/);
});

test('a failed final check links the registered node without offering another install', async () => {
  const { editor, state, slot } = adoptionView();
  state.next = () => reply(adoptionReport('incomplete', { node_id: 'node-1', revision: undefined, online: true }));
  await editor.serverStatus();
  assert.equal(editor.waitForAdoption, false);
  assert.match(slot.innerHTML, /data-adoption="incomplete"/);
  assert.match(slot.innerHTML, /Final check failed/);
  assert.match(slot.innerHTML, /already registered/);
  assert.match(slot.innerHTML, /data-adopt-link href="\/new\/nodes\/node-1"/);
  assert.doesNotMatch(slot.innerHTML, /data-adopt-open|Agent online/);
  editor.lang = 'ru';
  editor.delivery();
  assert.match(slot.innerHTML, /Агент уже зарегистрирован/);
  editor.openAdopt();
  assert.ok(!editor.adoptEditor);
});

test('retry targets the same named node and requires a valid SSH user', () => {
  const { editor, dialog, fields, calls, slot } = adoptionView();
  editor.server = adoptionReport('failed', { node_id: 'n_1' });
  editor.delivery();
  assert.match(slot.innerHTML, /data-adopt-link href="\/new\/nodes\/n_1"/);
  editor.openAdopt();
  assert.match(dialog.innerHTML, /data-adopt-name value="SUB-1" readonly/);
  fields.password.value = 'sample';
  fields.name.value = 'SUB-2';
  fields.submit.onclick();
  assert.equal(fields.submit.disabled, true);
  fields.name.value = 'SUB-1';
  fields.user.value = 'two words';
  fields.submit.onclick();
  assert.equal(fields.submit.disabled, true);
  fields.user.value = 'root';
  fields.user.oninput();
  assert.equal(fields.submit.disabled, false);
  assert.equal(calls.length, 0);
  editor.closeAdopt();
});

test('agent-only install clears the password before awaiting a single request and keeps the page draft', async () => {
  const { editor, calls, state, slot, dialog, fields } = adoptionView();
  editor.lang = 'ru';
  editor.openAdopt();
  assert.match(dialog.innerHTML, /резервную копию/);
  assert.match(dialog.innerHTML, /ключ хоста SSH/);
  assert.match(dialog.innerHTML, /порт 22/);
  assert.match(dialog.innerHTML, /data-adopt-name value="SUB-1"/);
  assert.match(dialog.innerHTML, /data-adopt-user value="root"/);
  assert.match(dialog.innerHTML, /Установить только агент/);
  assert.doesNotMatch(dialog.innerHTML, /<form| name="/);
  const { name, password, submit, key } = fields;
  password.value = ' sample ';
  for (name.value of ['AB', ' '.repeat(5), 'A'.repeat(31)]) {
    name.oninput();
    assert.equal(submit.disabled, true);
    submit.onclick();
  }
  assert.equal(calls.length, 0);
  name.value = ' SUB-2 ';
  name.oninput();
  assert.equal(submit.disabled, false);
  let release;
  state.next = () => new Promise(resolve => { release = resolve; });
  const pending = submit.onclick();
  assert.equal(editor.busy, 'server');
  assert.equal(dialog.removed, true);
  assert.equal(password.value + key.value, '');
  submit.onclick();
  editor.openAdopt();
  await editor.serverStatus('rollback');
  assert.equal(calls.length, 1);
  assert.equal(calls[0].method, 'POST');
  assert.equal(calls[0].url, '/api/v1/subscription-page/server?view=adopt&connection_id=c');
  assert.equal(calls[0].headers['X-Axottle-Project'], 'p');
  assert.equal(calls[0].cache, 'no-store');
  assert.equal(calls[0].redirect, 'error');
  assert.deepEqual(calls[0].body, {
    revision: 'active-v2', name: 'SUB-2', ssh_user: 'root', ssh_auth_mode: 'password',
    ssh_password: ' sample ', ssh_private_key: '',
  });
  state.next = () => reply(adoptionReport('linked', { online: true, node_id: 'n_1', name: 'SUB-2' }));
  release(accepted(installing));
  await pending;
  assert.equal(calls.length, 2);
  assert.equal(calls[1].method, 'GET');
  assert.equal(calls[1].url, '/api/v1/subscription-page/server?connection_id=c');
  assert.match(slot.innerHTML, /Агент на связи/);
  assert.match(slot.innerHTML, /Управление выдачей остаётся по SSH/);
  assert.match(slot.innerHTML, /data-adopt-link href="\/new\/nodes\/n_1"/);
  assert.doesNotMatch(slot.innerHTML, /data-adopt-open| sample /);
  assert.equal(editor.dirty, true);
  assert.equal(editor.settings.brand, 'Draft');
  assert.equal(editor.busy, '');
});

test('closing or changing scope clears both credentials and invalidates the old dialog', () => {
  for (const close of [
    ({ fields }) => fields.cancel.onclick(),
    ({ dialog }) => dialog.onclose(),
    ({ editor }) => editor.showPane('edit'),
    ({ editor }) => editor.clear('loading'),
    ({ editor }) => { editor.server = adoptionReport('conflict'); },
    ({ state }) => { state.workspace = 'other'; },
  ]) {
    const view = adoptionView();
    const { editor, fields, calls } = view;
    editor.openAdopt();
    const { password, mode, key, submit } = fields;
    password.value = 'sample';
    mode.value = 'key';
    mode.onchange();
    assert.equal(password.value, '');
    assert.equal(submit.disabled, true);
    key.value = 'fixture';
    key.oninput();
    close(view);
    submit.onclick();
    assert.equal(key.value, '');
    assert.equal(calls.length, 0);
    assert.ok(!editor.adoptEditor);
  }
});

test('a slow SSH login uses only the ticket, then serial GETs until linked without replaying the key', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const { editor, state, calls, fields, slot, progress } = adoptionView();
  editor.openAdopt();
  fields.mode.value = 'key';
  fields.mode.onchange();
  fields.user.value = 'manage';
  fields.key.value = 'sample\nkey\n';
  fields.key.oninput();
  const ticket = 'a0'.repeat(24);
  const connecting = stage => accepted({ status: 'connecting', stage, ticket });
  state.next = () => connecting('login');
  const pending = fields.submit.onclick();
  await tick();
  assert.equal(fields.key.value, '');
  assert.equal(calls[0].body.ssh_password, '');
  assert.equal(calls[0].body.ssh_auth_mode, 'key');
  assert.equal(calls[0].body.ssh_private_key, 'sample\nkey\n');
  assert.equal(calls[0].body.ssh_user, 'manage');
  assert.match(progress.textContent, /Connecting over SSH/);
  const step = async ms => { t.mock.timers.tick(ms); await tick(); };
  await step(2499);
  assert.equal(calls.length, 1);
  state.next = () => connecting('check');
  await step(1);
  assert.match(progress.textContent, /Checking delivery server/);
  state.next = () => connecting('register');
  await step(2500);
  assert.match(progress.textContent, /Registering node/);
  let release;
  state.next = call => call.method === 'POST' ? accepted(installing) : new Promise(resolve => { release = resolve; });
  await step(2500);
  assert.equal(calls.length, 5);
  for (const call of calls.slice(1, 4)) {
    assert.equal(call.url, '/api/v1/nodes/install/start-status');
    assert.equal(call.headers['X-Axottle-Project'], 'p');
    assert.deepEqual(call.body, { ticket });
    assert.equal(call.cache, 'no-store');
  }
  assert.equal(editor.busy, '');
  assert.equal(editor.checking, true);
  assert.match(slot.innerHTML, /data-adoption="running"/);
  assert.doesNotMatch(slot.innerHTML, /data-adopt-open|data-server-action="rollback"/);
  await step(15000);
  assert.equal(calls.length, 5);
  release(reply(adoptionReport('running')));
  await pending;
  state.next = () => reply({}, 503);
  await step(10000);
  assert.equal(calls.length, 6);
  assert.match(slot.innerHTML, /check again without restarting/);
  state.next = () => reply(adoptionReport('linked', { node_id: 'n_1', online: true }));
  await step(20000);
  await step(30000);
  assert.equal(calls.length, 7);
  assert.ok(calls.slice(4).every(call => call.method === 'GET' && !call.body));
  assert.match(slot.innerHTML, /Agent online/);
  assert.doesNotMatch(slot.innerHTML, /sample|ticket/);
  assert.equal(editor.settings.brand, 'Draft');
});

test('a temporary ticket error retries status only and shows a localised SSH warning on rejection', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const { editor, state, fields, calls, slot } = adoptionView();
  state.next = () => accepted({ status: 'connecting', stage: 'login', ticket: 'f'.repeat(48) });
  editor.openAdopt();
  fields.password.value = 'sample';
  const pending = fields.submit.onclick();
  await tick();
  state.next = () => reply({}, 503);
  t.mock.timers.tick(2500);
  await tick();
  state.next = () => reply({ code: 'ssh.host_key_changed', error: 'sample' }, 422);
  t.mock.timers.tick(2500);
  await pending;
  assert.equal(calls.length, 3);
  assert.deepEqual(calls[1].body, calls[2].body);
  assert.match(slot.innerHTML, /host key changed/);
  assert.doesNotMatch(slot.innerHTML, /sample|data-adopt-open/);
});

test('a reloaded running adoption polls only in the delivery pane and stops after failure', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const { editor, state, calls, slot } = adoptionView();
  state.next = () => reply(adoptionReport('running', { revision: undefined }));
  await editor.serverStatus();
  assert.equal(editor.waitForAdoption, true);
  editor.showPane('edit');
  t.mock.timers.tick(15000);
  assert.equal(calls.length, 1);
  state.next = () => reply(adoptionReport('failed'));
  const select = editor.querySelector;
  editor.querySelector = s => s === '[data-subpage]' ? { dataset: {}, querySelectorAll: () => [] } : select(s);
  editor.showPane('server');
  await tick();
  assert.match(slot.innerHTML, /Agent installation failed/);
  assert.match(slot.innerHTML, /data-adopt-open/);
  t.mock.timers.tick(30000);
  assert.equal(calls.length, 2);
  assert.ok(calls.every(call => call.method === 'GET'));
});

test('scope changes stop login polling and a late success never replaces a different project', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  for (const result of [installing, { status: 'connecting', stage: 'login', ticket: 'f'.repeat(48) }]) {
    const { editor, state, calls, fields } = adoptionView();
    state.next = () => accepted(result);
    editor.openAdopt();
    fields.password.value = 'sample';
    const pending = fields.submit.onclick();
    if (result.ticket) await tick();
    editor.clear('loading');
    t.mock.timers.tick(3000);
    await pending;
    assert.equal(calls.length, 1);
    assert.equal(editor.server, null);
    assert.equal(editor.busy, '');
  }
});

test('unconfirmed and rejected installations never retry automatically or echo submitted input', async () => {
  for (const [response, expected] of [
    [reply({ error: 'sample' }, 409), 'changed'],
    [reply({ error: 'sample' }, 422), 'adopt'],
    [reply({ error: 'sample' }, 500), 'pending'],
    [accepted({ status: 'connecting', ticket: 'invalid' }), 'pending'],
    [accepted({ status: 'running' }), 'pending'],
    [reply(installing), 'pending'],
    [reply({}, 403), 'denied'],
  ]) {
    const { editor, state, calls, fields, slot } = adoptionView();
    state.next = () => response;
    editor.openAdopt();
    fields.password.value = 'sample';
    await fields.submit.onclick();
    editor.openAdopt();
    fields.submit.onclick();
    assert.equal(calls.length, 1);
    assert.equal(editor.server, null);
    assert.equal(editor.serverError || editor.state, expected);
    assert.equal(fields.password.value, '');
    assert.equal(editor.busy, '');
    if (expected !== 'denied') assert.doesNotMatch(slot.innerHTML, /sample|data-adopt-open/);
  }
});

function verificationView(fields = {}) {
  const view = adoptionView();
  view.editor.server = adoptionReport('incomplete', {
    revision:undefined, verify_revision:'b'.repeat(64), online:true, node_id:'node-1', ...fields,
  });
  const button = {};
  view.slot.querySelector = s => s === '[data-adopt-verify]' && view.slot.innerHTML.includes('data-adopt-verify') ? button : null;
  view.editor.delivery();
  return { ...view, button };
}

test('rechecking a registered agent posts the verify revision once, then reloads the SSH site', async () => {
  const { editor, state, calls, slot, button } = verificationView();
  editor.lang = 'ru';
  editor.delivery();
  assert.match(slot.innerHTML, /Повторить проверку/);
  assert.doesNotMatch(slot.innerHTML, /data-adopt-open|data-adopt-password/);
  let release;
  state.next = () => new Promise(resolve => { release = resolve; });
  const pending = button.onclick();
  await button.onclick();
  assert.equal(calls.length, 1);
  assert.equal(calls[0].method, 'POST');
  assert.equal(calls[0].url, '/api/v1/subscription-page/server?view=verify&connection_id=c');
  assert.deepEqual(calls[0].body, { revision:'b'.repeat(64) });
  assert.equal(calls[0].headers['X-Axottle-Project'], 'p');
  assert.equal(editor.busy, 'server');
  state.next = () => reply(adoptionReport('linked', { online:true, node_id:'node-1' }));
  release(reply({ ok:true }));
  await pending;
  assert.equal(calls.length, 2);
  assert.equal(calls[1].method, 'GET');
  assert.equal(calls[1].url, '/api/v1/subscription-page/server?connection_id=c');
  assert.equal(editor.busy, '');
  assert.equal(editor.settings.brand, 'Draft');
  assert.match(slot.innerHTML, /Агент на связи/);
  assert.doesNotMatch(slot.innerHTML, /data-adopt-verify/);
});

test('verification requires a current online incomplete node and an exact server revision', async () => {
  for (const fields of [{ online:false }, { online:undefined }, { verify_revision:undefined },
    { verify_revision:'0'.repeat(63) }, { verify_revision:'q'.repeat(64) }, { state:'linked' }]) {
    const { editor, calls, slot } = verificationView(fields);
    assert.doesNotMatch(slot.innerHTML, /data-adopt-verify/);
    await editor.verifyAdoption(editor.server.adoption);
    assert.equal(calls.length, 0);
  }
  const { editor, state, button, calls } = verificationView();
  state.next = () => reply({ok:true});
  const pending = button.onclick();
  editor.clear('loading');
  await pending;
  await button.onclick();
  assert.equal(calls.length, 1);
  assert.equal(editor.server, null);
});

test('verification refreshes conflicts without retry and requires a confirmed 200 result', async () => {
  for (const [result, refresh] of [[reply({},409), true], [reply({},503), false],
    [reply({ok:false}), false], [accepted({ok:true}), false]]) {
    const { button, calls, slot, state, editor } = verificationView();
    state.next = call => call.method === 'POST' ? result : reply(adoptionReport('linked'));
    await button.onclick();
    assert.equal(calls.length, refresh ? 2 : 1);
    if (refresh) assert.equal(calls[1].method, 'GET');
    else assert.match(slot.innerHTML, /Final check not confirmed/);
    assert.equal(editor.busy, '');
    assert.doesNotMatch(slot.innerHTML, /data-adopt-verify/);
  }
});

function poolReport() {
  const first = { id:'sub1', name:'SUB-1', ip:'192.0.2.1', domain:'main.example.org', online:true, ready:true, configured:true };
  const host = { domain:first.domain, node_id:first.id, ip:first.ip, kind:'main', state:'ready' };
  return {
    project_id:'p', connection_id:'c', revision:'1'.repeat(64), gateway_ip:first.ip,
    nodes:[first,
      {...first,id:'sub2',name:'SUB-2',ip:'192.0.2.2',domain:'standby.example.org',configured:false},
      {...first,id:'sub3',name:'SUB-3',ip:'192.0.2.3',domain:'',configured:false},
      {...first,id:'sub4',name:'SUB-4',ip:'192.0.2.4',domain:'',ready:false,configured:false,online:false}],
    domains:[host,
      {...host,domain:'next.example.org',kind:'free',can_primary:true,can_partner:true,can_move:true},
      {...host,domain:'partner.example.org',kind:'partner',name:'Partner <Partners>'},
      {...host,domain:'old.example.org',kind:'alias',can_primary:true,can_partner:true},
      {...host,domain:'wait.example.org',kind:'draft',state:'dns',txt:'proof-1'},
      {...host,domain:'gateway.example.org',kind:'free',state:'gateway',can_partner:true}],
  };
}

function poolView() {
  const f = fixture();
  const slot = { innerHTML:'', querySelector:() => null, contains:() => true };
  const body = { dataset:{}, querySelectorAll:() => [], setAttribute() {} };
  const detail = {innerHTML:''};
  const { editor } = f;
  editor.querySelector = s => ({'[data-sub-pool]':slot,'[data-subpage]':body,'[data-delivery]':detail})[s] || null;
  editor.pane = 'server';
  editor.poolEnabled = true;
  editor.pool = poolReport();
  editor.renderPool();
  const click = (action, value = '') => slot.onclick({target:{closest:() => ({dataset:{poolCommand:action,value}})}});
  return { ...f, slot, detail, click };
}
const poolURL = '/api/v1/subscription-page/server?view=pool&connection_id=c';

test('owners see the pool without contacting the main delivery server first, even without a configured agent', async () => {
  const { editor, state, calls, slot, detail } = poolView();
  const sequence = [
    { project_id:'p', connections:[{id:'c',name:'Main'}], pool:true },
    { project_id:'p', connection_id:'c', pages:[{uuid:'one',name:'First'}] },
    page(), poolReport(),
  ];
  state.next = () => reply(sequence.shift());
  await editor.load('', '');
  await tick();
  assert.equal(editor.pane, 'server');
  assert.equal(editor.agentAllowed, false);
  assert.equal(calls.length, 4);
  assert.equal(calls[3].url, poolURL);
  assert.match(slot.innerHTML,/data-pool-servers/);
  assert.match(slot.innerHTML,/href="\/new\/nodes\/\?install=subscription&amp;connection_id=c"/);
  assert.match(slot.innerHTML,/data-pool-node="sub3"[\s\S]*First domain required/);
  assert.equal(detail.hidden,true);
  await editor.serverStatus();
  editor.showPane('agent');
  assert.equal(calls.length,4);
  assert.match(slot.innerHTML,/data-pool-domains/);
  assert.match(slot.innerHTML,/Partner &lt;Partners&gt;/);
});

test('direct SUB handoff selects just the requested node and returning to the pool preserves a page draft', async () => {
  const { editor, state, calls, slot, detail, click, change } = poolView();
  change();
  state.next = () => reply({...roleReport('ready',{current:'',target:'192.0.2.2',domain:'standby.example.org',
    origin_ready:false,installation:'staged'}), setup_node:'sub2'});
  await click('node','sub2');
  await tick();
  assert.match(slot.innerHTML,/data-pool-detail="sub2"/);
  assert.equal(detail.hidden,false);
  assert.equal(editor.server.server.target,'192.0.2.2');
  assert.equal(calls.length,1);
  assert.match(calls[0].url,/connection_id=c&node_id=sub2$/);
  await click('servers');
  assert.equal(detail.hidden,true);
  assert.equal(editor.server,null);
  await click('node','sub3');
  assert.equal(calls.length,1);
  assert.equal(detail.hidden,true);
  assert.match(slot.innerHTML,/Add the first domain/);
  await click('servers');
  await click('node','gone');
  assert.equal(calls.length,1);
  assert.match(slot.innerHTML,/unavailable in this pool/);
  await click('servers');
  state.next = () => reply(roleReport('ready',{target:'192.0.2.1',domain:'main.example.org'}));
  await click('node','sub1');
  await tick();
  assert.equal(calls.length,2);
  assert.equal(calls[1].url,'/api/v1/subscription-page/server?connection_id=c');
  assert.equal(editor.server.server.target,'192.0.2.1');
  assert.equal(editor.settings.brand, 'Draft');
  assert.equal(editor.dirty,true);
});

test('wizard shortcut preselects the exact SUB and never substitutes another node after removal', async () => {
  for (const id of ['sub3','gone','sub4']) {
    const { editor, slot, state, calls } = poolView();
    const sequence = [
      {project_id:'p',connections:[{id:'c',name:'Main'}],pool:true},
      {project_id:'p',connection_id:'c',pages:[]}, poolReport(),
    ];
    state.next = () => reply(sequence.shift());
    await editor.load('c','',false,'','agent',id);
    await tick();
    assert.equal(editor.pane,'agent');
    assert.equal(calls.length,3);
    if (id === 'sub3') {
      assert.match(slot.innerHTML,/data-pool-hostname/);
      assert.match(slot.innerHTML,/value="sub3" selected/);
    } else assert.doesNotMatch(slot.innerHTML,/data-pool-hostname/);
  }
});

test('adding a first domain writes once, shows A and TXT and leaves setup to the owner', async () => {
  const { editor, slot, calls, state, click } = poolView();
  const added = poolReport();
  const host = added.nodes[2].domain = 'new.example.org';
  added.domains.push({domain:host, node_id:'sub3', ip:'192.0.2.3', kind:'draft', state:'dns', txt:'sample-record'});
  await click('add','sub3');
  const source = editor.pool;
  const post = Promise.withResolvers();
  state.next = call => call.method === 'GET' ? reply(added) : post.promise;
  for (const invalid of ['https://new.example.org','mail@example.org','sub','main.example.org']) {
    await editor.changePool(source,'add',invalid,'sub3');
  }
  await editor.changePool(source,'add',host,'sub4');
  assert.equal(calls.length,0);
  const pending = editor.changePool(source,'add',host,'sub3');
  await editor.changePool(source,'add',host,'sub3');
  assert.equal(calls.length,1);
  assert.equal(calls[0].url,poolURL);
  assert.equal(calls[0].headers['X-Axottle-Project'],'p');
  assert.deepEqual(calls[0].body,{action:'add',domain:host,node_id:'sub3',revision:source.revision});
  post.resolve(reply({ok:true}));
  await pending;
  assert.equal(calls.length,2);
  assert.equal(calls[1].method,'GET');
  assert.match(slot.innerHTML,/_axottle\.new\.example\.org/);
  assert.match(slot.innerHTML,/sample-record/);
  assert.match(slot.innerHTML,/Set up delivery/);
  assert.equal(editor.busy,'');
});

function domainFormView() {
  const view=poolView();
  const {slot,click}=view;
  const fields={
    '[data-pool-hostname]':{value:'',setAttribute(k,v){this[k]=v}},
    '[name=pool-node]':{value:''},
    '[data-pool-command=create],[data-pool-command=move]':{click(){return click('create')}},
    '[data-pool-hint]':{},
    '[data-pool-form=add]':{toggleAttribute(k,v){this[k]=v}},
  };
  slot.querySelector=s=>slot.innerHTML.includes('data-pool-form="add"') && fields[s] || null;
  return {...view, name:fields['[data-pool-hostname]'], picker:fields['[name=pool-node]'],
    hint:fields['[data-pool-hint]'],submit:fields['[data-pool-command=create],[data-pool-command=move]']};
}

test('adding by button or Enter saves exactly once and only an explicit check performs DNS work',async()=>{
  for (const submitBy of ['enter','button']) {
    const {name,picker,hint,submit,calls,slot,state,click}=domainFormView();
    const host='test1.example.xyz';
    const after=poolReport();
    after.domains.push({domain:host,kind:'free',state:'dns',node_id:'sub2',ip:'192.0.2.2',txt:'proof',can_remove:true});
    state.next=call=>call.method==='POST' ? reply({ok:true}) : reply(after);
    await click('add');
    for (const [invalid,msg] of [['https://test.example.org/',/protocol/],['bad_name.test',/letters/],
      ['a.'+'x'.repeat(240)+'.test',/244/],['example.1a',/suffix/]]) {
      name.value=invalid;
      name.oninput();
      assert.equal(submit.disabled,true);
      assert.match(hint.textContent,msg);
    }
    name.value=' TEST1.EXAMPLE.XYZ. ';
    name.oninput();
    assert.equal(submit.disabled,true);
    assert.match(hint.textContent,/Choose a delivery server/);
    picker.value='sub2';
    picker.onchange();
    assert.equal(submit.textContent,'Add domain');
    assert.equal(submit.disabled,false);
    if (submitBy==='enter') {
      name.onkeydown({key:'Enter',isComposing:true});
      assert.equal(calls.length,0);
      name.onkeydown({key:'Enter',preventDefault(){}});
      await tick();
    } else await submit.click();
    assert.deepEqual(calls.map(c=>c.method),['POST','GET']);
    assert.deepEqual(calls[0].body,{action:'add',domain:host,node_id:'sub2',revision:'1'.repeat(64)});
    assert.match(slot.innerHTML,/Domain added/);
    await click('domains');
    assert.doesNotMatch(slot.innerHTML,/>Check<|>Assign</);
    await click('domain',host);
    assert.equal(calls.length,2);
    await click('check',host);
    assert.deepEqual(calls.map(c=>c.body?.action||c.method),['add','GET','check','GET']);
  }
});

test('managed domains use Franchises on a gateway or secondary address, but allow a first node domain',async()=>{
  const {editor,name,picker,hint,submit,calls,click}=domainFormView();
  editor.pool.managed_zones=['example.org'];
  editor.pool.gateway_ip='192.0.2.9';
  await click('add');
  for (const target of ['gateway','sub2']) {
    picker.value=target;
    picker.onchange();
    for (const domain of ['example.org','new.example.org','sub.new.example.org']) {
      name.value=domain.toUpperCase()+'.';
      name.oninput();
      assert.equal(submit.disabled,true);
      assert.match(hint.textContent,/Franchises → Website.*managed zone/);
      name.onkeydown({key:'Enter',preventDefault(){}});
      await editor.changePool(editor.pool,'add',domain,target);
      assert.equal(calls.length,0);
    }
    name.value='new.notexample.org';
    name.oninput();
    assert.equal(submit.disabled,false);
  }
  name.value='new.example.org';
  name.oninput();
  picker.value='sub3';
  picker.onchange();
  assert.equal(submit.disabled,false);
  assert.doesNotMatch(hint.textContent,/Franchises/);
});

test('a legacy franchise domain opens its owner from duplicate input without adding, checking or deleting',async()=>{
  const {editor,name,picker,hint,submit,slot,calls,click}=domainFormView();
  const domain='legacy.example.org';
  editor.pool.managed_zones=['example.org'];
  editor.pool.domains.push({kind:'legacy',name:'Partner <P>',franchise_id:'f1',domain,node_id:'',ip:'',state:'unknown'});
  await click('add');
  picker.value='sub2';
  picker.onchange();
  name.value=domain.toUpperCase();
  name.oninput();
  assert.equal(picker.disabled,true);
  assert.equal(submit.disabled,false);
  assert.equal(submit.textContent,'Open domain');
  assert.match(hint.textContent,/Partner <P>/);
  await submit.click();
  assert.match(slot.innerHTML,/Franchise domain/);
  assert.match(slot.innerHTML,/Partner &lt;P&gt;/);
  assert.match(slot.innerHTML,/href="\/new\/franchises\/\?franchise=f1&amp;section=domain"/);
  assert.doesNotMatch(slot.innerHTML,/data-pool-command="(check|remove|transfer|gateway)"|pool-records|Unknown/);
  for (const action of ['check','remove','gateway']) await click(action,domain);
  assert.equal(calls.length,0);
});

test('a competing addition opens the existing domain or keeps the input on other conflicts',async()=>{
  for (const duplicate of [true,false]) {
    const {editor,name,picker,submit,calls,state,slot,click}=domainFormView();
    const domain='test1.example.xyz';
    const next=poolReport();
    if (duplicate) next.domains.push({domain,kind:'legacy',state:'unknown',name:'Other',node_id:'',ip:''});
    state.next=call=>call.method==='POST'? reply({},409) : reply(next);
    await click('add');
    name.value=domain;
    picker.value='sub2';
    name.oninput();
    await submit.click();
    assert.equal(calls.length,2);
    assert.equal(editor.poolMode,duplicate?'domain':'add');
    assert.match(slot.innerHTML,duplicate?/Showing the existing entry/:/Domain was not added/);
    if (!duplicate) {
      assert.equal(editor.poolTarget,'sub2');
      assert.equal(editor.poolDraft,domain);
    }
  }
});

test('removal from a row or a card requires explicit consent for the exact saved address',async()=>{
  for (const mode of ['row','card']) {
    const {editor,slot,click,calls,state,confirm}=poolView();
    const d=editor.pool.domains[1];
    d.can_remove=true;
    const after=poolReport();
    after.domains.splice(1,1);
    state.next=call=>call.method==='POST'?reply({ok:true}):reply(after);
    if (mode==='row') await click('domains');
    else await click('domain',d.domain);
    assert.match(slot.innerHTML,/data-pool-command="remove" data-value="next.example.org"/);
    state.answer=()=>false;
    await click('remove',d.domain);
    assert.equal(calls.length,0);
    assert.match(confirm[0][0],/next\.example\.org.*DNS/);
    assert.deepEqual(confirm[0].slice(1),['Remove domain','',true]);
    state.answer=()=>true;
    await click('remove',d.domain);
    assert.deepEqual(calls.map(c=>c.method),['POST','GET']);
    assert.deepEqual(calls[0].body,{action:'remove',domain:d.domain,node_id:'sub1',revision:'1'.repeat(64)});
    assert.match(slot.innerHTML,/Domain removed from the list/);
    assert.doesNotMatch(slot.innerHTML,/next\.example\.org/);
  }
});

test('active, assigned, old, newly protected and read-only domains cannot be removed',async()=>{
  for (const kind of ['draft','partner','main','alias','legacy','requested','unknown','readonly','stale']) {
    const {editor,calls,slot,click,state}=poolView();
    const d=editor.pool.domains[1];
    if (kind!=='unknown') d.can_remove=true;
    if (kind==='requested') editor.pool.requested_primary=d.domain;
    if (kind==='readonly') editor.data.deploy=false;
    if (kind==='stale') state.answer=()=>{d.can_remove=false;return true};
    if (['main','alias','partner','draft','legacy'].includes(kind)) d.kind=kind;
    await click('domain',d.domain);
    if (kind!=='stale') assert.doesNotMatch(slot.innerHTML,/data-pool-command="remove"/,kind);
    await click('remove',d.domain);
    assert.equal(calls.length,0,kind);
  }
});

test('removal is not reported until the refreshed list confirms absence',async()=>{
  for (const status of [200,409]) {
    const {editor,click,calls,state,slot}=poolView();
    const d=editor.pool.domains[1];
    d.can_remove=true;
    state.next=call=>call.method==='POST'?reply({ok:true},status):reply(poolReport());
    await click('domain',d.domain);
    await click('remove',d.domain);
    assert.equal(calls.length,2);
    assert.match(slot.innerHTML,status===200?/Result unconfirmed/:/state changed/);
    assert.doesNotMatch(slot.innerHTML,/Domain removed/);
  }
});

test('registry distinguishes pending DNS, a separate gateway, assigned, held and eligible addresses', async () => {
  const { editor, slot, calls, click, state } = poolView();
  editor.showPane('agent');
  await click('domain','gateway.example.org');
  assert.match(slot.innerHTML,/gateway runs on another server/);
  assert.doesNotMatch(slot.innerHTML,/delivery_domain|data-pool-command="editor"/);
  await click('domain','old.example.org');
  assert.match(slot.innerHTML,/cannot be reassigned/);
  assert.doesNotMatch(slot.innerHTML,/delivery_domain|data-pool-command="editor"/);
  await click('domain','next.example.org');
  assert.match(slot.innerHTML,/href="\/new\/franchises\/\?delivery_domain=next.example.org&amp;connection_id=c"/);
  await click('domain','wait.example.org');
  state.next = call => call.method === 'POST' ? reply({ok:true}) : reply(poolReport());
  await click('check','wait.example.org');
  assert.equal(calls.length,2);
  assert.deepEqual(calls[0].body,{action:'check',domain:'wait.example.org',node_id:'sub1',revision:'1'.repeat(64)});
  assert.equal(calls[1].method,'GET');
});

test('only an explicitly confirmed domain can be requested and preparation keeps the active address and page draft', async () => {
  const { editor, change, calls, confirm, state, slot, click } = poolView();
  change();
  await click('editor','next.example.org');
  assert.match(slot.innerHTML,/name="pool-primary"/);
  assert.match(slot.innerHTML,/main\.example\.org/);
  assert.match(slot.innerHTML,/next\.example\.org/);
  assert.doesNotMatch(slot.innerHTML,/(old|partner|wait|gateway)\.example\.org/);
  assert.equal(calls.length,0);
  state.answer = () => false;
  await click('primary','next.example.org');
  assert.match(confirm[0][0],/main\.example\.org → next\.example\.org/);
  assert.equal(calls.length,0);
  const next = poolReport();
  next.requested_primary = 'next.example.org';
  state.answer = () => true;
  state.next = call => call.method === 'POST' ? reply({ok:true}) : reply(next);
  await click('primary','next.example.org');
  assert.equal(calls.length,2);
  assert.deepEqual(calls[0].body,{action:'primary',domain:'next.example.org',node_id:'sub1',revision:'1'.repeat(64)});
  assert.match(slot.innerHTML,/Current · main\.example\.org/);
  assert.match(slot.innerHTML,/Change prepared for <strong>next\.example\.org/);
  assert.match(slot.innerHTML,/SUB_PUBLIC_DOMAIN/);
  assert.doesNotMatch(slot.innerHTML,/data-pool-command="primary"/);
  state.next = call => call.method === 'POST' ? reply({ok:true}) : reply(poolReport());
  await click('cancel_primary','next.example.org');
  assert.equal(calls[2].body.action,'cancel_primary');
  assert.doesNotMatch(slot.innerHTML,/data-pool-requested/);
  assert.match(slot.innerHTML,/Current · main\.example\.org/);
  assert.equal(editor.dirty,true);
  assert.equal(editor.settings.brand,'Draft');
});

test('preparing a transfer sends only the target node and never changes DNS automatically', async () => {
  const { editor, calls, state, confirm, slot, click } = poolView();
  const domain = 'next.example.org';
  await click('transfer',domain);
  assert.match(slot.innerHTML,/SUB-2/);
  assert.doesNotMatch(slot.innerHTML,/SUB-4/);
  await editor.changePool(editor.pool,'move',domain,'sub1');
  await editor.changePool(editor.pool,'move',domain,'sub4');
  assert.equal(calls.length,0);
  const next = poolReport();
  Object.assign(next.domains[1], {node_id:'sub2',ip:'192.0.2.2',state:'dns',can_primary:false});
  state.next = call => call.method === 'POST' ? reply({ok:true}) : reply(next);
  await editor.changePool(editor.pool,'move',domain,'sub2');
  assert.match(confirm[0][0],/DNS will stay unchanged/);
  assert.deepEqual(calls[0].body,{action:'move',domain,node_id:'sub2',revision:'1'.repeat(64)});
  assert.equal(calls.length,2);
  assert.match(slot.innerHTML,/Waiting for DNS/);
  assert.match(slot.innerHTML,/192\.0\.2\.2/);
});

test('a separate franchise gateway is explicit and never selected in place of a SUB', async () => {
  const { editor, state, slot, calls, click } = poolView();
  editor.pool.nodes = editor.pool.nodes.slice(0,1);
  editor.pool.gateway_ip = '192.0.2.10';
  await click('add');
  assert.match(slot.innerHTML,/value="sub1" selected/);
  assert.match(slot.innerHTML,/value="gateway" *>Franchise gateway · 192\.0\.2\.10/);
  const domain = 'gateway-new.example.org';
  const after = structuredClone(editor.pool);
  after.domains.push({domain,ip:after.gateway_ip,node_id:'gateway',state:'dns',kind:'free',txt:'fixture'});
  state.next = call => call.method === 'POST' ? reply({ok:true}) : reply(after);
  await editor.changePool(editor.pool,'add',domain,'gateway');
  assert.deepEqual(calls[0].body,{action:'add',domain,node_id:'gateway',revision:'1'.repeat(64)});
  assert.match(slot.innerHTML,/192\.0\.2\.10/);
  assert.match(slot.innerHTML,/_axottle\.gateway-new\.example\.org/);
  Object.assign(after.domains.at(-1),{state:'ready',can_partner:true});
  await click('check',domain);
  assert.equal(calls[2].body.node_id,'gateway');
  assert.match(slot.innerHTML,/DNS verified/);
  assert.doesNotMatch(slot.innerHTML,/DNS and HTTPS/);
  assert.match(slot.innerHTML,/HTTPS certificate will be issued when binding/);
  assert.match(slot.innerHTML,/delivery_domain=gateway-new.example.org/);
  assert.doesNotMatch(slot.innerHTML,/data-pool-command="editor"/);
  editor.pool.nodes = [];
  await click('add');
  assert.doesNotMatch(slot.innerHTML,/value="gateway" selected/);
  assert.match(slot.innerHTML,/value="" selected/);
  editor.pool.nodes = poolReport().nodes;
  editor.pool.gateway_ip = editor.pool.nodes[0].ip;
  editor.renderPool();
  assert.doesNotMatch(slot.innerHTML,/value="gateway"/);
});

test('only movable free names and unbound drafts can transfer, and a legacy main domain can be checked without an agent', async () => {
  const { editor, slot, calls, state, click } = poolView();
  const pool = editor.pool;
  pool.domains[0].node_id = '';
  for (const row of pool.domains) {
    row.can_move = !['free','draft'].includes(row.kind);
    await click('domain',row.domain);
    assert.doesNotMatch(slot.innerHTML,/data-pool-command="transfer"/);
    await click('transfer',row.domain);
    await editor.changePool(pool,'move',row.domain,'sub2');
  }
  assert.equal(calls.length,0);
  await click('domain','main.example.org');
  assert.doesNotMatch(slot.innerHTML,/_axottle\./);
  state.next = call => call.method === 'POST' ? reply({ok:true}) : reply(pool);
  await click('check','main.example.org');
  assert.deepEqual(calls[0].body,{action:'check',domain:'main.example.org',node_id:'',revision:pool.revision});
  assert.equal(calls.length,2);
});

test('conflicts refresh the pool once without resubmitting a stale intent', async () => {
  const { editor, slot, calls, state, click } = poolView();
  const domain = 'next.example.org';
  const fresh = poolReport();
  fresh.revision = '2'.repeat(64);
  fresh.domains[1].kind = 'partner';
  await click('editor',domain);
  state.next = call => call.method === 'POST' ? reply({},409) : reply(fresh);
  await click('primary',domain);
  await click('primary',domain);
  assert.equal(calls.length,2);
  assert.equal(calls[1].method,'GET');
  assert.match(slot.innerHTML,/state changed/);
  assert.doesNotMatch(slot.innerHTML,/data-pool-command="primary"/);
  assert.equal(editor.poolPrimary,'');
  assert.equal(editor.pool.revision,fresh.revision);
});

test('no pending confirmation, write or read can cross a project change', async () => {
  for (const stage of ['confirm','write','read']) {
    const { editor, calls, state, click } = poolView();
    const deferred = Promise.withResolvers();
    await click('editor','next.example.org');
    state.answer = () => stage === 'confirm' ? deferred.promise : true;
    state.next = call => call.method === 'POST' && stage === 'read' ? reply({ok:true}) : deferred.promise;
    const pending = click('primary','next.example.org');
    await tick();
    state.workspace='other';
    editor.clear('loading');
    deferred.resolve(stage === 'confirm' ? true : reply(stage === 'write' ? {ok:true} : poolReport()));
    await pending;
    assert.equal(calls.length,{confirm:0,write:1,read:2}[stage]);
    assert.equal(editor.pool,null);
    assert.equal(editor.busy,'');
    assert.equal(editor.poolPrimary,'');
  }
});

test('a missing pool route falls back to the legacy server, denied or malformed data does not', async () => {
  for (const [result, expected] of [
    [reply({},404),'legacy'],[reply({},403),'denied'],[reply({},502),'offline'],
    [reply({...poolReport(),project_id:'q'}),'offline'],
    [reply({...poolReport(),connection_id:'other'}),'offline'],
    [reply({...poolReport(),revision:'short'}),'offline'],
    [reply({...poolReport(),domains:[poolReport().domains[0],poolReport().domains[0]]}),'offline'],
  ]) {
    const { editor, calls, state } = poolView();
    editor.pool = null;
    state.next = call => call.url === poolURL ? result : reply(adoptionReport());
    await editor.loadPool();
    await tick();
    assert.equal(calls.length, expected === 'legacy' ? 2 : 1);
    if (expected === 'legacy') {
      assert.equal(editor.poolEnabled,false);
      assert.equal(calls[1].url,'/api/v1/subscription-page/server?connection_id=c');
    } else assert.equal(editor.poolError || editor.state,expected);
  }
});

test('back to pool aborts a slow server read and its stale response cannot replace a different SUB', async () => {
  const { editor, state, calls, click } = poolView();
  const slow = Promise.withResolvers();
  state.next = () => slow.promise;
  await click('node','sub1');
  assert.equal(editor.checking,true);
  await click('servers');
  assert.equal(calls[0].signal.aborted,true);
  assert.equal(editor.checking,false);
  const standby = {...roleReport('ready',{current:'',domain:'standby.example.org',target:'192.0.2.2',
    origin_ready:false,installation:'staged'}),setup_node:'sub2'};
  state.next = () => reply(standby);
  await click('node','sub2');
  await tick();
  slow.resolve(reply(roleReport('ready',{domain:'main.example.org',target:'192.0.2.1'})));
  await tick();
  assert.equal(editor.server.setup_node,'sub2');
  assert.equal(editor.serverError,'');
  await click('servers');
  state.next = () => reply(roleReport('ready',{domain:'main.example.org',target:'192.0.2.1'}));
  await click('node','sub2');
  await tick();
  assert.equal(editor.server,null);
  assert.equal(editor.serverError,'unavailable');
});

test('the franchise shortcut opens the domain form without choosing an unrelated connection or writing', async () => {
  for (const id of ['c', 'missing']) {
    const { editor, slot, state, calls } = poolView();
    const sequence = [
      {project_id:'p',connections:[{id:'c',name:'Main'}],pool:true},
      {project_id:'p',connection_id:'c',pages:[]}, poolReport(),
    ];
    state.next = () => reply(sequence.shift());
    await editor.load(id,'',false,'','agent','',true);
    await tick();
    assert.equal(editor.pane,'agent');
    assert.equal(calls.length,id === 'c' ? 3 : 1);
    assert.ok(calls.every(call => call.method === 'GET'));
    if (id === 'c') {
      assert.match(slot.innerHTML,/data-pool-form="add"/);
      assert.match(slot.innerHTML,/value="" selected/);
      assert.match(slot.innerHTML,/data-pool-command="create"[^>]+disabled/);
    } else assert.equal(editor.poolError, 'scope');
  }
});

test('service and heartbeat freshness expire independently even when the pool is left open', t => {
  t.mock.timers.enable({apis:['Date','setTimeout'], now:2_000_000_000_000});
  const { editor, slot, calls } = poolView();
  editor.poolReadAt = {wall:Date.now(),monotonic:performance.now()};
  const n = editor.pool.nodes[0];
  editor.pool.nodes = [n];
  n.services = {agent:'online',heartbeat_at:new Date(Date.now()-175000).toISOString(),
    subpage:'running',caddy:'running',checked_at:new Date(Date.now()-178000).toISOString()};
  editor.renderPool();
  assert.match(slot.innerHTML,/Ready · 1 of 1/);
  assert.match(slot.innerHTML,/Agent online/);
  t.mock.timers.tick(2500);
  assert.match(slot.innerHTML,/Agents online · 1 of 1/);
  assert.match(slot.innerHTML,/Open to check services/);
  assert.doesNotMatch(slot.innerHTML,/Ready for setup|Ready · 0 of 1/);
  assert.match(slot.innerHTML,/Agent online/);
  assert.doesNotMatch(slot.innerHTML,/RW-Subpage is running/);
  t.mock.timers.tick(3000);
  assert.doesNotMatch(slot.innerHTML,/Agent online/);
  assert.equal(calls.length,0);
});

test('node service signals require matching, recent local evidence, independent of the remote origin', t => {
  t.mock.timers.enable({apis:['Date','setTimeout'], now:2_000_000_000_000});
  const { editor, slot } = poolView();
  const n = editor.pool.nodes[0];
  editor.pool.gateway_ip = '192.0.2.77';
  editor.poolNode = n.id;
  editor.poolReadAt = editor.reportReadAt = {wall:Date.now(),monotonic:performance.now()};
  n.services = {agent:'online',heartbeat_at:new Date().toISOString(),subpage:'running',caddy:'running',checked_at:new Date().toISOString()};
  const server = {target:n.ip,domain:n.domain,installed:true,synced:true,pages:1,https:true,days:2,
    evaluated_at:Date.now()/1000-1,checked:1,problem:'origin'};
  const signals = () => {
    editor.renderPool();
    return [...slot.innerHTML.matchAll(/data-service="(\w+)" data-tone="ok"/g)].map(m => m[1]);
  };
  editor.server = {server};
  assert.deepEqual(signals(),['agent','subpage','caddy']);
  assert.match(slot.innerHTML,/On another server/);
  editor.pool.gateway_ip = n.ip;
  editor.server = {server:{...server,days:0}};
  assert.deepEqual(signals(),['agent','subpage']);
  assert.doesNotMatch(slot.innerHTML,/On another server/);
  editor.server = {server:{...server,pages:0}};
  assert.deepEqual(signals(),['agent','caddy']);
  for (const invalid of [{installed:false},{installation:'failed'},{domain:'other.example.org'},{target:'192.0.2.99'},
    {evaluated_at:undefined},{evaluated_at:Date.now()/1000-180},{evaluated_at:Date.now()/1000+15}]) {
    editor.server = {server:{...server,...invalid}};
    assert.deepEqual(signals(),['agent']);
  }
  for (const scope of [{binding_error:'mismatch'}, {setup_node:'sub2'}]) {
    editor.server = {server,...scope};
    assert.deepEqual(signals(),['agent']);
  }
  editor.server = null;
  editor.serverError = 'unavailable';
  assert.deepEqual(signals(),['agent']);
});

test('return from a checked node reloads the pool service report once without contacting other servers', async () => {
  const { editor, state, calls, slot, click } = poolView();
  const fresh = poolReport();
  const n = fresh.nodes[0];
  const checked = new Date(Date.now()-3000).toISOString();
  n.services = {agent:'online',heartbeat_at:checked,subpage:'running',caddy:'running',checked_at:checked};
  editor.pool.nodes[0].services = {...n.services,subpage:'unknown',caddy:'unknown'};
  state.next = call => call.url === poolURL ? reply(fresh) :
    reply(roleReport('ready',{target:n.ip,domain:n.domain,evaluated_at:Math.floor(Date.now()/1000)}));
  await click('node',n.id);
  await tick();
  await click('servers');
  await tick();
  assert.equal(calls.length,2);
  assert.equal(calls[1].url,poolURL);
  assert.equal(calls[1].method,'GET');
  assert.match(slot.innerHTML,/Ready · 1 of 4/);
});

function pageInPool(state, cid, pid, status = 200) {
  const responses = [
    {project_id:'p', connections:[{id:'c',name:'First'},{id:'d',name:'Second'}], pool:true},
    {project_id:'p', connection_id:cid, pages:[{uuid:'one',name:'First'},{uuid:'two',name:'Second'}]},
    {...page(), connection_id:cid, page_id:pid},
    {...poolReport(), connection_id:cid},
  ];
  state.next = () => reply(responses.shift(), responses.length ? 200 : status);
}

test('changing pages preserves a proposed domain only inside the current connection', async () => {
  const {editor, state, calls} = poolView();
  editor.pane = 'edit';
  editor.poolPrimary = 'next.example.org';
  for (const [cid,pid,expected] of [['c','two','next.example.org'],['d','one','']]) {
    pageInPool(state,cid,pid);
    await editor.switchTo(cid,pid);
    await tick();
    assert.equal(editor.pid, pid);
    assert.equal(editor.poolPrimary,expected);
    assert.equal(editor.pane,'edit');
  }
  assert.ok(calls.every(call => call.method === 'GET'));
});

test('a failed pool read still updates the scope in the URL and reveals the name field', async t => {
  const {editor, state} = poolView();
  editor.pane = 'edit';
  const address = new URL('https://panel.test/?pane=edit&connection_id=c');
  globalThis.location = address;
  globalThis.history = {replaceState(_, title, url) { address.href = url.href; }};
  t.after(() => { delete globalThis.location; delete globalThis.history; });
  pageInPool(state,'d','one',503);
  await editor.switchTo('d','one');
  await tick();
  assert.equal(editor.poolError,'offline');
  assert.equal(editor.state,'ready');
  assert.equal(address.searchParams.get('connection_id'),'d');
  assert.match(editor.form(editor.settings), /name="brand"/);
  assert.doesNotMatch(editor.form(editor.settings), /primary-advanced/);
});

test('reset after an unavailable write reloads the same page in the editor', async () => {
  const {editor, state, change} = poolView();
  editor.pane = 'edit';
  change();
  state.next = () => reply({},503);
  await editor.save();
  assert.ok(editor.problem);
  pageInPool(state,'c','one');
  await editor.reset();
  await tick();
  assert.equal(editor.pane,'edit');
  assert.equal(editor.settings.brand, 'Brand');
  assert.equal(editor.dirty,false);
});

test('expired domain checks stay neutral, show DNS records and support an explicit retry in RU and EN', async () => {
  for (const [lang, stale, retry] of [['ru','Проверка устарела','Повторить проверку'],['en','Check expired','Check again']]) {
    const { editor, state, slot, calls, click } = poolView();
    editor.lang = lang;
    const d = editor.pool.domains.find(d => d.txt);
    Object.assign(d, {state:'unknown',checked_at:new Date(Date.now() - 20 * 60000).toISOString()});
    const badge = new RegExp('data-tone="neutral" data-pool-state="unknown"[^>]*>[^]*?<span>' + stale + '</span>');
    await click('domains');
    assert.match(slot.innerHTML,badge);
    await click('domain',d.domain);
    assert.match(slot.innerHTML,badge);
    assert.doesNotMatch(slot.innerHTML,/Ждёт DNS|Waiting for DNS|No check result yet|Результата проверки пока нет/);
    assert.match(slot.innerHTML,lang === 'ru' ? /Последняя проверка · <time/ : /Last checked · <time/);
    assert.doesNotMatch(slot.innerHTML,/<details|data-pool-command="node"/);
    const visible = slot.innerHTML.split('<details')[0];
    assert.match(visible,/_axottle\.wait\.example\.org/);
    assert.match(visible,/proof-1/);
    assert.match(visible,/192\.0\.2\.1/);
    assert.match(visible,new RegExp('data-pool-command="check"[^]*?' + retry));
    assert.equal(calls.length,0);
    state.next = c => c.method === 'POST' ? reply({ok:true}) : reply(poolReport());
    await click('check',d.domain);
    assert.deepEqual(calls.map(c => c.method),['POST','GET']);
    assert.equal(calls[0].body.action,'check');
    assert.equal(calls[0].body.domain,d.domain);
    assert.doesNotMatch(slot.innerHTML,badge);
    assert.match(slot.innerHTML,/data-pool-state="dns"/);
  }
});

test('unknown without a valid check time is distinct from an expired result and respects read-only access', async () => {
  const { editor, slot, click } = poolView();
  editor.data.deploy = false;
  const d = editor.pool.domains.find(d => d.txt);
  for (const checked_at of [undefined,'','invalid']) {
    Object.assign(d,{state:'unknown',checked_at});
    await click('domain',d.domain);
    assert.match(slot.innerHTML,/No check result yet/);
    assert.doesNotMatch(slot.innerHTML,/Check expired|data-pool-command="check"/);
  }
  d.checked_at = '2025-01-01T04:32:00Z';
  await click('domain',d.domain);
  assert.match(slot.innerHTML,/Check expired/);
  assert.doesNotMatch(slot.innerHTML,/data-pool-command="check"/);
});

function scopedAgentView(t) {
  const view = poolView();
  const {editor,state} = view;
  editor.agentAllowed = true;
  const summary = {textContent:''};
  const agent = {innerHTML:'',querySelector:()=>({}),querySelectorAll:()=>[]};
  const panel = {open:false,hidden:true,dataset:{},querySelector:s => s === 'summary' ? summary : agent};
  const find = editor.querySelector;
  editor.querySelector = s => s === '[data-domain-agent]' ? panel : s === '[data-delivery-agent]' ? agent : find(s);
  const result = agentDraft({domain:'wait.example.org',txt:'proof-1',ip:'192.0.2.1'});
  result.targets.push({kind:'published',id:'franchise',domain:'partner.example.org',managed:true,auto:true,
    version:'d'.repeat(64),probe_config:{source:'none',revision:'a'.repeat(64)}});
  state.next = () => reply(result);
  const expand = async () => {
    panel.open = true;
    await editor.loadAgent();
  };
  t.after(() => clearTimeout(editor.agentTimer));
  return {...view,summary,panel,agent,result,expand};
}

test('the registry, alias and free address do not offer unrelated delivery agent checks',async t=>{
  const {editor,slot,panel,agent,click,calls} = scopedAgentView(t);
  await click('domains');
  assert.equal(panel.hidden,true);
  for (const host of ['old.example.org','next.example.org','gateway.example.org']) {
    await click('domain',host);
    assert.equal(panel.hidden,true);
    assert.equal(agent.innerHTML,'');
    assert.equal((slot.innerHTML.match(/data-pool-command="domains"/g)||[]).length,1);
    assert.equal((slot.innerHTML.match(/data-pool-command="check"/g)||[]).length,1);
    assert.doesNotMatch(slot.innerHTML,/data-pool-command="node"|Check later/);
    await editor.loadAgent();
  }
  assert.equal(calls.length,0);
});

test('each domain exposes only its own role, controls and version, and leaving stops polling',async t=>{
  t.mock.timers.enable({apis:['setTimeout']});
  const {editor,slot,panel,agent,click,calls,expand,summary} = scopedAgentView(t);
  await click('domain','partner.example.org');
  assert.equal(panel.hidden,false);
  assert.equal(panel.open,false);
  assert.equal(calls.length,0);
  assert.match(slot.innerHTML,/Check DNS and HTTPS/);
  assert.doesNotMatch(slot.innerHTML,/data-pool-command="node"|href="\/new\/franchises/);
  await expand();
  assert.match(summary.textContent,/Link check and repair/);
  assert.match(agent.innerHTML,/data-agent-kind="published"/);
  assert.match(agent.innerHTML,/data-probe-action="assign"/);
  assert.match(agent.innerHTML,/data-agent-action="disable"/);
  assert.doesNotMatch(agent.innerHTML,/main\.example|wait\.example|data-agent-kind="main"|data-agent-kind="draft"|<a /);
  const previous = editor.agent[0];
  await click('domains');
  assert.equal(panel.hidden,true);
  assert.equal(panel.open,false);
  assert.equal(agent.innerHTML,'');
  t.mock.timers.tick(61000);
  assert.equal(calls.length,1);
  await click('domain','wait.example.org');
  await expand();
  assert.match(summary.textContent,/Franchise domain setup/);
  assert.match(agent.innerHTML,/data-agent-action="schedule"/);
  assert.doesNotMatch(agent.innerHTML,/data-agent-kind="published"|data-agent-kind="main"|proof-1/);
  assert.equal((slot.innerHTML.match(/proof-1/g)||[]).length,1);
  await editor.loadAgent('disable',previous);
  assert.equal(calls.length,2);
  assert.ok(calls.every(c => c.method === 'GET'));
  await click('domain','main.example.org');
  await expand();
  assert.match(agent.innerHTML,/data-agent-kind="main"/);
  assert.doesNotMatch(agent.innerHTML,/data-agent-action|data-agent-kind="published"|data-agent-kind="draft"/);
});

test('agent reads, actions and refreshes stay on the selected domain and role',async t=>{
  const {editor,state,agent,result,click,expand,calls} = scopedAgentView(t);
  const prefix='/api/v1/subscription-page/server?connection_id=c&view=agent&domain=';
  for (const target of result.targets) {
    const url = prefix+target.domain+'&kind='+target.kind;
    state.next = c => {
      if (c.method === 'POST') {
        target.auto = false;
        if (target.kind === 'draft') target.scheduled = true;
        return reply({project_id:'p',connection_id:'c',id:target.id,action:c.body.action});
      }
      return reply({...result,targets:[target]});
    };
    await click('domain',target.domain);
    await expand();
    assert.equal(calls.at(-1).url,url);
    assert.equal(editor.agent[0].kind,target.kind);
    if (target.kind === 'main') continue;
    const action = target.kind === 'published' ? 'disable' : 'schedule';
    await editor.loadAgent(action,editor.agent[0]);
    assert.deepEqual(calls.slice(-2).map(c=>[c.url,c.method]),[[url,'POST'],[url,'GET']]);
    assert.deepEqual(calls.at(-2).body,{action,id:target.id,version:target.version});
    assert.equal(editor.agentNotice,action);
    assert.match(agent.innerHTML,target.kind === 'published' ? /data-agent-action="enable"/ : /data-agent-action="cancel"/);
  }
  state.next = () => reply({...result,targets:[]});
  await expand();
  assert.deepEqual(editor.agent,[]);
  assert.match(agent.innerHTML,/No agent report for this domain/);
});

test('a late agent report cannot reveal another domain or authorize a mismatched role',async t=>{
  const {editor,state,panel,agent,result,click,expand,calls} = scopedAgentView(t);
  const pending = Promise.withResolvers();
  await click('domain','main.example.org');
  state.next = () => pending.promise;
  const read = expand();
  await click('domains');
  await click('domain','partner.example.org');
  assert.equal(panel.open,false);
  assert.equal(calls[0].signal.aborted,true);
  state.next = () => reply({...result,targets:[result.targets[2]]});
  await expand();
  assert.match(agent.innerHTML,/data-agent-kind="published"/);
  pending.resolve(reply({...result,targets:[result.targets[0]]}));
  await read;
  assert.match(agent.innerHTML,/data-agent-kind="published"/);
  result.targets[2].kind = 'draft';
  await expand();
  assert.equal(editor.agent.length,0);
  assert.doesNotMatch(agent.innerHTML,/data-agent-kind|data-probe-action|data-agent-action/);
  await click('domains');
  assert.equal(agent.innerHTML,'');
});

test('changing the server of an unpublished draft hides old records until its gateway is configured', async () => {
  const {editor, state, slot, click, calls, confirm} = poolView();
  const draft = editor.pool.domains.find(d => d.kind === 'draft');
  draft.can_move = true;
  await click('domain',draft.domain);
  assert.match(slot.innerHTML,/Change node/);
  await click('transfer',draft.domain);
  assert.match(slot.innerHTML,/SUB-2/);
  assert.doesNotMatch(slot.innerHTML,/SUB-3|SUB-4/);
  await editor.changePool(editor.pool,'move',draft.domain,'sub3');
  assert.equal(calls.length,0);
  const next=poolReport();
  Object.assign(next.domains.find(d => d.kind==='draft'), {node_id:'sub2',ip:'192.0.2.2',state:'gateway',txt:'',can_move:true});
  state.next=call=>call.method==='POST' ? reply({ok:true}) : reply(next);
  await editor.changePool(editor.pool,'move',draft.domain,'sub2');
  assert.match(confirm[0][0],/Automatic binding.*set up subdomains/);
  assert.deepEqual(calls[0].body,{action:'move',domain:draft.domain,node_id:'sub2',revision:'1'.repeat(64)});
  assert.match(slot.innerHTML,/Draft server saved/);
  assert.match(slot.innerHTML,/SUB-2/);
  assert.match(slot.innerHTML,/Subdomain setup is unconfirmed/);
  assert.doesNotMatch(slot.innerHTML,/pool-records|proof-1|data-pool-command="(check|gateway)"|Check the A record/);
});

function gatewayFixture(action) {
  const view = poolView();
  const pool = view.editor.pool;
  const draft = pool.domains.find(d=>d.kind==='draft');
  Object.assign(draft,{node_id:'sub2',ip:'192.0.2.2',state:'gateway',txt:'',can_move:true,gateway_action:action});
  return {...view,draft,pool};
}

test('gateway setup is an explicit action on the saved draft, followed by GET-only status reads',async t=>{
  t.mock.timers.enable({apis:['Date','setTimeout']});
  const {editor,draft,pool,slot,state,calls,click,confirm}=gatewayFixture('install');
  editor.lang='ru';
  await click('domain',draft.domain);
  assert.match(slot.innerHTML,/Настроить на SUB-2/);
  assert.match(slot.innerHTML,/Сменить ноду/);
  assert.doesNotMatch(slot.innerHTML,/Нужен шлюз|pool-records|data-pool-command="check"/);
  state.answer=()=>false;
  await click('gateway',draft.domain);
  assert.match(confirm[0][0],/SUB-2.*wait.example.org.*агент.*основную выдачу.*DNS не изменится/);
  assert.equal(calls.length,0);
  state.answer=()=>true;
  const next=structuredClone(pool);
  const updated=next.domains.find(d=>d.kind==='draft');
  updated.gateway_action='running';
  state.next=call=>call.method==='POST' ? reply({ok:true}) : reply(next);
  await click('gateway',draft.domain);
  assert.equal(confirm.length,2);
  assert.deepEqual(calls.map(c=>[c.method,c.url]),[['POST',poolURL],['GET',poolURL]]);
  assert.deepEqual(calls[0].body,{action:'gateway',domain:draft.domain,node_id:'sub2',revision:pool.revision});
  assert.match(slot.innerHTML,/Агент настраивает/);
  assert.doesNotMatch(slot.innerHTML,/undefined|data-pool-command="gateway"|pool-records/);
  await click('gateway',draft.domain);
  assert.equal(confirm.length,2);
  Object.assign(updated,{txt:'new-proof',state:'dns',gateway_action:''});
  t.mock.timers.tick(5000);
  await tick();
  assert.match(slot.innerHTML,/192\.0\.2\.2[\s\S]*new-proof[\s\S]*Передайте партнёру обе записи A и TXT/);
  assert.match(slot.innerHTML,/data-pool-command="check"/);
  assert.doesNotMatch(slot.innerHTML,/data-pool-command="gateway"|Агент настраивает/);
  t.mock.timers.tick(200000);
  await tick();
  assert.deepEqual(calls.map(c=>c.method),['POST','GET','GET']);
});

test('a new unassigned secondary domain can set up subdomains before franchise assignment',async()=>{
  const {draft,slot,click,state,calls}=gatewayFixture('install');
  Object.assign(draft,{kind:'free',can_remove:true});
  await click('domain',draft.domain);
  assert.match(slot.innerHTML,/Set up on SUB-2/);
  assert.match(slot.innerHTML,/Remove domain/);
  assert.doesNotMatch(slot.innerHTML,/pool-records|data-pool-command="check"/);
  state.next=call=>call.method==='POST'?reply({ok:true}):reply(poolReport());
  await click('gateway',draft.domain);
  assert.equal(calls[0].body.action,'gateway');
});

test('gateway retries need explicit approval and a conflict never starts another job',async()=>{
  const {editor,draft,pool,slot,state,calls,click,confirm}=gatewayFixture('failed');
  await click('domain',draft.domain);
  assert.match(slot.innerHTML,/Retry setup/);
  state.next=call=>call.method==='POST' ? reply({},409) : reply(pool);
  await click('gateway',draft.domain);
  assert.equal(confirm.length,1);
  assert.deepEqual(calls.map(c=>c.method),['POST','GET']);
  assert.equal(editor.poolDomain,draft.domain);
  assert.match(slot.innerHTML,/The state changed/);
  assert.match(slot.innerHTML,/Retry setup/);
});

test('do not offer or submit setup for read-only accounts, moved addresses, stale or incompatible nodes',async()=>{
  for (const [action,reason] of [['offline',/Wait for the agent/],['update_agent',/Update the agent/],
    ['conflict',/assignment or node settings/],['primary_required',/primary domain/],['unknown',/unconfirmed/]]) {
    const {draft,slot,click,calls,confirm}=gatewayFixture(action);
    await click('domain',draft.domain);
    assert.match(slot.innerHTML,reason);
    assert.doesNotMatch(slot.innerHTML,/data-pool-command="gateway"/);
    await click('gateway',draft.domain);
    assert.equal(calls.length+confirm.length,0);
  }
  for (const mode of ['unapproved','readonly','published','missing','other','ip','txt','offline','changed','modal']) {
    const {editor,draft,pool,slot,click,calls,confirm,state}=gatewayFixture('install');
    if (mode==='unapproved') delete editor.data.deploy;
    if (mode==='readonly') editor.data.deploy=false;
    if (mode==='published') draft.kind='partner';
    if (mode==='missing') draft.node_id='missing';
    if (mode==='ip') draft.ip='192.0.2.77';
    if (mode==='txt') draft.txt='ready-to-check';
    if (mode==='offline') pool.nodes[1].online=false;
    if (mode==='changed') state.answer=()=>{editor.pool=structuredClone(pool); return true};
    if (mode==='modal') delete editor.confirmAction;
    await click('domain',mode==='other' ? 'next.example.org' : draft.domain);
    if (!['changed','modal'].includes(mode)) assert.doesNotMatch(slot.innerHTML,/data-pool-command="gateway"/,mode);
    await click('gateway',draft.domain);
    assert.equal(calls.length,0,mode);
    assert.equal(confirm.length,mode==='changed' ? 1 : 0,mode);
  }
});

test('gateway polling stops on hidden tabs, preserves navigation and times out without an installation retry',async t=>{
  t.mock.timers.enable({apis:['Date','setTimeout']});
  const {editor,document,draft,pool,state,calls,slot,click}=gatewayFixture('running');
  const step=async ms=>{t.mock.timers.tick(ms);await tick()};
  let release;
  state.next=()=>new Promise(resolve=>{release=resolve});
  await click('domain',draft.domain);
  await step(5000);
  assert.equal(calls.length,1);
  assert.match(slot.innerHTML,/setting up subdomains/);
  await click('domains');
  assert.ok(calls[0].signal.aborted);
  release(reply(pool));
  await step(10000);
  assert.match(slot.innerHTML,/data-pool-domains/);
  assert.equal(calls.length,1);
  await click('domain',draft.domain);
  state.next=()=>reply(pool);
  document.hidden=true;
  editor.refreshPoolStatus();
  await step(25000);
  assert.equal(calls.length,1);
  document.hidden=false;
  editor.refreshPoolStatus();
  await step(5000);
  assert.equal(calls.length,2);
  await step(150000);
  assert.match(slot.innerHTML,/Automatic refresh paused/);
  assert.match(slot.innerHTML,/Refresh status/);
  assert.equal(calls.length,2);
  await click('reload');
  await step(5000);
  assert.equal(calls.length,4);
  editor.showPane('edit');
  await step(200000);
  assert.equal(calls.length,4);
  assert.ok(calls.every(c=>c.method==='GET'));
});

test('same address alias is not a new delivery server for a draft',async()=>{
  const {editor,slot,click}=poolView();
  const draft=editor.pool.domains.find(d=>d.kind==='draft');
  Object.assign(draft,{can_move:true,node_id:'gateway'});
  editor.pool.nodes=editor.pool.nodes.slice(0,1);
  await click('domain',draft.domain);
  assert.doesNotMatch(slot.innerHTML,/data-pool-command="transfer"/);
  assert.match(slot.innerHTML,/no other available delivery server/);
});

test('legacy gateway and matching SUB are one server without changing the saved API identifier',async()=>{
  const {editor,slot,click}=poolView();
  const draft=editor.pool.domains.find(d=>d.kind==='draft');
  draft.node_id='gateway';
  await click('domains');
  assert.match(slot.innerHTML,/data-pool-host="wait.example.org"[\s\S]*?SUB-1/);
  await click('domain',draft.domain);
  assert.match(slot.innerHTML,/SUB-1/);
  assert.equal(draft.node_id,'gateway');
  editor.agentAllowed=true;
  draft.state='gateway';
  draft.txt='';
  assert.equal(editor.agentDomain(),undefined);
});

const moveLink = 'https://panel.test/new/subscription-page/?pane=agent&connection_id=c&pool_domain=wait.example.org&pool_move=1';
function draftMovePool() {
  const pool = poolReport();
  pool.nodes = pool.nodes.slice(0,1);
  pool.gateway_ip = '192.0.2.10';
  Object.assign(pool.domains.find(d=>d.kind==='draft'),{node_id:'gateway',ip:pool.gateway_ip,can_move:true});
  return pool;
}
async function followMoveLink(t, {url=moveLink,pool=draftMovePool(),deploy=true,allowed=true}={}) {
  const view=poolView();
  const address = new URL(url);
  globalThis.location = address;
  globalThis.history = {replaceState(_, title, url) { address.href = url.href; }};
  t.after(() => { delete globalThis.location; delete globalThis.history; });
  const sequence = [
    {project_id:'p',connections:[{id:'c',name:'Current'}],pool:allowed},
    {project_id:'p',connection_id:'c',pages:[{uuid:'one',name:'First'}]},
    {...page(),deploy},pool,
  ];
  view.state.next = () => reply(sequence.shift());
  view.editor.dataset={project:'p'};
  view.editor.project=undefined;
  view.editor.sync();
  await tick();
  return {...view,address};
}

test('direct draft move opens the only eligible SUB without a gateway and keeps a safe reload URL', async t=>{
  const {editor,address,slot,click,calls,state,confirm} = await followMoveLink(t);
  assert.equal(address.href,moveLink);
  assert.equal(editor.poolMode,'move');
  assert.match(slot.innerHTML,/data-pool-form="move"/);
  assert.match(slot.innerHTML,/value="sub1" selected[^>]*>SUB-1 · 192\.0\.2\.1<\/option>/);
  assert.match(slot.innerHTML,/data-pool-setup-hint *>The selected node requires gateway setup/);
  assert.match(slot.innerHTML,/Automatic binding|automatic binding/);
  assert.ok(calls.every(c => c.method==='GET'));
  assert.equal(calls.length,4);
  state.answer=()=>false;
  await editor.changePool(editor.pool,'move','wait.example.org','sub1');
  assert.equal(confirm.length,1);
  assert.equal(calls.length,4);
  assert.equal(address.href,moveLink);
  await click('domain','wait.example.org');
  assert.equal(address.href,moveLink.split('&pool_move')[0]);
  assert.match(slot.innerHTML,/data-pool-domain="wait.example.org"/);
  await click('domains');
  assert.equal(address.href,moveLink.split('&pool_domain')[0]);
  assert.match(slot.innerHTML,/data-pool-command="transfer" data-value="wait.example.org"/);
  await click('transfer','wait.example.org');
  assert.equal(address.href,moveLink);
  editor.showPane('server');
  assert.equal(address.searchParams.has('pool_domain'),false);
  assert.equal(address.searchParams.has('pool_move'),false);
  assert.ok(calls.every(c => c.method==='GET'));
});

test('disabled node changes explain permissions, assigned roles and unavailable destinations', async t=>{
  for (const [mode,reason] of [['permission',/read-only/],['locked',/reservations/],['offline',/no other available/],
    ['partner',/unpublished drafts/],['missing',/not available on this connection/]]) {
    const pool=draftMovePool();
    const d=pool.domains.find(d=>d.kind==='draft');
    if (mode==='locked') d.can_move=false;
    if (mode==='offline') pool.nodes[0].online=false;
    if (mode==='partner') d.kind='partner';
    if (mode==='missing') pool.domains=pool.domains.filter(row=>row!==d);
    const {editor,address,slot,calls,click}=await followMoveLink(t,{pool,deploy:mode!=='permission'});
    assert.doesNotMatch(slot.innerHTML,/data-pool-form="move"/);
    assert.match(slot.innerHTML,reason);
    assert.equal(address.searchParams.has('pool_move'),false);
    if (mode!=='missing') {
      assert.match(slot.innerHTML,/data-pool-domain="wait.example.org"/);
      assert.equal(editor.poolMode,'domain');
      assert.doesNotMatch(slot.innerHTML,/data-pool-command="transfer"/);
      await click('domains');
      if (mode!=='partner') assert.match(slot.innerHTML,reason);
    }
    assert.ok(calls.every(c=>c.method==='GET'));
  }
});

test('incomplete or conflicting move links never select another connection or create a domain', async t=>{
  for (const url of [moveLink.replace('&connection_id=c',''),moveLink.replace('connection_id=c','connection_id=other'),
    moveLink+'&connection_id=c',moveLink+'&pool_add=1',moveLink+'&pool_node=sub1',moveLink+'&pool_domain=other.example.org',
    moveLink.replace('wait.example.org',''),moveLink.replace('wait.example.org','bad%2Fname')]) {
    const {editor,calls} = await followMoveLink(t,{url});
    assert.ok(['scope','link'].includes(editor.poolError));
    assert.equal(calls.length,1);
    assert.equal(editor.pool,null);
  }
  const {editor,calls}=await followMoveLink(t,{allowed:false});
  assert.equal(editor.poolError,'access');
  assert.equal(calls.length,1);
});

test('the registry exposes change node for both free and draft addresses, then refreshes the same card on conflict',async t=>{
  const {editor,address,slot,click,state,calls} = await followMoveLink(t,{url:moveLink.split('&pool_domain')[0]});
  editor.lang='ru';
  await click('domains');
  for (const domain of ['wait.example.org','next.example.org']) {
    assert.ok(slot.innerHTML.includes('data-pool-command="transfer" data-value="'+domain+'"'));
  }
  assert.equal((slot.innerHTML.match(/Сменить ноду<\/button>/g)||[]).length,2);
  await click('transfer','wait.example.org');
  const next = draftMovePool();
  next.domains.find(d=>d.kind==='draft').can_move=false;
  state.next=call=>call.method==='POST' ? reply({},409) : reply(next);
  await editor.changePool(editor.pool,'move','wait.example.org','sub1');
  assert.equal(calls.filter(c=>c.method==='POST').length,1);
  assert.equal(address.href,moveLink.split('&pool_move')[0]);
  assert.match(slot.innerHTML,/Состояние изменилось/);
  assert.match(slot.innerHTML,/Сменить ноду пока нельзя/);
  assert.doesNotMatch(slot.innerHTML,/data-pool-command="move"/);
});

test('a franchise outside the pool explains missing ownership and helps prepare empty SUBs', async () => {
  const {editor,slot,click,calls}=poolView();
  const row={domain:'test1.example.org',name:'Shop',kind:'legacy',franchise_id:'shop',move_blocked:'squad',state:'unknown',ip:'',node_id:''};
  editor.pool.domains.push(row);
  editor.showPane('agent');
  await click('domain',row.domain);
  assert.match(slot.innerHTML,/external squad/);
  assert.doesNotMatch(slot.innerHTML,/name="pool-node"|data-pool-command="move"/);
  await editor.changePool(editor.pool,'move',row.domain,'sub1');
  assert.equal(calls.length,0);
  editor.pool.gateway_ip='';
  editor.pool.nodes=editor.pool.nodes.slice(2);
  Object.assign(row,{can_move:true,move_blocked:''});
  editor.renderPool();
  assert.match(slot.innerHTML,/data-pool-command="add" data-value="sub3"/);
  assert.doesNotMatch(slot.innerHTML,/data-pool-command="move"/);
  await click('add','sub3');
  assert.equal(editor.poolTarget,'sub3');
  assert.match(slot.innerHTML,/data-pool-form="add"/);
});

test('published transfers preserve the franchise, require TXT before activation and allow cancellation', async () => {
  const {editor,slot,click,calls,state}=poolView();
  const domain='test1.managed.example.org';
  const live={domain,name:'Shop',kind:'legacy',franchise_id:'shop',can_move:true,state:'unknown',ip:'',node_id:''};
  editor.pool.domains.push(live);
  const target=editor.pool.nodes[1];
  target.partner_gateway=true;
  const next=structuredClone(editor.pool);
  const d=next.domains.at(-1);
  editor.showPane('agent');
  await click('domain',domain);
  assert.match(slot.innerHTML,/Shop/);
  assert.match(slot.innerHTML,/name="pool-node"/);
  assert.match(slot.innerHTML,/data-pool-command="move"/);
  assert.doesNotMatch(slot.innerHTML,/<option value="sub3"/);
  state.next=call=>call.method==='POST'?reply({ok:true}):reply(next);
  Object.assign(d,{transferring:true,ip:target.ip,node_id:target.id,txt:'new-proof',state:'dns'});
  await editor.changePool(editor.pool,'move',domain,target.id);
  assert.match(slot.innerHTML,/new-proof/);
  assert.match(slot.innerHTML,/data-pool-command="verify_txt"/);
  assert.doesNotMatch(slot.innerHTML,/data-pool-command="(activate|remove|transfer|check)"/);
  d.challenge_until=Math.floor(Date.now()/1000)+600;
  await click('verify_txt',domain);
  assert.match(slot.innerHTML,/data-pool-command="activate"/);
  state.answer=()=>false;
  await click('activate',domain);
  assert.equal(calls.length,4);
  state.answer=()=>true;
  await click('activate',domain);
  assert.match(slot.innerHTML,/Core could not verify DNS/);
  d.state='https';
  await click('activate',domain);
  assert.match(slot.innerHTML,/DNS verified\. The gateway has not yet confirmed the domain and squad over HTTPS/);
  assert.doesNotMatch(slot.innerHTML,/Replace the A record|restore the original A/);
  d.challenge_until=Math.floor(Date.now()/1000)-1;
  await click('activate',domain);
  assert.match(slot.innerHTML,/Verification expired/);
  assert.doesNotMatch(slot.innerHTML,/data-pool-command="activate"/);
  next.domains[next.domains.length-1]=live;
  await click('cancel_transfer',domain);
  assert.deepEqual(calls.filter(c=>c.method==='POST').map(c=>c.body.action),['move','verify_txt','activate','activate','activate','cancel_transfer']);
  assert.match(slot.innerHTML,/data-pool-command="move"/);
});

test('gateway maintenance runs on the selected managed SUB and stays on its page',async()=>{
  const { editor, state, slot, calls, click } = poolView();
  editor.data = { ...editor.data, deploy:true };
  editor.poolNode = 'sub2';
  const node = editor.pool.nodes[1];
  node.gateway_maintenance='rebind';
  editor.renderPool();
  assert.match(slot.innerHTML,/Rebind gateway/);
  const updated = structuredClone(editor.pool);
  updated.nodes[1].gateway_maintenance='ready';
  editor.confirm = async () => true;
  state.next = c => reply(c.method === 'POST' ? {ok:true} : updated);
  await click('gateway_update','sub1');
  assert.equal(calls.length,0);
  await click('gateway_update','sub2');
  assert.deepEqual(calls[0].body,{action:'gateway_update',domain:node.domain,node_id:'sub2',revision:editor.pool.revision});
  assert.equal(editor.poolNode,'sub2');
  assert.match(slot.innerHTML,/last gateway check passed/);
  assert.equal(editor.pane,'server');
});

test('only a recognized update offers kit maintenance on the serving node', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const { editor, state, calls, confirm } = fixture();
  state.next = () => reply(roleReport('ready', { installed:true, current:'target', installation:'update' }));
  await editor.serverStatus();
  const slot = deliveryView(editor);
  assert.match(slot.innerHTML, /Update kit/);
  assert.doesNotMatch(slot.innerHTML, /data-server-action="(update|move)"/);
  state.next = () => reply(roleReport('ready', { ...installedRole, current:'target' }));
  await editor.serverStatus('install');
  assert.match(confirm[0][0], /health and refresh scripts.*DNS/);
  assert.deepEqual(calls[1].body, {action:'install',domain:'sub.example.org',revision:'v1'});
  assert.doesNotMatch(slot.innerHTML, /Update kit/);
  await editor.serverStatus('install');
  assert.equal(calls.length, 2);
});
