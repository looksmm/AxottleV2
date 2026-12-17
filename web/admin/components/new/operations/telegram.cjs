'use strict';
const { pollVisible } = require('./poll.cjs');
function validChats(list) {
  return (
    list.length <= 5 &&
    list.every(
      ({ chat, topic }) =>
        /^-?[1-9]\d{0,15}$/.test(chat) &&
        (!topic || (/^[1-9]\d{0,9}$/.test(topic) && Number(topic) <= 2147483647)),
    ) &&
    new Set(list.map((r) => r.chat + '/' + r.topic)).size === list.length
  );
}

function TelegramForm({ Modal, React, Button, Card, Title, Toggle, Input, Field, api }) {
  const h = React.createElement,
    ru = (document.documentElement.lang || navigator.language).toLowerCase().startsWith('ru'),
    t = (r, e) => (ru ? r : e);
  const endpoint = '/api/v1/notifications/telegram';
  const [view, setView] = React.useState(null),
    [edit, setEdit] = React.useState(null),
    [busy, lock] = React.useState(''),
    [failed, error] = React.useState(false),
    [message, report] = React.useState(null);
  const [removal, setRemoval] = React.useState(null);
  const order = React.useRef(0);
  async function refresh() {
    const req = ++order.current;
    try {
      const v = await api.get(endpoint);
      if (req === order.current) {
        setView(v);
        error(false);
      }
    } catch {
      if (req === order.current) error(true);
    }
  }
  React.useEffect(() => {
    const stop = pollVisible(refresh, 20000);
    return () => {
      stop();
      order.current++;
    };
  }, []);
  const button = (label, action, off = false, variant = 'outline') =>
    h(Button, { type: 'button', variant, onClick: action, disabled: !!busy || off }, label);
  const note = (...parts) => h('div', { className: 'tg-note' }, ...parts);
  const group = (...parts) => h('div', { className: 'tg-group' }, ...parts);
  const card = (title, description, ...parts) =>
    h(
      Card,
      { padding: 'md' },
      h('div', { className: 'tg-stack' }, h(Title, { title, description }), ...parts),
    );
  const when = (date) => new Date(date).toLocaleString();
  const link = (url, title) => h('a', { href: url, target: '_blank', rel: 'noreferrer' }, title);
  const warn = (x) => h('div', { role: 'alert', style: { color: 'var(--axo-status-warn)' } }, x);
  if (!view || !view.routes)
    return card(
      'Telegram',
      failed
        ? t('Не удалось загрузить настройки.', 'Could not load settings.')
        : !view
          ? t('Загрузка…', 'Loading…')
          : !view.installed
            ? t(
                'Обновите службу Watch и установите схему Telegram.',
                'Update Watch and install the Telegram schema.',
              )
            : !view.scoped
              ? t('Watch обслуживает другой проект.', 'Watch monitors a different project.')
              : t('Службе Core недоступен ключ Telegram.', 'Telegram key is missing in Core.'),
      button(t('Обновить', 'Refresh'), refresh),
    );
  const conflict = edit && (edit.revision !== view.revision || edit.project !== view.project);
  const disabled = !!busy || !view.can_manage || !!conflict || failed;
  const base = {
    project: view.project,
    revision: view.revision,
    recipients: view.recipients || [],
    routes: view.routes,
    token: '',
  };
  const draft = edit || base;
  const { recipients, routes, token } = draft;
  const change = (part) => {
    setEdit({ ...draft, ...part });
    report(null);
  };
  const dirty = !!edit;
  const valid = validChats(recipients);
  const hasToken = !!token || view.configured;
  const complete = valid && (!routes.enabled || (hasToken && recipients.length > 0));
  const labels = {
    rate_limit: t('Слишком частые запросы. Подождите и повторите.', 'Too many requests. Wait and try again.'),
    invalid_token: t(
      'Telegram отклонил токен. Проверьте его в BotFather.',
      'Telegram rejected this token. Check BotFather.',
    ),
    chat_rejected: t(
      'Проверьте ID чата, тему и доступ бота. Для личного чата сначала отправьте /start.',
      'Check the chat, topic and permissions. Send /start in a private chat first.',
    ),
    unavailable: t('Telegram не подтвердил запрос.', 'Telegram did not confirm the request.'),
    transport: t('Не удалось связаться с Telegram.', 'Could not reach Telegram.'),
    ok: t('Доставлено', 'Delivered'),
  };
  async function act(action, index) {
    if (busy || disabled) return;
    if (action === 'remove') {
      if (!removal || dirty || removal.project !== draft.project || removal.revision !== draft.revision)
        return;
      setRemoval(null);
    }
    lock(action);
    report(null);
    order.current++;
    const common = { project: draft.project, revision: draft.revision };
    try {
      if (action === 'test') {
        await api.post(endpoint + '/test', { ...common, index });
        report({
          action,
          text: t('Тест доставлен получателю №', 'Test delivered to recipient #') + (index + 1),
        });
        await refresh();
      } else if (action === 'verify') {
        const v = await api.post(endpoint + '/verify', { ...common, token, recipients });
        report({
          action,
          text:
            '@' +
            v.username +
            ' · ' +
            t('доступ подтверждён. Сообщения не отправлялись.', 'access verified. No messages sent.'),
        });
      } else {
        const result = await api.patch(
          endpoint,
          action === 'remove'
            ? { ...common, remove: true, recipients: [], routes: { ...view.routes, enabled: false } }
            : draft,
        );
        order.current++;
        setView(result);
        setEdit(null);
        error(false);
        report({
          action,
          text:
            action === 'remove'
              ? t('Бот отключён.', 'Bot disconnected.')
              : t(
                  'Сохранено. Watch подхватит изменения в следующем цикле.',
                  'Saved. Watch will apply changes on its next cycle.',
                ),
        });
      }
    } catch (e) {
      const detail = String(e.message) + ' ' + String(e.body?.error) + ' ' + String(e.data?.error);
      const key = Object.keys(labels).find((k) => k !== 'ok' && detail.includes(k));
      report({
        action,
        bad: true,
        text:
          e.status === 409 || /409|settings changed/.test(detail)
            ? t(
                'Настройки изменились. Загрузите текущую версию.',
                'Settings changed. Reload the current version.',
              )
            : labels[key] ||
              t(
                'Не удалось выполнить действие. Проверьте токен, чаты и соединение.',
                'Action failed. Check the token, chats and connectivity.',
              ),
      });
      await refresh();
    } finally {
      lock('');
    }
  }
  const toggle = (key, label, hint) =>
    h(Toggle, {
      label,
      hint,
      checked: routes[key],
      disabled,
      onChange: (v) => change({ routes: { ...routes, [key]: v } }),
    });
  const field = (label, value, onInput, opt) =>
    h(
      Field,
      { label },
      h(Input, {
        'aria-label': label,
        value,
        disabled,
        autoComplete: 'off',
        spellCheck: false,
        onChange: (e) => onInput(e.target.value.trim()),
        ...opt,
      }),
    );
  const w = view.watch;
  const status = !view.configured
    ? t('Бот не подключён', 'No bot connected')
    : !view.routes.enabled
      ? t('Доставка выключена', 'Delivery off')
      : !view.sources.health
        ? t('Планировщик Health выключен', 'Health scheduler off')
        : !w.fresh
          ? t('Нет свежего отчёта Watch', 'No recent Watch report')
          : !w.applied
            ? t('Ожидаем подтверждение Watch', 'Waiting for Watch')
            : w.state === 'retry'
              ? t('Ошибка доставки · Watch повторит отправку', 'Delivery failed · retry pending')
              : w.state === 'configured'
                ? t('Watch готов к отправке', 'Watch ready')
                : t('Проверьте подключение Watch', 'Check Watch connection');
  const source = (key, label, hint, tab) =>
    h(
      'div',
      { className: 'tg-row' },
      toggle(key, label, hint),
      h(
        'div',
        { className: 'tg-source' },
        link(
          '/new/settings?tab=' + tab,
          view.sources[key]
            ? t('Настройки ↗', 'Settings ↗')
            : t('Проверки выключены ↗', 'Checks disabled ↗'),
        ),
      ),
    );
  const feedback =
    message &&
    (message.bad
      ? warn(message.text)
      : h('div', { role: 'status', style: { color: 'var(--axo-status-ok)' } }, message.text));
  return h(
    'div',
    { className: 'tg-form tg-stack' },
    removal &&
      h(
        Modal,
        {
          open: true,
          size: 'sm',
          title: t('Отключить бота', 'Disconnect bot'),
          onClose: () => setRemoval(null),
          footer: h(
            React.Fragment,
            null,
            h(Button, { variant: 'outline', onClick: () => setRemoval(null) }, t('Отмена', 'Cancel')),
            h(
              Button,
              {
                variant: 'danger',
                disabled:
                  disabled ||
                  dirty ||
                  !!busy ||
                  removal.revision !== draft.revision ||
                  removal.project !== draft.project,
                onClick: () => act('remove'),
              },
              t('Отключить', 'Disconnect'),
            ),
          ),
        },
        t(
          'Уведомления остановятся. Токен и все получатели будут удалены.',
          'Notifications will stop. The token and all recipients will be deleted.',
        ),
      ),

    failed && warn(t('Связь с панелью потеряна. Повторяем запрос.', 'Panel unavailable. Retrying.')),
    !view.can_manage &&
      note(
        t(
          'Только просмотр. Для изменения бота нужны глобальные права на настройки.',
          'Read only. Global settings access required.',
        ),
      ),
    card(
      view.username ? '@' + view.username : t('Бот уведомлений', 'Notification bot'),
      status,
      toggle(
        'enabled',
        t('Отправлять уведомления', 'Send notifications'),
        t(
          'Общий выключатель для всех источников. Проверки продолжают работать.',
          'Master switch for all sources. Checks keep running.',
        ),
      ),
      view.can_manage &&
        field(t('Токен бота', 'Bot token'), token, (v) => change({ token: v }), {
          type: 'password',
          maxLength: 150,
          autoComplete: 'new-password',
          placeholder: view.configured
            ? t('Сохранён · введите новый для замены', 'Saved · type to replace')
            : '123456789:…',
        }),
      view.can_manage &&
        note(
          link('https://t.me/BotFather', 'BotFather'),
          ' · ',
          t('Токен хранится в зашифрованном виде.', 'Token stored encrypted.'),
        ),
      view.can_manage &&
        group(
          button(
            busy === 'verify' ? t('Проверяем…', 'Checking…') : t('Проверить подключение', 'Check connection'),
            () => act('verify'),
            disabled || !valid || !hasToken,
          ),
          view.configured &&
            button(
              t('Отключить бота', 'Disconnect bot'),
              () => setRemoval({ project: draft.project, revision: draft.revision }),
              disabled || dirty,
            ),
        ),
      view.can_manage &&
        note(
          t(
            'Проверка подтверждает токен и доступ к чатам без отправки сообщений. Тему проверяет только тест.',
            'Checks token and chat access silently. Use a test to verify a topic.',
          ),
        ),
      !view.can_manage && note(t('Получателей · ', 'Recipients · ') + view.count),
      ['remove', 'verify'].includes(message?.action) && feedback,
    ),
    view.can_manage &&
      card(
        t('Получатели', 'Recipients'),
        t(
          'До пяти чатов. Для личного чата сначала отправьте боту /start. У группы ID начинается с минуса.',
          'Up to five chats. For a private chat, send /start first. Group IDs start with a minus.',
        ),
        ...recipients.map((r, i) => {
          const set = (part) =>
            change({ recipients: recipients.map((x, j) => (i === j ? { ...x, ...part } : x)) });
          return h(
            'div',
            { className: 'tg-chat', key: i },
            field(t('ID чата', 'Chat ID') + ' №' + (i + 1), r.chat, (v) => set({ chat: v }), {
              placeholder: '-100…',
              maxLength: 17,
            }),
            field(t('ID темы', 'Topic ID') + ' №' + (i + 1), r.topic, (v) => set({ topic: v }), {
              placeholder: t('Необязательно', 'Optional'),
              inputMode: 'numeric',
              maxLength: 10,
            }),
            group(
              button(
                t('Отправить тест', 'Send test'),
                () => act('test', i),
                disabled || dirty || !view.configured,
              ),
              button(
                t('Убрать', 'Remove'),
                () => change({ recipients: recipients.filter((_, j) => i !== j) }),
                disabled,
              ),
            ),
          );
        }),
        message?.action === 'test' && feedback,
        recipients.length < 5 &&
          group(
            button(
              t('Добавить чат', 'Add chat'),
              () => change({ recipients: [...recipients, { chat: '', topic: '' }] }),
              disabled,
            ),
          ),
        !valid &&
          warn(
            t(
              'Укажите числовые ID и уберите повторяющиеся пары чата и темы.',
              'Enter numeric IDs and remove duplicate chat and topic pairs.',
            ),
          ),
        dirty && note(t('Тест будет доступен после сохранения.', 'Save changes before sending a test.')),
      ),
    card(
      t('Что отправлять', 'Notifications'),
      t(
        'Здесь меняется только доставка. Расписание и выбор нод остаются в источниках.',
        'Delivery only. Schedules and targets stay with their sources.',
      ),
      source(
        'health',
        'Health',
        t(
          'Агенты, службы, входы, зависшие задачи и восстановление связи.',
          'Agents, services, listeners, overdue tasks and recovery.',
        ),
        'health',
      ),
      source(
        'abuse',
        'Anti-abuse',
        t('Новые инциденты по порогам нагрузки и соединений.', 'New load and connection incidents.'),
        'antiabuse',
      ),
      source(
        'latencylab',
        'LatencyLab',
        t(
          'Два сбоя подряд у операторов с белыми списками и восстановление.',
          'Two consecutive carrier failures and recovery.',
        ),
        'providers',
      ),
      source(
        'iwtsy',
        'IWTSY',
        t(
          'Первый замер ниже 80% или закрытый порт. Затем изменение от 10 п. п. с последнего уведомления, переход через 0% и восстановление до 80% или выше.',
          'First check below 80% or a closed port, then changes of 10 percentage points or more since the last alert, transitions to or from 0% and recovery to at least 80%.',
        ),
        'providers',
      ),
      view.routes.enabled &&
        w.applied &&
        w.fresh &&
        w.state === 'configured' &&
        view.sources.health &&
        ((view.routes.abuse && !w.abuse) || ((view.routes.iwtsy || view.routes.latencylab) && !w.probes)) &&
        warn(
          t(
            'Watch не подтвердил готовность всех источников. Проверьте установку службы.',
            'Watch has not confirmed all adapters. Check the service installation.',
          ),
        ),
    ),
    view.can_manage &&
      h(
        'div',
        { className: 'tg-row' },
        h(
          'div',
          null,
          conflict
            ? warn(t('Данные изменились. Сбросьте черновик.', 'Settings changed. Discard draft.'))
            : !complete
              ? warn(
                  t('Для включения нужны токен и получатель.', 'Enable delivery with a token and recipient.'),
                )
              : message?.action === 'save'
                ? feedback
                : dirty
                  ? note(t('Есть несохранённые изменения', 'Unsaved changes'))
                  : note(status),
        ),
        group(
          dirty &&
            button(t('Сбросить', 'Reset'), () => {
              setEdit(null);
              report(null);
              refresh();
            }),
          button(
            busy === 'save' ? t('Сохраняем…', 'Saving…') : t('Сохранить', 'Save'),
            () => act('save'),
            disabled || !dirty || !complete,
            'primary',
          ),
        ),
      ),
    view.can_manage &&
      card(
        t('Журнал доставки', 'Delivery history'),
        t(
          'Последние 20 попыток для сохранённой версии. Текст сообщений не записывается.',
          'Last 20 attempts for this version. Message bodies are never stored.',
        ),
        !view.attempts.length &&
          note(t('Для этой версии настроек отправок пока нет.', 'No deliveries for these settings yet.')),
        ...view.attempts.map((v, i) =>
          h(
            'div',
            { className: 'tg-row', key: i },
            note(when(v.at), ' · ', v.test ? t('Тест', 'Test') : 'Watch', ' · №', v.recipient),
            v.result === 'ok' ? labels.ok : warn(labels[v.result] || labels.unavailable),
          ),
        ),
        group(button(t('Обновить', 'Refresh'), refresh), w.fresh && note('Watch · ' + when(w.at))),
      ),
  );
}
module.exports = { validChats, TelegramForm };
