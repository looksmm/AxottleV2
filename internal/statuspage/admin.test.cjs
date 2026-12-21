const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const source = fs.readFileSync(path.join(__dirname, 'admin.js'), 'utf8');
const fixture = (patch = {}) => ({
  project_id: 'p', version: 3, slug: 'public-id', published: null, published_at: null, origin: '',
  draft: { brand: 'A', description: 'Network', countries: ['NL'], subscription: false,
    period: 30, alerts: true, incident: '', maintenance: '' },
  options: { countries: ['NL', 'DE'], subscription: true, detailed: false },
  access: { edit: true, incidents: true, maintenance: true, publish: true, deploy: true },
  ...patch,
});
const tick = () => new Promise(setImmediate);

function setup(t, locale = 'ru') {
  const calls = [], timers = new Map(), confirmations = [];
  let workspace = 'p', Editor;
  const registry = { get() {}, define(name, klass) { assert.equal(name, 'axottle-statuspage'); Editor = klass; } };
  class Host {
    classList = { add() {} };
    dataset = { project: 'p' };
    isConnected = true;
    lang = locale;
    setAttribute() {}
    querySelectorAll() { return []; }
    querySelector() { return null; }
    confirmAction(...args) {
      const current = Promise.withResolvers();
      confirmations.push({ ...current, args });
      return current.promise;
    }
  }
  class Observer { observe() {} disconnect() {} }
  const fetch = (path, { signal, method, headers, body }) => {
    const call = { ...Promise.withResolvers(), path, method, signal, headers, body: body && JSON.parse(body) };
    calls.push(call);
    signal.addEventListener('abort', () => call.reject(signal.reason));
    return call.promise;
  };
  new Function('customElements', 'HTMLElement', 'document', 'MutationObserver', 'sessionStorage', 'fetch',
    'location', 'countryName', 'countryFlag', 'panelStyle', 'decoratePanel', 'setTimeout', 'clearTimeout',
    'FormData', source)(registry, Host, { documentElement: { lang: locale } }, Observer,
    { getItem: () => workspace }, fetch, { origin: 'https://test.invalid' }, k => k, () => '<i></i>', '', () => {},
    (fn, delay) => { timers.set(fn, delay); return fn; }, id => timers.delete(id),
    class { constructor(f) { return f.values; } });
  const el = new Editor();
  el.connectedCallback();
  t.after(() => {
    el.disconnectedCallback();
    assert.equal(timers.size, 0);
  });
  async function answer(data, status = 200, call = calls.at(-1)) {
    call.resolve({ ok: status === 200, status, json: async () => data });
    await tick();
  }
  function edit(action, values) {
    const form = { dataset: { form: action }, values: new URLSearchParams() };
    if (action === 'draft') {
      const d = { ...el.local, ...values };
      for (const k of ['brand', 'description', 'period']) form.values.set(k, d[k]);
      for (const k of d.countries) form.values.append('countries', k);
      for (const k of ['alerts', 'subscription']) if (d[k]) form.values.set(k, 'on');
    } else form.values.set(action === 'origin' ? 'origin' : 'text', values);
    el.read(form);
    return form;
  }
  return { el, edit, answer, calls, confirmations, timers, switchProject(id) { workspace = id; } };
}

test('first draft permits creation and cannot publish or preview an unsaved page', async t => {
  const { el, calls, answer } = setup(t);
  const p = fixture({ slug: '', version: 0 });
  await answer(p);
  assert.match(el.innerHTML, /data-status-editor="ready"/);
  assert.doesNotMatch(el.innerHTML, /data-action="preview"|data-action="publish"|data-form="origin"/);
  await el.change('publish');
  await el.change('incident');
  assert.equal(calls.length, 1);
  const pending = el.change('draft');
  assert.equal(el.saving, true);
  assert.equal(calls[1].method, 'PUT');
  assert.equal(calls[1].headers['X-Axottle-Project'], 'p');
  assert.deepEqual(calls[1].body, { draft: p.draft, version: 0 });
  await answer(fixture({ version: 1 }));
  await pending;
  assert.equal(el.saving, false);
  assert.match(el.innerHTML, /href="\/api\/v1\/statuspage\/preview\/p\/"/);
  assert.match(el.innerHTML, /data-action="publish"/);
});

test('one form saves only its own edits, keeps other local values and the original published snapshot', async t => {
  const { el, calls, edit, answer } = setup(t);
  const p = fixture({ published: fixture().draft, published_at: '2026-12-19T13:00:00Z' });
  await answer(p);
  const incident = edit('incident', 'Investigating');
  edit('maintenance', 'Scheduled');
  edit('origin', 'https://status.example.org/');
  edit('draft', { brand: '  Other  ', countries: ['NL', 'DE'], period: 7 });
  const save = el.change('draft');
  await el.change('draft');
  assert.equal(calls.length, 2);
  assert.equal(calls[1].body.draft.incident, '');
  assert.equal(calls[1].body.draft.maintenance, '');
  assert.equal(calls[1].body.draft.brand, 'Other');
  const current = { ...p, draft: calls[1].body.draft, version: 4 };
  await answer(current);
  await save;
  assert.equal(el.changed('draft'), false);
  assert.equal(el.local.incident, 'Investigating');
  assert.equal(el.local.maintenance, 'Scheduled');
  assert.equal(el.local.origin, 'https://status.example.org/');
  assert.equal(el.dirty, true);
  await el.change('publish');
  assert.equal(calls.length, 2);
  el.control('reset', incident);
  assert.equal(el.local.incident, '');
  const write = el.change('origin');
  assert.deepEqual(calls[2].body, { version: 4, origin: 'https://status.example.org' });
  await answer({ ...current, origin: calls[2].body.origin, version: 5 });
  await write;
  assert.equal(el.local.maintenance, 'Scheduled');
  assert.equal(el.data.published.brand, 'A');
  assert.equal(el.dirty, true);
});

test('conflicts compare only overlapping fields, do not overwrite unrelated changes or resubmit', async t => {
  for (const choice of ['keep', 'discard']) {
    const { el, calls, edit, answer } = setup(t);
    const p = fixture();
    await answer(p);
    edit('draft', { brand: 'Mine', description: 'Also mine' });
    edit('incident', 'First notice');
    const write = el.change('draft');
    await answer({}, 409);
    await write;
    assert.equal(el.message, 'conflict');
    await el.change('draft');
    assert.equal(calls.length, 2);
    const load = el.control('check');
    const current = { ...p, version: 4, draft: { ...p.draft, brand: 'Theirs', maintenance: 'New' } };
    await answer(current);
    await load;
    assert.deepEqual(el.conflicts, ['brand']);
    assert.match(el.innerHTML, /data-status-conflict/);
    await el.change('draft');
    el.control(choice);
    assert.equal(el.local.brand, choice === 'keep' ? 'Mine' : 'Theirs');
    assert.equal(el.local.description, 'Also mine');
    assert.equal(el.local.maintenance, 'New');
    assert.equal(el.local.incident, 'First notice');
    assert.equal(calls.length, 3);
    const retry = el.change('draft');
    assert.equal(calls[3].body.version, 4);
    assert.equal(calls[3].body.draft.maintenance, 'New');
    assert.equal(calls[3].body.draft.incident, '');
    await answer({ ...current, version: 5, draft: calls[3].body.draft });
    await retry;
    assert.equal(el.local.incident, 'First notice');
  }
});

test('post timeout or unconfirmed payload requires a read, never automatic replay', async t => {
  for (const outcome of ['timeout', 'same', 'wrong project', 'wrong payload', 'wrong live']) {
    const { el, calls, edit, answer, timers } = setup(t);
    const p = fixture();
    await answer(p);
    edit('maintenance', 'Maintenance');
    const submit = el.change('maintenance');
    assert.deepEqual(calls[1].body, { version: 3, text: 'Maintenance' });
    assert.equal(calls[1].method, 'POST');
    const updated = { ...p, version: 4, draft: { ...p.draft, maintenance: 'Maintenance' } };
    if (outcome === 'timeout') {
      const [[expire, delay]] = timers;
      assert.equal(delay, 15000);
      expire();
    } else {
      const response = { same: p, 'wrong project': { ...updated, project_id: 'other' },
        'wrong payload': { ...p, version: 4 }, 'wrong live': { ...updated, published: updated.draft } };
      await answer(response[outcome]);
    }
    await submit;
    assert.equal(el.message, 'unknown');
    assert.equal(el.local.maintenance, 'Maintenance');
    await el.change('maintenance');
    assert.equal(calls.length, 2);
    const read = el.control('check');
    await answer({}, 503);
    await read;
    assert.ok(el.pending);
    const retry = el.control('check');
    await answer(updated);
    await retry;
    assert.equal(el.message, 'confirmed');
    assert.equal(el.dirty, false);
    assert.deepEqual(calls.map(c => c.method), ['GET', 'POST', 'GET', 'GET']);
  }
});

test('invalid inputs never write and values with non-BMP characters use the Go code point limit', async t => {
  const { el, calls, edit, answer } = setup(t);
  await answer(fixture());
  for (const patch of [{ brand: '   ' }, { brand: '🌍'.repeat(41) }, { countries: [] }, { description: 'a\tb' }]) {
    edit('draft', { ...fixture().draft, ...patch });
    await el.change('draft');
  }
  for (const url of ['http://status.example.org', 'https://user@status.example.org', 'https://status.example.org/path']) {
    edit('origin', url);
    await el.change('origin');
  }
  edit('maintenance', 'а'.repeat(481));
  await el.change('maintenance');
  assert.equal(calls.length, 1);
  edit('draft', { ...fixture().draft, brand: '🌍'.repeat(40) });
  const write = el.change('draft');
  assert.equal(calls[1].method, 'PUT');
  await answer({}, 400);
  await write;
  assert.equal(el.dirty, true);
});

test('older responses, language changes, literal markup and invalid links', async t => {
  const { el, edit, answer, calls } = setup(t);
  await answer({ project_id: 'p', slug: 'lab', version: 1, draft: { brand: 'Sandbox', countries: ['nl'], period: 30 },
    access: { edit: true, publish: true }, options: { countries: ['de', 'nl', 'us', 'ee', 'pl'] } });
  assert.equal(el.data.draft.countries[0], 'NL');
  edit('draft', { brand: '<img src=x>' });
  el.lang = 'en';
  el.sync();
  assert.match(el.innerHTML, /Save draft/);
  assert.match(el.innerHTML, /Netherlands/);
  assert.doesNotMatch(el.innerHTML, /<img src=x>/);
  assert.match(el.innerHTML, /&lt;img src=x&gt;/);
  assert.equal(el.dirty, true);
  assert.equal(calls.length, 1);
  for (const patch of [{ origin: 'javascript:example' }, { project_id: 'wrong' }, { slug: '../' }, { draft: {} },
    { access: { edit: 'true' } }, { options: { countries: ['NL', 'NL'] } }]) {
    const f = setup(t);
    await f.answer(fixture(patch));
    assert.equal(f.el.phase, 'error');
    assert.equal(f.el.data, null);
  }
});

test('a late response or confirmation for a previous workspace is discarded', async t => {
  const { el, calls, confirmations, switchProject, answer } = setup(t);
  await answer(fixture());
  const confirm = el.change('publish');
  await el.change('publish');
  assert.equal(confirmations.length, 1);
  switchProject('other');
  el.dataset.project = 'other';
  el.sync();
  confirmations[0].resolve(true);
  await confirm;
  assert.deepEqual(calls.map(c => c.method), ['GET', 'GET']);
  const old = calls[1];
  switchProject('third');
  el.dataset.project = 'third';
  el.sync();
  await answer(fixture({ project_id: 'third' }));
  assert.equal(old.signal.aborted, true);
  assert.equal(el.data.project_id, 'third');
  assert.equal(el.dirty, false);
});

test('publication and withdrawal ask for confirmation, preserve drafts and avoid duplicate writes', async t => {
  const { el, calls, confirmations, answer } = setup(t);
  const p = fixture();
  await answer(p);
  const publish = el.change('publish');
  confirmations[0].resolve(true);
  await tick();
  assert.deepEqual(calls[1].body, { version: 3 });
  assert.ok(calls[1].path.endsWith('/publish'));
  await answer({ ...p, version: 4, published: p.draft });
  await publish;
  assert.match(el.innerHTML, /data-status-live="true"/);
  assert.doesNotMatch(el.innerHTML, /data-action="publish"/);
  const remove = el.change('unpublish');
  assert.equal(confirmations[1].args.at(-1), true);
  confirmations[1].resolve(true);
  await tick();
  await answer({ ...p, version: 5 });
  await remove;
  assert.equal(el.data.draft.brand, 'A');
  assert.equal(el.data.published, null);
});

test('a denied response clears previous project data and read-only actions cannot write', async t => {
  const { el, calls, edit, answer } = setup(t);
  await answer(fixture({ access: { incidents: true } }));
  await el.change('draft');
  await el.change('publish');
  await el.change('origin');
  assert.equal(calls.length, 1);
  edit('incident', 'Private text');
  const pending = el.change('incident');
  await answer({ error: 'private error' }, 403);
  await pending;
  assert.equal(el.phase, 'denied');
  assert.equal(el.data, null);
  assert.equal(el.local, null);
  assert.doesNotMatch(el.innerHTML, /Private text|private error/);
  const retry = el.load();
  await answer(fixture());
  await retry;
  assert.equal(el.phase, 'ready');
});

test('publish requires an actual service or some content when no location exists', async t => {
  const { el, calls, answer, confirmations } = setup(t);
  const p = fixture();
  p.options = { countries: [], subscription: false };
  p.draft.countries = [];
  p.draft.description = '';
  await answer(p);
  await el.change('publish');
  assert.equal(confirmations.length, 0);
  assert.equal(calls.length, 1);
  assert.match(el.innerHTML, /Активных нод с агентом и кодом страны пока нет/);
});

test('a refresh with the same version cannot replace edited values or bypass review', async t => {
  const { el, edit, answer } = setup(t);
  const p = fixture();
  await answer(p);
  edit('draft', { brand: 'Mine' });
  const put = el.change('draft');
  await answer({}, 503);
  await put;
  const refresh = el.control('check');
  await answer({ ...p, draft: { ...p.draft, brand: 'Mine' } });
  await refresh;
  assert.equal(el.message, 'failed');
  assert.equal(el.local.brand, 'Mine');
  assert.equal(el.data.draft.brand, 'A');
  assert.ok(el.pending);
  assert.ok(el.dirty);
});

test('refresh applies current permissions per form and preserves unaffected edits', async t => {
  const { el, edit, answer } = setup(t);
  const p = fixture();
  await answer(p);
  edit('draft', { description: 'Updated' });
  edit('incident', 'In progress');
  const reload = el.load();
  await answer({ ...p, access: { ...p.access, incidents: false } });
  await reload;
  assert.equal(el.message, 'revoked');
  assert.equal(el.local.incident, '');
  assert.equal(el.local.description, 'Updated');
  assert.equal(el.dirty, true);
});
