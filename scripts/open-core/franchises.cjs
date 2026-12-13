#!/usr/bin/env node
'use strict';
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');

// The separate administration export has a Next flight registry. Register
// a distinct page, module and chunk instead of reusing the subscriptions route.
function migrate(root, dest) {
  const files = fs.readdirSync(root, { recursive: true });
  if (files.includes('new/franchises.html')) throw Error('Franchises already installed');
  const nav =
    "'href':'/new/connections','label':_0x3fca4e(0x7e7),'icon':_0xa85d38['A'],'perm':_0x3fca4e(0x583)}";
  prepareExport(root, dest, {
    required: 'new/subscription-page.html',
    removed: [],
    inputs: {
      layout: [
        '_next/static/chunks/app/new/layout-2c646075e8e94ad8.js',
        '2c646075e8e94ad8ce2c2ab5a1be82b3d17f94a076307bd867ced02100098a95',
      ],
    },
    transform(_, s) {
      if (s.split(nav).length !== 2) throw Error('Unknown services navigation');
      const next = s.replace(
        nav,
        nav +
          ",{'href':'/new/franchises','label':'Франшизы','icon':_0x1eb825['A'],'perm':(_0x10b883('settings.manage')&&_0x10b883('nodes.operate')&&_0x10b883('subscribers.manage')&&_0x10b883('remnawave.manage'))?null:'global.admin'}",
      );
      new vm.Script(next);
      return next;
    },
    forbidden: /(?!)/,
  });
  const html = fs
    .readFileSync(path.join(dest, 'new/subscription-page.html'), 'utf8')
    .replaceAll('subscription-page', 'franchises')
    .replaceAll('page-9fe0fe557a4dae3c.js', 'page-axottle-franchises-141.js')
    .replaceAll('16:I[83190,', '16:I[114183190,')
    .replaceAll(
      '\\"995\\",\\"static/chunks/app/new/franchises/',
      '\\"1141995\\",\\"static/chunks/app/new/franchises/',
    );
  if (!['114183190', '1141995', 'page-axottle-franchises-141.js'].every((t) => html.includes(t)))
    throw Error('Missing Flight registration');
  fs.writeFileSync(path.join(dest, 'new/franchises.html'), html);
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate };
