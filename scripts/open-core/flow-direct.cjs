#!/usr/bin/env node
'use strict';
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');

function pathLabel(n, t) {
  if (n === 'entry') return t('Основной вход', 'Published entry');
  if (n === 'template') return t('Шаблон', 'Template');
  const role = /^(ai_)?d_/.test(n) ? t('Напрямую', 'Direct') : t('Каскад', 'Relay');
  const nodes = n.replace(/^(ai_)?[dr]_/, '').replaceAll('_', ' → ').toUpperCase();
  return (n.startsWith('ai_') ? 'AI · ' : '') + role + (nodes ? ' · ' + nodes : '');
}

function migrate(root, dest) {
  prepareExport(root, dest, {
    required: 'new/connection-units.html',
    removed: [],
    inputs: {
      overview: [
        '_next/static/chunks/app/new/connection-units/page-fc415479afc52d07.js',
        'fc415479afc52d072d188ee85ca25db741cb6a10b14652071903a30d3b852284',
      ],
    },
    transform: (_, s) => {
      const start = s.indexOf('  const pathName = (n) =>');
      const end = s.indexOf('  const info = (f) =>', start);
      if (start < 0 || end < start) throw Error('Unsupported dashboard');
      const source = s.slice(0, start) + '  const pathName = (n) => (' + pathLabel.toString() +
        ')(n,t);\n' + s.slice(end);
      const updated = source
        .replace('Время входа включает подключение и ответ HTTPS с панели.', 'Время маршрута включает подключение и ответ HTTPS с панели.')
        .replace('Entry timing includes', 'Route timing includes')
        .replace('!!v?.direct_excluded &&', "!!v?.direct_paths && small(t('Прямых маршрутов · ', 'Direct paths · '), v.direct_paths),\n          !!v?.direct_excluded &&");
      new vm.Script(updated);
      return updated;
    },
    forbidden: /(?!)/,
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate, pathLabel };
