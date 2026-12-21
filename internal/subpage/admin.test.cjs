'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const source = fs.readFileSync(require.resolve('./admin.js'), 'utf8');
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
  const document = { documentElement: { lang: 'ru' } };
  const runtime = new Function(
    'customElements',
    'HTMLElement',
    'sessionStorage',
    'document',
    'fetch',
    'decoratePanel',
    source + '\nreturn {Editor,validate,validPage,normalized,rebase};',
  )(customElements, class {}, { getItem: () => state.workspace }, document, request, () => {});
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
  const server = { domain: 'example.test', revision: 'server-1', origin: 'origin', target: 'target' };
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
