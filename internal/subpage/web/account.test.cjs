const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const { webcrypto } = require('node:crypto');
const read = (name) => fs.readFileSync(__dirname + '/' + name, 'utf8');
const context = vm.createContext({
  URL,
  TextEncoder,
  TextDecoder,
  atob,
  btoa,
  crypto: webcrypto,
  window: {},
  self: {},
  navigator: {},
  console,
});
vm.runInContext(read('widgets.bundle.js') + '\n' + read('account.js'), context);
const link = 'https://example.org/prefix/abc_123';
test('import uses the original platform template and encodes the user label', () => {
  for (const app of ['happ', 'incy']) {
    assert.equal(
      context.deepLink(app + '://add/{{SUBSCRIPTION_LINK}}', link, 'test'),
      app + '://add/' + link,
    );
  }
  assert.equal(
    context.deepLink('clashmeta://install-config?name={{USERNAME}}&url={{SUBSCRIPTION_LINK}}', link, 'a&b'),
    'clashmeta://install-config?name=a%26b&url=' + link,
  );
});
test('never open an arbitrary web redirect or an unexpanded template', () => {
  for (const scheme of ['javascript:', 'https://', 'data:', '//', 'file:///']) {
    assert.equal(context.deepLink(scheme + 'example.org/{{SUBSCRIPTION_LINK}}', link, 'a'), '');
  }
  assert.equal(context.deepLink('happ://add/{{MISSING}}', link, 'a'), '');
  assert.equal(context.https('javascript:alert(1)'), '');
  assert.equal(context.https('https://user:pass@example.org'), '');
});
test('protected links stay protected', () => {
  for (const [key, prefix] of [
    ['HAPP_CRYPT3_LINK', 'happ://crypt3/'],
    ['HAPP_CRYPT4_LINK', 'happ://crypt4/'],
    ['INCY_CRYPT1_LINK', 'incy://crypt1/'],
  ]) {
    const target = context.deepLink('{{' + key + '}}', link, 'test');
    assert.ok(target.startsWith(prefix), key);
    assert.ok(!target.includes(link));
  }
});
