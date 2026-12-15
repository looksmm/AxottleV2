#!/usr/bin/env node
'use strict';
const assert = require('node:assert/strict');
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');

// Keep the flow-137 and flow-138 migrations reproducible. Upgrade the final
// settings page after both the probe editor and Telegram routes are present.
function migrate(root, dest) {
  prepareExport(root, dest, {
    required: 'new/settings.html',
    removed: [],
    forbidden: /(?!)/,
    inputs: {
      settings: [
        '_next/static/chunks/app/new/settings/page-54102cf6af7d8c11.js',
        '54102cf6af7d8c11e86403a88583bb1e8c51aeb46a4b97bbd1d0f9060a07b1a2',
      ],
    },
    transform(_name, source) {
      function replace(before, after) {
        assert.equal(source.split(before).length, 2, 'Unexpected settings source: ' + before);
        source = source.replace(before, () => after);
      }
      replace(
        'Доступность ниже 80% или закрытый порт дважды подряд и восстановление.',
        'Первый замер ниже 80% или закрытый порт. Затем изменение от 10 п. п. с последнего уведомления, переход через 0% и восстановление до 80% или выше.',
      );
      replace(
        'Two consecutive checks below 80% or a closed port, then recovery.',
        'First check below 80% or a closed port, then changes of 10 percentage points or more since the last alert, transitions to or from 0% and recovery to at least 80%.',
      );
      replace(
        "!view.can_manage\n      ? note(t('Только просмотр', 'Read only'))",
        `!lab && p.consent && !p.enabled && draft.rows.length > 0 &&
      warn(t(
        'Проверки выключены. Включите «Проверять по расписанию» и сохраните настройки IWTSY.',
        'Checks are off. Enable “Run on schedule” and save the IWTSY settings.',
      )),
    !view.can_manage
      ? note(t('Только просмотр', 'Read only'))`,
      );
      replace(
        "const name = (node?.name || z.address) + ' · TCP ' + z.port;",
        `const name = (node?.name || z.address) + ' · TCP ' + z.port;
    const percent = lab || !r?.total ? '' : ' · ' + (
      r.ok === 0 ? 0 : r.ok === r.total ? 100 : Math.min(99, Math.max(1, Math.round(100 * r.ok / r.total)))
    ) + '%';`,
      );
      replace(
        "(r?.total ? ' · ' + r.ok + '/' + r.total : '')",
        "percent + (r?.total ? ' · ' + r.ok + '/' + r.total : '')",
      );
      new vm.Script(source);
      return source;
    },
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate };
