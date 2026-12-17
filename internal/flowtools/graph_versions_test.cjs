const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const js = fs.readFileSync(path.join(__dirname, 'operations.js'), 'utf8');
const graphVersions = vm.runInNewContext(
  js.slice(js.indexOf('function graphVersions('), js.indexOf('function createPanelClient(')) +
    '; graphVersions',
  { URL, Headers, Response, DOMException, location: new URL('https://panel.example/') },
);
const url = '/api/v1/connection-units/one/graph';
const stamp = 'X-Axottle-Graph-Stamp';
const reply = (v, status = 200) => new Response('{}', { status, headers: { [stamp]: v } });
const read = (project) => ({ headers: { 'X-Axottle-Project': project } });
const write = (project) => ({ ...read(project), method: 'PUT' });
test('two rapid saves advance only their own project and a rejected save stops queued work', async () => {
  const requests = [];
  let unblock;
  const fetch = graphVersions(async (_, init) => {
    const headers = new Headers(init.headers);
    const key = headers.get('X-Axottle-Project');
    if (!init.method) return reply(key + '1');
    requests.push(headers.get(stamp));
    if (requests.length === 1)
      return new Promise((resolve) => {
        unblock = resolve;
      });
    if (requests.length === 4) return reply('ignored', 409);
    return reply(key + '3');
  });
  await fetch(url, read('p'));
  await fetch(url, read('b'));
  const one = fetch(url, write('p')),
    two = fetch(url, write('p'));
  await fetch(url, write('b'));
  assert.deepEqual(requests, ['p1', 'b1']);
  unblock(reply('p2'));
  await Promise.all([one, two]);
  assert.deepEqual(requests, ['p1', 'b1', 'p2']);
  const results = await Promise.all([fetch(url, write('p')), fetch(url, write('p'))]);
  assert.deepEqual(
    results.map((r) => r.status),
    [409, 409],
  );
  assert.deepEqual(requests, ['p1', 'b1', 'p2', 'p3']);
});
test('a delayed graph refresh does not undo a completed save', async () => {
  let n = 0,
    resolve;
  const fetch = graphVersions(async (_, init) => {
    n++;
    if (n === 1) return reply('first');
    if (n === 2)
      return new Promise((done) => {
        resolve = done;
      });
    assert.equal(init.headers.get(stamp), n === 3 ? 'first' : 'second');
    return reply('second');
  });
  await fetch(url, read('p'));
  const slow = fetch(url, read('p'));
  await fetch(url, write('p'));
  resolve(reply('first'));
  await assert.rejects(slow, { name: 'AbortError' });
  await fetch(url, write('p'));
});
