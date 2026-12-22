'use strict';

const assert = require('node:assert/strict');
const { EventEmitter } = require('node:events');
const test = require('node:test');
const check = require('./health.cjs');

for (const [status, page, ok] of [[204, true, true], [503, true, false], [404, true, false], [204, false, false]]) {
  test('registry ' + status + ', page reachable ' + page, async () => {
    let calls = 0;
    function get(options, callback) {
      assert.equal(options.host, '127.0.0.1');
      assert.equal(options.port, 3011);
      assert.equal(options.path, '/internal/franchise-edge-health');
      assert.deepEqual(options.headers, { Host: 'axottle-domain-gate:3011' });
      queueMicrotask(() => callback({ statusCode: status, resume() {} }));
      return new EventEmitter();
    }
    function connect(options) {
      assert.deepEqual(options, { host: 'page', port: 3010 });
      calls++;
      const socket = new EventEmitter();
      socket.destroy = () => {};
      queueMicrotask(() => socket.emit(page ? 'connect' : 'error', new Error()));
      return socket;
    }
    if (ok) await check(get, connect);
    else await assert.rejects(check(get, connect));
    assert.equal(calls, status === 204 ? 1 : 0);
  });
}
