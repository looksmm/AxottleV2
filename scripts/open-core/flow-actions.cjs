#!/usr/bin/env node
'use strict';
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');

// Compiled into the existing Flow Studio module. Use its dialog, form,
// permissions, session-aware client and list refresh functions.
function FlowActions({ item, refresh, point = false, children }) {
  const R = _0x114c5b,
    h = R.createElement,
    Button = _0x22b743.$,
    Modal = _0x3806a7.lG,
    Input = _0x123cce.pd,
    Field = _0x123cce.zB,
    api = _0x13945a.FH;
  const { can } = _0x5ce5e2.A(),
    { lang } = _0x2ef25b.s();
  const t = (ru, en) => (lang === 'en' ? en : ru);
  const [mode, open] = R.useState(''),
    [value, setValue] = R.useState(''),
    [plan, setPlan] = R.useState(null),
    [error, fail] = R.useState(''),
    [busy, wait] = R.useState(false);
  const serial = R.useRef(0),
    editing = mode === 'edit',
    used = point && item.flow_usage_count > 0;
  const name = item.name,
    url = '/api/v1/' + (point ? 'node-groups/' : 'connection-units/') + encodeURIComponent(item.id);
  const rename = t('Переименовать', 'Rename'),
    remove = t('Удалить', 'Delete'),
    noun = point ? t('внутреннюю точку', 'internal point') : 'Flow';
  const canEdit = point && can('connection_units.edit'),
    canRemove = can('connection_units.delete') && (point || !item.active_version_id || can('connection_units.apply'));
  const locked = used
    ? t(
        'Сначала уберите точку из связанных Flow и примените изменения.',
        'First remove the point from linked Flows and apply the changes.',
      )
    : '';
  const close = () => {
    if (!busy) {
      ++serial.current;
      open('');
      setPlan(null);
      fail('');
    }
  };
  function message(e) {
    const reason = [e?.code, e?.message, e?.data?.code, e?.error, e?.body?.code, e?.response?.data?.code].join(' ');
    if (/in_use|pool in use/.test(reason))
      return t(
        'Точка используется в Flow или балансировщике. Обновите список.',
        'A Flow or balancer still uses this point. Refresh the list.',
      );
    if (/incomplete/.test(reason))
      return t(
        'Очистка прервана. Откройте удаление повторно, чтобы завершить его.',
        'Cleanup was interrupted. Reopen this dialog to resume.',
      );
    if (/changed/.test(reason))
      return t('Данные изменились. Обновите список и проверьте ещё раз.', 'Data has changed. Refresh and check again.');
    if (/unsafe/.test(reason))
      return t(
        'Не удалось подтвердить принадлежность ресурсов. Проверьте привязки в Remnawave.',
        'Resource ownership could not be verified. Check Remnawave bindings.',
      );
    if (/busy/.test(reason))
      return t(
        'В проекте идёт другая операция. Завершите её и повторите.',
        'Complete the other project operation and retry.',
      );
    if (/apply_required|403/.test(reason))
      return t('Недостаточно прав для этой операции.', 'Insufficient permissions.');
    return t(
      'Не удалось завершить операцию. Обновите список и проверьте доступ к панели и Remnawave.',
      'Operation failed. Refresh the list and check access to the panel and Remnawave.',
    );
  }
  async function start(action) {
    const n = ++serial.current;
    setValue(action === 'edit' ? name : '');
    fail('');
    setPlan(null);
    open(action);
    if (!point) {
      try {
        const data = await api.get(url + '/delete-preview');
        if (n !== serial.current) return;
        if (!data?.revision || data.name !== name || typeof data.applied !== 'boolean') throw Error('changed');
        setPlan(data);
      } catch (e) {
        if (n === serial.current) fail(message(e));
      }
    }
  }
  const needName = !!plan?.applied,
    valid = editing
      ? value.trim() && value.trim() !== name
      : point
        ? !used && !!item.revision
        : !!plan && plan.name === name && (!needName || value === name);
  async function submit() {
    if (!valid || busy) return;
    wait(true);
    fail('');
    try {
      if (editing) await api.patch(url, { name: value.trim(), revision: item.revision });
      else await api.delete(url + '?revision=' + encodeURIComponent(point ? item.revision : plan.revision));
      open('');
      setPlan(null);
    } catch (e) {
      fail(message(e));
      if (!point) setPlan(null);
      return;
    } finally {
      wait(false);
    }
    await refresh();
  }
  const list = (label, items) =>
    items?.length
      ? h(
          'details',
          null,
          h('summary', { className: 'cursor-pointer' }, label + ' · ' + items.length),
          h(
            'ul',
            { className: 'mt-2 space-y-1 text-sm' },
            ...items.map((row) => h('li', { key: row.id, className: 'break-words' }, row.name)),
          ),
        )
      : null;
  const title = editing ? rename + ' ' + noun : remove + ' ' + noun + ' «' + name + '»?';
  const text = t('Удалить ', 'Delete ') + noun + ' ' + name;
  return h(
    R.Fragment,
    null,
    h(
      'div',
      {
        className: 'flex items-center gap-2',
        style: point ? undefined : { position: 'relative', zIndex: 2, marginLeft: 'auto' },
      },
      children,
      canEdit &&
        h(
          Button,
          { size: 'sm', variant: 'ghost', onClick: () => start('edit'), 'aria-label': rename + ' ' + name },
          rename,
        ),
      canRemove &&
        h(
          'span',
          { title: locked || text },
          h(
            Button,
            {
              size: 'sm',
              variant: 'ghost',
              disabled: used,
              onClick: () => start('delete'),
              'aria-label': text,
              title: locked || text,
            },
            h(_0x1862af.A, { className: 'h-4 w-4' }),
          ),
        ),
    ),
    mode &&
      h(
        Modal,
        {
          open: true,
          onClose: close,
          title,
          footer: h(
            'div',
            { className: 'flex items-center gap-2' },
            h(Button, { variant: 'ghost', disabled: busy, onClick: close }, t('Отмена', 'Cancel')),
            h(
              Button,
              { variant: editing ? 'primary' : 'danger', disabled: busy || !valid, loading: busy, onClick: submit },
              editing ? t('Сохранить', 'Save') : plan?.resuming ? t('Завершить удаление', 'Finish removal') : remove,
            ),
          ),
        },
        h(
          'div',
          { className: 'space-y-4 text-sm' },
          !editing &&
            point &&
            h(
              'p',
              null,
              t(
                'Удалятся холст и список серверов этой точки. Сами серверы и одноимённые Flow сохранятся.',
                'The point and its canvas will be deleted. Servers and Flows with the same name will remain.',
              ),
            ),
          !point &&
            !plan &&
            !error &&
            h('p', { role: 'status' }, t('Проверяем связи Flow…', 'Checking Flow dependencies…')),
          plan &&
            !plan.applied &&
            h(
              'p',
              null,
              t(
                'Удалятся черновик и история этого Flow. Внутренние точки сохранятся.',
                'This draft and Flow history will be removed. Internal points will remain.',
              ),
            ),
          needName &&
            h(
              R.Fragment,
              null,
              plan.resuming &&
                h(
                  'p',
                  null,
                  t(
                    'Удаление началось ранее. Показаны оставшиеся действия.',
                    'Removal has already started. Only remaining actions are listed.',
                  ),
                ),
              h(
                'p',
                null,
                t(
                  'Клиенты потеряют этот маршрут. Удалятся Flow, его черновик, история и перечисленные ресурсы Remnawave.',
                  'Clients will lose this route. The Flow, draft, history and listed Remnawave resources will be deleted.',
                ),
              ),
              list(t('Хосты', 'Hosts'), plan.hosts),
              list(t('Шаблоны', 'Templates'), plan.templates),
              plan.account && h('p', null, t('Служебный аккаунт · ', 'Service account · '), plan.account),
              list(
                t('Профили, из которых уберём маршруты Flow', 'Profiles where Flow routes will be removed'),
                plan.profiles,
              ),
              h(
                'p',
                { className: 'text-[var(--axo-text-muted)]' },
                t(
                  'Ноды, профили, сквады и внутренние точки сохранятся. При обновлении профиля возможны переподключения.',
                  'Nodes, profiles, squads and internal points will remain. Profile updates may briefly reconnect clients.',
                ),
              ),
              plan.preserved?.length > 0 &&
                h('p', null, t('Сторонние и общие шаблоны сохранятся.', 'Custom and shared templates will remain.')),
            ),
          (editing || needName) &&
            h(
              Field,
              {
                label: editing ? t('Название', 'Name') : t('Для подтверждения введите ', 'To confirm, type ') + name,
                required: true,
              },
              h(Input, {
                autoFocus: true,
                'aria-label': editing ? t('Название', 'Name') : t('Название Flow', 'Flow name'),
                maxLength: editing ? 120 : undefined,
                value,
                disabled: busy,
                onChange: (e) => setValue(e.target.value),
                onKeyDown: (e) => {
                  if (editing && e.key === 'Enter' && !e.nativeEvent.isComposing) {
                    e.preventDefault();
                    submit();
                  }
                },
              }),
            ),
          error && h('p', { role: 'alert' }, error),
        ),
      ),
  );
}
function adapt(_, s) {
  // Keep the card's Next link and delete button as siblings. The stretched
  // link cannot intercept clicks on a button or the portalled dialog.
  const edits = [
    [114634, 114634, FlowActions.toString() + '\n'],
    [
      119526,
      119879,
      '_0x114c5b.createElement(FlowActions,{item:_0x1e9c54,point:true,refresh:_0x49553c},' +
        s.slice(119526, 119879) +
        ')',
    ],
    [295553, 295697, "_0x114c5b.createElement('div',{className:'block h-full group'},"],
    [302556, 302556, ',_0x114c5b.createElement(FlowActions,{item:_0x4befb4,refresh:_0x405bcc.refresh})'],
    [
      302559,
      302559,
      ",_0x114c5b.createElement(_0x286682(),{href:_0x56bbba,'aria-label':_0x4befb4.name,style:{position:'absolute',inset:0,zIndex:1}})",
    ],
    [302562, 302563, ''],
    [s.indexOf("'unit':_0x41ab1b", 378090), s.indexOf("'unit':_0x41ab1b", 378090), 'refresh:_0x38bf2d,'],
  ];
  for (const [a, b, text] of edits.reverse()) s = s.slice(0, a) + text + s.slice(b);
  new vm.Script(s);
  return s;
}
function migrate(root, dest) {
  prepareExport(root, dest, {
    required: 'new/connection-units.html',
    removed: [],
    inputs: {
      studio: [
        '_next/static/chunks/app/new/connection-units/page-6843035aa47861cc.js',
        '6843035aa47861cccef1750e4601855989b13bb17ea1188414883c6b1ad2e3ef',
      ],
    },
    transform: adapt,
    forbidden: /(?!)/,
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate };
