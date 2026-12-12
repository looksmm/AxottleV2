const test = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const theme = require('../../web/admin/components/new/button-theme/classes.json');

function control() {
  const tokens = new Set();
  return {
    dataset: {},
    classList: { add: (...classes) => classes.forEach((value) => tokens.add(value)) },
    set className(value) {
      tokens.clear();
      this.classList.add(...value.split(/\s+/));
    },
    get className() {
      return [...tokens].join(' ');
    },
    addEventListener() {},
  };
}

const context = vm.createContext({
  theme,
  nativeButtonTheme: theme,
  Element: class {},
  document: { createElement: control, addEventListener() {} },
  MutationObserver: class {
    observe() {}
  },
});
for (const file of ['canvas.js', 'pointjson.js', '../adminui/editor.js']) {
  vm.runInContext(readFileSync(join(__dirname, file), 'utf8'), context);
}

test('Core editor actions and Flow use the same React button variants and sizes', () => {
  for (const [variant, colors] of Object.entries(theme.variants)) {
    for (const [size, dimensions] of Object.entries(theme.sizes)) {
      const expected = [theme.base, colors, dimensions].join(' ');
      const el = control();
      el.dataset = { variant, size };
      const root = { querySelectorAll: () => [el] };
      context.decorateActions(root);
      context.decorateActions(root);
      assert.equal(el.className, expected);
      const button = context.flowButton('', variant, size);
      assert.equal(button.className, expected);
      assert.equal(button.type, 'button');
    }
  }
});

test('JSON actions distinguish ordinary, primary, icon and segmented controls', () => {
  const actions = [];
  context.parent = { append: (b) => actions.push(b) };
  for (const kind of ['outline', 'primary', 'icon', 'xj-tab']) {
    context.kind = kind;
    vm.runInContext("xjButton(parent, 'Test', () => {}, kind)", context);
  }
  assert.ok(actions[0].className.includes(theme.variants.outline));
  assert.ok(actions[1].className.includes(theme.variants.primary));
  assert.ok(actions[2].className.includes(theme.sizes.icon));
  assert.equal(actions[3].className, 'axo-focus-ring xj-tab');
});

test('Flow fields share the panel input classes and leave checkbox sizing alone', () => {
  for (const tag of ['input', 'textarea', 'select']) {
    context.tag = tag;
    const field = vm.runInContext("element(tag, '', 'xj-input')", context);
    assert.ok(field.className.includes(theme.field));
    assert.ok(field.className.includes(tag === 'textarea' ? theme.textarea : theme.input));
  }
  assert.equal(vm.runInContext("element('input', '', theme.checkbox).className", context), theme.checkbox);
});
