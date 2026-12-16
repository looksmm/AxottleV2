#!/usr/bin/env node
'use strict';
const vm = require('node:vm');
const assert = require('node:assert/strict');
const { prepareExport } = require('./static-export.cjs');

// Compiled into the node page so the action shares its API client, error
// display, loading state and refresh with certificate operations.
function activateButton({
  row,
  node,
  count,
  permitted,
  busy,
  jsx,
  Button,
  t,
  action,
  api,
  base,
  notify,
  variant,
}) {
  if (!permitted || !row.managed || count !== 1 || row.domain === node.domain)
    return null;
  return jsx(Button, {
    variant,
    size: 'sm',
    disabled: busy || !row.dns_ready,
    title: row.dns_ready
      ? t(
          'Использовать установленный сертификат и перенести сайт на этот домен',
          'Use the installed certificate and move the site to this domain',
        )
      : t('Сначала проверьте DNS', 'Check DNS first'),
    children: t(
      'Сделать основным и перенести сайт',
      'Set as primary and move site',
    ),
    onClick: () =>
      action(row.id, async () => {
        await api.post(base + '/' + row.id + '/activate', {});
        notify(t('Основной домен обновлён', 'Primary domain updated'));
      }),
  });
}
function adapt(_, s) {
  const marker = "]})]},_0x297b4f['id']);}),!_0x1cfc28";
  const i = s.indexOf(marker, s.lastIndexOf('_0x3a716a('));
  assert(i > 0 && i - s.lastIndexOf('_0x3a716a(') < 200);
  const added = `,(${activateButton})({row:_0x297b4f,node:_0x460b86,count:_0x1cfc28.data?.domains?.length,permitted:_0x2a0b4c && _0x37749f,
    busy:_0x573c66,jsx:_0x44720a.jsx,Button:_0xb065e5.$,t:_0x4a8d6a,action:_0x42622c,api:_0x4ab784.FH,base:_0x285f49,notify:_0x4d4f9e,variant:_0x1bcdc4.LLnjp})`;
  s = s.slice(0, i) + added + s.slice(i);
  new vm.Script(s);
  return s;
}
function migrate(root, dest) {
  prepareExport(root, dest, {
    required: 'new/nodes.html',
    removed: [],
    forbidden: /(?!)/,
    inputs: {
      node: [
        '_next/static/chunks/app/new/nodes/%5Bid%5D/page-dd320f46bf432bd6.js',
        'dd320f46bf432bd6d5348813e675a21175defb3e86af934c203e0a80f21f526e',
      ],
    },
    transform: adapt,
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate, activateButton };
