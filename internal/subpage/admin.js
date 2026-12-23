if (customElements.get('axottle-subpage')) return;
const workspace = () => {
  try {
    return sessionStorage.getItem('axo.workspace') || '';
  } catch {
    return '';
  }
};
const esc = (value) =>
  String(value ?? '').replace(
    /[&<>"']/g,
    (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c],
  );
const osNames = {
  ios: 'iOS',
  android: 'Android',
  macos: 'macOS',
  windows: 'Windows',
  linux: 'Linux',
  androidTV: 'Android TV',
  appleTV: 'Apple TV',
};
const info = (t) => ({
  cards: t('Карточки', 'Cards'),
  expanded: t('Подробно', 'Expanded'),
  collapsed: t('Свёрнуто', 'Collapsed'),
  hidden: t('Скрыть', 'Hidden'),
});
const guides = (t) => ({
  cards: t('Карточки', 'Cards'),
  accordion: t('Раскрывающиеся блоки', 'Accordion'),
  minimal: t('Компактно', 'Compact'),
  timeline: t('Шаги', 'Steps'),
});
const select = (
  name,
  label,
  options,
  value,
  disabled = false,
) => `<label>${label}<select name="${name}" ${disabled ? 'disabled' : ''}>
    ${options.map(([id, text]) => `<option value="${esc(id)}" ${String(id) === String(value) ? 'selected' : ''}>${esc(text)}</option>`).join('')}</select></label>`;
const check = (name, label, on) =>
  `<label class="check"><input name="${name}" type="checkbox" ${on ? 'checked' : ''}>${label}</label>`;
const object = (v) => !!v && typeof v === 'object' && !Array.isArray(v);
const string = (v) => typeof v === 'string';
const roleAgentStates = {
  ready: (t) => [t('Готов', 'Ready'), ''],
  offline: (t) => [
    t('Нет связи', 'Offline'),
    t('Проверьте службу axottle-agent на ноде и повторите проверку.', 'Check the axottle-agent service on the node and try again.'),
  ],
  unsupported: (t) => [
    t('Нужно обновление', 'Update required'),
    t('Обновите агент ноды до flow-233 или новее.', 'Update the node agent to flow-233 or later.'),
  ],
  mismatch: (t) => [
    t('Проверьте привязку', 'Check binding'),
    t('Сверьте ноду и адрес в настройках Core. Проверьте, нет ли на сервере другого комплекта выдачи.', 'Check the node and address configured on Core. Check for an existing delivery installation.'),
  ],
  busy: (t) => [
    t('Агент занят', 'Agent busy'),
    t('Дождитесь завершения текущего задания и повторите проверку.', 'Wait for the current task to finish and check again.'),
  ],
  unavailable: (t) => [
    t('Нет данных', 'Unavailable'),
    t('Core не получил состояние агента. Проверьте привязку ноды и повторите проверку.', 'Core could not read agent status. Check the node binding and try again.'),
  ],
  prerequisite: (t) => [
    t('Нужны зависимости', 'Missing dependencies'),
    t('Проверьте Docker Engine, Docker Compose 2.17+ и Python 3.11+. Перед первой установкой освободите порты 80 и 443.',
      'Check Docker Engine, Docker Compose 2.17+ and Python 3.11+. Free ports 80 and 443 before the first installation.'),
  ],
};
const agentSetupGuide = (t) => `<a class="button" data-icon="open" target="_blank" rel="noopener noreferrer"
  href="https://github.com/looksmm/AxottleV2/blob/main/docs/subscription-page.md#установка-через-агента">${t('Как привязать ноду', 'How to bind a node')}</a>`;
const bindingStates = {
  ready: roleAgentStates.ready,
  active: (t) => [
    t('Выдача активна', 'Delivery active'),
    t('Этот сервер уже выдаёт подписки. Пока DNS указывает на него, менять привязку нельзя.',
      'This server is serving subscriptions. Binding changes are blocked while DNS points to it.'),
  ],
  unavailable: (t) => [
    t('Нет подтверждения', 'Unconfirmed'),
    t('Не удалось подтвердить адрес выдачи. Проверьте исходный сервер и повторите проверку.',
      'Delivery address unconfirmed. Check the origin and try again.'),
  ],
  missing: (t) => [
    t('Нода не найдена', 'Node not found'),
    t('Зарегистрируйте в этом проекте ноду с адресом сервера выдачи.',
      'Register the node with the delivery server address in this project.'),
  ],
  mismatch: (t) => [
    t('Проверьте настройки', 'Check settings'),
    t('Сверьте IP и регистрацию ноды, подключение Remnawave и его HTTPS-адрес.',
      'Check the node IP and registration, the Remnawave connection and its HTTPS address.'),
  ],
  offline: roleAgentStates.offline,
  unsupported: roleAgentStates.unsupported,
  busy: roleAgentStates.busy,
};
function validBinding(b, response) {
  const s = response.server;
  const setup = !!response.setup_node;
  return object(b) && b.domain === response.delivery.domain &&
    (setup ? b.setup_node === response.setup_node && (!b.node || b.node.id === b.setup_node) && string(b.origin) : !b.setup_node && string(b.origin) && b.origin) &&
    ['target', 'revision'].every((k) => string(b[k]) && b[k]) && b.origin !== b.target &&
    (!s || (b.domain === s.domain && b.target === s.target && b.origin === s.origin)) &&
    ['ssh', 'pending', 'agent'].includes(b.mode) && string(b.state) && Object.hasOwn(bindingStates, b.state) &&
    (setup ? b.current === '' && b.mode !== 'ssh' : b.state === 'unavailable' ? string(b.current) : b.current === (b.state === 'active' ? b.target : b.origin)) &&
    (b.node === null || (string(b.node?.id) && b.node.id && string(b.node.name) && b.node.name.trim())) &&
    typeof b.has_token === 'boolean' && string(b.panel_url) &&
    (!b.panel_url || (https(b.panel_url) && new URL(b.panel_url).origin === b.panel_url)) &&
    (b.state !== 'ready' || !!(b.node && b.panel_url));
}
function bindingAction(b) {
  if (!b || (b.setup_node ? b.current !== '' : b.current !== b.origin) || ['active', 'busy', 'unavailable'].includes(b.state)) return '';
  if (b.mode === 'agent') return 'unbind';
  return b.state === 'ready' && b.node && b.panel_url ? 'bind' : '';
}
function recentSample(row) {
  const now = Math.floor(Date.now() / 1000);
  const s = row.sample;
  return s && s.checked <= now + 60 && now - s.checked < 660 ? s : null;
}
function draftActions(row) {
  if (!row.managed || row.bound || row.preparing) return [];
  if (row.scheduled === true) return ['cancel'];
  if (!row.ip || !row.txt) return [];
  return row.can_schedule === true && !row.schedule_failed && !recentSample(row)?.dns
    ? ['schedule', 'prepare'] : ['prepare'];
}
function probeSource(row) {
  const config = row?.probe_config;
  if (!object(config) || !['none', 'panel', 'file'].includes(config.source) ||
      !string(config.revision) || !/^[a-f0-9]{64}$/.test(config.revision)) return '';
  if (row.kind === 'main' ? row.id !== '' : row.kind !== 'published' || !row.id) return '';
  return config.source;
}
const validProbeName = value => /^[a-zA-Z0-9_-]{1,64}$/.test(value);
const textMap = (v) => object(v) && Object.values(v).every(string);
const rows = (items, key) =>
  Array.isArray(items) &&
  items.every((i) => string(i?.[key]) && i[key] && string(i.name)) &&
  new Set(items.map((i) => i[key])).size === items.length;
const validPage = (data) => {
  const d = data.settings;
  return (
    typeof data.deploy === 'boolean' &&
    string(data.name) &&
    string(data.revision) &&
    data.revision.length > 0 &&
    object(d) &&
    ['brand', 'title', 'description', 'support', 'logo', 'info', 'guide'].every((k) => string(d[k])) &&
    typeof d.hide_link === 'boolean' &&
    typeof d.show_keys === 'boolean' &&
    object(d.apps) &&
    Object.values(d.apps).every(
      (list) =>
        Array.isArray(list) &&
        list.every(
          (app, i) =>
            app?.index === i &&
            string(app.name) &&
            typeof app.featured === 'boolean' &&
            Array.isArray(app.blocks) &&
            app.blocks.every(
              (b) =>
                textMap(b?.title) && (b.color === undefined || string(b.color)) &&
                textMap(b.description) &&
                Array.isArray(b.buttons) &&
                b.buttons.every(
                  (btn) =>
                    textMap(btn?.text) &&
                    (btn.url === undefined || string(btn.url)) &&
                    (btn.type === undefined || string(btn.type)),
                ),
            ),
        ),
    )
  );
};
function https(url) {
  if (!/^https:\/\//i.test(url) || /[\\\s]/.test(url) || new TextEncoder().encode(url).length > 2048) return false;
  try {
    const parsed = new URL(url);
    return !!parsed.hostname && !parsed.username && !parsed.password && !url.split('/')[2].includes('@');
  } catch {
    return false;
  }
}
// Validate all changed translations, including those hidden by another platform or language.
function validate(d, base, t) {
  if (!d.brand.trim()) return t('Укажите название сервиса.', 'Enter a service name.');
  for (const [k, label, max] of [
    ['brand', t('Название', 'Name'), 128],
    ['title', t('Заголовок', 'Title'), 256],
    ['description', t('Описание', 'Description'), 1024],
  ]) {
    if (base[k] !== d[k] && ([...d[k]].length > max || /[<>\p{Cc}]/u.test(d[k])))
      return (
        label +
        t(' допускает до ', ' allows up to ') +
        max +
        t(' символов без угловых скобок и переносов строк.', ' characters without angle brackets or line breaks.')
      );
  }
  if ((base.logo !== d.logo && d.logo && !https(d.logo)) || (base.support !== d.support && !https(d.support)))
    return t(
      'Для логотипа и поддержки укажите HTTPS-ссылки без логина и пароля.',
      'Use HTTPS links without credentials for the logo and support.',
    );
  if (!Object.hasOwn(info(t), d.info) || !Object.hasOwn(guides(t), d.guide))
    return t('Выберите вид обоих блоков страницы.', 'Choose a layout for both page sections.');
  for (const [platform, apps] of Object.entries(d.apps)) {
    for (const app of apps) {
      const blocks = base.apps[platform][app.index].blocks;
      const invalid = (map, original) =>
        Object.keys(map).find(
          (k) => map[k] !== original[k] && (/[<>\0]/.test(map[k]) || new TextEncoder().encode(map[k]).length > 16000),
        );
      for (const [i, block] of app.blocks.entries()) {
        const label = `${Object.hasOwn(osNames, platform) ? osNames[platform] : platform} · ${app.name} · ${i + 1} · `;
        const old = blocks[i];
        let language = invalid(block.title, old.title) || invalid(block.description, old.description);
        for (const [j, button] of block.buttons.entries()) {
          const previous = old.buttons[j];
          if (button.url !== previous.url && !https(button.url))
            return label + t('Для кнопки нужна HTTPS-ссылка.', 'The button needs an HTTPS link.');
          language ||= invalid(button.text, previous.text);
        }
        if (language)
          return (
            label +
            language.toUpperCase() +
            t(
              ' · Уберите угловые скобки и сократите текст до 16 000 байт.',
              ' · Remove angle brackets and keep the text under 16,000 bytes.',
            )
          );
      }
    }
  }
  return '';
}
const equal = (a, b) => JSON.stringify(a) === JSON.stringify(b);
// Remnawave reassigns array positions on read. Compare the order and content, not the old indices.
function normalized(settings) {
  const result = structuredClone(settings);
  for (const list of Object.values(result.apps))
    list.forEach((app, i) => {
      app.index = i;
    });
  return result;
}
function rebase(base, draft, latest) {
  const result = structuredClone(latest);
  for (const key of Object.keys(base)) {
    if (equal(base[key], draft[key])) continue;
    if (key === 'apps' && equal(normalized(draft).apps, latest.apps)) continue;
    if (key === 'apps' && !equal(base.apps, latest.apps)) return null;
    result[key] = structuredClone(draft[key]);
  }
  return result;
}
const rejected = (e) => [401, 403].includes(e?.status);
async function get(url, options, timeout, expectedStatuses) {
  const cancel = new AbortController();
  const abort = () => cancel.abort();
  const timer = setTimeout(abort, timeout);
  const parent = options.signal;
  if (parent.aborted) abort();
  parent.addEventListener('abort', abort, { once: true });
  try {
    const response = await fetch(url, { ...options, signal: cancel.signal, cache: 'no-store' });
    if (!response.ok || expectedStatuses && !expectedStatuses.includes(response.status)) {
      const error = Object.assign(Error(), { status: response.status });
      if (expectedStatuses && response.status === 422) {
        const detail = await response.json().catch(() => null);
        if (string(detail?.code)) error.code = detail.code;
      }
      throw error;
    }
    const result = await response.json();
    cancel.signal.throwIfAborted();
    return result;
  } finally {
    clearTimeout(timer);
    parent.removeEventListener('abort', abort);
  }
}

// Only the specific sandbox we just opened can request the in-memory sample.
// The channel is closed on completion, dialog dismissal and project changes.
function showSample(frame, signal, sample, live = false) {
  const view = frame.ownerDocument.defaultView;
  return new Promise((resolve, reject) => {
    let port;
    const failed = () => finish(false);
    const timer = setTimeout(failed, 16000);
    function finish(ok) {
      clearTimeout(timer);
      view.removeEventListener('message', ready);
      signal.removeEventListener('abort', failed);
      if (ok && live) {
        port.onmessage = port.onmessageerror = null;
        signal.addEventListener('abort', () => port.close(), {once:true});
        resolve(port);
        return;
      }
      port?.close();
      if (ok) resolve();
      else reject(Error('preview'));
    }
    function ready(event) {
      if (event.data !== 'axottle:subscription-preview' || event.origin !== 'null' ||
          !frame.contentWindow || event.source !== frame.contentWindow || event.ports.length !== 1) return;
      view.removeEventListener('message', ready);
      port = event.ports[0];
      port.onmessage = ({ data }) => finish(data === true);
      port.onmessageerror = failed;
      try { port.postMessage(sample()); } catch { failed(); }
    }
    if (signal.aborted) return failed();
    signal.addEventListener('abort', failed, { once: true });
    view.addEventListener('message', ready);
    frame.src = '/axottle-assets/subscription-preview.html';
  });
}

const remarkFields = { EXPIRED: 'expiredUsers', LIMITED: 'limitedUsers', DISABLED: 'disabledUsers' };

// Configuration can be checked without a service account, even though
// there is no evidence about the profile actually sent to a client.
function remarkSetup(a, partner, t) {
  if (partner && !['default', 'linked'].includes(a.squad))
    return t('Сверьте External Squad и его страницу.', 'Check the External Squad and its assigned page.');
  if (a.custom === false)
    return t('Показ сообщений отключён. Проверьте isShowCustomRemarks.', 'Status messages are off. Check isShowCustomRemarks.');
  const statuses = Object.keys(remarkFields);
  const missing = statuses.filter(status => a.remarks?.[status] === false);
  if (missing.length)
    return t('Проверьте текст в Remnawave для ', 'Check the message in Remnawave for ') +
      missing.map(status => remarkFields[status]).join(', ') + '.';
  if (a.custom !== true || statuses.some(status => a.remarks?.[status] !== true))
    return t('Для сверки сообщений проверьте доступ к API Remnawave.', 'Check Remnawave API access to verify status messages.');
  return t('В настройках включены сообщения для трёх статусов.', 'All three status messages are configured and enabled.');
}

// A verified account is only the input to the link test. Both clients and,
// for partners, both delivery paths must independently confirm its state.
function deliverySummary(d, partner, t, source = '') {
  const active = d.status === 'ACTIVE';
  const a = d.settings;
  const routes = partner ? [d.direct, d.public] : [d.public];
  const result = (state, title, action, matches) => {
    let path = '';
    if (matches) {
      if (!partner) path = t('По действующей ссылке', 'Current link');
      else if (!matches(d.direct)) path = t('Через шлюз', 'Via gateway');
      else if (!matches(d.public)) path = t('Прямая выдача', 'Direct delivery');
      else path = t('Оба пути выдачи', 'Direct and gateway');
    }
    return { state, title, action, path };
  };
  if (d.probe === 'denied')
    return result('unchecked', t('Нет прав на проверку ссылки', 'Link check not permitted'),
      t('Для проверки нужны права управления подписчиками.', 'Request permission to manage subscribers.'));
  if (partner && !d.gateway)
    return result('unchecked', t('Шлюз не подтвердил домен', 'Gateway domain unverified'),
      t('Проверьте привязку домена к франшизе и повторите проверку.', 'Check the partner domain assignment and retry.'));
  if (d.probe === 'unverified')
    return result('unchecked', t('Служебная подписка не подтверждена', 'Service subscription unverified'),
      (source === 'panel' ? t('Проверьте метку AXOTTLE_PROBE. ', 'Check the AXOTTLE_PROBE tag. ') : '') +
        t('Сверьте учётную запись без лимита устройств, домен, префикс и группу.',
          'Verify the service account has no device limit and check the domain, prefix and squad.'));
  if (d.probe !== 'checked') {
    let hint = t('Дождитесь следующей проверки агента.', 'Wait for the next agent check.');
    if (source === 'none')
      hint = t('Выберите служебную подписку для проверки ссылки.', 'Select a service subscription to test the link.');
    if (!source)
      hint = t('Попросите владельца назначить служебную подписку. Поле в настройках Core — ',
        'Ask the owner to assign a service subscription. The Core setting is ') + (partner ? 'PartnerProbes' : 'ProbeUser') + '.';
    return result('unchecked', t('Ссылка не проверялась', 'Link not tested'), remarkSetup(a, partner, t) + ' ' + hint);
  }

  const endpoint = (r) => r.client === 'endpoints';
  const placeholder = (r) => ['remarks', 'placeholder'].includes(r.client);
  const mismatch = (r) => r.browser === 'mismatch';
  const has = (code) => (r) => r.browser === code || r.client === code;
  const incomplete = (r) => r.browser !== 'matched' || r.client !== (active ? 'endpoints' : 'remarks');
  if (!active && routes.some(endpoint))
    return result('mismatch', t('В профиле неактивной подписки остались точки подключения',
      'An inactive subscription still lists connection endpoints'),
      partner && !endpoint(d.direct)
        ? t('Сверьте правила и кэш шлюза с прямой выдачей.', 'Compare gateway rules and cache with direct delivery.')
        : t('Проверьте правила ответа и сообщения в Remnawave.', 'Check response rules and messages in Remnawave.'), endpoint);
  if (active && routes.some(placeholder))
    return result('mismatch', t('Вместо точек осталась заглушка', 'Active subscription still shows a placeholder'),
      t('Проверьте синхронизацию после продления и обновите список в Happ.',
        'Check synchronization after renewal and refresh the list in Happ.'), placeholder);
  if (routes.some(mismatch))
    return result('mismatch', t('Страница не совпадает с API', 'Page does not match the API'),
      t('Сверьте служебную ссылку, статус подписки и кэш страницы.', 'Check the service link, subscription status and page cache.'), mismatch);
  if (routes.some(has('error')))
    return result('unavailable', t('Нет пригодного ответа', 'No usable response'),
      t('Проверьте доступность адреса по HTTPS и повторите запрос.', 'Check HTTPS availability and retry.'), has('error'));
  if (routes.some(has('redirect')))
    return result('incomplete', t('Проверка остановилась на перенаправлении', 'Check stopped at a redirect'),
      t('Сверьте домен и префикс ссылки с маршрутом прокси.', 'Check the domain, path prefix and proxy redirect.'), has('redirect'));
  if (routes.some(has('headers')))
    return result('incomplete', t('Адрес в заголовке не подтверждён', 'Response header URL unverified'),
      t('Сверьте публичные HTTPS-адреса в заголовках ответа.', 'Check public HTTPS URLs in the response headers.'), has('headers'));
  if (partner && !['default', 'linked'].includes(a.squad))
    return result(['missing', 'changed', 'missing_page'].includes(a.squad) ? 'mismatch' : 'incomplete',
      t('Привязка страницы не подтверждена', 'Page assignment unverified'),
      t('Проверьте External Squad и выбранную в нём страницу.', 'Check the External Squad and its assigned page.'));
  if (!active && a.custom === false)
    return result('mismatch', t('Сообщения вместо точек отключены', 'Status messages are disabled'),
      t('Включите isShowCustomRemarks в Remnawave.', 'Enable isShowCustomRemarks in Remnawave.'));
  if (!active && a.remarks?.[d.status] === false) {
    const key = remarkFields[d.status];
    return result('mismatch', t('Нет текста для этого статуса', 'Message missing for this status'),
      t('Задайте текст в Remnawave в поле ', 'Set the message in Remnawave in ') + key + '.');
  }
  if (!active && routes.some(has('placeholder')))
    return result('incomplete', t('Текст заглушки не подтверждён', 'Placeholder message unverified'),
      t('Сверьте текст в Happ с сообщением для этого статуса в Remnawave.',
        'Compare the message in Happ with the one configured for this status in Remnawave.'), has('placeholder'));
  if (routes.some(has('html')))
    return result('incomplete', t('HTML не подтверждает статус', 'HTML does not confirm the status'),
      t('Откройте служебную ссылку в браузере и сверьте статус с API.', 'Open the service link in a browser and compare its status with the API.'), has('html'));
  if (routes.some(incomplete))
    return result('incomplete', t('Формат ответа не подтверждён', 'Response format unverified'),
      t('Сверьте шаблон выдачи и обновите подписку в браузере и Happ.', 'Check the delivery template and refresh the link in the browser and Happ.'), incomplete);
  if (!(Date.parse(d.certificate) > d.checked * 1000))
    return result('incomplete', t('Сертификат HTTPS не подтверждён', 'HTTPS certificate unverified'),
      t('Проверьте срок действия сертификата домена.', 'Check the domain certificate expiry date.'), (r) => r === d.public);
  if (!a.version || !Number.isSafeInteger(a.pages) || a.pages <= 0 ||
      (!active && (a.custom !== true || a.remarks?.[d.status] !== true)))
    return result('incomplete', t('Данные Remnawave неполны', 'Incomplete Remnawave data'),
      t('Проверьте доступ к API, страницы и настройки подписки.', 'Check API access, pages and subscription settings.'));
  const followUp = {
    EXPIRED: t('После продления проверьте ту же ссылку.', 'Recheck the same link after renewal.'),
    LIMITED: t('Повторите проверку после сброса лимита.', 'Recheck after the limit resets.'),
    DISABLED: t('Повторите проверку после включения подписки.', 'Recheck after reactivation.'),
  };
  const detail = active
    ? t('Браузер подтвердил статус. В ответе для Happ есть точки подключения.',
        'The browser confirms the status and the Happ response lists endpoints.')
    : t('В ответе для Happ вместо точек передан заданный текст. ',
        'The Happ response contains the configured message instead of endpoints. ') + followUp[d.status];
  return result('ok', t('Ответы соответствуют статусу', 'Responses match the status'), detail, () => true);
}

// Anchor each external check to the Core clock once. Neither a redraw nor a
// sleeping tab may renew that observation. Older Cores supply only checked.
const clock = () => ({ wall: Date.now(), monotonic: performance.now() });
const validUnixSecond = n => Number.isSafeInteger(n) && n > 0 && n <= 8640000000000;
function monitorWindow(server, started = clock()) {
  const { checked, evaluated_at: evaluated, checked_until: until } = server;
  const legacy = evaluated === undefined && until === undefined;
  if (!validUnixSecond(checked)) return { server, state: 'missing' };
  const now = legacy ? Math.floor(Date.now() / 1000) : evaluated;
  if (!validUnixSecond(now)) return { server, state: 'missing' };
  if (checked > now) return { server, state: 'future' };
  const end = legacy ? checked + 660 : until;
  if (!validUnixSecond(end) || end <= now || end > checked + 660) return { server, state: 'stale' };
  const duration = legacy ? end * 1000 - started.wall : (end - now) * 1000;
  return { server, started, duration, state: server.healthy ? 'ok' : 'failed' };
}

function remaining(check) {
  if (!check.started) return 0;
  const elapsed = Math.max(Date.now() - check.started.wall, performance.now() - check.started.monotonic);
  if (elapsed < check.duration) return Math.ceil(check.duration - elapsed);
  check.state = 'stale';
  check.started = null;
  return 0;
}

function readiness(s, external) {
  const role = s.installed && !s.installation && (!s.agent || s.agent.state === 'ready');
  const https = s.https && Number.isSafeInteger(s.days) && s.days > 0;
  const sync = s.synced && Number.isSafeInteger(s.pages) && s.pages > 0;
  const ready = s.ready && !s.problem && role && https && sync && external === 'ok';
  return { role, https, sync, external, ready };
}

const poolHost = domain => string(domain) && domain.length <= 253 &&
  /^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$/i.test(domain);
function newDomainError(domain,t,pool,node) {
  if (!domain) return t('Укажите домен, например sub.example.org.', 'Enter a domain such as sub.example.org.');
  if (domain.length > 244) return t('Домен должен быть не длиннее 244 символов.', 'Use no more than 244 characters.');
  if (/[:/?#@]/.test(domain)) return t('Укажите только домен без протокола, порта или пути.', 'Enter only the domain, without a protocol, port or path.');
  if (!poolHost(domain) || !/\.[a-z]{2,63}$/.test(domain))
    return t('Проверьте имя и зону домена. Используйте латинские буквы, цифры и дефис, например sub.example.org.',
      'Check the domain and suffix. Use Latin letters, digits and hyphens, for example sub.example.org.');
  if ((node?.domain || node?.id === 'gateway') &&
      pool?.managed_zones?.some(zone => domain === zone || domain.endsWith('.' + zone)))
    return t('Зоной управляет проект. В разделе «Франшизы → Домен и сайт» выберите франшизу и укажите поддомен в управляемой зоне.',
      'The project manages this zone. Open Franchises → Website, select a franchise and enter a subdomain in the managed zone.');
  return '';
}
const canRemoveDomain = (pool,d) => d?.kind === 'free' && d.can_remove === true &&
  !!d.node_id && pool.requested_primary !== d.domain;
function validPool(data, project, cid) {
  return data?.project_id === project && data.connection_id === cid &&
    string(data.revision) && /^[a-f0-9]{64}$/i.test(data.revision) && string(data.gateway_ip) &&
    (data.managed_zones === undefined || Array.isArray(data.managed_zones) && data.managed_zones.every(poolHost)) &&
    (data.requested_primary === undefined || data.requested_primary === '' || poolHost(data.requested_primary)) &&
    Array.isArray(data.nodes) && data.nodes.every(n => string(n?.id) && /^[a-z0-9_-]+$/i.test(n.id) &&
      string(n.name) && n.name && string(n.ip) && string(n.domain) &&
      ['online','ready','configured'].every(k => typeof n[k] === 'boolean')) &&
    new Set(data.nodes.map(n => n.id)).size === data.nodes.length &&
    Array.isArray(data.domains) && data.domains.every(d => poolHost(d?.domain) && string(d.node_id) && string(d.ip) &&
      ['main','partner','free','alias','draft','legacy'].includes(d.kind) &&
      ['ready','dns','https','offline','gateway','unknown'].includes(d.state) &&
      ['name','txt','checked_at','gateway_action','franchise_id','previous_ip','move_blocked'].every(k => d[k] === undefined || string(d[k])) &&
      (d.challenge_until === undefined || validUnixSecond(d.challenge_until)) &&
      ['can_primary','can_partner','can_move','can_remove','transferring'].every(k => d[k] === undefined || typeof d[k] === 'boolean')) &&
    new Set(data.domains.map(d => d.domain.toLowerCase())).size === data.domains.length &&
    data.domains.filter(d => d.kind === 'main').length <= 1;
}
const canAddDomain = n => n.online && n.ready;
const freeDomain = d => d?.kind === 'free' && d.state === 'ready';
const primaryDomain = d => freeDomain(d) && d.can_primary === true;
const needsGateway = d => !d?.txt && (d?.transferring || d?.kind === 'draft' || d?.kind === 'free' && !!d.gateway_action);
const canPrepareGateway = (d,n) => needsGateway(d) && ['install','failed'].includes(d.gateway_action) &&
  n?.id === d.node_id && n.id !== 'gateway' && n.ip === d.ip && canAddDomain(n) && !!n.domain;
const liveDomain = d => ['legacy','partner'].includes(d?.kind) && !!d.franchise_id;
const unassignedFranchise = d => d?.kind === 'legacy' || d?.kind === 'draft' && !d.node_id && !d.ip;
const canMoveDomain = d => !d?.transferring && (d?.kind === 'free' || d?.kind === 'draft' || liveDomain(d)) && d.can_move === true;
// A legacy gateway reservation retains its API identity and DNS proof when
// the same server later joins the pool. Only display an unambiguous match.
function gatewayNode(pool) {
  const match = pool.nodes.filter(n => n.ip && n.ip === pool.gateway_ip);
  return match.length === 1 ? match[0] : null;
}
function displayedNode(d, gateway) {
  return d.node_id === 'gateway' && gateway && d.ip === gateway.ip ? gateway.id : d.node_id;
}
function poolTargets(pool, t, move) {
  const targets = pool.nodes.filter(n => move ? canAddDomain(n) && n.id !== move.node_id && n.ip !== move.ip &&
    ((move.kind !== 'draft' && !liveDomain(move)) || n.domain || n.ip === pool.gateway_ip) : canAddDomain(n));
  if (move?.node_id !== 'gateway' && move?.ip !== pool.gateway_ip && pool.gateway_ip && !pool.nodes.some(n => n.ip === pool.gateway_ip || n.id === 'gateway'))
    targets.push({id:'gateway', name:t('Шлюз франшиз','Franchise gateway'), ip:pool.gateway_ip});
  return targets;
}
function domainRoute(params) {
  if (params.get('pane') !== 'agent' || !params.has('pool_domain') && !params.has('pool_move')) return null;
  const domain = params.get('pool_domain')?.toLowerCase();
  if (!params.get('connection_id') || params.getAll('connection_id').length !== 1 ||
      params.getAll('pool_domain').length !== 1 || !poolHost(domain) ||
      params.getAll('pool_move').length > 1 || params.has('pool_move') && params.get('pool_move') !== '1' ||
      params.has('pool_add') || params.has('pool_node')) return { invalid:true };
  return {domain,move:params.get('pool_move') === '1'};
}
const poolIcons={
  globe:'M22 12a10 10 0 1 1-20 0 10 10 0 0 1 20 0M2 12h20M12 2c5 5 5 15 0 20-5-5-5-15 0-20Z',
  server:'M5 3h14q2 0 2 2v3q0 2-2 2H5q-2 0-2-2V5q0-2 2-2ZM5 14h14q2 0 2 2v3q0 2-2 2H5q-2 0-2-2v-3q0-2 2-2ZM7 6.5h.2M7 17.5h.2',
  page:'M4 3h16q1 0 1 1v16q0 1-1 1H4q-1 0-1-1V4q0-1 1-1ZM3 8h18M8 8v13',
  users:'M3 20v-1a5 5 0 0 1 5-5h3a5 5 0 0 1 5 5v1m-3-13a3.5 3.5 0 1 1-7 0 3.5 3.5 0 0 1 7 0ZM16 4q6 3.5 0 7m2 3q4 1 4 6',
  plus:'M12 4v16M4 12h16',right:'m9 6 6 6-6 6',back:'M19 12H5m7-7-7 7 7 7',
  tick:'m5 12 4 4L19 6',ok:'M22 12a10 10 0 1 1-20 0 10 10 0 1 1 20 0ZM8 12l3 3 6-6',
  info:'M22 12a10 10 0 1 1-20 0 10 10 0 0 1 20 0M12 11v5m0-9v.4',
  lock:'M6 10h12q2 0 2 2v7q0 2-2 2H6q-2 0-2-2v-7q0-2 2-2ZM8 10V7a4 4 0 0 1 8 0v3M12 14v3',
  link:'m10 14 4-4m-5-1 3-3c6-6 13 1 7 7l-3 3M8 8l-3 3c-6 6 1 13 7 7l3-3',
  layers:'m12 2 10 5-10 5L2 7l10-5ZM2 12l10 5 10-5M2 17l10 5 10-5',
  refresh:'M20 6v5h-5 M4 18v-5h5 M20 11a8 8 0 0 0-14-4 M4 13a8 8 0 0 0 14 4',
  external:'M7 17 17 7 M7 7h10v10', unknown:'M5 12h14', warn:'M12 9v4m0 4h.01M10 4 2 19h20L14 4q-2-3-4 0Z',
};
function poolIcon(key) {
  return `<svg class="pool-icon" width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor"
    stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="${poolIcons[key]}"/></svg>`;
}
function poolInfo(text) {
  return `<div class="pool-info">${poolIcon('info')}<span>${esc(text)}</span></div>`;
}
function poolTag(text, tone, icon, state) {
  return `<span class="pool-tag" data-tone="${tone}" ${state ? `data-pool-state="${state}"` : ''}>
    ${icon ? poolIcon(icon) : '<i aria-hidden="true"></i>'}<span>${esc(text)}</span></span>`;
}
// The server decides when a previous check expires. An unknown domain without
// a check time has no previous result to report.
const staleDomainCheck = d => d.state === 'unknown' && Number.isFinite(Date.parse(d.checked_at));
const agentKind = d => d.kind === 'partner' ? 'published' : d.kind;
function poolBadge(d, t) {
  if (d.transferring && !needsGateway(d)) return poolTag(t('Перенос','Transferring'),'wait','server');
  if (d.kind === 'legacy' && !d.transferring) return poolTag(t('Используется','In use'),'neutral');
  if (needsGateway(d)) {
    const label = {
      running:t('Настраиваем','Setting up'),
      failed:t('Ошибка настройки','Setup failed'),
      offline:t('Нет связи','Offline'),
      update_agent:t('Обновите агент','Update agent'),
      conflict:t('Проверьте ноду','Check node'),
      primary_required:t('Нужна выдача','Delivery required'),
    }[d.gateway_action];
    return poolTag(label || t('Нужна настройка','Setup needed'),'wait','','gateway');
  }
  const title = {
    ready:freeDomain(d) && d.can_partner || d.kind === 'draft' ? t('DNS подтверждён','DNS verified') : t('Готов','Ready'),
    dns:t('Ждёт DNS','Waiting for DNS'), https:t('Ждёт HTTPS','Waiting for HTTPS'),
    offline:t('Нет связи','Offline'), gateway:t('Нужен шлюз','Gateway required'),
    unknown:staleDomainCheck(d) ? t('Проверка устарела','Check expired') : t('Нет данных','Unknown'),
  }[d.state];
  const ok = d.state === 'ready';
  return poolTag(title,ok ? 'ok' : d.state === 'unknown' ? 'neutral' : 'wait',ok ? 'ok' : '',d.state);
}
function poolIdentity(label, hint, server = false, tint = 'accent') {
  return `<div class="pool-identity" data-tint="${tint}">${poolIcon(server ? 'server' : 'globe')}
    <div><strong>${esc(label)}</strong>${hint ? `<small>${esc(hint)}</small>` : ''}</div></div>`;
}
const domainTone = d => d.kind === 'main' ? 'accent' : d.kind === 'partner' ? 'purple' : freeDomain(d) ? 'sky' : 'neutral';
// Treat age at observation and time spent in the tab independently. A later
// render cannot make cached service information fresh again.
function poolFreshFor(read, at, now) {
  if (!read) return 0;
  const observed = at === undefined ? read.wall : string(at) ? Date.parse(at) : NaN;
  if (!Number.isFinite(observed) || observed > now.wall) return 0;
  const elapsed = Math.max(now.wall - read.wall, now.monotonic - read.monotonic);
  return Math.max(0, 180000 - elapsed - Math.max(0, read.wall - observed));
}
function poolEvidence(node, pool, read, report, reportRead, now = clock()) {
  const services = node.services;
  const heartbeat = poolFreshFor(read,services?.heartbeat_at,now);
  const recent = services?.checked_at && poolFreshFor(read,services.checked_at,now);
  const online = node.online && heartbeat && (!services || services.agent === 'online' && services.heartbeat_at);
  const offline = !node.online && poolFreshFor(read,undefined,now) && (!services || services.agent === 'offline');
  const snapshot = report?.server;
  const same = snapshot && !report.binding_error && snapshot.target === node.ip && snapshot.domain === node.domain &&
    (report.setup_node === node.id || !report.setup_node && node.configured);
  const reportTime = same && validUnixSecond(snapshot.evaluated_at) ? new Date(snapshot.evaluated_at * 1000).toISOString() : undefined;
  const fresh = same && reportTime && !snapshot.installation && poolFreshFor(reportRead,reportTime,now);
  const agent = online ? 'online' : offline ? 'offline' : 'unknown';
  const subpage = report ? fresh && snapshot.installed && snapshot.synced && snapshot.pages > 0
    : online && recent && services?.subpage === 'running';
  const caddy = report ? fresh && snapshot.installed && snapshot.https && snapshot.days > 0
    : online && recent && services?.caddy === 'running';
  const separate = pool.gateway_ip && node.ip !== pool.gateway_ip;
  return {agent, subpage:!!subpage, caddy:!!caddy, separate:!!separate,
    expires:Math.min(...[heartbeat,recent,fresh,poolFreshFor(read,undefined,now)].filter(ms => ms > 0))};
}

class Editor extends HTMLElement {
  static get observedAttributes() {
    return ['lang', 'data-project'];
  }
  t = (ru, en) => (/^en\b/i.test(this.lang || document.documentElement.lang || 'ru') ? en : ru);
  connectedCallback() {
    document.addEventListener('visibilitychange', this.refreshReadiness);
    window.addEventListener('pageshow', this.refreshReadiness);
    document.addEventListener('visibilitychange', this.refreshPoolStatus);
    window.addEventListener('pageshow', this.refreshPoolStatus);
    window.addEventListener('pagehide', this.closeAdopt);
    this.classList.add('axo-panel-editor');
    this.language = new MutationObserver(() => {
      if (!this.lang) this.translate();
    });
    this.language.observe(document.documentElement, { attributes: true, attributeFilter: ['lang'] });
    this.sync();
  }
  disconnectedCallback() {
    this.stopPreview();
    document.removeEventListener('visibilitychange', this.refreshReadiness);
    window.removeEventListener('pageshow', this.refreshReadiness);
    document.removeEventListener('visibilitychange', this.refreshPoolStatus);
    window.removeEventListener('pageshow', this.refreshPoolStatus);
    clearTimeout(this.poolTimer);
    this.stopGatewayWatch();
    window.removeEventListener('pagehide', this.closeAdopt);
    clearTimeout(this.readinessTimer);
    this.closeAdopt();
    this.closeProbe();
    this.clearBinding();
    clearTimeout(this.installTimer);
    clearTimeout(this.agentTimer);
    this.language?.disconnect();
    this.cancel?.abort();
    this.project = null;
  }
  attributeChangedCallback(key) {
    if (!this.isConnected || !this.language) return;
    if (key === 'lang') this.translate();
    else this.sync();
  }
  translate() {
    if (this.state && this.isConnected && this.project === workspace()) this.draw();
  }
  sync() {
    const current = workspace();
    const selected = !this.dataset.project || current === this.dataset.project ? current : '';
    if (this.project === selected) return;
    this.project = selected;
    this.platform = undefined;
    this.translation = undefined;
    const params = new URLSearchParams(globalThis.location?.search || '');
    const pane = ['server','agent','edit'].includes(params.get('pane')) ? params.get('pane') : '';
    void this.load(pane ? params.get('connection_id') || '' : '', '', pane === 'server',
      pane === 'server' ? params.get('node_id') || '' : '', pane, pane === 'agent' ? params.get('pool_node') || '' : '',
      pane === 'agent' && params.get('pool_add') === '1', '', domainRoute(params));
  }
  active(signal) {
    return (
      this.isConnected &&
      !signal.aborted &&
      this.cancel.signal === signal &&
      this.project === workspace() &&
      (!this.dataset?.project || this.dataset.project === this.project)
    );
  }
  async request(connection, page, save, signal) {
    const params = new URLSearchParams();
    if (connection) params.set('connection_id', connection);
    if (page) params.set('page_id', page);
    const result = await get(
      '/api/v1/subscription-page/remnawave?' + params,
      {
        method: save ? 'PUT' : 'GET',
        headers: { 'X-Axottle-Project': this.project, 'Content-Type': 'application/json' },
        signal,
        body: save ? JSON.stringify({ revision: this.data.revision, settings: this.settings }) : undefined,
      },
      save ? 50000 : 16000,
    );
    if (
      !this.active(signal) ||
      result?.project_id !== this.project ||
      (connection && result.connection_id !== connection) ||
      (page && result.page_id !== page) ||
      !(page ? validPage(result) : connection ? rows(result.pages, 'uuid') : rows(result.connections, 'id'))
    )
      throw Error();
    return result;
  }
  clear(state) {
    this.stopPreview();
    this.abortPoolRead();
    clearTimeout(this.readinessTimer);
    this.monitor = null;
    this.closeAdopt();
    this.closeProbe();
    this.clearBinding();
    clearTimeout(this.installTimer);
    this.waitForInstall = false;
    this.waitForAdoption = false;
    clearTimeout(this.agentTimer);
    this.agentRead?.abort();
    this.agentRead = null;
    this.agent = null;
    this.agentNotice = '';
    this.agentAllowed = this.agentBusy = false;
    this.pane = 'edit';
    this.subNodes = [];
    this.setupNode = '';
    this.poolEnabled = this.poolBusy = false;
    clearTimeout(this.poolTimer);
    this.stopGatewayWatch();
    this.poolReadAt = this.reportReadAt = null;
    this.openPoolSettings = false;
    this.pool = null;
    this.poolNode = this.poolTarget = this.poolDomain = this.poolPrimary = '';
    this.poolMode = this.poolError = this.poolNotice = this.poolDraft = '';
    this.cancel?.abort();
    this.cancel = new AbortController();
    this.state = state;
    this.cid = this.pid = '';
    this.connections = this.pages = [];
    this.data = this.settings = this.latest = this.server = null;
    this.partner = this.inspecting = '';
    this.results = {};
    this.note = this.serverError = this.problem = this.busy = '';
    this.dirty = this.saving = this.confirming = this.checking = this.previewing = false;
    this.app = 0;
  }
  denied() {
    this.clear('denied');
    this.draw();
  }
  async load(connection, page, serverPane = false, node = '', requestedPane = '', target = '', addDomain = false, primary = '', route = null) {
    this.clear(this.project ? 'loading' : 'empty');
    const { signal } = this.cancel;
    this.draw();
    if (!this.project) return;
    try {
      const first = await this.request('', '', false, signal);
      if (!this.active(signal)) return;
      this.connections = first.connections;
      if (!this.connections.length) return this.empty();
      this.cid = this.connections.find((c) => c.id === connection)?.id || this.connections[0].id;
      this.subNodes = Array.isArray(first.sub_nodes)
        ? first.sub_nodes.filter(n => n?.connection_id === this.cid && string(n.id) && n.id && string(n.name)) : [];
      this.agentAllowed = first.agent_connection_id === this.cid;
      this.poolEnabled = first.pool === true;
      if (route && (!this.poolEnabled || route.invalid || !connection || this.cid !== connection)) {
        this.state = 'error';
        this.pane = 'agent';
        this.poolError = !this.poolEnabled ? 'access' : route.invalid ? 'link' : 'scope';
        this.draw();
        return;
      }
      if (this.poolEnabled) {
        this.pane = requestedPane || 'server';
        this.poolNode = node;
        this.poolTarget = target;
        this.openPoolSettings = !!node;
        if (route) {
          this.poolMode = route.move ? 'move' : 'domain';
          this.poolDomain = route.domain;
        } else if (target || addDomain) this.poolMode = 'add';
        if (connection && this.cid !== connection) {
          this.state = 'error';
          this.poolError = 'scope';
          this.draw();
          return;
        }
        this.poolPrimary = primary;
        this.poolLocation();
      } else if (serverPane) {
        this.pane = 'server';
        if (connection && this.cid !== connection || node && !this.subNodes.some(n => n.id === node)) {
          this.state = 'error';
          this.serverError = 'node';
          this.draw();
          return;
        }
        this.setupNode = node;
      }
      const list = await this.request(this.cid, '', false, signal);
      if (!this.active(signal)) return;
      this.pages = list.pages;
      if (!this.pages.length) return this.empty();
      this.pid = (
        this.pages.find((p) => p.uuid === page) ||
        this.pages.find((p) => p.uuid === '00000000-0000-0000-0000-000000000000') ||
        this.pages[0]
      ).uuid;
      const data = await this.request(this.cid, this.pid, false, signal);
      if (!this.active(signal)) return;
      this.accept(data);
      this.draw();
      this.loadDelivery();
    } catch (e) {
      if (!this.active(signal)) return;
      if (rejected(e)) return this.denied();
      this.state = 'error';
      this.draw();
      this.loadDelivery();
    }
  }
  empty() {
    this.state = 'empty';
    this.draw();
    this.loadDelivery();
  }
  loadDelivery() {
    if (!this.cid) return;
    if (this.poolEnabled) void this.loadPool();
    else if (!this.agentAllowed || this.pane === 'server') void this.serverStatus();
  }
  accept(data) {
    this.state = 'ready';
    if (this.data?.revision !== data.revision) this.results = {};
    this.data = data;
    this.settings = structuredClone(data.settings);
    this.latest = null;
    this.note = this.problem = '';
    this.dirty = false;
    const platforms = Object.keys(this.settings.apps);
    if (!platforms.includes(this.platform)) this.platform = platforms.includes('ios') ? 'ios' : platforms[0];
    if (!this.settings.apps[this.platform]?.[this.app]) this.app = 0;
  }
  async confirm(...args) {
    if (this.busy || this.confirming || !this.confirmAction) return false;
    const { signal } = this.cancel;
    this.confirming = true;
    try {
      return (await this.confirmAction(...args)) && this.active(signal);
    } finally {
      if (this.cancel.signal === signal) this.confirming = false;
    }
  }
  async leave() {
    const t = this.t;
    return (
      !this.busy &&
      !this.confirming &&
      (!this.dirty ||
        this.confirm(
          t('Несохранённые изменения страницы будут потеряны.', 'Unsaved page changes will be lost.'),
          t('Сбросить', 'Discard'),
          '',
          true,
        ))
    );
  }
  async switchTo(connection, page) {
    const { signal } = this.cancel;
    if (!(await this.leave()) || !this.active(signal)) return;
    const node = this.poolEnabled ? this.poolNode : this.setupNode;
    const same = connection === this.cid;
    return this.load(connection, page, this.pane === 'server',
      same && this.pane === 'server' ? node : '', this.pane,
      same && this.poolMode === 'add' ? this.poolTarget : '', same && this.poolMode === 'add', same ? this.poolPrimary : '',
      same && this.pane === 'agent' && this.poolDomain ? {domain:this.poolDomain,move:this.poolMode === 'move'} : null);
  }
  lock(operation) {
    this.busy = operation;
    this.saving = !!operation;
    const body = this.querySelector('[data-subpage]');
    if (body) {
      body.inert = !!operation;
      body.setAttribute('aria-busy', String(!!operation || this.state === 'loading'));
    }
    const progress = this.querySelector('[data-progress]');
    if (progress)
      progress.textContent =
        operation === 'saving'
          ? this.t('Сохраняем страницу…', 'Saving page…')
          : operation === 'checking'
            ? this.t('Сверяем версию…', 'Checking version…')
            : operation === 'server'
              ? this.t('Выполняем операцию на сервере…', 'Applying server changes…')
              : '';
  }
  async save() {
    const { data, settings, t } = this;
    const { signal } = this.cancel;
    if (!this.active(signal) || this.problem || this.busy || !this.dirty || data?.deploy !== true) return;
    const error = validate(settings, data.settings, t);
    if (error) return this.notify(error, true);
    const body = JSON.stringify(settings);
    if (
      !(await this.confirm(
        t('Сохранить в Remnawave страницу «', 'Save the Remnawave page “') + data.name + t('»?', '”?'),
        t('Сохранить страницу', 'Save page'),
      ))
    )
      return;
    if (!this.active(signal) || this.busy || data !== this.data || body !== JSON.stringify(this.settings)) return;
    this.lock('saving');
    try {
      const updated = await this.request(this.cid, this.pid, true, signal);
      if (!this.active(signal)) return;
      if (!updated.deploy) {
        this.accept(updated);
        this.note = 'readOnly';
      } else if (
        !equal(normalized(settings), updated.settings) ||
        (updated.revision === data.revision && !equal(data.settings, updated.settings))
      )
        this.problem = 'unconfirmed';
      else {
        this.accept(updated);
        this.note = 'saved';
      }
    } catch (e) {
      if (!this.active(signal)) return;
      if (rejected(e)) return this.denied();
      if (e.status === 400 || e.status === 413) this.note = 'invalid';
      else this.problem = e.status === 409 ? 'conflict' : 'unconfirmed';
    } finally {
      if (this.active(signal)) {
        this.lock('');
        this.draw();
        this.querySelector('[data-feedback]')?.scrollIntoView?.({ block: 'nearest' });
      }
    }
  }
  async verify() {
    const { signal } = this.cancel;
    if (!this.active(signal) || !this.problem || this.busy) return;
    this.lock('checking');
    try {
      const latest = await this.request(this.cid, this.pid, false, signal);
      if (!this.active(signal)) return;
      this.note = '';
      if (latest.deploy !== true) {
        this.accept(latest);
        this.note = 'readOnly';
      } else if (latest.revision === this.data.revision && !equal(latest.settings, this.data.settings)) {
        throw Error();
      } else if (equal(latest.settings, normalized(this.settings))) {
        this.accept(latest);
        this.note = 'matched';
      } else if (equal(latest.settings, this.data.settings)) {
        this.data = latest;
        this.problem = '';
        this.note = 'retry';
      } else {
        this.latest = latest;
        this.problem = 'conflict';
      }
    } catch (e) {
      if (!this.active(signal)) return;
      if (rejected(e)) return this.denied();
      this.note = 'checkFailed';
      this.latest = null;
    } finally {
      if (this.active(signal)) {
        this.lock('');
        this.draw();
      }
    }
  }
  merge() {
    if (!this.latest || this.busy) return;
    const merged = rebase(this.data.settings, this.settings, this.latest.settings);
    if (!merged) return;
    this.accept(this.latest);
    this.settings = merged;
    this.dirty = !equal(this.data.settings, merged);
    this.note = 'merged';
    this.draw();
  }
  async reset() {
    const { signal } = this.cancel;
    if (!(await this.leave()) || !this.active(signal)) return;
    if (this.problem && !this.latest) return this.load(this.cid, this.pid, false, '', this.pane);
    this.accept(this.latest || this.data);
    this.draw();
  }
  changed() {
    this.querySelector('[data-alert]').hidden = true;
    this.dirty = !equal(this.data.settings, this.settings);
    this.note = '';
    const sample = this.querySelector('[data-primary-sample]');
    if (sample) sample.textContent = this.settings.brand;
    this.updatePreview();
    const save = this.querySelector('[data-save]');
    if (save) save.disabled = !this.dirty || !!this.problem;
    const reset = this.querySelector('[data-reset]');
    if (reset) reset.hidden = !this.dirty && !this.problem;
    const label = this.querySelector('[data-changes]');
    label.dataset.dirty = String(this.dirty);
    label.textContent = this.changeLabel();
    this.feedback();
  }
  changeLabel() {
    return this.data?.deploy !== true
      ? this.t('Только просмотр', 'Read only')
      : this.dirty
        ? this.t('Не сохранено', 'Unsaved')
        : this.t('Без изменений', 'Unchanged');
  }
  notify(message, error = false) {
    const out = this.querySelector('[data-alert]');
    out.hidden = false;
    out.innerHTML = `<div role="${error ? 'alert' : 'status'}" class="notice">${esc(message)}</div>`;
    out.scrollIntoView?.({ block: 'nearest' });
  }

  feedback() {
    const t = this.t;
    const out = this.querySelector('[data-feedback]');
    const labels = {
      saved: t(
        'Страница сохранена в Remnawave. Если служба загружает настройки при запуске, перезапустите её.',
        'Page saved in Remnawave. Restart the service if it loads settings at startup.',
      ),
      readOnly: t(
        'Права изменились. Открыта версия для просмотра.',
        'Permissions changed. The current version is read only.',
      ),
      retry: t(
        'На сервере исходная версия. Проверьте черновик перед повтором.',
        'The server has the original version. Review your draft before saving again.',
      ),
      merged: t(
        'Правки перенесены в новую версию. Проверьте изменения перед сохранением.',
        'Draft applied to the new version. Review it before saving.',
      ),
      matched: t('На сервере уже сохранены эти настройки.', 'The server already has these settings.'),
      invalid: t(
        'Remnawave не приняла настройки. Проверьте поля и размер страницы.',
        'Remnawave rejected the settings. Check the fields and page size.',
      ),
      checkFailed: t('Не удалось получить версию с сервера.', 'Could not load the current version.'),
    };
    const error = this.note === 'invalid' || this.note === 'checkFailed';
    let html = this.note ? `<div class="notice" role="${error ? 'alert' : 'status'}">${labels[this.note]}</div>` : '';
    if (this.problem) {
      const latest = this.latest?.settings;
      const title =
        this.problem === 'conflict'
          ? t('Страница изменилась в Remnawave', 'Page changed in Remnawave')
          : t('Результат сохранения неизвестен', 'Save result unknown');
      const merge = latest && rebase(this.data.settings, this.settings, latest);
      const keys = {
        brand: t('Сервис', 'Service'),
        support: t('Поддержка', 'Support'),
        logo: t('Логотип', 'Logo'),
        title: t('Заголовок', 'Title'),
        description: t('Описание', 'Description'),
        info: t('Сведения', 'Details'),
        guide: t('Инструкции', 'Instructions'),
        hide_link: t('Скрыть ссылку', 'Hide link'),
        show_keys: t('Показать ключи', 'Show keys'),
        apps: t('Приложения', 'Apps'),
      };
      const changes = latest
        ? Object.keys(keys)
            .filter((k) => !equal(this.data.settings[k], latest[k]))
            .map((k) => {
              const display =
                k === 'apps'
                  ? t('Изменены', 'Updated')
                  : k === 'info'
                    ? info(t)[latest[k]]
                    : k === 'guide'
                      ? guides(t)[latest[k]]
                      : typeof latest[k] === 'boolean'
                        ? latest[k]
                          ? t('Да', 'Yes')
                          : t('Нет', 'No')
                        : latest[k];
              return `<div><small>${keys[k]}</small><p>${esc(display || '—')}</p></div>`;
            })
            .join('')
        : '';
      html += `<div class="stack notice" role="alert"><strong>${title}</strong>
        ${latest ? `<div class="compare stack"><b>${t('Изменения на сервере', 'Changes on the server')}</b>${changes}</div>` : ''}
        <p>${
          merge
            ? t(
                'Ваши правки заменят эти же поля на сервере после сохранения. Остальные изменения сохранятся.',
                'Your edits will replace the same fields when saved. Other server changes will be kept.',
              )
            : latest
              ? t(
                  'Приложения изменены с обеих сторон. Скопируйте нужные правки перед сбросом и загрузкой новой версии.',
                  'Apps changed on both sides. Copy your edits before discarding the draft and loading the new version.',
                )
              : t(
                  'Черновик сохранён в форме. Сверьте его с версией на сервере.',
                  'Your draft remains in the form. Compare it with the server version.',
                )
        }</p>
        <div class="actions">
          <button type="button" data-check-version data-icon="refresh">${t('Сверить версию', 'Check version')}</button>
          ${merge ? `<button type="button" data-rebase>${t('Перенести правки', 'Apply draft')}</button>` : ''}
        </div></div>`;
    }
    out.innerHTML = html;
    out.hidden = !html;
    decoratePanel(out);
    out.querySelector('[data-check-version]')?.addEventListener('click', () => this.verify());
    out.querySelector('[data-rebase]')?.addEventListener('click', () => this.merge());
  }
  draw() {
    this.stopPreview();
    this.closeAdopt();
    this.closeProbe();
    const { state, t, data, settings: d } = this;
    const opened = new Set([...this.querySelectorAll('details[open]')].map((el) => el.dataset.block));
    const message =
      this.poolError === 'access' ? t('Для выбора ноды нужны права управления пулом выдачи.', 'Choosing a node requires access to the delivery pool.')
      : state === 'error'
        ? t(
            'Не удалось загрузить страницу. Проверьте подключение Remnawave.',
            'Could not load the page. Check your Remnawave connection.',
          )
        : state === 'denied'
          ? t('Нет доступа к странице подписок.', 'Subscription page access denied.')
          : state === 'loading'
            ? t('Загружаем настройки…', 'Loading settings…')
            : !this.project
              ? t('Выберите проект в панели.', 'Select a project in the panel.')
              : !this.connections.length
                ? t('Добавьте подключение в разделе Remnawave.', 'Add a connection in Remnawave.')
                : t('В этом подключении нет страниц подписок.', 'This connection has no subscription pages.');
    this.innerHTML = `<style>${panelStyle}</style><div role="status" data-progress></div>
      <div class="stack" data-subpage="${state}" data-pane="${this.pane}" ${this.poolEnabled ? 'data-with-pool' : ''}>
        ${this.closest('[data-editor-page]') ? '' : `<h1 class="legacy-name">${t('Выдача подписок', 'Subscription delivery')}</h1>`}
        ${this.cid ? `<div class="agent-tabs" role="group" aria-label="${t('Выдача подписок', 'Subscription delivery')}">
          <button type="button" id="delivery-servers" data-pane-button="server">${poolIcon('server')}${t('Серверы выдачи','Delivery servers')}</button>
          ${this.agentAllowed || this.poolEnabled ? `<button type="button" id="delivery-domains" data-pane-button="agent">${poolIcon('globe')}${t('Агенты и домены','Agents and domains')}</button>` : ''}
          <button type="button" id="delivery-editor" data-pane-button="edit">${poolIcon('page')}${t('Редактор страницы','Page editor')}</button>
        </div>` : ''}
        <section class="stack toolbar">
          <div class="row"><div class="sub-heading">
            <h2>Remnawave</h2>
            ${data ? `<span class="pill" data-changes data-dirty="${this.dirty}">${this.changeLabel()}</span>` : ''}
          </div>
          <div class="actions">
            <button type="button" data-refresh data-icon="refresh" ${state === 'loading' ? 'disabled' : ''}>${t('Обновить', 'Refresh')}</button>
            ${data ? `<button type="button" data-preview data-icon="open" ${this.previewing ? 'disabled' : ''}>${t('Предпросмотр', 'Preview')}</button>` : ''}
            ${
              data?.deploy === true
                ? `<button type="button" data-save data-icon="save" data-variant="primary" ${!this.dirty || this.problem ? 'disabled' : ''}>${this.poolEnabled ? t('Сохранить страницу','Save page') : t('Сохранить', 'Save')}</button>
             <button type="button" data-reset ${this.dirty || this.problem ? '' : 'hidden'}>${t('Сбросить', 'Discard')}</button>`
                : ''
            }
          </div></div>
          ${
            this.connections.length
              ? `<div class="pickers divider">${select(
                  'connection',
                  t('Подключение', 'Connection'),
                  this.connections.map((c) => [c.id, c.name || c.id]),
                  this.cid,
                )}
            ${
              this.pages.length
                ? select(
                    'page',
                    t('Страница', 'Page'),
                    this.pages.map((p) => [p.uuid, p.name || p.uuid]),
                    this.pid,
                  )
                : ''
            }</div>`
              : ''
          }
          ${data ? '' : `<div class="notice" role="${state === 'error' || state === 'denied' ? 'alert' : 'status'}">${message}</div>`}
        </section>
        <div class="stack" data-feedback hidden></div>
        <div data-alert hidden></div>
        ${this.poolEnabled ? '<div class="stack" data-sub-pool></div>' : ''}
        ${this.agentAllowed ? this.poolEnabled
          ? `<details class="instruction" data-domain-agent hidden ${opened.has('domain-agent') ? 'open' : ''} data-block="domain-agent">
            <summary></summary><div class="stack" data-delivery-agent></div></details>`
          : '<div class="stack" data-delivery-agent></div>' : ''}
        ${!this.poolEnabled && this.subNodes?.length ? `<label class="stack" data-sub-target>${t('Сервер подписок', 'Subscription server')}
          <select data-sub-node><option value="">${t('Основная выдача', 'Main delivery')}</option>
          ${this.subNodes.map(n => `<option value="${esc(n.id)}" ${n.id === this.setupNode ? 'selected' : ''}>${esc(n.name)}</option>`).join('')}</select>
        </label>` : ''}
        ${this.cid ? this.poolEnabled
          ? `<details class="instruction" data-pool-settings data-block="pool-settings" ${opened.has('pool-settings') ? 'open' : ''}>
            <summary>${t('Настройки сервера выдачи','Delivery server settings')}</summary>
            <section class="stack" data-delivery></section></details>
            <details class="instruction" data-pool-links hidden data-block="pool-links" ${opened.has('pool-links') ? 'open' : ''}>
              <summary>${t('Проверка выдачи в браузере и Happ','Browser and Happ delivery checks')}</summary><div class="stack" data-pool-tests></div>
            </details>`
          : '<section class="stack" data-delivery></section>' : ''}
        ${data ? `<div class="page-workspace">
          ${this.form(d, opened)}
          <section class="live-preview stack" data-primary-preview>
            <div class="row"><h2>${t('Предпросмотр','Preview')}</h2><small data-primary-sample>${esc(d.brand)}</small></div>
            <div class="primary-address"></div>
            <iframe title="${t('Образец страницы','Live page sample')}" sandbox="allow-scripts" referrerpolicy="no-referrer"></iframe>
            <small data-sample-status>${t('Демонстрационные данные','Sample data')}</small>
          </section>
        </div>` : ''}
      </div>`;
    decoratePanel(this);
    this.lock(this.busy);
    this.feedback();
    this.querySelector('[data-refresh]').onclick = () => this.poolEnabled && this.pane !== 'edit'
      ? this.loadPool() : this.switchTo(this.cid, this.pid);
    this.querySelector('[data-save]')?.addEventListener('click', () => this.save());
    this.querySelector('[data-reset]')?.addEventListener('click', () => this.reset());
    this.querySelector('[data-preview]')?.addEventListener('click', () => this.preview());
    for (const key of ['connection', 'page']) {
      const input = this.querySelector(`[name="${key}"]`);
      if (input)
        input.onchange = () => {
          const value = input.value;
          input.value = key === 'connection' ? this.cid : this.pid;
          void this.switchTo(key === 'connection' ? value : this.cid, key === 'page' ? value : '');
        };
    }
    for (const button of this.querySelectorAll('[data-pane-button]')) {
      button.setAttribute('aria-pressed', String(button.dataset.paneButton === this.pane));
      button.onclick = () => {
        const pane = button.dataset.paneButton;
        if (this.poolEnabled && this.pane === pane && pane !== 'edit') this.poolGo(pane);
        else this.showPane(pane);
      };
    }
    this.renderPool();
    const domainAgent = this.querySelector('[data-domain-agent]');
    if (domainAgent) domainAgent.ontoggle = () => {
      if (!this.agentVisible()) clearTimeout(this.agentTimer);
      else if (!this.agentBusy) void this.loadAgent();
    };
    this.delivery();
    const subNode = this.querySelector('[data-sub-node]');
    if (subNode) subNode.onchange = async () => {
      const desired = subNode.value;
      subNode.value = this.setupNode;
      const { signal } = this.cancel;
      if (this.checking || this.confirming || this.binding?.loading || !await this.leave() || !this.active(signal)) return;
      const url = new URL(location.href);
      url.searchParams.set('pane', 'server');
      url.searchParams.set('connection_id', this.cid);
      if (desired) url.searchParams.set('node_id',desired);
      else url.searchParams.delete('node_id');
      history.replaceState(history.state,'',url);
      void this.load(this.cid, this.pid, true, desired);
    };
    if (this.pane === 'agent') this.renderAgent();
    if (!data) return;
    const form = this.querySelector('form');
    form.onsubmit = (e) => e.preventDefault();
    this.querySelectorAll('form input,form select,form textarea').forEach((input) => {
      const key = input.name;
      if (key === 'platform') {
        input.onchange = () => {
          this.platform = input.value;
          this.app = 0;
          this.renderApps();
          this.updatePreview();
        };
        return;
      }
      input.disabled = data.deploy !== true;
      input.oninput = () => {
        d[key] = input.type === 'checkbox' ? input.checked : input.value;
        this.changed();
      };
    });
    this.renderApps(opened);
    this.startPreview();
  }
  form(d, opened) {
    const t = this.t;
    const field = (key, label, type = 'text') =>
      `<label>${label}<input type="${type}" name="${key}" value="${esc(d[key])}" ${key === 'brand' ? 'required' : ''}></label>`;
    const title = label => `<h2>${label}</h2>`;
    const options = (choices, key) =>
      Object.hasOwn(choices, d[key])
        ? Object.entries(choices)
        : [[d[key], t('Выберите оформление', 'Choose layout')], ...Object.entries(choices)];
    const platforms = Object.keys(d.apps);
    return `<form class="primary-config" novalidate>
      <div class="stack">
        <section class="stack">${title(t('Оформление', 'Branding'))}
          ${field('brand', t('Название сервиса', 'Service name'))}
          <div data-accent></div>
          ${field('logo', t('Логотип · HTTPS', 'Logo · HTTPS'), 'url')}
          ${field('support', t('Поддержка · HTTPS', 'Support · HTTPS'), 'url')}
          <details class="metadata" data-block="meta" ${opened?.has('meta') ? 'open' : ''}>
            <summary>${t('Заголовок и описание вкладки', 'Browser title and description')}</summary>
            ${field('title', t('Заголовок вкладки', 'Browser tab title'))}
            ${field('description', t('Описание страницы', 'Page description'))}
          </details>
        </section>
        <section class="stack">${title(t('Блоки страницы', 'Page sections'))}
          ${select('info', t('Сведения о подписке', 'Subscription details'), options(info(t), 'info'), d.info)}
          ${select('guide', t('Инструкции по установке', 'Installation guides'), options(guides(t), 'guide'), d.guide)}
          ${check('hide_link', t('Скрыть кнопку получения ссылки', 'Hide the get link button'), d.hide_link)}
          ${check('show_keys', t('Показывать ключи подключения', 'Show connection keys'), d.show_keys)}
        </section>
      </div>
      <div class="stack">
        <section class="stack">${title(t('Приложения', 'Applications'))}
          ${
            platforms.length
              ? `<div class="row">${select(
                  'platform',
                  t('Платформа', 'Platform'),
                  platforms.map((os) => [os, Object.hasOwn(osNames, os) ? osNames[os] : os]),
                  this.platform,
                )}
          <span class="pill">${t('Платформы', 'Platforms')} · ${platforms.length}</span></div>`
              : ''
          }
          <div data-apps></div>
        </section>
        <section class="stack">${title(t('Инструкции и кнопки', 'Instructions and buttons'))}<div data-blocks></div></section>
      </div>
    </form>`;
  }

  renderApps(opened) {
    const t = this.t;
    const target = this.querySelector('[data-apps]');
    const apps = this.settings.apps[this.platform] || [];
    const locked = this.data.deploy !== true;
    const move = (i, delta) => `<button type="button" data-size="sm" data-index="${i}" data-step="${delta}"
      aria-label="${delta < 0 ? t('Поднять', 'Move up') : t('Опустить', 'Move down')} · ${esc(apps[i].name)}"
      ${locked || !apps[i + delta] ? 'disabled' : ''}>${delta < 0 ? '↑' : '↓'}</button>`;
    target.innerHTML = apps.length
      ? `<ol class="app-list">${apps
          .map(
            (app, i) =>
              `<li><div><div class="name"><small>${i + 1}</small><b>${esc(app.name)}</b></div>
        ${check('feature-' + i, t('Рекомендовать', 'Recommend'), app.featured)}
        <div class="actions">${move(i, -1)}${move(i, 1)}</div></div>
        ${!i ? `<small>${t('Открывается по умолчанию', 'Opens by default')}</small>` : ''}</li>`,
          )
          .join('')}</ol>`
      : `<p>${t('Нет приложений для этой платформы.', 'No applications on this platform.')}</p>`;
    decoratePanel(target);
    target.querySelectorAll('button').forEach((button) => {
      button.onclick = () => {
        if (locked || button.disabled) return;
        const i = Number(button.dataset.index),
          delta = Number(button.dataset.step),
          j = i + delta,
          active = apps[this.app];
        [apps[i], apps[j]] = [apps[j], apps[i]];
        this.app = apps.indexOf(active);
        this.renderApps(new Set([...this.querySelectorAll('details[open]')].map((el) => el.dataset.block)));
        this.changed();
        const step = apps[j + delta] ? delta : -delta;
        target.querySelector(`[data-index="${j}"][data-step="${step}"]`)?.focus();
      };
    });
    target.querySelectorAll('input').forEach((input, i) => {
      input.disabled = locked;
      input.onchange = () => {
        apps[i].featured = input.checked;
        this.changed();
      };
    });
    this.renderBlocks(opened);
  }
  renderBlocks(opened) {
    const target = this.querySelector('[data-blocks]');
    const apps = this.settings.apps[this.platform] || [],
      app = apps[this.app],
      t = this.t;
    const accent = this.querySelector('[data-accent]');
    if (accent) {
      const first = app?.blocks[0];
      accent.hidden = !first;
      accent.innerHTML = first ? `<label class="step-color"><span>${t('Цвет страницы','Page color')} · ${esc(app.name)} · ${esc(osNames[this.platform] || this.platform)}</span>
        <input type="color" value="${guideColor(first.color) || '#2568de'}" ${this.data.deploy === true ? '' : 'disabled'}></label>` : '';
      if (first) accent.querySelector('input').oninput = event => {
        first.color = event.target.value;
        this.changed();
      };
    }
    if (!app) {
      target.innerHTML = `<p>${t('Выберите платформу с приложениями.', 'Choose a platform with applications.')}</p>`;
      return;
    }
    const langs = [
      ...new Set(
        app.blocks.flatMap((b) => [b.title, b.description, ...b.buttons.map((btn) => btn.text)]).flatMap(Object.keys),
      ),
    ];
    const preferred = t('ru', 'en');
    if (!langs.includes(this.translation)) this.translation = langs.includes(preferred) ? preferred : langs[0];
    const language = this.translation;
    const edits = [];
    const field = (obj, key, label, type = 'text') => {
      if (key === undefined || !Object.hasOwn(obj, key)) return '';
      const i = edits.push({ obj, key }) - 1;
      return `<label>${label}${
        type === 'area'
          ? `<textarea data-edit="${i}" rows="4">${esc(obj[key])}</textarea>`
          : `<input type="${type}" data-edit="${i}" value="${esc(obj[key])}">`
      }</label>`;
    };
    target.innerHTML = `<div class="stack"><div class="pickers">${select(
      'app',
      t('Приложение', 'Application'),
      apps.map((a, i) => [i, a.name]),
      this.app,
    )}
      ${
        langs.length
          ? select(
              'lang',
              t('Язык инструкции', 'Guide language'),
              langs.map((lang) => [lang, lang.toUpperCase()]),
              language,
            )
          : ''
      }</div>
      ${
        app.blocks
          .map((block, i) => {
            const fields = (i ? `<label class="step-color">${t('Цвет шага','Step color')}
              <input type="color" data-edit="${edits.push({obj:block, key:'color'}) - 1}" value="${guideColor(block.color) || '#2568de'}"></label>` : '') +
              field(block.title, language, t('Заголовок', 'Heading')) +
              field(block.description, language, t('Описание', 'Description'), 'area') +
              block.buttons
                .map(
                  (button, j) =>
                    field(button.text, language, t('Кнопка ', 'Button ') + (j + 1)) +
                    (button.url
                      ? field(button, 'url', t('Ссылка для всех языков · HTTPS', 'Shared link · HTTPS'), 'url')
                      : ''),
                )
                .join('');
            return `<details class="instruction" data-block="${i}" ${opened?.has(String(i)) ? 'open' : ''}>
          <summary>${i + 1}. <span>${esc(block.title[language] || t('Инструкция', 'Instructions'))}</span></summary>
          <div class="stack">${fields || `<p>${t('Нет полей для этого языка.', 'No fields in this language.')}</p>`}</div></details>`;
          })
          .join('') || `<p>${t('Инструкции для этого приложения не заданы.', 'This app has no instructions yet.')}</p>`
      }
    </div>`;
    decoratePanel(target);
    for (const key of ['app', 'lang']) {
      const pick = target.querySelector(`[name="${key}"]`);
      if (pick)
        pick.onchange = () => {
          if (key === 'app') this.app = Number(pick.value);
          else this.translation = pick.value;
          this.renderBlocks();
          this.updatePreview();
          target.querySelector(`[name="${key}"]`)?.focus();
        };
    }
    target.querySelectorAll('[data-edit]').forEach((input) => {
      input.disabled = this.data.deploy !== true;
      const { obj, key } = edits[Number(input.dataset.edit)];
      if (input.tagName === 'TEXTAREA') input.value = obj[key];
      input.oninput = () => {
        obj[key] = input.value;
        const details = input.closest('details');
        if (obj === app.blocks[details.dataset.block].title)
          details.querySelector('summary span').textContent = input.value || t('Инструкция', 'Instructions');
        this.changed();
      };
    });
  }
  async preview() {
    const { data, t } = this;
    const { signal } = this.cancel;
    if (this.busy || this.previewing || !data || !this.active(signal)) return;
    this.previewing = true;
    this.querySelector('[data-preview]').disabled = true;
    const closed = new AbortController();
    let dialog;
    try {
      dialog = document.createElement('dialog');
      dialog.className = 'preview';
      dialog.setAttribute('aria-label', t('Предпросмотр «Горизонта»', 'Horizon preview'));
      dialog.innerHTML = `<div class="row"><div><h2>${t('Горизонт', 'Horizon')}</h2>
        <small>${t('Демонстрационные данные', 'Sample data')} · ${esc(data.name)}</small></div>
        <div class="actions"><button type="button" data-width aria-pressed="false">${t('Телефон', 'Phone')}</button>
        <button type="button" data-close>${t('Закрыть', 'Close')}</button></div></div>
        <iframe title="${t('Предпросмотр страницы подписки', 'Subscription page preview')}" sandbox="allow-scripts" referrerpolicy="no-referrer"></iframe>`;
      const mobile = dialog.querySelector('[data-width]');
      mobile.onclick = () => {
        const active = dialog.classList.toggle('mobile');
        mobile.setAttribute('aria-pressed', String(active));
        mobile.textContent = active ? t('На всю ширину', 'Full width') : t('Телефон', 'Phone');
      };
      dialog.querySelector('[data-close]').onclick = () => dialog.close();
      dialog.onclose = () => {
        closed.abort();
        dialog.remove();
      };
      decoratePanel(dialog);
      this.append(dialog);
      dialog.showModal();
      await showSample(dialog.querySelector('iframe'), AbortSignal.any([signal, closed.signal]), () => {
        if (!this.active(signal) || this.data !== data || this.busy || !dialog.open) throw Error();
        return this.sample(false);
      });
      this.querySelector('[data-alert]').hidden = true;
    } catch {
      dialog?.remove();
      if (!closed.signal.aborted && this.active(signal) && this.data === data)
        this.notify(t('Не удалось открыть предпросмотр. Повторите попытку.', 'Preview unavailable. Try again.'), true);
    } finally {
      if (this.active(signal)) {
        this.previewing = false;
        const button = this.querySelector('[data-preview]');
        if (button) button.disabled = false;
      }
    }
  }

  canManageServer() {
    // Managing delivery also requires the page deployment grant. An older
    // server report cannot restore a permission that the page just lost.
    return (
      this.server?.manage === true &&
      !this.server.delivery?.check_only &&
      (!this.data || this.data.deploy === true)
    );
  }
  serverReadiness(s) {
    if (this.monitor?.server !== s) this.monitor = monitorWindow(s);
    remaining(this.monitor);
    return readiness(s, this.monitor.state);
  }
  serverActions(view) {
    const s = this.server?.server;
    if (!s || !this.canManageServer() || this.waitForAdoption) return {};
    const actions = {};
    const active = s.current === s.target;
    const agentReady = !s.agent || s.agent.state === 'ready';
    if (s.agent && s.installation === 'update') return { install: agentReady };
    if (this.server.setup_node) {
      return { install: !!s.agent && agentReady && !s.installed && ['staged','failed'].includes(s.installation) };
    }
    // Rollback runs on the origin even if the target agent is unreachable.
    if (active) actions.rollback = s.origin_ready;
    if (s.installation === 'running') return actions;
    if (s.agent) {
      if (!active && (!s.installed || s.installation))
        actions.install = agentReady && ['staged', 'failed'].includes(s.installation);
    } else if (s.installed) actions.update = true;
    else if (!active) actions.install = true;
    if (!active) actions.move = (view || this.serverReadiness(s)).ready && s.origin_ready;
    return actions;
  }
  serverStatusLabel(s, view) {
    const t = this.t;
    if (s.installation === 'update') return t('Доступно обновление комплекта', 'Kit update available');
    if (s.current === s.target)
      return view.ready ? t('Выдача активна', 'Delivery active')
        : t('Выдача активна · нужна проверка', 'Delivery active · check required');
    if (s.installation === 'running') return t('Идёт установка', 'Installing');
    if (s.installation === 'failed') return t('Ошибка установки', 'Installation failed');
    if (s.installation === 'staged') {
      if (!s.agent) return t('Комплект подготовлен', 'Package staged');
      return s.agent.state === 'ready' ? t('Можно установить роль', 'Ready to install')
        : t('Установка приостановлена', 'Installation paused');
    }
    return view.ready && s.origin_ready ? t('Готов к переносу', 'Ready to switch')
      : t('Перенос приостановлен', 'Switch paused');
  }
  serverChecks(s, { role, https, sync, external }) {
    const t = this.t;
    const step = (key, state, title, value, detail = '') => `<li data-check="${key}" data-state="${state}">
      <span aria-hidden="true">${state === 'ok' ? '✓' : state === 'warn' ? '!' : '·'}</span>
      <div><small>${title}</small><strong>${value}</strong>${detail}</div></li>`;
    const blocked = s.agent && s.agent.state !== 'ready';
    const later = s.installation === 'staged' || s.installation === 'running';
    const unknown = later ? t('После установки', 'After installation') : t('Нет данных', 'No data');
    const roleLabel = {
      update: t('Доступно обновление', 'Update available'),
      staged: t('Ожидает установки', 'Awaiting install'),
      running: t('Устанавливается', 'Installing'),
      failed: t('Ошибка установки', 'Installation failed'),
    }[s.installation] || (blocked ? t('Нет отчёта агента', 'No agent report')
      : role ? t('Установлена', 'Installed') : t('Не подтверждена', 'Unconfirmed'));
    const date = validUnixSecond(s.checked) ? new Date(s.checked * 1000) : null;
    const time = date ? `<time datetime="${date.toISOString()}">${date.toLocaleString(t('ru-RU','en-GB'))}</time>` : '';
    const checkLabel = {
      ok: t('Пройдена', 'Passed'),
      failed: t('Ошибка проверки', 'Check failed'),
      stale: t('Отчёт устарел', 'Report expired'),
      future: t('Время в будущем', 'Future timestamp'),
      missing: later ? unknown : t('Нет отчёта', 'No report'),
    }[external];
    const wait = later || !role;
    const hint = external === 'future' ? t('Сверьте часы исходного сервера и Core.', 'Check the clocks on the origin and Core.')
      : external === 'stale' || (external === 'missing' && !wait)
        ? t('Дождитесь следующего отчёта с исходного сервера и нажмите «Проверить».',
            'Wait for the next report from the origin, then select Check.')
        : '';
    return `<h3>${s.current === s.target ? t('Состояние сервера', 'Server status') : t('Готовность к переносу', 'Switch readiness')}</h3>
      <ul>
        ${step('role', role ? 'ok' : later ? 'waiting' : 'warn', t('Роль на сервере', 'Server role'), roleLabel)}
        ${step('https', https ? 'ok' : wait ? 'waiting' : 'warn', t('Сертификат HTTPS', 'HTTPS certificate'),
          https ? t('Осталось ', 'Valid for ') + s.days + t(' дн.', ' days') : wait ? unknown
            : s.https && s.days === 0 ? t('Срок менее суток', 'Less than one day') : t('Проверьте HTTPS', 'Check HTTPS'))}
        ${step('sync', sync ? 'ok' : wait ? 'waiting' : 'warn', t('Синхронизация', 'Page sync'),
          sync ? t('Страниц · ', 'Pages · ') + s.pages : wait ? unknown
            : s.synced ? t('Нет страниц Remnawave', 'No Remnawave pages') : t('Нет синхронизации', 'Not synced'))}
        ${step('external', external === 'ok' ? 'ok' : external === 'missing' && wait ? 'waiting' : 'warn',
          t('Внешняя проверка', 'External check'), checkLabel, time)}
        ${step('rollback', s.origin_ready ? 'ok' : 'warn', t('Возврат на исходный сервер', 'Rollback to origin'),
          s.origin_ready ? t('Доступен', 'Available') : t('Недоступен', 'Unavailable'))}
      </ul>
      <p>${hint || t('Внешнюю проверку выполняет исходный сервер по IP сервера выдачи.',
        'The origin runs the external check directly against the delivery server IP.')}</p>`;
  }
  refreshReadiness = () => {
    clearTimeout(this.readinessTimer);
    const check = this.monitor;
    if (!check || check.server !== this.server?.server || !this.active(this.cancel.signal)) return;
    const ms = remaining(check);
    if (ms > 0) {
      this.readinessTimer = setTimeout(this.refreshReadiness, ms);
      this.readinessTimer.unref?.();
      return;
    }
    // Update only the observation and its dependent control. The editor,
    // binding form and link inspection may have unsaved user input.
    const checks = this.querySelector('[data-server-checks]');
    if (!checks || checks.dataset.monitor === check.state) return;
    const view = readiness(check.server, check.state);
    checks.dataset.monitor = check.state;
    checks.innerHTML = this.serverChecks(check.server, view);
    const status = this.querySelector('[data-server-status]');
    status.className = 'pill warn';
    status.textContent = this.serverStatusLabel(check.server, view);
    const move = this.querySelector('[data-server-action=move]');
    if (move && document.activeElement === move) this.querySelector('[data-server-action=""]')?.focus();
    move?.remove();
  };
  roleAgent({ name, state }) {
    const t = this.t;
    const [label, problem] = roleAgentStates[state](t);
    const ready = state === 'ready';
    const hint = problem || (!this.canManageServer()
      ? t('Только просмотр. Для установки роли и переноса DNS нужны права владельца.',
          'Read only. Installing the role and switching DNS require owner access.')
      : '');
    return `<div class="role-agent" data-role-agent="${state}">
      <div class="sub-heading"><strong>${t('Агент ноды', 'Node agent')} · <bdi>${esc(name || t('Имя недоступно', 'Name unavailable'))}</bdi></strong>
        <span class="pill ${ready ? 'ok' : 'warn'}" role="status">${label}</span></div>
      ${agentSetupGuide(t)}
      ${hint ? `<p>${hint}</p>` : ''}
    </div>`;
  }
  metric(label, value, tone = '') {
    return `<div class="${tone}"><small>${esc(label)}</small><strong>${esc(value)}</strong></div>`;
  }
  report(kind) {
    const { t, metric } = this;
    if (this.inspecting === kind)
      return `<p role="status">${t('Проверяем выдачу…', 'Checking delivery…')}</p>`;
    const d = this.results[kind];
    if (d === false)
      return `<div class="notice" role="alert">${t('Не удалось подтвердить результат. Обновите список серверов и повторите проверку.', 'Could not verify the result. Refresh the server list and retry.')}</div>`;
    if (!d) return '';
    const missing = t('Нет данных', 'No data');
    const fact = (label, value, yes, no) =>
      metric(label, value === true ? yes : value === false ? no : missing, value === true ? 'ok' : 'warn');
    const a = d.settings;
    const labels = {
      html: t('HTML без подтверждения статуса', 'HTML, status unconfirmed'),
      matched: t('Статус совпал с API', 'Status matches API'),
      mismatch: t('Проверьте синхронизацию с API', 'Check API synchronization'),
      error: t('Ответ не подтверждён', 'Response unconfirmed'),
      redirect: t('Перенаправление остановлено', 'Redirect stopped'),
      headers: t('Проверьте адреса в заголовках', 'Review header URLs'),
      endpoints: t('Точки подключения', 'Connection endpoints'),
      remarks: t('Сообщение совпало', 'Message matches'),
      placeholder: t('Заглушка, текст не подтверждён', 'Placeholder, unverified text'),
      unknown: t('Формат не распознан', 'Unrecognized format'),
    };
    const response = (source, label) => {
      if (!source) return '';
      const card = (key, caption, expected) =>
        metric(
          caption,
          Object.hasOwn(labels, source[key]) ? labels[source[key]] : missing,
          source[key] === expected ? 'ok' : 'warn',
        );
      return `<div class="stack" data-response><h3>${label}</h3><div class="delivery-info">
        ${card('browser', t('Браузер', 'Browser'), 'matched')}${card('client', 'Happ', d.status === 'ACTIVE' ? 'endpoints' : 'remarks')}
      </div></div>`;
    };
    const squad = {
      default: t('Страница по умолчанию', 'Default page'),
      linked: t('Страница привязана', 'Page linked'),
      missing: t('Сквад не найден', 'Squad not found'),
      missing_page: t('Страница удалена', 'Missing page'),
      changed: t('Привязка изменена', 'Page link changed'),
    };
    const instant = (ms) => new Date(ms).toLocaleString(t('ru-RU', 'en-GB'));
    const cert = Date.parse(d.certificate);
    const ok = Number.isSafeInteger(a.pages) && a.pages > 0;
    const sections = [
      metric('Remnawave', a.version || missing),
      metric(
        t('Страницы по API', 'Pages via API'),
        ok
          ? String(a.pages)
          : a.pages === 0
            ? t('Нет страниц', 'No pages')
            : t('Доступ не подтверждён', 'Access unconfirmed'),
        ok ? 'ok' : 'warn',
      ),
    ];
    if (d.domain)
      sections.push(
        metric(
          t('Сертификат HTTPS до', 'HTTPS certificate expires'),
          Number.isFinite(cert) ? instant(cert) : missing,
          cert > d.checked * 1000 ? 'ok' : 'warn',
        ),
      );
    if (kind === 'partner') {
      sections.push(
        fact(
          t('Шлюз', 'Gateway'),
          d.gateway,
          t('Домен подтверждён', 'Domain verified'),
          t('Нет подтверждения', 'Unverified'),
        ),
      );
      sections.push(
        metric(
          'External Squad',
          Object.hasOwn(squad, a.squad) ? squad[a.squad] : missing,
          ['default', 'linked'].includes(a.squad) ? 'ok' : 'warn',
        ),
      );
    }
    const statusLabels = {
      ACTIVE: t('Активна', 'Active'),
      EXPIRED: t('Срок истёк', 'Expired'),
      LIMITED: t('Лимит исчерпан', 'Limit reached'),
      DISABLED: t('Отключена', 'Disabled'),
    };
    const notes = [
      fact(
        t('Сообщения вместо точек', 'Show status messages'),
        a.custom,
        t('Включены', 'Enabled'),
        t('Выключены', 'Disabled'),
      ),
      ...Object.keys(remarkFields).map((status) =>
        fact(
          statusLabels[status] + ' · ' + status,
          a.remarks?.[status],
          t('Текст задан', 'Text configured'),
          t('Пустой текст', 'Empty text'),
        ),
      ),
    ];
    const verdict = deliverySummary(d, kind === 'partner', t);
    const status = statusLabels[d.status];
    return `<div class="stack delivery-report" data-inspection="${kind}">
      <div class="row"><h3>${t('Результат проверки', 'Check result')}</h3><small>${esc(instant(d.checked * 1000))}</small></div>
      <div class="delivery-verdict" data-delivery-state="${verdict.state}" role="${verdict.state === 'mismatch' ? 'alert' : 'status'}">
        ${status ? `<small>${t('Служебная подписка', 'Service subscription')} · ${status} (${esc(d.status)})${verdict.path ? ' · ' + verdict.path : ''}</small>` : ''}
        <strong>${esc(verdict.title)}</strong>
        <p>${esc(verdict.action)}</p>
      </div>
      ${response(d.direct, t('Прямая выдача', 'Direct delivery'))}
      ${response(d.public, kind === 'partner' ? t('Через шлюз', 'Via gateway') : t('По действующей ссылке', 'Current link'))}
      <details class="delivery-settings">
        <summary>${t('Настройки Remnawave и сертификат', 'Remnawave settings and certificate')}</summary>
        <div class="stack">
          <div class="delivery-info">${sections.join('')}</div>
          <h3>${t('При окончании подписки', 'When access ends')}</h3>
          ${kind === 'partner' ? `<p>${a.override ? t('Учтены настройки External Squad.', 'Includes External Squad settings.') : ['missing', 'unknown'].includes(a.squad) ? t('Показаны только общие настройки. Параметры сквада не подтверждены.', 'Global settings only. Squad settings are unconfirmed.') : t('Общие настройки Remnawave', 'Global Remnawave settings')}</p>` : ''}
          <div class="delivery-info">${notes.join('')}</div>
          ${a.custom === false ? `<p>${t('Для показа текста включите isShowCustomRemarks в Remnawave.', 'Enable isShowCustomRemarks in Remnawave to display the messages.')}</p>` : ''}
          ${!ok || typeof a.custom !== 'boolean' || !a.version ? `<p>${t('Часть данных недоступна. Проверьте права токена и версию API.', 'Some data is unavailable. Check token permissions and API version.')}</p>` : ''}
        </div>
      </details>
    </div>`;
  }
  poolButton(action, title, value = '', variant = '', disabled = false, glyph = '') {
    const icon = glyph || ({add:'plus',reload:'refresh',check:'ok',editor:'page',transfer:'server'})[action];
    return `<button type="button" data-pool-command="${action}" data-value="${esc(value)}"
      ${variant ? `data-variant="${variant}"` : ''} ${disabled ? 'disabled' : ''}>${icon ? poolIcon(icon) : ''}${esc(title)}</button>`;
  }
  poolHeader(title, subtitle, actions = '') {
    return `<div class="pool-head"><div><h2>${esc(title)}</h2>${subtitle ? `<small>${esc(subtitle)}</small>` : ''}</div>
      ${actions ? `<div class="pool-buttons">${actions}</div>` : ''}</div>`;
  }
  poolReload() {
    const label = this.t('Обновить','Refresh');
    return `<button type="button" data-pool-command="reload" data-variant="ghost" aria-label="${label}" title="${label}">${poolIcon('refresh')}</button>`;
  }
  refreshPoolStatus = () => {
    if (document.hidden) this.stopGatewayWatch(true);
    if (this.poolEnabled && !document.hidden && this.active(this.cancel.signal) && this.pool &&
        (this.pane === 'server' || this.pane === 'agent' && this.poolMode === 'domain')) {
      const expanded = this.querySelector('[data-pool-domain] .pool-extra')?.open;
      this.renderPool();
      const extra = this.querySelector('[data-pool-domain] .pool-extra');
      if (expanded && extra) extra.open = true;
    }
  };
  stopGatewayWatch(pause = false) {
    const watch = this.gatewayWatch;
    if (!watch) return;
    clearTimeout(watch.timer);
    watch.read?.abort();
    watch.read = null;
    if (!pause) this.gatewayWatch = null;
  }
  // Only watch the selected domain or SUB. A return from the background
  // must not restart the time limit or retry an installation.
  watchGateway(row) {
    const node = this.pane === 'server' && this.pool?.nodes.find(n => n.id === this.poolNode);
    const updating = node?.gateway_maintenance === 'running';
    const installing = this.pane === 'agent' && this.poolMode === 'domain' && needsGateway(row) && row.gateway_action === 'running';
    if ((!updating && !installing) || this.poolBusy || this.poolError) {
      this.stopGatewayWatch();
      return;
    }
    const scope = (updating ? [this.cid,'server',node.id,node.ip] : [this.cid,row.domain,row.node_id,row.ip]).join('/');
    if (this.gatewayWatch?.scope !== scope) {
      this.stopGatewayWatch();
      this.gatewayWatch = { scope, started:clock(), duration:180000 };
    }
    const watch = this.gatewayWatch;
    clearTimeout(watch.timer);
    const left = remaining(watch);
    if (!left || document.hidden || watch.read) return;
    watch.timer = setTimeout(() => {
      if (this.gatewayWatch !== watch || document.hidden || !this.active(this.cancel.signal)) return;
      if (!remaining(watch)) return this.renderPool();
      if (this.busy || this.checking || this.confirming || this.inspecting || this.binding || this.adoptEditor)
        return this.watchGateway(row);
      watch.read = new AbortController();
      void this.loadPool(null, watch.read);
    }, Math.min(5000,left));
    watch.timer.unref?.();
  }
  poolNodeStatus(node) {
    const current = this.poolNode === node.id ? this.server || (this.serverError ? {} : null) : null;
    const result = poolEvidence(node,this.pool,this.poolReadAt,current,this.reportReadAt);
    this.poolExpires = Math.min(this.poolExpires, result.expires);
    return result;
  }
  gatewayMaintenance(n) {
    const { t } = this;
    const phase = n.gateway_maintenance;
    if (!phase || this.data?.deploy !== true) return '';
    if (phase === 'update_agent') return poolInfo(t('Для обновления шлюза сначала обновите агент ноды.', 'Update the node agent before updating the gateway.'));
    if (phase === 'running') return poolInfo(t('Агент проверяет и обновляет шлюз…','Checking and updating the gateway…')) + this.poolButton('reload',t('Проверить','Check status'));
    const label = phase === 'rebind' ? t('Перепривязать шлюз','Rebind gateway') : t('Проверить и обновить шлюз','Check and update gateway');
    const note = phase === 'failed' ? t('Не удалось подтвердить готовность шлюза. Проверьте конфигурацию ноды.', 'Gateway readiness unconfirmed. Check the node configuration.')
      : phase === 'ready' ? t('Последняя проверка шлюза прошла успешно.', 'The last gateway check passed.') : '';
    return `<div class="pool-head"><small role="status">${note}</small>${this.poolButton('gateway_update',label,n.id)}</div>`;
  }
  poolNodeDetails(n, rows, add, back) {
    const { t } = this;
    const status = this.poolNodeStatus(n);
    const unknown = t('Нет данных','Unknown');
    const running = t('Работает','Running');
    const pending = this.checking ? t('Проверяем…','Checking…') : unknown;
    const item = (name,title,value,tone) => `<li data-service="${name}" data-tone="${tone}">
      ${poolIcon(tone === 'ok' ? 'ok' : tone === 'wait' ? 'warn' : 'unknown')}<span>${title}</span><small>${value}</small></li>`;
    const link = `<a class="pool-node-link" href="/new/nodes/${encodeURIComponent(n.id)}" target="_blank" rel="noopener noreferrer"
      title="${t('Карточка ноды','Open node')}">${esc(n.name)}${poolIcon('external')}</a>`;
    return `<section class="pool-sheet pool-card" data-pool-detail="${esc(n.id)}">
      <div class="pool-head"><div><h2>${link}</h2><small>${esc(n.ip)}</small></div>${back}</div>
      <ul class="pool-services">
        ${item('agent',t('Агент','Agent'),status.agent === 'online' ? t('На связи','Online')
          : status.agent === 'offline' ? t('Нет связи','Offline') : unknown,
          status.agent === 'online' ? 'ok' : status.agent === 'offline' ? 'wait' : 'neutral')}
        ${item('subpage','RW-Subpage',status.subpage ? running : pending,status.subpage ? 'ok' : 'neutral')}
        ${item('caddy','Caddy',status.caddy ? running : pending,status.caddy ? 'ok' : 'neutral')}
        ${item('gateway',t('Партнёрский шлюз','Partner gateway'),n.partner_gateway ? t('Настроен','Configured') : status.separate ? t('На другом сервере','On another server') : unknown,'neutral')}
      </ul>
      ${this.gatewayMaintenance(n)}
      <div class="pool-head pool-divider"><h2>${t('Домены','Domains')}</h2>${add}</div>
      ${rows.map(d => `<div class="pool-head">${poolIdentity(d.domain,d.name || this.poolUse(d),false,domainTone(d))}
        ${this.poolButton('domain',d.state === 'dns' ? t('Проверить DNS','Check DNS') : t('Открыть','Open'),d.domain)}</div>`).join('')}
      ${rows.length ? '' : `<small>${t('Пока нет привязанных доменов','No linked domains yet')}</small>`}
      ${!n.domain && !n.configured && !status.subpage ? poolInfo(t('Добавьте первый домен, чтобы перейти к установке службы выдачи.',
          'Add the first domain to continue with delivery service setup.')) : ''}
    </section>`;
  }
  poolNodeList() {
    const { t, pool: { nodes, domains }, poolNode } = this;
    const add = n => canAddDomain(n) && this.data?.deploy !== false
      ? this.poolButton('add', t('Добавить домен','Add domain'), n.id, poolNode ? 'primary' : 'subtle') : '';
    const assigned = new Map(nodes.map(n => [n.id, []]));
    const gateway = gatewayNode(this.pool);
    for (const d of domains) assigned.get(displayedNode(d,gateway))?.push(d);
    if (poolNode) {
      const n = nodes.find(n => n.id === poolNode);
      const back = this.poolButton('servers',t('К пулу','Back to pool'),'','ghost',false,'back');
      if (!n) return this.poolHeader(poolNode === '@current' ? t('Действующая выдача','Current delivery')
        : t('Нода недоступна в этом пуле','Node unavailable in this pool'), '', back);
      return this.poolNodeDetails(n,assigned.get(n.id),add(n),back);
    }
    const create = this.data?.deploy === false ? '' : `<a class="button" data-variant="primary" data-pool-create
      href="/new/nodes/?install=subscription&amp;connection_id=${encodeURIComponent(this.cid)}" target="_blank" rel="noopener noreferrer">
      ${poolIcon('plus')}${t('Добавить SUB','Add SUB')}</a>`;
    let ready = 0, online = 0, unchecked = false;
    const rows = nodes.map(n => {
      const status = this.poolNodeStatus(n);
      const connected = status.agent === 'online';
      const service = status.subpage ? t('RW-Subpage работает','RW-Subpage is running')
        : !n.domain ? t('Нужен первый домен','First domain required') : t('RW-Subpage · нет данных','RW-Subpage · unknown');
      const working = n.ready && connected && status.subpage && status.caddy;
      if (connected) online++;
      if (working) ready++;
      if (connected && n.configured && !working) unchecked = true;
      const readiness = working ? t('Службы работают','Services running')
        : connected && n.configured ? t('Откройте для проверки','Open to check services') : connected && n.ready
        ? t('Готов к настройке','Ready for setup') : t('Нужна проверка','Check required');
      return `<div class="pool-node" data-pool-node="${esc(n.id)}">
        ${poolIdentity(n.name,n.ip,true)}
        <div><span class="pool-status" data-tone="${connected ? 'ok' : 'neutral'}">${poolIcon(connected ? 'ok' : 'unknown')}
          ${connected ? t('Агент на связи','Agent online') : status.agent === 'offline' ? t('Агент не на связи','Agent offline')
            : t('Агент · нет данных','Agent · unknown')}</span><small>${service}</small></div>
        <div><strong>${t('Домены','Domains')} · ${assigned.get(n.id).length}</strong><small>${readiness}</small></div>
        <div class="pool-buttons">${add(n)}${this.poolButton('node', t('Открыть','Open'), n.id)}</div></div>`;
    }).join('');
    return `<section class="pool-sheet" data-pool-servers>
      ${this.poolHeader(t('Пул SUB','SUB pool'), (unchecked ? t('Агенты на связи','Agents online') + ' · ' + online
        : t('Готовы к работе','Ready') + ' · ' + ready) + t(' из ',' of ') + nodes.length,create)}
      ${rows || `<p>${t('В этом подключении пока нет серверов подписок. Добавьте SUB или откройте действующую выдачу.',
        'There are no subscription servers on this connection yet. Add a SUB or open current delivery.')}</p>`}
      ${!nodes.some(n => n.configured) ? `<div class="pool-head">${this.poolButton('node',
        t('Открыть действующую выдачу','Open current delivery'), '@current')}</div>` : ''}
      </section><div class="pool-info">${poolIcon('info')}<span>${t('На одной ноде могут работать несколько доменов. Каждый домен использует выбранную ноду из пула.',
        'One node can serve multiple domains. Each domain uses its selected node in the pool.')}</span>${this.poolReload()}</div>`;
  }
  poolUse(d) {
    return { main:this.t('Основной домен','Primary domain'), partner:this.t('Франшиза','Franchise'),
      legacy:this.t('Домен франшизы','Franchise domain'),
      alias:this.t('Прежние ссылки','Existing links'), draft:this.t('Черновик','Draft'),
      free:d.state === 'ready' ? this.t('Свободен','Free') : this.t('Не назначен','Unassigned') }[d.kind];
  }
  poolMoveReason(d) {
    const {t} = this;
    if (!d) return t('Домен недоступен в этом подключении.', 'This domain is not available on this connection.');
    if (this.data?.deploy === false) return t('Сменить ноду может владелец с правом управления выдачей. У вас доступ только для просмотра.',
      'An owner with delivery management access can change the node. Your access is read-only.');
    if (d.transferring) return t('Сначала завершите или отмените перенос.', 'Finish or cancel the pending transfer first.');
    if (!canMoveDomain(d)) {
      if (d.move_blocked === 'check_only') return t('Выдача работает в режиме проверки. Для переноса включите управление выдачей.', 'Delivery is in check-only mode. Enable management to move this domain.');
      if (d.move_blocked === 'squad') return t('У франшизы нет внешнего сквада. Выберите его в настройках подписки и привяжите домен.', 'Select an external squad in the franchise subscription settings and bind the domain.');
      if (d.move_blocked === 'claims') return t('Домен и сквад должны быть закреплены за одной франшизой. Проверьте привязку в «Домен и сайт».', 'The domain and squad must belong to this franchise. Check the binding under Website.');
      if (d.move_blocked === 'reserved') return t('Адрес уже зарезервирован. Проверьте основные домены нод, сайты и другие привязки.', 'This address is reserved. Check node primary domains, sites and other bindings.');
      if (d.move_blocked === 'zone') return t('Проверьте проект и подключение управляемой зоны для этого поддомена.', 'Check the managed zone project and connection for this subdomain.');
      if (d.move_blocked === 'publication') return t('В черновике указан другой домен. Проверьте действующую публикацию франшизы.', 'The draft has a different domain. Check the active publication.');
      if (liveDomain(d)) return t('Проверьте публикацию франшизы и привязки домена и внешнего сквада.', 'Check the publication and its domain and external squad assignments.');
      if (d.kind === 'draft') return t('Сменить ноду пока нельзя. Проверьте привязки и резервирование домена в настройках франшизы.',
        'Cannot change the node yet. Check domain bindings and reservations in franchise settings.');
      if (d.kind === 'free') return t('Смена ноды для этого адреса заблокирована. Проверьте, используется ли он службой выдачи или для смены основного адреса.',
        'Node changes are locked for this address. Check the delivery service and pending primary domain changes.');
      return t('Сменить ноду здесь можно только для свободного домена или неопубликованного черновика.',
        'Only free domains and unpublished drafts can change nodes here.');
    }
    if (!poolTargets(this.pool,t,d).length) return d.kind === 'draft' || liveDomain(d)
      ? t('Нет другой доступной ноды. Нужна SUB с другим IP, работающим агентом и доменом выдачи либо отдельный шлюз франшиз.',
        'There is no other available delivery server. Choose a SUB with another IP, an online agent and a delivery domain, or a separate franchise gateway.')
      : t('Нет другой доступной ноды. Добавьте SUB с другим IP или проверьте связь с агентом.',
        'No other node is available. Add a SUB with a different IP or check its agent connection.');
    return '';
  }
  poolMoveButton(d) {
    return this.poolButton('transfer',this.t('Сменить ноду','Change node'),d.domain,'subtle');
  }
  poolRemoveButton(d) {
    return this.data?.deploy !== false && canRemoveDomain(this.pool,d)
      ? this.poolButton('remove',this.t('Удалить домен','Remove domain'),d.domain,'ghost') : '';
  }
  domainOwner(d) {
    const {t}=this;
    if (['partner','legacy','draft'].includes(d.kind)) {
      const owner = d.name ? t('франшизой «','franchise “') + d.name + t('»','”') : t('франшизой','a franchise');
      return d.kind === 'draft'
        ? t('Адрес сохранён в черновике франшизы','Saved in a franchise draft') + (d.name ? ' «'+d.name+'»' : '') + '.'
        : t('Домен уже используется ','Domain already used by ') + owner + '.';
    }
    if (d.kind === 'main') return t('Это основной домен выдачи.','This is the primary delivery domain.');
    if (d.kind === 'alias') return t('Адрес сохранён для ранее выданных ссылок.','Reserved for previously issued links.');
    if (this.pool.requested_primary === d.domain) return t('Адрес выбран для перехода на основной домен.','Selected as the next primary domain.');
    return t('Домен уже в списке.','Domain already listed.');
  }
  franchiseLink(d) {
    if (!d.franchise_id && d.kind !== 'legacy') return '';
    const link = '/new/franchises/' + (d.franchise_id ? '?franchise='+encodeURIComponent(d.franchise_id)+'&section=domain' : '');
    return `<a class="button" href="${esc(link)}" target="_blank" rel="noopener noreferrer">${this.t('Открыть франшизу','Open franchise')}</a>`;
  }
  domainProtection(d) {
    const {t}=this;
    if (['partner','draft','legacy'].includes(d.kind)) {
      return `<div class="pool-owner-info"><small>${esc(this.domainOwner(d))}</small>${this.franchiseLink(d)}</div>`;
    }
    if (d.kind === 'alias') return poolInfo(t('Адрес сохранён для ранее выданных ссылок. Назначить его другому владельцу нельзя.',
      'This address is reserved for previously issued links. It cannot be reassigned.'));
    if (d.kind === 'main')
      return `<div class="pool-owner-info"><small>${t('Основной домен переносится через контроллер выдачи.','Use the delivery controller to move the primary domain.')}</small>
        ${this.poolButton('node', t('Открыть настройки выдачи','Open delivery settings'), '@current')}</div>`;
    if (this.pool.requested_primary === d.domain)
      return `<small>${esc(this.domainOwner(d))} ${t('Сменить адрес можно в редакторе страницы.', 'Change it in the page editor.')}</small>`;
    return `<small>${t('Удаление недоступно. Проверьте привязку в «Серверах выдачи».',
      'Removal unavailable. Check the assignment under Delivery servers.')}</small>`;
  }
  poolDomainList() {
    const { t, pool: { nodes, domains } } = this;
    const byId = new Map(nodes.map(n => [n.id,n]));
    const gateway = gatewayNode(this.pool);
    const title = t('Всего ','Total ') + domains.length + t(' · Свободно ',' · Free ') + domains.filter(freeDomain).length;
    const add = this.data?.deploy === false ? '' : this.poolButton('add', t('Добавить домен','Add domain'), '', 'primary');
    return `<section class="pool-sheet" data-pool-domains>
      ${this.poolHeader(t('Домены','Domains'), title, add)}
      ${domains.length ? `<div class="pool-domain pool-legend" aria-hidden="true">
        <span>${t('Домен','Domain')}</span><span>${t('Нода','Node')}</span><span>${t('Назначение','Assignment')}</span><span>${t('Статус','Status')}</span></div>` : ''}
      ${domains.map(d => {
        const node = byId.get(displayedNode(d, gateway));
        const assign = freeDomain(d) && (d.can_primary || d.can_partner);
        const movable = !d.transferring && (d.kind === 'draft' || d.kind === 'free' || liveDomain(d) && d.can_move);
        const reason = movable && this.poolMoveReason(d);
        const owner = d.name || (d.kind === 'main' && this.settings?.brand);
        return `<div class="pool-domain" data-pool-host="${esc(d.domain)}">
          ${poolIdentity(d.domain,'',false,domainTone(d))}
          <div class="pool-location"><strong>${esc(d.kind === 'legacy' && !d.transferring ? t('Вне пула','Outside pool') : node?.name || (d.node_id === 'gateway' ? t('Шлюз франшиз','Franchise gateway') : '—'))}</strong><small>${esc(d.ip || node?.ip)}</small></div>
          <div class="pool-owner">${owner ? `<strong>${esc(owner)}</strong>` : ''}<small>${this.poolUse(d)}</small></div>
          ${poolBadge(d,t)}
          <div class="pool-domain-actions">
            ${this.poolButton('domain',t('Открыть','Open'),d.domain,assign ? 'subtle' : '')}
            ${movable && !reason ? this.poolMoveButton(d) : ''}
            ${this.poolRemoveButton(d)}
          </div>
          ${reason ? `<small class="pool-move-reason">${esc(reason)}</small>` : ''}</div>`;
      }).join('')}
      ${!domains.length ? `<p>${t('Подключите домен для страницы подписок или франшизы.','Connect a domain for the subscription page or a franchise.')}</p>` : ''}
    </section>
    <div class="pool-foot">${poolIcon('server')}<span>${t('В пуле','In pool')} · ${nodes.length} SUB · ${t('Проверки DNS и HTTPS','DNS and HTTPS checks')}</span>${this.poolReload()}</div>`;
  }
  poolNodeHelp(d) {
    const {t,pool} = this;
    const blank = pool.nodes.filter(n => canAddDomain(n) && !n.domain && n.ip !== pool.gateway_ip && n.ip !== d.ip && n.id !== d.node_id);
    if (!blank.length) return poolTargets(pool,t,d).length ? '' : this.poolButton('servers',t('Серверы выдачи','Delivery servers'));
    return blank.map(n => `<div class="pool-owner-info"><small>${esc(n.name)} · ${esc(n.ip)} — ${t('сначала добавьте основной домен SUB.','add the primary SUB domain first.')}</small>
      ${this.poolButton('add',t('Добавить основной домен','Add primary domain'),n.id)}</div>`).join('');
  }
  poolDomainForm(move, back = '') {
    const { t, pool, poolTarget } = this;
    const d = move && pool.domains.find(d => d.domain === this.poolDomain);
    const eligible = poolTargets(pool,t,d);
    const servers = eligible.filter(n => n.id !== 'gateway');
    const gateway = eligible.length !== servers.length;
    const selected = poolTarget ? eligible.find(n => n.id === poolTarget) : servers.length === 1 ? servers[0] : null;
    const cancel = back || this.poolButton(move ? 'domain' : 'domains',t('Отмена','Cancel'),d?.domain);
    if (!eligible.length || poolTarget && !selected) return `<section class="pool-sheet pool-card">${this.poolHeader(
      t('Нужна доступная нода','An available node is required'), t('Проверьте состояние агента в пуле.',
        'Check the agent status in the pool.'))}<div class="pool-finish">${cancel}${this.poolButton('servers',t('К пулу','Back to pool'))}</div></section>`;
    const current = move && (pool.nodes.find(n => n.id === displayedNode(d,gatewayNode(pool)))?.name ||
      (d.node_id === 'gateway' ? t('Шлюз франшиз','Franchise gateway') : t('Вне пула','Outside pool')));
    const sub = this.connections.find(c => c.id === this.cid);
    const connection = sub?.name && sub.name.toLowerCase() !== 'remnawave' ? 'Remnawave · ' + sub.name : 'Remnawave';
    const draft = d?.kind === 'draft' || liveDomain(d);
    const targetName = n => n.name + ' · ' + n.ip;
    const needsSetup = draft && selected && !selected.partner_gateway && selected.ip !== pool.gateway_ip;
    const hint = liveDomain(d)
      ? t('Новая нода сначала получит только проверочный запрос. Франшиза, сквад и действующие ссылки сохранятся. DNS нужно будет изменить отдельно.',
          'Only the verification request will reach the new node at first. The franchise, squad and links are retained. Update DNS separately.')
      : draft
      ? t('Проверка DNS и разрешение на автопривязку сбросятся. После сохранения здесь появятся записи A и TXT для партнёра или кнопка настройки ноды.',
          'DNS verification and automatic binding consent will reset. After saving, you’ll see A and TXT records for your partner or an option to set up the node.')
      : move ? t('Подготовим новые записи DNS. После обновления записей у владельца домена запустите проверку.',
        'We will prepare new DNS records. Run the check once the domain owner updates the records.')
      : t('Сначала сохраните домен. В карточке появятся дальнейшие шаги. Проверку DNS можно запустить позже.',
        'Save the domain to see the next steps. You can check DNS later.');
    return `<section class="pool-sheet pool-card" data-pool-form="${move ? 'move':'add'}" ${back ? 'data-pool-domain="'+esc(d.domain)+'"' : ''}>
      ${back ? this.poolHeader(d.domain,[this.poolUse(d),d.name].filter(Boolean).join(' · '),back)
        : this.poolHeader(move ? t('Сменить ноду','Change node') : t('Добавить домен','Add domain'),
        move ? d.domain : connection)}
      <div class="pool-fields">${move ? poolIdentity([current,d.ip].filter(Boolean).join(' · '),t('Текущая нода','Current node'),true)
        : `<label class="binding-field">${t('Домен','Domain')}
          <input type="text" data-pool-hostname value="${esc(this.poolDraft)}" placeholder="sub.example.org" autocomplete="off" autocapitalize="off" spellcheck="false" enterkeyhint="done">
          <small data-pool-hint aria-live="polite">${t('Без https:// и пути','Without https:// or a path')}</small></label>`}
        ${!move && eligible.length === 1 && selected ? poolIdentity(targetName(selected),
          t('Выбрана автоматически','Selected automatically'),true)
          : select('pool-node',back ? t('Нода выдачи подписок','Subscription server') : gateway ? t('Сервер или шлюз','Server or gateway') : move ? t('Новая нода','New node') : t('Нода из пула','Node from pool'),
            [['',t('Выберите сервер','Choose a server')], ...eligible.map(n => [n.id,targetName(n)])],selected?.id || '')}
      </div>
      ${draft ? `<small data-pool-setup-hint ${needsSetup ? '' : 'hidden'}>${t('На выбранной ноде потребуется настроить шлюз для поддоменов.', 'The selected node requires gateway setup for subdomains.')}</small>` : ''}
      ${poolInfo(hint)}
      ${back ? this.poolNodeHelp(d) : ''}
      <div class="pool-finish">${back ? this.franchiseLink(d) : cancel}${this.poolButton(move ? 'move' : 'create', move ? t('Сменить ноду','Change node')
        : t('Добавить домен','Add domain'), selected?.id || '', 'primary', !move || !selected)}</div>
    </section>`;
  }
  gatewaySetup(d, node) {
    const { t } = this;
    const name = node?.name || d.ip;
    const action = d.gateway_action;
    const canStart = this.data?.deploy === true && canPrepareGateway(d,node);
    const timedOut = action === 'running' && !this.gatewayWatch?.started;
    let message = {
      install:t('Агент настроит выдачу для поддоменов на этой ноде. После проверки здесь появятся записи A и TXT для партнёра.',
        'The agent will set up partner subdomains on this node. After verification, the A and TXT records will appear here.'),
      failed:t('Агент не подтвердил настройку. Проверьте основную выдачу на ноде и повторите попытку. DNS пока не меняйте.',
        'The agent could not confirm setup. Check primary delivery on the node and retry. Leave DNS unchanged for now.'),
      running:timedOut ? t('Автообновление остановлено. Обновите статус, чтобы узнать результат.',
        'Automatic refresh paused. Refresh the status to see the result.')
        : t('Агент настраивает поддомены и проверяет основную выдачу. DNS пока не меняйте. Эту вкладку можно закрыть.',
          'The agent is setting up subdomains and checking primary delivery. Leave DNS unchanged for now. You can close this tab.'),
      update_agent:t('В разделе «Ноды» обновите агент на ' + name + '. Вернитесь сюда и обновите статус.',
        'Update the agent on ' + name + ' under Nodes, then return here and refresh the status.'),
      primary_required:t('Сначала настройте основной домен в разделе «Серверы выдачи» на ' + name + '. Затем обновите статус.',
        'Set up the primary domain on ' + name + ' under Delivery servers first. Then refresh the status.'),
      offline:t('Дождитесь подключения агента на ' + name + ' и обновите статус.',
        'Wait for the agent on ' + name + ' to connect, then refresh the status.'),
      conflict:t('Назначение домена или настройки ноды изменились. Обновите статус и проверьте выбранную ноду.',
        'The domain assignment or node settings changed. Refresh the status and check the selected node.'),
    }[action];
    if (!message || ['install','failed'].includes(action) && !canStart)
      message = this.data?.deploy === false
        ? t('Настройка поддоменов доступна владельцу выдачи.', 'The delivery owner can set up subdomains.')
        : t('Панель не подтвердила настройку поддоменов. Обновите статус перед изменением DNS.',
          'Subdomain setup is unconfirmed. Refresh the status before changing DNS.');
    const button = canStart
      ? this.poolButton('gateway',action === 'failed' ? t('Повторить настройку','Retry setup')
        : t('Настроить на ','Set up on ') + name,d.domain,'primary',false,'server')
      : action !== 'running' || timedOut ? this.poolButton('reload',t('Обновить статус','Refresh status'),'','',false,'refresh') : '';
    return `<div class="pool-setup" data-pool-setup aria-live="polite">${poolInfo(message)}
      ${button ? `<div class="pool-finish">${button}</div>` : ''}</div>`;
  }
  transferPanel(d,node,back) {
    const {t} = this;
    const target = [node?.name,d.ip].filter(Boolean).join(' · ');
    const source = d.previous_ip || t('Вне пула','Outside pool');
    const cancel = this.poolButton('cancel_transfer',t('Отменить перенос','Cancel transfer'),d.domain,'ghost');
    const verified = d.challenge_until && d.challenge_until * 1000 > Date.now();
    const waiting = needsGateway(d);
    if (verified) this.poolExpires = Math.min(this.poolExpires, d.challenge_until * 1000 - Date.now());
    const record = (key,host,value) => `<div><b>${key}</b><span>${esc(host)}</span><code>${esc(value)}</code></div>`;
    const step = !verified
      ? t('Сначала добавьте новую TXT-запись. Сохраните старые записи TXT и A до подтверждения.', 'Add the new TXT record first. Keep the existing TXT and A records until verified.')
      : d.state === 'https' ? t('При последней проверке TXT и адрес ноды совпали. До подтверждения HTTPS новая нода отвечает только на проверочные запросы.',
          'The last check matched TXT and the node address. Until HTTPS is verified, the new node only answers verification requests.')
      : t('Замените A на адрес новой ноды. Уберите другие A и AAAA. Сразу после обновления DNS подтвердите перенос. До подтверждения на новой ноде доступна только проверка HTTPS.',
        'Replace the A record with the new IP and remove other A and AAAA records. Confirm as soon as DNS updates. Only HTTPS verification is available on the new node until then.');
    return `<section class="pool-sheet pool-card" data-pool-domain="${esc(d.domain)}">
      ${this.poolHeader(d.domain,source+' → '+target,back)}
      ${this.domainProtection(d)}
      ${waiting ? this.gatewaySetup(d,node) : `
        <h3>${verified ? t('2. Переключение выдачи','2. Switch delivery') : t('1. Подтверждение домена','1. Verify ownership')}</h3>
        ${poolInfo(step)}
        <div class="pool-records">${record('TXT','_axottle.'+d.domain,d.txt)}
          ${verified ? record('A',d.domain,d.ip) : ''}</div>
        ${verified ? `<small>${t('Проверка разрешена до ','Verification available until ')}${esc(new Date(d.challenge_until*1000).toLocaleTimeString())}</small>` : ''}`}
      <div class="pool-finish">${cancel}
        ${waiting ? '' : this.poolButton('verify_txt', verified ? t('Обновить TXT','Recheck TXT') : t('Проверить TXT','Check TXT'),d.domain,verified ? '' : 'primary',d.state==='offline')}
        ${verified && !waiting ? this.poolButton('activate', t('Проверить и переключить','Verify and switch'),d.domain,'primary',d.state==='offline') : ''}
      </div></section>`;
  }
  poolDomainDetails(d) {
    const { t, pool } = this;
    const displayed = displayedNode(d, gatewayNode(pool));
    const node = pool.nodes.find(n => n.id === displayed && n.ip === d.ip);
    const writable = this.data?.deploy !== false;
    const moveReason = this.poolMoveReason(d);
    const back = this.poolButton('domains',t('К доменам','All domains'),'','ghost',false,'back');
    if (d.transferring) return this.transferPanel(d,node,back);
    if (unassignedFranchise(d) && !moveReason) return this.poolDomainForm(true,back);
    if (unassignedFranchise(d)) return `<section class="pool-sheet pool-card" data-pool-domain="${esc(d.domain)}">
      ${this.poolHeader(d.domain,this.poolUse(d),back)}
      ${this.domainProtection(d)}
      ${poolInfo(moveReason)}
      ${writable && canMoveDomain(d) ? this.poolNodeHelp(d) : ''}
    </section>`;
    const remove = this.poolRemoveButton(d);
    const title = [displayed === 'gateway' ? t('Шлюз франшиз','Franchise gateway') : node?.name,d.ip].filter(Boolean).join(' · ');
    const record = (key,host,value) => `<div><b>${key}</b><span>${esc(host)}</span><code>${esc(value)}</code></div>`;
    const waitingGateway = needsGateway(d);
    const records = !waitingGateway && (d.ip || d.txt) ? `<div class="pool-records">${d.ip ? record('A',d.domain,d.ip) : ''}
      ${d.txt ? record('TXT','_axottle.'+d.domain,d.txt) : ''}</div>` : '';
    const checked = d.checked_at && Date.parse(d.checked_at);
    const link = '/new/franchises/?' + new URLSearchParams({delivery_domain:d.domain,connection_id:this.cid});
    const dns = d.state === 'dns';
    const ready = !waitingGateway && d.state === 'ready';
    const setup = !waitingGateway && node && node.domain === d.domain && !node.configured && !ready;
    const openNode = setup && writable ? this.poolButton('node',t('Настроить выдачу','Set up delivery'),node.id) : '';
    const stale = staleDomainCheck(d);
    const tlsCheck = d.kind === 'main' || d.kind === 'partner' || d.kind === 'free' && d.ip !== pool.gateway_ip && !node?.partner_gateway;
    const checkLabel = stale ? t('Повторить проверку','Check again')
      : tlsCheck ? t('Проверить DNS и HTTPS','Check DNS and HTTPS') : t('Проверить DNS','Check DNS');
    const check = writable && d.ip && !waitingGateway
      ? this.poolButton('check',checkLabel,d.domain,ready ? '' : 'primary') : '';
    const message = writable && (d.kind === 'draft' || d.kind === 'free') && d.txt && !ready && (dns || d.state === 'unknown')
      ? t('Передайте партнёру обе записи A и TXT вместе с именами. Когда он добавит их в DNS, запустите проверку здесь.',
        'Send both the A and TXT records, including their names, to the partner. Check them here once the partner adds them to DNS.')
      : {
      gateway: t('Шлюз партнёров работает на другом сервере. Подготовьте шлюз на выбранной ноде перед назначением.',
        'The partner gateway runs on another server. Prepare the gateway on this node before assignment.'),
      dns: t('Эти записи добавляет владелец домена. Доступ к его DNS-панели не нужен.',
        'The domain owner adds these records. You do not need access to their DNS panel.'),
      https: t('Сертификат HTTPS пока не подтверждён. Проверьте настройку службы на ноде.',
        'HTTPS is not verified yet. Check the service setup on the node.'),
      offline: t('Проверьте связь с агентом выбранной ноды.', 'Check the connection to the node agent.'),
      unknown: stale ? '' : t('Результата проверки пока нет.', 'No check result yet.'),
    }[d.state];
    const verifiedTLS = ready && (d.kind === 'main' || d.kind === 'partner' || primaryDomain(d));
    const assign = writable && freeDomain(d) && (d.can_primary || d.can_partner);
    const editor = writable && primaryDomain(d);
    const franchise = writable && freeDomain(d) && d.can_partner;
    return `<section class="pool-sheet pool-card" data-pool-domain="${esc(d.domain)}">
      ${this.poolHeader(d.domain,[title,d.name || this.poolUse(d)].filter(Boolean).join(' · '),back)}
      <div class="pool-head"><div class="pool-tags">
        ${ready ? poolTag(t('DNS подтверждён','DNS verified'),'ok','ok',d.state) : poolBadge(d,t)}
        ${verifiedTLS ? poolTag(t('HTTPS готов','HTTPS verified'),'ok','lock') : ''}
        ${ready && node && this.poolNodeStatus(node).agent === 'online' ? poolTag(t('Агент на связи','Agent online'),'ok') : ''}
        ${dns ? `<small>${d.txt ? t('Проверка прав на домен','Domain ownership check') : t('Проверка адреса','Address check')}</small>` : ''}
      </div>${moveReason ? '' : this.poolMoveButton(d)}</div>
      ${Number.isFinite(checked) ? `<small>${t('Последняя проверка','Last checked')} · <time datetime="${esc(d.checked_at)}">${esc(new Date(checked).toLocaleString(t('ru','en')))}</time></small>` : ''}
      ${ready && records ? `<details class="pool-extra"><summary>${t('Записи DNS','DNS records')}</summary>${records}</details>` : records}
      ${waitingGateway ? this.gatewaySetup(d,node) : message ? poolInfo(message) : ''}
      ${moveReason && !waitingGateway && (d.kind === 'draft' || d.kind === 'free' || liveDomain(d)) ? poolInfo(moveReason) : ''}
      ${assign ? `<h3>${t('Кому назначить этот домен?','Who should use this domain?')}</h3>` : ''}
      ${freeDomain(d) && d.can_partner && !verifiedTLS ? `<small>${t('Выберите этот домен в редакторе франшизы. Сертификат HTTPS будет выпущен при привязке.',
        'Select this domain in the franchise editor. The HTTPS certificate will be issued when binding.')}</small>` : ''}
      ${ready && d.kind === 'free' && !assign ? poolInfo(t('Проверка пройдена. Назначение пока недоступно.',
        'Check passed. Assignment is not available yet.')) : ''}
      ${editor || franchise ? `<div class="pool-buttons">
        ${editor ? this.poolButton('editor',t('Основной странице','Main page'),d.domain,'primary') : ''}
        ${franchise ? `<a class="button" href="${esc(link)}" target="_blank" rel="noopener noreferrer">${poolIcon('users')}${t('Франшизе','Franchise')}</a>` : ''}
      </div>` : ''}
      ${!remove && (writable || d.kind === 'alias') ? this.domainProtection(d) : ''}
      ${remove || check || openNode ? `<div class="pool-finish">${remove}${openNode}${check}</div>` : ''}
    </section>`;
  }
  // The form and preview outlive pool refreshes. Only an opaque-origin
  // frame created for this page can receive a new in-memory sample.
  stopPreview() {
    clearTimeout(this.previewTimer);
    this.previewController?.abort();
    this.previewController = this.samplePort = null;
  }
  sample(live = true) {
    return {settings:this.settings, platform:this.platform || '', app:this.app, language:this.translation, live};
  }
  async startPreview() {
    if (this.pane !== 'edit') return this.stopPreview();
    const frame = this.querySelector('[data-primary-preview] iframe');
    if (!frame || this.previewController) return;
    this.previewController = new AbortController();
    const {signal} = this.previewController;
    try {
      const port = await showSample(frame, signal, () => this.sample(), true);
      if (!signal.aborted) {
        this.samplePort = port;
        this.updatePreview();
      }
    } catch {
      if (!signal.aborted) {
        this.stopPreview();
        this.querySelector('[data-sample-status]').textContent = this.t('Не удалось загрузить образец.', 'Preview unavailable.');
      }
    }
  }
  updatePreview() {
    clearTimeout(this.previewTimer);
    if (this.samplePort) this.previewTimer = setTimeout(() => this.samplePort?.postMessage(this.sample()), 150);
  }
  poolEditor() {
    const { t, pool: { nodes, domains } } = this;
    const active = domains.find(d => d.kind === 'main');
    const pending = this.pool.requested_primary;
    const choices = domains.filter(d => primaryDomain(d) && d.domain !== pending);
    const candidate = choices.find(d => d.domain === this.poolPrimary);
    const selected = candidate || active;
    const node = selected && nodes.find(n => n.id === selected.node_id);
    const title = t('Основной домен выдачи','Primary delivery domain');
    const label = active?.domain || t('Домен не назначен','No domain assigned');
    const options = [[active?.domain || '',label], ...choices.map(d => [d.domain,d.domain])];
    const canWrite = this.data?.deploy !== false;
    const changing = !!candidate && canWrite;
    const domainStatus = selected?.state === 'ready'
      ? t('DNS и HTTPS подтверждены', 'DNS and HTTPS verified')
      : selected?.state === 'offline' ? t('Нет связи', 'Offline')
      : selected ? t('Требуется проверка', 'Check required') : '';
    return `<section class="domain-settings" data-pool-editor>
      <div class="domain-picker">
        <div><h2>${t('Домен выдачи','Delivery domain')}</h2><small>${t('Сейчас','Current')} · ${esc(label)}</small></div>
        ${select('pool-primary',title,options,selected?.domain || '', !choices.length || !canWrite)}
        ${selected ? `<div class="primary-node">${poolIcon('server')}<span>${esc([node?.name, domainStatus].filter(Boolean).join(' · '))}</span></div>` : ''}
        <div class="actions">
          ${canWrite ? this.poolButton('add',t('Добавить домен','Add domain')) : ''}
          ${changing ? this.poolButton('primary',t('Подготовить смену','Prepare change'),candidate.domain,'primary') : ''}
        </div>
      </div>
      ${pending ? `<div class="primary-notice" role="status" data-pool-requested>${poolIcon('info')}<span>${t('Подготовлена смена на ','Change prepared for ')}<strong>${esc(pending)}</strong>.
          ${t('Настройте SUB_PUBLIC_DOMAIN в Remnawave и подключите адрес к контроллеру. Текущие ссылки не изменены.',
            'Set SUB_PUBLIC_DOMAIN in Remnawave and connect the address to the controller. Existing links are unchanged.')}</span>
          ${canWrite ? this.poolButton('cancel_primary',t('Отменить выбор','Cancel selection'),pending) : ''}</div>` : ''}
        ${changing ? `<div class="primary-notice" role="status">${poolIcon('info')}<span><b>${esc(label)} → ${esc(candidate.domain)}</b>
          ${t('Подготовка сохранит выбор в панели. Новые ссылки изменятся после настройки Remnawave.',
              'Preparation records your choice. New links will change once Remnawave is configured.')}</span></div>` : ''}
    </section>`;
  }
  renderPool() {
    if (!this.poolEnabled) return;
    const slot = this.querySelector('[data-sub-pool]');
    if (!slot) return;
    clearTimeout(this.poolTimer);
    this.poolExpires = Infinity;
    const { t, pool, pane, poolMode: mode } = this;
    const row = pool?.domains.find(d => d.domain === this.poolDomain);
    this.watchGateway(row);
    const detail = this.querySelector('[data-delivery]');
    if (detail) {
      detail.hidden = !this.poolServer() || !!this.poolError || this.poolBusy;
      if (!this.poolServer()) detail.innerHTML = '';
      const links = this.querySelector('[data-pool-links]');
      if (links) {
        links.hidden = detail.hidden || !links.querySelector('[data-delivery-inspect]');
        if (!this.poolServer()) {
          links.open = false;
          links.querySelector('[data-pool-tests]').innerHTML = '';
        }
      }
      const settings = this.querySelector('[data-pool-settings]');
      if (settings) {
        settings.hidden = detail.hidden;
        if (!detail.hidden && settings.dataset.node !== this.poolNode) {
          settings.dataset.node = this.poolNode;
          if (this.openPoolSettings) settings.open = true;
          this.openPoolSettings = false;
        } else if (detail.hidden && !this.poolNode) {
          settings.open = false;
          delete settings.dataset.node;
        }
      }
    }
    const messages = {
      offline:t('Не удалось загрузить пул. Повторите проверку.', 'Could not load the pool. Try again.'),
      scope:t('Подключение недоступно в этом проекте.', 'This connection is unavailable in this project.'),
      link:t('Проверьте ссылку. Нужны одно подключение и один домен.', 'Check the link. Include one connection and one domain.'),
      missing:t('Домен недоступен в этом подключении.', 'This domain is not available on this connection.'),
      changed:t('Состояние изменилось. Список обновлён. Сверьте настройки перед повтором.',
        'The state changed. Review the refreshed settings before retrying.'),
      invalid:t('Проверьте домен и выбранную ноду.', 'Check the domain and selected node.'),
      unknown:t('Результат не подтверждён. Обновите список перед повтором.',
        'Result unconfirmed. Refresh the list before trying again.'),
      remove:t('Домен удалён из списка. Записи DNS не изменились.', 'Domain removed from the list. DNS records are unchanged.'),
      duplicate:t('Домен уже в списке. Открыта его карточка.', 'Domain already listed. Showing the existing entry.'),
      taken:t('Домен не добавлен. Проверьте, свободен ли адрес и доступна ли выбранная нода.',
        'Domain was not added. Check that the address and selected node are available.'),
      add:t('Домен добавлен.','Domain added.'), move:t('Перенос подготовлен. Проверьте запись A.','Transfer prepared. Check the A record.'),
      check:t('Состояние домена обновлено.','Domain status updated.'),
    };
    if (this.poolBusy || !pool || this.poolError) {
      slot.innerHTML = this.poolError ? `<div class="notice" role="alert">${messages[this.poolError]}</div>
        ${['scope','link'].includes(this.poolError) ? '' : this.poolButton('reload',t('Обновить список','Refresh list'))}`
        : `<div class="notice" role="status">${this.busy ? t('Выполняем операцию…','Applying changes…') : t('Загружаем пул SUB…','Loading SUB pool…')}</div>`;
    } else {
      const view = pane === 'server' ? this.poolNodeList()
        : pane === 'edit' ? this.poolEditor()
        : mode === 'add' || mode === 'move' && !this.poolMoveReason(row) ? this.poolDomainForm(mode === 'move')
        : row ? this.poolDomainDetails(row) : this.poolDomainList();
      if (this.poolNotice === 'locked') messages.locked = this.poolMoveReason(row);
      if (freeDomain(row) && row.can_partner) {
        messages.check = row.can_primary ? t('Домен готов. Выберите страницу или франшизу.', 'Domain ready. Choose a page or a franchise.')
          : t('DNS подтверждён. Выберите франшизу.', 'DNS verified. Choose a franchise.');
      }
      if (row?.transferring) {
        messages.verify_txt = row.challenge_until ? t('TXT подтверждён.','TXT verified.') : t('TXT пока не найден. Проверьте имя и значение записи.','TXT not found yet. Check the name and value.');
        messages.move = t('Нода выбрана. Действующая выдача сохранена.', 'Node selected. Existing delivery is unchanged.');
        if (!row.challenge_until || row.challenge_until * 1000 <= Date.now()) {
          messages.activate = t('Время проверки истекло. Подтвердите текущую TXT-запись ещё раз.', 'Verification expired. Check the existing TXT record again.');
        } else if (row.state === 'https') {
          messages.activate = t('DNS подтверждён. Шлюз пока не подтвердил домен и сквад по HTTPS. Повторите проверку после выпуска сертификата. Если ошибка останется, проверьте журнал Caddy и связь шлюза с Core.',
            'DNS verified. The gateway has not yet confirmed the domain and squad over HTTPS. Retry after certificate issuance. If the error persists, check the Caddy log and gateway connectivity to Core.');
        } else if (row.state === 'offline') {
          messages.activate = t('Нода выдачи недоступна. Проверьте связь с агентом и повторите проверку.', 'The delivery node is offline. Check the agent connection and retry.');
        } else {
          messages.activate = t('Core пока не подтвердил DNS. Проверьте TXT и адрес ноды в A. Уберите лишние A и AAAA. После обновления DNS повторите проверку.',
            'Core could not verify DNS. Check TXT and the A record for the node. Remove extra A and AAAA records. Retry after DNS propagation.');
        }
      } else {
        messages.activate = t('Шлюз подтвердил домен и сквад. Проверьте ранее выданную ссылку.', 'The gateway confirmed the domain and squad. Check an existing link.');
        messages.cancel_transfer = t('Перенос отменён. DNS у провайдера не изменился.', 'Transfer cancelled. Provider DNS is unchanged.');
      }
      if (row?.kind === 'draft') messages.move = t('Сервер черновика сохранён. DNS не менялся.', 'Draft server saved. DNS is unchanged.');
      const verified = row?.state === 'ready' && this.poolNotice === 'check';
      slot.innerHTML = (this.poolNotice ? `<div class="notice" role="status" ${verified ? 'data-pool-verified' : ''}>${messages[this.poolNotice]}</div>` : '') + view;
    }
    if (Number.isFinite(this.poolExpires)) {
      this.poolTimer = setTimeout(this.refreshPoolStatus, Math.ceil(this.poolExpires) + 2);
      this.poolTimer.unref?.();
    }
    this.syncDomainAgent();
    decoratePanel(slot);
    const address = this.querySelector('.primary-address');
    if (address) address.textContent = slot.querySelector('[name=pool-primary]')?.value || '';
    const primary = slot.querySelector('[name=pool-primary]');
    if (primary) primary.onchange = () => {
      this.poolPrimary = primary.value;
      this.renderPool();
      slot.querySelector('[name=pool-primary]')?.focus();
    };
    const name = slot.querySelector('[data-pool-hostname]');
    const picker = slot.querySelector('[name=pool-node]');
    const submit = slot.querySelector('[data-pool-command=create],[data-pool-command=move]');
    const domain = () => name?.value.trim().toLowerCase().replace(/\.$/,'') || '';
    const target = () => picker ? picker.value : submit?.dataset.value;
    const listed = () => pool.domains.find(d => d.domain.toLowerCase() === domain());
    if (submit) {
      const targets = name ? poolTargets(pool,t) : [];
      const update = () => {
        submit.disabled = !target();
        if (!name) {
          const hint = slot.querySelector('[data-pool-setup-hint]');
          const selected = pool.nodes.find(n => n.id === target());
          if (hint) hint.hidden = !selected || selected.partner_gateway || selected.ip === pool.gateway_ip;
          return;
        }
        this.poolDraft = name.value;
        const duplicate = listed();
        const error = newDomainError(domain(),t,pool,targets.find(n => n.id === target()));
        const form = slot.querySelector('[data-pool-form=add]');
        form.toggleAttribute('data-duplicate', !!duplicate);
        form.toggleAttribute('data-invalid', !!name.value && !!error);
        if (picker) picker.disabled = !!duplicate;
        submit.disabled = !duplicate && (!!error || !target());
        submit.textContent = duplicate ? t('Открыть домен','Open domain') : t('Добавить домен','Add domain');
        name.setAttribute('aria-invalid', String(!!name.value && !!error && !duplicate));
        slot.querySelector('[data-pool-hint]').textContent = duplicate ? this.domainOwner(duplicate)
          : error || (!target() ? t('Выберите сервер выдачи.', 'Choose a delivery server.')
            : t('Без https:// и пути','Without https:// or a path'));
      };
      if (picker) picker.onchange = () => {
        this.poolTarget = picker.value;
        update();
      };
      if (name) {
        name.oninput = update;
        name.onkeydown = event => {
          if (event.key !== 'Enter' || event.isComposing || event.repeat) return;
          event.preventDefault();
          update();
          if (!submit.disabled) submit.click();
        };
      }
      update();
    }
    slot.onclick = event => {
      const button = event.target.closest('button[data-pool-command]');
      if (!button || button.disabled || !slot.contains(button) || this.pool !== pool) return;
      const { poolCommand: action, value } = button.dataset;
      switch (action) {
        case 'reload': return this.loadPool();
        case 'servers': return this.poolGo('server');
        case 'node': return this.poolGo('server','',value);
        case 'domains': return this.poolGo('agent');
        case 'domain': return this.poolGo('agent','domain',value);
        case 'editor': return this.poolGo('edit','',value);
        case 'add': return this.poolGo('agent','add',value);
        case 'transfer': return this.poolGo('agent','move',value);
        case 'create': {
          const duplicate = listed();
          return duplicate ? this.poolGo('agent','domain',duplicate.domain) : this.changePool(pool,'add',domain(),target());
        }
        case 'gateway_update': return this.changePool(pool,action,pool.nodes.find(n => n.id === value)?.domain,value);
        case 'move': return this.changePool(pool,'move',this.poolDomain,target());
        case 'remove':
        case 'cancel_transfer':
        case 'verify_txt':
        case 'activate':
        case 'gateway':
        case 'check':
        case 'primary':
        case 'cancel_primary':
          return this.changePool(pool,action,value,pool.domains.find(d => d.domain === value)?.node_id);
      }
    };
  }
  resolvePoolDomain() {
    if (!this.poolDomain || !this.pool) return;
    const row = this.pool.domains.find(d => d.domain === this.poolDomain);
    if (!row) {
      this.poolDomain = this.poolTarget = this.poolMode = '';
      this.poolNotice = 'missing';
    } else if (this.poolMode === 'move' && this.poolMoveReason(row)) {
      this.poolMode = 'domain';
      this.poolTarget = '';
      if (!['draft','free'].includes(row.kind)) this.poolNotice = 'locked';
    }
  }
  poolLocation() {
    if (!this.poolEnabled || !globalThis.location || !globalThis.history) return;
    const url = new URL(location.href);
    url.searchParams.set('pane', this.pane);
    url.searchParams.set('connection_id', this.cid);
    url.searchParams.delete('pool_node');
    url.searchParams.delete('pool_add');
    url.searchParams.delete('pool_domain');
    url.searchParams.delete('pool_move');
    url.searchParams.delete('node_id');
    if (this.pane === 'server' && this.poolNode && this.poolNode !== '@current') url.searchParams.set('node_id', this.poolNode);
    if (this.pane === 'agent' && this.poolMode === 'add' && this.poolTarget) url.searchParams.set('pool_node', this.poolTarget);
    if (this.pane === 'agent' && this.poolMode === 'add' && !this.poolTarget) url.searchParams.set('pool_add', '1');
    if (this.pane === 'agent' && this.poolDomain) {
      url.searchParams.set('pool_domain',this.poolDomain);
      if (this.poolMode === 'move') url.searchParams.set('pool_move','1');
    }
    history.replaceState(history.state, '', url);
  }
  poolServer() {
    if (!this.poolEnabled) return true;
    const n = this.pool?.nodes.find(item => item.id === this.poolNode);
    return !!this.pool && (this.poolNode === '@current' || !!n && (!!n.domain || n.configured));
  }
  abortPoolRead() {
    if (!this.poolRead) return;
    this.poolRead.abort();
    this.poolRead = null;
    this.server = this.monitor = null;
    this.checking = false;
  }
  resetPoolServer() {
    this.abortPoolRead();
    this.closeAdopt();
    this.clearBinding();
    clearTimeout(this.installTimer);
    clearTimeout(this.readinessTimer);
    this.server = this.monitor = null;
    this.setupNode = this.serverError = this.partner = '';
    this.waitForInstall = this.waitForAdoption = this.moved = false;
    this.results = {};
  }
  poolGo(pane, mode = '', value = '') {
    if (!this.poolEnabled || !this.active(this.cancel.signal) || this.poolBusy || this.busy ||
        this.confirming || this.checking && !this.poolRead || this.inspecting || this.binding?.loading) return;
    this.poolNotice = '';
    const refresh = pane === 'server' && !value && !!this.server && this.pool?.nodes.some(n => n.id === this.poolNode && n.services);
    if (pane === 'server') {
      this.resetPoolServer();
      this.poolNode = value;
      const node = this.pool?.nodes.find(n => n.id === value);
      this.openPoolSettings = value === '@current' || !!node && !node.configured && node.domain === this.poolDomain;
      if (node && !node.configured) this.setupNode = node.id;
    }
    this.poolMode = mode;
    this.poolDraft = '';
    this.poolDomain = ['domain','move'].includes(mode) ? value : '';
    this.poolTarget = mode === 'add' ? value : '';
    if (pane === 'edit' && value) this.poolPrimary = value;
    this.resolvePoolDomain();
    this.showPane(pane);
    if (refresh) void this.loadPool();
    const tabs = this.querySelector('.agent-tabs');
    if (tabs && tabs.getBoundingClientRect().top < 0) tabs.scrollIntoView({block:'start'});
  }
  async changePool(source, action, domain, nodeId) {
    const { t, pane, cid, poolMode, poolDomain } = this;
    const { signal } = this.cancel;
    const current = () => this.active(signal) && this.poolEnabled && this.pool === source && !!source &&
      this.pane === pane && this.cid === cid && !this.poolBusy && !this.busy && !this.confirming &&
      !this.poolError && this.data?.deploy !== false && !this.checking && !this.inspecting;
    if (!current()) return;
    const row = source.domains.find(d => d.domain === domain);
    const node = poolTargets(source,t,action === 'move' && row).find(n => n.id === nodeId);
    let question, confirm;
    if (action === 'add') {
      if (pane !== 'agent' || this.poolMode !== 'add' || row || !node || newDomainError(domain,t,source,node)) return;
    } else if (action === 'remove') {
      if (pane !== 'agent' || !(poolMode === '' || poolMode === 'domain' && poolDomain === domain) ||
          !canRemoveDomain(source,row) || row.node_id !== nodeId) return;
      question = t('Удалить ' + domain + ' из списка доменов выдачи? Записи DNS у провайдера сохранятся.',
        'Remove ' + domain + ' from the delivery domain list? DNS records at the provider will remain unchanged.');
      confirm = t('Удалить домен','Remove domain');
    } else if (['verify_txt','activate','cancel_transfer'].includes(action)) {
      if (pane !== 'agent' || poolMode !== 'domain' || poolDomain !== domain || !row?.transferring || row.node_id !== nodeId) return;
      if (action === 'activate') {
        question = t('После проверки DNS и HTTPS переключить выдачу для ','After DNS and HTTPS verification, switch delivery for ') + domain + ' → ' + row.ip + '?';
        confirm = t('Переключить','Switch');
      } else if (action === 'cancel_transfer') {
        question = t('Отменить перенос ','Cancel transfer of ') + domain + t('? Если вы изменили DNS, верните старую запись A.', '? Restore the previous A record if you changed DNS.');
        confirm = t('Отменить перенос','Cancel transfer');
      }
    } else if (action === 'check') {
      if (pane !== 'agent' || !row || row.transferring || row.kind === 'legacy' || row.node_id !== nodeId || this.poolDomain !== domain || needsGateway(row)) return;
    } else if (action === 'gateway_update') {
      const target = source.nodes.find(n => n.id === nodeId);
      if (pane !== 'server' || this.poolNode !== nodeId || this.data?.deploy !== true ||
          !target?.ready || target.domain !== domain || !['update','rebind','ready','failed'].includes(target.gateway_maintenance)) return;
      question = t('Проверить шлюз на ' + target.name + '? При необходимости агент обновит регистрацию и перезапустит только шлюз. DNS останется прежним.',
        'Check the gateway on ' + target.name + '? If needed the agent will refresh its registration and restart only the gateway. DNS will stay unchanged.');
      confirm = t('Проверить и обновить','Check and update');
    } else if (action === 'gateway') {
      if (pane !== 'agent' || this.poolMode !== 'domain' || this.poolDomain !== domain ||
          this.data?.deploy !== true || !canPrepareGateway(row,node)) return;
      question = t('Подготовить ' + node.name + ' для ' + domain + '? Штатный агент настроит выдачу для поддоменов и проверит основную выдачу. DNS не изменится.',
        'Prepare ' + node.name + ' for ' + domain + '? The node agent will set up subdomains and check primary delivery. DNS will stay unchanged.');
      confirm = t('Настроить на ','Set up on ') + node.name;
    } else if (action === 'cancel_primary') {
      if (pane !== 'edit' || !row || row.node_id !== nodeId || domain !== source.requested_primary) return;
      question = t('Отменить выбор основного домена в панели? Настройки Remnawave останутся прежними.', 'Cancel the primary domain selection in the panel? This will leave Remnawave unchanged.');
      confirm = t('Отменить выбор','Cancel selection');
    } else if (action === 'primary') {
      if (pane !== 'edit' || !primaryDomain(row) || row.node_id !== nodeId || this.poolPrimary !== domain ||
          domain === source.requested_primary) return;
      const old = source.domains.find(d => d.kind === 'main')?.domain;
      question = t('Подготовить смену основного адреса?', 'Prepare a change of primary address?') +
        ' ' + (old ? old + ' → ' : '') + domain + t('. Текущие ссылки останутся без изменений. Настройте SUB_PUBLIC_DOMAIN в Remnawave отдельно.',
          '. Current links will stay unchanged. Set SUB_PUBLIC_DOMAIN separately in Remnawave.');
      confirm = t('Подготовить смену', 'Prepare change');
    } else if (action === 'move') {
      if (pane !== 'agent' || !(poolMode === 'move' || poolMode === 'domain' && unassignedFranchise(row)) || poolDomain !== domain || !canMoveDomain(row) ||
          !node || nodeId === row.node_id) return;
      if (row.kind === 'draft') {
        question = t('Сменить ноду черновика','Change draft node for') + ' ' + domain + ' → ' + node.name + '? ' +
          t('Автопривязка будет отменена. Записи DNS останутся прежними.', 'Automatic binding will be cancelled. DNS will stay unchanged.') +
          (!node.partner_gateway && node.ip !== source.gateway_ip
            ? t(' После сохранения подготовьте ноду для поддоменов в этой карточке.', 'After saving, set up subdomains on this node here.') : '');
        confirm = t('Сменить ноду','Change node');
      } else {
        question = t('Подготовить перенос', 'Prepare transfer of') + ' ' + domain + ' → ' + node.name + '? ' +
          t('DNS останется без изменений.', 'DNS will stay unchanged.');
        confirm = t('Подготовить перенос', 'Prepare transfer');
      }
    } else return;
    if (question && (!await this.confirm(question, confirm, '', true) || !current())) return;
    if (action === 'gateway_update' && (this.poolNode !== nodeId || this.data?.deploy !== true)) return;
    if (action === 'move' && (this.poolMode !== poolMode || this.poolDomain !== poolDomain)) return;
    if (action === 'remove' && (this.poolMode !== poolMode || this.poolDomain !== poolDomain ||
        !canRemoveDomain(source,row) || row.node_id !== nodeId)) return;
    if (action === 'gateway' && (this.poolDomain !== domain || this.poolMode !== 'domain' ||
        this.data?.deploy !== true || !canPrepareGateway(row,node))) return;
    await this.loadPool({ action, domain, node_id: nodeId, revision: source.revision });
  }
  async loadPool(command, background) {
    const { cid, project, pool: previous } = this;
    const { signal } = this.cancel;
    const current = () => this.active(signal) && this.cid === cid && this.poolEnabled &&
      (!background || this.gatewayWatch?.read === background);
    if (!current() || !cid || this.poolBusy || this.busy || this.checking || this.inspecting ||
        this.confirming || this.binding || this.adoptEditor || ['scope','link'].includes(this.poolError)) return;
    const url = '/api/v1/subscription-page/server?' + new URLSearchParams({ view: 'pool', connection_id: cid });
    const headers = { 'X-Axottle-Project': project, 'Content-Type': 'application/json' };
    if (!background) {
      this.poolBusy = true;
      this.poolError = this.poolNotice = '';
      if (command) this.lock('server');
      this.renderPool();
    }
    let conflict = false;
    try {
      if (command) {
        try {
          const result = await get(url, { method:'POST', headers, signal, body:JSON.stringify(command) }, 140000, [200]);
          if (result?.ok !== true) throw Error();
        } catch (e) {
          if (e.status !== 409) throw e;
          conflict = true;
        }
        if (!current()) return;
      }
      const readAt = clock();
      const result = await get(url, {method:'GET', headers, signal:background?.signal || signal}, background ? 12000 : 40000);
      if (!current()) return;
      if (!validPool(result, project, cid)) throw Error();
      const node = result.nodes.find(n => n.id === this.poolNode);
      const old = previous?.nodes.find(n => n.id === this.poolNode);
      if (node?.configured !== old?.configured || node?.domain !== old?.domain || node?.ip !== old?.ip) this.resetPoolServer();
      this.pool = result;
      if (this.poolPrimary && !result.domains.some(d => d.domain === this.poolPrimary && primaryDomain(d))) {
        this.poolPrimary = '';
      }
      this.poolReadAt = readAt;
      this.setupNode = node && !node.configured ? node.id : '';
      if (command && !conflict) {
        const row = result.domains.find(d => d.domain === command.domain);
        this.poolNotice = command.action === 'gateway' ? '' : command.action;
        if (command.action === 'gateway_update') {
          this.poolNotice = '';
        } else if (command.action === 'cancel_primary') {
          this.poolNotice = result.requested_primary ? 'unknown' : '';
          this.poolPrimary = '';
        } else if (command.action === 'primary') {
          this.poolNotice = result.requested_primary === command.domain ? '' : 'unknown';
          this.poolPrimary = '';
        } else {
          this.poolMode = row ? 'domain' : '';
          this.poolDomain = row?.domain || '';
          this.poolTarget = '';
          this.poolDraft = '';
          if (command.action === 'remove' ? !!row : !row ||
              ['move','gateway','verify_txt','activate'].includes(command.action) && command.node_id !== row.node_id ||
              command.action === 'verify_txt' && !row.transferring ||
              command.action === 'activate' && !row.transferring && (row.kind !== 'partner' || row.state !== 'ready') ||
              command.action === 'cancel_transfer' && row.transferring)
            this.poolNotice = 'unknown';
        }
      }
      if (conflict) {
        this.poolPrimary = this.poolDomain = this.poolMode = this.poolTarget = '';
        this.poolNotice = 'changed';
        if (command.action === 'add') {
          const existing = result.domains.find(d => d.domain === command.domain);
          this.poolNotice = existing ? 'duplicate' : 'taken';
          this.poolDomain = existing?.domain || '';
          this.poolMode = existing ? 'domain' : 'add';
          this.poolTarget = !existing && poolTargets(result,this.t).some(n => n.id === command.node_id) ? command.node_id : '';
        } else if (['move','gateway','remove','activate','verify_txt','cancel_transfer'].includes(command.action)) {
          this.poolDomain = command.domain;
          this.poolMode = 'domain';
        }
      }
      this.resolvePoolDomain();
      this.poolLocation();
    } catch (e) {
      if (!current()) return;
      if (rejected(e)) return this.denied();
      if (!previous && !command && [404,405,501].includes(e.status)) {
        this.poolEnabled = this.poolBusy = false;
        if (this.poolNode && !this.subNodes.some(n => n.id === this.poolNode)) this.serverError = 'node';
        else this.setupNode = this.poolNode;
        if (this.pane === 'agent' && !this.agentAllowed) this.pane = 'server';
        this.draw();
        this.loadDelivery();
        if (this.pane === 'agent') void this.loadAgent();
        return;
      }
      this.poolError = command ? (e.status === 422 || e.status === 400 ? 'invalid' : 'unknown') : 'offline';
    } finally {
      if (current()) {
        if (background) this.gatewayWatch.read = null;
        this.poolBusy = false;
        if (command) this.lock('');
        this.renderPool();
      }
    }
    if (current() && this.pane === 'server' && !this.poolError && this.poolServer() && !this.server) void this.serverStatus();
  }
  showPane(pane) {
    if (pane !== 'server') this.abortPoolRead();
    if (pane !== 'server') this.closeAdopt();
    if (pane !== 'agent') this.closeProbe();
    if (pane !== 'server' && this.binding) this.closeBinding();
    clearTimeout(this.installTimer);
    this.pane = pane;
    const slot = this.querySelector('[data-subpage]');
    if (!slot) return;
    slot.dataset.pane = pane;
    this.startPreview();
    for (const button of slot.querySelectorAll('[data-pane-button]')) {
      button.setAttribute('aria-pressed', String(button.dataset.paneButton === pane));
    }
    if (this.poolEnabled) {
      this.renderPool();
      this.poolLocation();
    }
    if (this.agentVisible()) void this.loadAgent();
    if (pane === 'server' && this.serverError !== 'node' && (!this.server || this.waitForInstall || this.waitForAdoption) && !this.checking)
      void this.serverStatus();
  }
  // A domain's role can change after publication. Use both fields for the
  // agent request and independently verify the response before rendering.
  agentDomain() {
    if (!this.poolEnabled || this.pane !== 'agent' || this.poolMode !== 'domain' ||
        !this.agentAllowed || this.poolBusy || this.poolError) return;
    const d = this.pool?.domains.find(d => d.domain === this.poolDomain);
    if (d && !d.transferring && (d.kind === 'main' || d.kind === 'partner' || d.kind === 'draft' && d.txt)) return d;
  }
  agentMatches(row, d = this.agentDomain()) {
    if (!this.poolEnabled) return true;
    return !!d && row.domain === d.domain && row.kind === agentKind(d);
  }
  agentVisible() {
    if (!this.agentAllowed || this.pane !== 'agent') return false;
    if (!this.poolEnabled) return true;
    const panel = this.querySelector('[data-domain-agent]');
    return !!panel?.open && !panel.hidden && !!this.agentDomain();
  }
  syncDomainAgent() {
    const panel = this.querySelector('[data-domain-agent]');
    if (!panel) return;
    const d = this.agentDomain();
    const scope = d && [d.kind,d.domain,d.node_id,d.ip].join('/');
    if (!d || panel.dataset.scope && panel.dataset.scope !== scope) {
      clearTimeout(this.agentTimer);
      if (this.agentRead) {
        this.agentRead.abort();
        this.agentRead = null;
        this.agentBusy = false;
      }
      this.closeProbe();
      this.agent = null;
      this.agentNotice = '';
      panel.open = false;
      delete panel.dataset.scope;
      panel.querySelector('[data-delivery-agent]').innerHTML = '';
    }
    panel.hidden = !d;
    if (!d) return;
    panel.dataset.scope = scope;
    panel.querySelector('summary').textContent = d.kind === 'draft'
      ? this.t('Подготовка домена франшизы','Franchise domain setup')
      : d.kind === 'partner' ? this.t('Проверка ссылки и восстановление','Link check and repair')
      : this.t('Проверка служебной ссылки','Service link check');
  }
  probeControls(row, index) {
    const source = probeSource(row);
    if (!source) return '';
    const t = this.t;
    const label = {
      none: t('Не назначена', 'Not assigned'),
      file: t('Настроена в файле на Core', 'Configured in a file on Core'),
      panel: t('Назначена в панели', 'Assigned in the panel'),
    }[source];
    return `<div class="row probe-controls" data-probe-source="${source}">
      <div class="stack"><strong>${t('Служебная подписка', 'Service subscription')}</strong><small>${label}</small></div>
      ${source === 'file' ? '' : `<button type="button" data-probe-action="${source === 'panel' ? 'clear' : 'assign'}"
        data-index="${index}" ${this.agentBusy ? 'disabled' : ''}>
        ${source === 'panel' ? t('Отключить проверку ссылки', 'Disable link check') : t('Настроить проверку ссылки', 'Set up link check')}
      </button>`}
    </div>`;
  }
  closeProbe() {
    const dialog = this.probeEditor?.dialog;
    if (!dialog) return;
    this.probeEditor = null;
    dialog.querySelector('[data-probe-name]').value = '';
    if (dialog.open) dialog.close();
    dialog.remove();
  }
  canEditProbe(row, source) {
    return this.pane === 'agent' && this.agentAllowed && !this.busy && !this.agentBusy && !this.confirming &&
      this.active(this.cancel.signal) && this.agent?.includes(row) && this.agentMatches(row) && probeSource(row) === source;
  }
  openProbe(row) {
    if (this.probeEditor || !this.canEditProbe(row, 'none')) return;
    const t = this.t;
    const dialog = document.createElement('dialog');
    const title = t('Проверка ссылки', 'Subscription link check');
    const group = row.kind === 'main'
      ? t('Без внешней группы', 'No external squad')
      : t('External Squad этой франшизы', 'This partner’s External Squad');
    dialog.className = 'probe-dialog';
    dialog.setAttribute('aria-label', title);
    dialog.innerHTML = `<div class="stack">
      <div class="agent-domain"><h2>${title}</h2><small>${esc(row.domain)}</small></div>
      <p>${t('Выберите отдельный тестовый аккаунт Remnawave. Каждые 5 минут агент проверяет, что по его ссылке видят браузер и приложение.',
        'Use a dedicated Remnawave test account. Every 5 minutes the agent checks what a browser and an app receive from its link.')}</p>
      <dl>
        <div><dt>${t('Метка', 'Tag')}</dt><dd>AXOTTLE_PROBE</dd></div>
        <div><dt>${t('Лимит устройств', 'Device limit')}</dt><dd>hwidDeviceLimit = 0</dd></div>
        <div><dt>${t('Группа', 'Squad')}</dt><dd>${group}</dd></div>
      </dl>
      <label class="binding-field">${t('Логин в Remnawave', 'Remnawave username')}
        <input type="text" data-probe-name autocomplete="off" autocapitalize="off" spellcheck="false"
          pattern="[A-Za-z0-9_\\-]{1,64}" required autofocus>
        <small data-probe-help>${t('Только логин, без ссылки и пароля.', 'Username only. Leave out links and passwords.')}</small>
      </label>
      <label class="check"><input type="checkbox" data-probe-dedicated>
        ${t('Подтверждаю, что это тестовая подписка без привязки к клиентам.',
          'I confirm this test subscription is not linked to any customer.')}</label>
      <div class="notice" data-probe-stale role="alert" hidden>
        <p>${t('Не удалось сверить настройки. Обновите состояние перед назначением.',
          'Could not verify settings. Refresh the status before assigning.')}</p>
        <button type="button" data-probe-retry>${t('Обновить состояние', 'Refresh status')}</button>
      </div>
      <div class="actions">
        <button type="button" data-probe-cancel>${t('Отмена', 'Cancel')}</button>
        <button type="button" data-probe-save disabled data-variant="primary">${t('Проверить и назначить', 'Verify and assign')}</button>
      </div>
    </div>`;
    const name = dialog.querySelector('[data-probe-name]');
    const dedicated = dialog.querySelector('[data-probe-dedicated]');
    const save = dialog.querySelector('[data-probe-save]');
    const retry = dialog.querySelector('[data-probe-retry]');
    const editor = this.probeEditor = {row, dialog, connection:this.cid, stale:false, update: () => {
      retry.disabled = this.agentBusy;
      dialog.querySelector('[data-probe-stale]').hidden = !editor.stale;
      save.disabled = this.agentBusy || editor.stale || !validProbeName(name.value) || !dedicated.checked;
    }};
    retry.onclick = () => this.loadAgent();
    name.oninput = () => {
      dedicated.checked = false;
      const invalid = !!name.value && !validProbeName(name.value);
      name.setAttribute('aria-invalid', String(invalid));
      dialog.querySelector('[data-probe-help]').textContent = invalid
        ? t('Допустимы от 1 до 64 латинских букв, цифр, дефисов и подчёркиваний.',
            'Use 1–64 letters A–Z, digits, hyphens or underscores.')
        : t('Только логин, без ссылки и пароля.', 'Username only. Leave out links and passwords.');
      editor.update();
    };
    dedicated.onchange = editor.update;
    dialog.onclose = dialog.querySelector('[data-probe-cancel]').onclick = () => {
      if (this.probeEditor === editor) this.closeProbe();
    };
    save.onclick = () => this.saveProbe(editor.row, editor);
    decoratePanel(dialog);
    this.append(dialog);
    dialog.showModal();
  }
  async saveProbe(row, editor) {
    const { cid, project, t } = this;
    const { signal } = this.cancel;
    const valid = () => this.canEditProbe(row, editor ? 'none' : 'panel') && cid === this.cid && this.cancel.signal === signal;
    if (!valid()) return;
    const body = {id: row.id, version: row.version, revision: row.probe_config.revision, action: editor ? 'assign' : 'clear'};
    if (editor) {
      if (editor !== this.probeEditor || editor.row !== row || editor.connection !== cid || editor.stale || !editor.dialog.open) return;
      const username = editor.dialog.querySelector('[data-probe-name]').value;
      if (!validProbeName(username) || !editor.dialog.querySelector('[data-probe-dedicated]').checked) return;
      Object.assign(body, {username, dedicated: true});
      this.closeProbe();
    } else {
      if (this.probeEditor || !await this.confirm(row.domain + ' · ' + t(
        'Отключить проверку ссылки? Аккаунт Remnawave и сама подписка сохранятся.',
        'Disable link checks? The Remnawave account and subscription will be kept.'),
        t('Отключить проверку', 'Disable check'), '', false)) return;
      if (!valid()) return;
    }
    this.lock('server');
    this.results = {};
    this.delivery();
    const url = '/api/v1/subscription-page/server?' + new URLSearchParams({connection_id: cid, view: 'probe'});
    const headers = {'X-Axottle-Project': project, 'Content-Type': 'application/json'};
    try {
      const result = await get(url, {method: 'POST', headers, signal, body: JSON.stringify(body)}, 40000);
      if (!this.active(signal)) return;
      if (result?.ok !== true) throw Error();
    } catch (e) {
      if (!this.active(signal)) return;
      if (rejected(e)) return this.denied();
      if (e.status === 422) this.agentNotice = 'probeInvalid';
      else {
        this.agent = null;
        this.agentNotice = e.status === 409 ? 'probeChanged' : 'probeUnknown';
      }
      this.renderAgent();
      return;
    } finally {
      if (this.active(signal)) this.lock('');
    }
    await this.loadAgent('', row, body.action);
  }
  async loadAgent(action = '', row, notice = '') {
    const { cid, project, t } = this;
    const { signal } = this.cancel;
    if (!this.agentAllowed || this.agentBusy || this.busy || this.confirming || !this.active(signal) ||
        this.poolEnabled && !this.agentVisible()) return;
    if (action) {
      if (this.probeEditor || !row?.managed || !this.agent?.includes(row) || !this.agentMatches(row) ||
          (row.kind === 'draft' ? !draftActions(row).includes(action)
            : row.kind !== 'published' || action !== (row.auto ? 'disable' : 'enable'))) return;
      const question = {
        enable: t('Агент сможет вернуть исходную страницу, если привязка группы в Remnawave опустеет. Управляйте этой парой только через Axottle.', 'The agent may restore the original page if the group loses its binding. Manage this pair exclusively through Axottle.'),
        disable: t('Агент продолжит проверять домен без исправления привязки.', 'The agent will keep checking this domain without restoring its binding.'),
        prepare: t('При необходимости агент создаст страницу и группу в Remnawave, закрепит домен и проверит HTTPS. Публикация остаётся за вами.', 'The agent will create a page and squad if needed, reserve the domain and check HTTPS. Publication remains manual.'),
        schedule: t('После подтверждения записей A и TXT агент один раз попробует подготовить домен. При необходимости он создаст группу и страницу в Remnawave и проверит HTTPS. DNS и публикация останутся без изменений.',
          'Once A and TXT are confirmed, the agent will attempt domain setup once. It will create a Remnawave squad and page if needed and check HTTPS. DNS and publication will stay unchanged.'),
        cancel: t('Отменить ожидание DNS? Автоматическая подготовка этого черновика будет отключена.',
          'Stop waiting for DNS? Automatic setup will be cancelled for this draft.'),
      };
      if (!await this.confirm(row.domain + ' · ' + question[action], t('Подтвердить', 'Confirm'), '', false)) return;
      if (!this.active(signal) || this.agentBusy || this.busy || !this.agent?.includes(row) || !this.agentMatches(row)) return;
      this.lock('server');
    }
    const domain = this.agentDomain();
    const filter = domain ? {domain:domain.domain,kind:agentKind(domain)} : {};
    const url = '/api/v1/subscription-page/server?' + new URLSearchParams({connection_id:cid,view:'agent',...filter});
    const read = domain && !action ? new AbortController() : null;
    if (read) this.agentRead = read;
    const current = () => this.active(signal) && !read?.signal.aborted;
    const headers = { 'X-Axottle-Project': project, 'Content-Type': 'application/json' };
    const scoped = (v) => v?.project_id === project && v.connection_id === cid;
    this.agentBusy = true;
    this.agentNotice = '';
    this.renderAgent();
    let received = false;
    try {
      if (action) {
        const updated = await get(url, { method: 'POST', headers, signal,
          body: JSON.stringify({ action, id: row.id, version: row.version }) }, 70000);
        if (!scoped(updated) || updated.action !== action || updated.id !== row.id) throw Error();
      }
      const readSignal = read ? AbortSignal.any([signal,read.signal]) : signal;
      const result = await get(url, { method: 'GET', headers, signal:readSignal }, 12000);
      received = true;
      if (!current()) return;
      if (!scoped(result) || !Array.isArray(result.targets) || (!domain && result.targets[0]?.kind !== 'main') ||
          result.ttl !== 660 || !result.targets.every((item) =>
            ['main', 'published', 'draft'].includes(item?.kind) && string(item.domain) && string(item.id) &&
            /^[a-f0-9]{64}$/.test(item.version) && (!item.sample || Number.isSafeInteger(item.sample.checked)) &&
            ['bound','managed','scheduled','preparing','can_schedule','schedule_failed'].every(k => item[k] === undefined || typeof item[k] === 'boolean'))) throw Error();
      this.agent = result.targets;
      if (domain) {
        const matches = result.targets.filter(item => this.agentMatches(item,domain));
        this.agent = matches.length === 1 ? matches : [];
      }
      this.agentNotice = action || notice;
      if (notice && !this.agent.some(item => item.id === row.id && item.version === row.version &&
          probeSource(item) === (notice === 'assign' ? 'panel' : 'none') &&
          item.probe_config.revision !== row.probe_config.revision)) this.agentNotice = 'probeChanged';
      // The dialog lives outside the polling list. Keep the same input only
      // while the owner is editing this exact domain and configuration.
      if (this.probeEditor) {
        const old = this.probeEditor.row;
        const current = this.agent.find(item => item.id === old.id && item.kind === old.kind &&
          item.domain === old.domain && item.version === old.version && probeSource(item) === 'none' &&
          item.probe_config.revision === old.probe_config.revision);
        if (current && this.probeEditor.connection === cid) {
          this.probeEditor.row = current;
          this.probeEditor.stale = false;
        } else {
          this.closeProbe();
          this.agentNotice = 'probeChanged';
        }
      }
    } catch (e) {
      if (!current()) return;
      if (rejected(e)) return this.denied();
      if (this.probeEditor && !received && (!e.status || e.status >= 500)) this.probeEditor.stale = true;
      else this.closeProbe();
      this.agent = null;
      this.agentNotice = e.status === 409 ? 'conflict' : 'error';
    } finally {
      if (read && this.agentRead === read) this.agentRead = null;
      if (current()) {
        this.agentBusy = false;
        if (action) this.lock('');
        this.renderAgent();
        clearTimeout(this.agentTimer);
        if (this.isConnected && this.agentVisible()) {
          this.agentTimer = setTimeout(() => {
            if (this.active(signal) && this.agentVisible()) void this.loadAgent();
          }, 60000);
        }
      }
    }
  }
  renderAgent() {
    this.probeEditor?.update();
    const slot = this.querySelector('[data-delivery-agent]');
    if (!slot) return;
    const { t, metric, agentBusy: busy, agentNotice: notice } = this;
    const scoped = this.agentDomain();
    if (this.poolEnabled && !scoped) {
      slot.innerHTML = '';
      return;
    }
    const rows = this.agent || [];
    const labels = {
      linked: t('Страница подключена', 'Page linked'),
      unbound: t('Страница не привязана', 'No page assigned'),
      restored: t('Привязка восстановлена', 'Binding restored'),
      manual: t('Под управлением владельца', 'Owner managed'),
      changed: t('Привязка изменилась', 'Binding changed'),
      unavailable: t('Не удалось сверить группу', 'Could not verify squad'),
    };
    const render = (row, index) => {
      const sample = recentSample(row);
      const d = sample?.inspection;
      const draft = row.kind === 'draft';
      const partner = row.kind === 'published';
      const title = draft ? t('Черновик партнёра', 'Partner draft') : partner ? t('Домен франшизы', 'Franchise domain') : t('Основной домен', 'Main domain');
      const when = sample ? new Date(sample.checked * 1000).toLocaleString(t('ru-RU', 'en-GB')) : t('Нет свежего замера', 'No fresh check');
      let facts = '', text = '', control = '';
      if (draft) {
        if (row.ip && row.txt) {
          if (!scoped) facts = metric('A · ' + row.domain, row.ip) + metric('TXT · _axottle.' + row.domain, row.txt);
          text = row.bound ? t('Домен закреплён. Публикация доступна во «Франшизах».', 'Reserved. Publish from Franchises.') :
            sample?.dns ? t('Обе записи подтверждены. Агент может подготовить выдачу и проверить HTTPS.', 'Both DNS records confirmed. The agent can prepare delivery and check HTTPS.') :
            scoped ? '' : t('Передайте партнёру эти две записи. Доступ к его DNS не требуется. Агент проверит их автоматически.', 'Send these two records to your partner. No DNS credentials are required. The agent checks them automatically.');
        } else text = t('Подключите шлюз для партнёрских доменов на сервере выдачи.', 'Configure the partner gateway on your delivery server.');
        const actions = draftActions(row);
        let status = '', failed = false;
        if (!row.bound && row.preparing) {
          status = t('Подготовка домена выполняется', 'Domain setup in progress');
          text = t('Повторный запуск недоступен. Обновите состояние, чтобы увидеть результат.',
            'Setup cannot be started again while running. Refresh the status to see the result.');
        } else if (!row.bound && row.scheduled) {
          status = t('Ожидаем DNS', 'Waiting for DNS');
          text = t('После подтверждения A и TXT агент один раз попробует подготовить домен. Публикация остаётся за вами.',
            'Once A and TXT are confirmed, the agent will attempt setup once. Publishing is up to you.');
        } else if (!row.bound && row.schedule_failed) {
          failed = true;
          status = t('Ошибка подготовки', 'Setup failed');
          text = t('Агенту не удалось подготовить домен. Проверьте записи A и TXT и повторите подготовку вручную.',
            'The agent could not prepare the domain. Check A and TXT and retry setup manually.');
        }
        const names = {
          schedule: t('Подготовить после обновления DNS', 'Prepare after DNS updates'),
          cancel: t('Отменить ожидание', 'Cancel waiting'),
          prepare: actions.length > 1 || row.schedule_failed ? t('Проверить и подготовить сейчас', 'Check and prepare now')
            : t('Подготовить домен', 'Prepare domain'),
        };
        if (actions.length || status) control = `<div class="row divider draft-control">
          ${status ? `<span class="pill warn" role="${failed ? 'alert' : 'status'}">${status}</span>` : ''}
          ${actions.length ? `<div class="actions">${actions.map(action => `<button type="button" data-agent-action="${action}"
            data-index="${index}" ${action === 'schedule' ? 'data-variant="primary"' : ''} ${busy ? 'disabled' : ''}>${names[action]}</button>`).join('')}</div>` : ''}
        </div>`;
      } else {
        const unknown = t('Нет данных', 'No data');
        facts = metric('Remnawave', d?.settings?.version || unknown);
        if (partner) facts += metric(t('Шлюз', 'Gateway'), d?.gateway === true ? t('Подтверждён', 'Verified') : d?.gateway === false ? t('Нет подтверждения', 'Unverified') : unknown);
        if (row.managed) facts += metric(t('Группа и страница', 'Squad and page'), labels[sample?.link] || unknown);
        else facts += metric(t('Страницы', 'Pages'), d?.settings?.pages ?? unknown);
        const cert = Date.parse(d?.certificate);
        facts += metric(t('Сертификат до', 'Certificate expires'), Number.isFinite(cert) ? new Date(cert).toLocaleDateString(t('ru-RU','en-GB')) : unknown);
        if (d?.settings && (d.probe !== 'checked' || (d.public && (!partner || d.direct)))) {
          const verdict = deliverySummary(d, partner, t, probeSource(row));
          text = verdict.title + '. ' + verdict.action;
        }
        if (scoped && !sample) facts = '';
        if (row.managed) {
          const enable = !row.auto && ['linked','unbound','restored'].includes(sample?.link);
          control = `<button type="button" data-agent-action="${row.auto ? 'disable' : 'enable'}" data-index="${index}" ${busy || (!row.auto && !enable) ? 'disabled' : ''}>${row.auto ? t('Отключить восстановление', 'Disable repair') : t('Включить восстановление', 'Enable repair')}</button>`;
        }
      }
      if (row.edge_placement && (partner || draft)) {
        const placement = {
          shared: t('На сервере SUB', 'On the SUB server'),
          separate: t('На другом сервере', 'On a different server'),
          unknown: t('Нет данных', 'Unknown'),
        };
        facts += metric(t('Адрес шлюза в настройках','Configured gateway address'), placement[row.edge_placement] || placement.unknown);
      }
      return `<section class="stack agent-entry" data-agent-kind="${row.kind}">
        <div class="row">${scoped ? '' : `<div class="agent-domain"><small>${title}</small><h3>${esc(row.domain)}</h3></div>`}<span class="pill">${esc(when)}</span></div>
        ${facts ? `<div class="delivery-info">${facts}</div>` : ''}
        ${text ? `<p>${esc(text)}</p>` : ''}
        ${this.probeControls(row, index)}
        ${row.managed && partner ? `<div class="row divider"><p>${row.auto ? t('Автовосстановление включено', 'Automatic repair enabled') : t('Только наблюдение', 'Monitoring only')} · ${t('Только для пустой привязки этой страницы', 'Only for a missing binding to this page')}</p>${control}</div>` : control}
      </section>`;
    };
    const messages = {
      assign: t('Служебная подписка назначена. Результат появится после проверки агента.', 'Service subscription assigned. Results will appear after the agent checks the link.'),
      clear: t('Проверка ссылки отключена. Подписка в Remnawave сохранена.', 'Link checks disabled. The Remnawave subscription was kept.'),
      probeInvalid: t('Служебная подписка не подтверждена. Сверьте логин, метку AXOTTLE_PROBE, лимит устройств 0, группу и домен в Remnawave.',
        'Service subscription could not be verified. Check the username, AXOTTLE_PROBE tag, device limit of 0, squad and domain in Remnawave.'),
      probeChanged: t('Настройки проверки изменились. Обновите список и сверьте домен.', 'Link check settings changed. Refresh and verify the domain.'),
      probeUnknown: t('Изменение не подтверждено. Обновите состояние и проверьте назначение перед повтором.',
        'Change unconfirmed. Refresh and check the assignment before retrying.'),
      conflict: t('Состояние изменилось или домен не готов. Обновите список и сверьте DNS и настройки франшизы.', 'State changed or domain not ready. Refresh and verify DNS and franchise settings.'),
      error: t('Нет подтверждения от агента. Обновите состояние перед повтором.', 'No confirmation. Refresh before retrying.'),
      prepare: t('Домен подготовлен. Завершите публикацию во «Франшизах».', 'Domain prepared. Publish from Franchises.'),
      schedule: t('Разовая подготовка запланирована. Агент проверит записи A и TXT.', 'One-time setup scheduled. The agent will check A and TXT.'),
      cancel: t('Ожидание DNS отменено. Домен можно подготовить вручную.', 'DNS wait cancelled. You can prepare the domain manually.'),
      enable: t('Автовосстановление включено для выбранного домена.', 'Automatic repair enabled for this domain.'),
      disable: t('Агент продолжит проверки без изменений в Remnawave.', 'The agent will continue checks without making changes.'),
    };
    const status = notice ? `<div role="${rows.length && !notice.startsWith('probe') ? 'status':'alert'}" class="notice">${esc(messages[notice])}</div>` : '';
    slot.innerHTML = scoped ? `<div class="row">
        <small>${!busy && !notice && !rows.length
          ? t('Для этого домена нет отчёта агента.', 'No agent report for this domain.')
          : t('Агент проверяет домен каждые 5 минут.', 'The agent checks this domain every 5 minutes.')}</small>
        <button type="button" data-agent-refresh data-icon="refresh" ${busy ? 'disabled' : ''}>
          ${busy ? t('Обновляем…','Loading…') : t('Обновить отчёт','Refresh report')}</button>
      </div>${status}${rows.map(render).join('')}` : `<section class="stack">
       <div class="row"><h2>${t('Агент выдачи на Core','Delivery agent on Core')}</h2>
       <button type="button" data-agent-refresh data-icon="refresh" ${busy ? 'disabled' : ''}>${busy ? t('Обновляем…','Loading…') : t('Обновить состояние','Refresh status')}</button></div>
       <p>${t('Агент проверяет выдачу каждые 5 минут. Для нового поддомена сохраните черновик во «Франшизах» и выберите «Домен партнёра».','The agent checks delivery every 5 minutes. To add a subdomain, select Partner domain and save a draft in Franchises.')}</p>
       <div class="actions"><a class="button" href="/new/franchises">${t('Франшизы','Franchises')}</a>
       <a class="button" target="_blank" rel="noopener noreferrer" href="https://github.com/looksmm/AxottleV2/blob/main/docs/partner-edge.ru.md">${t('Подключить шлюз','Set up gateway')}</a></div>
       ${status}
      </section>${rows.map(render).join('')}`;
    decoratePanel(slot);
    slot.querySelector('[data-agent-refresh]').onclick = () => this.loadAgent();
    for (const button of slot.querySelectorAll('[data-agent-action]')) {
      button.onclick = () => this.loadAgent(button.dataset.agentAction, rows[Number(button.dataset.index)]);
    }
    for (const button of slot.querySelectorAll('[data-probe-action]')) {
      const row = rows[Number(button.dataset.index)];
      button.onclick = () => button.dataset.probeAction === 'assign' ? this.openProbe(row) : this.saveProbe(row);
    }
  }
  adoption() {
    const s = this.server?.server;
    const a = this.server?.adoption;
    if (!this.canManageServer() || this.setupNode || this.server.setup_node ||
        !s || s.agent || s.current !== s.target || !string(a?.name) || !a.name.trim() ||
        !['ready', 'running', 'linked', 'incomplete', 'failed', 'conflict', 'unavailable'].includes(a.state)) return null;
    return a;
  }
  adoptionIdle() {
    return !this.waitForInstall && !this.waitForAdoption && !this.checking && !this.busy &&
      !this.confirming && !this.inspecting && !this.binding;
  }
  canAdopt(a) {
    return !!a && ['ready', 'failed'].includes(a.state) && string(a.revision) && !!a.revision.trim() && this.adoptionIdle();
  }
  canVerifyAdoption(a) {
    return a?.state === 'incomplete' && a.online === true && string(a.verify_revision) &&
      /^[a-f0-9]{64}$/i.test(a.verify_revision) && this.adoptionIdle() && !this.adoptEditor;
  }
  async verifyAdoption(a) {
    const { cid, project, server } = this;
    const { signal } = this.cancel;
    const current = () => this.active(signal) && this.cid === cid && this.pane === 'server' &&
      this.server === server && this.adoption() === a;
    if (!current() || !this.canVerifyAdoption(a)) return;
    this.lock('server');
    try {
      const params = new URLSearchParams({ view: 'verify', connection_id: cid });
      const result = await get('/api/v1/subscription-page/server?' + params, {
        method: 'POST', signal, redirect: 'error',
        headers: { 'X-Axottle-Project': project, 'Content-Type': 'application/json' },
        body: JSON.stringify({ revision: a.verify_revision }),
      }, 140000, [200]);
      if (result?.ok !== true) throw Error();
    } catch (e) {
      if (!current()) return;
      if (rejected(e)) return this.denied();
      if (e.status !== 409) {
        this.server = null;
        this.serverError = 'verify';
        this.delivery();
        return;
      }
    } finally {
      if (this.active(signal)) this.lock('');
    }
    if (current()) await this.serverStatus();
  }
  adoptionPanel() {
    const a = this.adoption();
    if (!a) return '';
    const t = this.t;
    const labels = {
      ready: t('Готов к подключению', 'Ready to connect'),
      running: t('Установка агента', 'Installing agent'),
      linked: a.online === true ? t('Агент на связи', 'Agent online')
        : a.online === false ? t('Агент не на связи', 'Agent offline') : t('Нода подключена', 'Node connected'),
      incomplete: t('Ошибка итоговой проверки', 'Final check failed'),
      failed: t('Не удалось установить агент', 'Agent installation failed'),
      conflict: t('Конфликт нод', 'Node conflict'),
      unavailable: t('Подключение недоступно', 'Connection unavailable'),
    };
    const linked = a.state === 'linked';
    const card = (linked || a.state === 'incomplete' || a.state === 'failed') && string(a.node_id) && /^[a-zA-Z0-9_-]+$/.test(a.node_id);
    const warning = ['incomplete', 'failed', 'conflict', 'unavailable'].includes(a.state) || linked && a.online === false;
    const notes = {
      ready: t('Добавьте сервер в «Ноды» для мониторинга. Достаточно установить агент.',
          'Install the agent to monitor this server in Nodes.'),
      running: t('Статус обновится автоматически. Установку можно оставить в фоне.',
          'Status updates automatically. Installation can continue in the background.'),
      incomplete: this.canVerifyAdoption(a)
        ? t('Агент уже зарегистрирован. Повторите проверку без переустановки и ввода данных SSH.',
          'The agent is already registered. Retry the check without reinstalling or entering SSH credentials.')
        : t('Агент уже зарегистрирован. Откройте карточку ноды и проверьте журнал установки.',
          'The agent is already registered. Open the node to review the installation log.'),
      conflict: t('Проверьте, какая нода уже использует этот адрес или домен.',
          'Check which node already uses this address or domain.'),
      unavailable: t('Проверьте состояние выдачи и доступность установщика на панели.',
          'Check delivery status and installer availability on the panel.'),
      failed: t('Проверьте журнал установки перед повтором.', 'Check the installation log before retrying.'),
    };
    const note = string(a.message) && a.message ? t(a.message, notes[a.state]) : notes[a.state];
    return `<section class="binding" data-adoption="${a.state}">
      <div class="row"><div class="binding-title">
        <h3>${t('Нода', 'Node')} ${esc(a.name)}</h3>
        <span class="pill ${warning ? 'warn' : linked ? 'ok' : ''}" data-adopt-status role="status">${labels[a.state]}</span>
      </div>
      ${card ? `<a class="button" data-adopt-link href="/new/nodes/${encodeURIComponent(a.node_id)}" target="_blank" rel="noopener noreferrer">${t('Карточка ноды', 'Open node')}</a>` : ''}
      ${this.canVerifyAdoption(a) ? `<button type="button" data-adopt-verify data-variant="primary">${t('Повторить проверку', 'Retry check')}</button>` : ''}
      ${this.canAdopt(a) ? `<button type="button" data-adopt-open data-variant="primary">${t('Подключить ноду', 'Connect node')}</button>` : ''}</div>
      <div class="binding-title">
        ${note ? `<p>${esc(note)}</p>` : ''}
        <p>${t('Управление выдачей остаётся по SSH. DNS не меняется.', 'Delivery stays managed over SSH. DNS stays unchanged.')}</p>
      </div>
    </section>`;
  }
  closeAdopt = () => {
    const editor = this.adoptEditor;
    if (!editor) return;
    this.adoptEditor = null;
    editor.clear();
    if (editor.dialog.open) editor.dialog.close();
    editor.dialog.remove();
  };
  openAdopt() {
    const { cid, server, t } = this;
    const { signal } = this.cancel;
    const a = this.adoption();
    const current = () => this.active(signal) && this.pane === 'server' && this.cid === cid &&
      server === this.server && this.adoption() === a && this.canAdopt(a);
    if (this.adoptEditor || !current()) return;
    const dialog = document.createElement('dialog');
    const title = t('Подключить ноду', 'Connect node');
    const existing = !!a.node_id;
    dialog.className = 'adopt-dialog';
    dialog.setAttribute('data-adopt-dialog', '');
    dialog.setAttribute('aria-label', title);
    dialog.innerHTML = `<div class="stack">
      <h2>${title}</h2>
      <dl>
        <div><dt>${t('Домен подписок', 'Subscription domain')}</dt><dd>${esc(server.server.domain)}</dd></div>
        <div><dt>SSH</dt><dd>${esc(server.server.target)} · ${t('порт', 'port')} 22</dd></div>
      </dl>
      <p>${t('Сверим ключ хоста SSH с сохранённым, создадим резервную копию и установим только агент. Выдача продолжит работать по прежнему адресу. DNS и управление ролью по SSH сохранятся.',
        'We will verify the saved SSH host key, create a backup and install only the agent. Delivery will continue at its current address. DNS and role management over SSH stay unchanged.')}</p>
      <div class="adopt-fields">
        <label class="binding-field">${t('Имя ноды', 'Node name')}
          <input type="text" data-adopt-name value="${esc(a.name)}" ${existing ? 'readonly' : 'required'} autocomplete="off" spellcheck="false">
          <small>${existing ? t('Повтор для этой ноды', 'Retrying this node') : t('От 3 до 30 символов', '3 to 30 characters')}</small>
        </label>
        <label class="binding-field">${t('Пользователь SSH', 'SSH user')}
          <input type="text" data-adopt-user value="root" required autocomplete="off" autocapitalize="off" spellcheck="false">
          <small>${t('root или sudo без пароля', 'root or passwordless sudo')}</small>
        </label>
      </div>
      <label class="binding-field">${t('Способ входа', 'Sign-in method')}
        <select data-adopt-mode autocomplete="off">
          <option value="password">${t('Пароль', 'Password')}</option>
          <option value="key">${t('Закрытый ключ', 'Private key')}</option>
        </select>
      </label>
      <label class="binding-field" data-adopt-password-field>${t('Пароль SSH', 'SSH password')}
        <input type="password" data-adopt-password autocomplete="new-password" spellcheck="false">
      </label>
      <label class="binding-field" data-adopt-key-field hidden>${t('Закрытый ключ SSH', 'SSH private key')}
        <textarea data-adopt-key rows="4" autocomplete="off" autocapitalize="off" spellcheck="false"></textarea>
      </label>
      <div class="actions">
        <button type="button" data-adopt-cancel>${t('Отмена', 'Cancel')}</button>
        <button type="button" data-adopt-submit disabled data-variant="primary">${t('Установить только агент', 'Install agent only')}</button>
      </div>
    </div>`;
    const field = key => dialog.querySelector(`[data-adopt-${key}]`);
    const name = field('name'), user = field('user'), mode = field('mode');
    const password = field('password'), key = field('key'), submit = field('submit');
    const clear = () => { password.value = key.value = ''; };
    const editor = this.adoptEditor = {dialog, clear};
    const update = () => {
      const length = Array.from(name.value.trim()).length;
      const valid = mode.value === 'key' ? key.value.trim() : mode.value === 'password' && password.value;
      submit.disabled = !valid || length < 3 || length > 30 || /[\r\n\0]/.test(name.value) ||
        existing && name.value !== a.name || !/^[a-zA-Z_][a-zA-Z0-9_.-]{0,62}$/.test(user.value.trim());
    };
    mode.onchange = () => {
      clear();
      field('password-field').hidden = mode.value !== 'password';
      field('key-field').hidden = mode.value !== 'key';
      update();
    };
    name.oninput = user.oninput = password.oninput = key.oninput = update;
    dialog.onclose = field('cancel').onclick = () => {
      if (this.adoptEditor === editor) this.closeAdopt();
    };
    submit.onclick = () => {
      if (this.adoptEditor !== editor) return;
      if (!current()) return this.closeAdopt();
      update();
      if (submit.disabled) return;
      const nodeName = name.value.trim();
      const body = JSON.stringify({
        revision: a.revision, name: nodeName, ssh_user: user.value.trim(), ssh_auth_mode: mode.value,
        ssh_password: mode.value === 'password' ? password.value : '',
        ssh_private_key: mode.value === 'key' ? key.value : '',
      });
      this.closeAdopt();
      return this.startAdoption(body, nodeName);
    };
    decoratePanel(dialog);
    this.append(dialog);
    dialog.showModal();
  }
  async startAdoption(body, name) {
    const { cid, project, server, t } = this;
    const { signal } = this.cancel;
    const headers = { 'X-Axottle-Project': project, 'Content-Type': 'application/json' };
    const current = () => this.active(signal) && this.cid === cid && this.server === server;
    const options = { method: 'POST', headers, signal, redirect: 'error' };
    const params = new URLSearchParams({ view: 'adopt', connection_id: cid });
    this.lock('server');
    const showProgress = stage => {
      const message = stage === 'register' ? t('Регистрируем ноду…', 'Registering node…')
        : stage === 'check' ? t('Проверяем сервер выдачи…', 'Checking delivery server…')
        : t('Подключаемся по SSH…', 'Connecting over SSH…');
      for (const selector of ['[data-progress]', '[data-adopt-status]']) {
        const status = this.querySelector(selector);
        if (status && status.textContent !== message) status.textContent = message;
      }
    };
    try {
      // Only the first request includes SSH credentials. Follow the ticket even
      // when the login is slow, without replaying the install on a timeout.
      showProgress('login');
      const request = get('/api/v1/subscription-page/server?' + params, { ...options, body }, 40000, [202]);
      body = '';
      let result = await request;
      let failures = 0;
      const ticket = result?.ticket;
      while (current() && result?.status === 'connecting') {
        if (!string(ticket) || !/^[a-f0-9]{48}$/i.test(ticket) || result.ticket !== ticket) throw Error();
        showProgress(result.stage);
        await new Promise(resolve => setTimeout(resolve, 2500));
        if (!current()) return;
        try {
          result = await get('/api/v1/nodes/install/start-status', { ...options, body: JSON.stringify({ ticket }) }, 20000, [200, 202]);
          failures = 0;
        } catch (e) {
          if (e.status < 500 || ++failures >= 3) throw e;
        }
      }
      if (!current()) return;
      if (result?.status !== 'running' || !string(result.id) || !result.id ||
          !string(result.recipe_id) || !result.recipe_id) throw Error();
      this.waitForAdoption = true;
      this.server = { ...server, adoption: { state: 'running', name } };
    } catch (e) {
      if (!current()) return;
      if (rejected(e)) return this.denied();
      // Require a fresh report before offering another attempt. Never insert
      // SSH error text or a submitted credential into the page.
      this.server = null;
      this.serverError = /^subscription\.check\.9[0-7]$/.test(e.code) ? 'sub_' + e.code.slice(-2)
        : e.code === 'ssh.host_key_changed' ? 'host_key'
        : e.code === 'ssh.auth_rejected' || e.code === 'ssh.auth_method' ? 'ssh_auth'
        : e.status === 409 ? 'changed'
        : e.status === 404 ? 'pending'
        : e.status >= 400 && e.status < 500 ? 'adopt' : 'pending';
    } finally {
      if (this.active(signal)) this.lock('');
    }
    if (this.waitForAdoption) await this.serverStatus();
    else this.delivery();
  }
  canBind() {
    const s = this.server;
    return s?.can_bind === true && !!s.delivery && !s.delivery.check_only &&
      (!this.data || this.data.deploy === true);
  }
  clearBinding() {
    this.binding?.controller?.abort();
    const input = this.querySelector('[data-binding-token]');
    if (input) input.value = '';
    this.binding = null;
    this.bindingNotice = '';
  }
  closeBinding() {
    if (this.busy || this.confirming) return;
    const reload = this.binding?.stale;
    this.clearBinding();
    if (reload) void this.serverStatus();
    else this.delivery();
  }
  bindingPanel() {
    const { t, binding: editor, bindingNotice } = this;
    const status = bindingNotice === 'bind'
      ? t('Агент привязан. Установку роли нужно подтвердить отдельно.', 'Agent bound. Installation needs a separate confirmation.')
      : bindingNotice === 'unbind'
        ? t('Привязка снята. Комплект и токен сохранены.', 'Binding removed. The kit and token have been kept.')
        : '';
    const adoption = this.adoption();
    const title = `<h3>${adoption ? t('Управление ролью', 'Role management') : t('Привязка агента', 'Agent binding')}</h3>`;
    if (!editor) {
      const { server } = this.server;
      const active = server && server.current === server.target;
      const description = adoption
        ? t('Во время выдачи подписок нельзя передать управление ролью от SSH агенту.',
            'You cannot transfer role management from SSH to the agent while delivery is active.')
        : active
        ? t('Пока сервер выдаёт подписки, доступен только просмотр.', 'Read only while this server is serving subscriptions.')
        : t('Нода определяется по IP сервера выдачи.', 'The delivery server IP identifies the node.');
      return `<div class="binding" data-binding="closed">
        <div class="row"><div class="binding-title">${title}<p ${status ? 'role="status"' : ''}>${status || description}</p></div>
        <button type="button" data-binding-open ${this.inspecting || this.waitForInstall ? 'disabled' : ''}>
          ${active ? t('Посмотреть', 'View binding') : t('Настроить привязку', 'Configure binding')}
        </button></div>
      </div>`;
    }
    const { entry, loading, error } = editor;
    const act = bindingAction(entry);
    const [label, hint] = entry ? bindingStates[entry.state](t) : [];
    const problem = {
      changed: t('Настройки изменились. Обновите привязку и сверьте ноду.', 'Settings changed. Refresh the binding and verify the node.'),
      invalid: t('Проверьте адрес исходной площадки, префикс, подключение Remnawave и отдельный токен Subscription Page.', 'Check the origin address, prefix, Remnawave connection and dedicated Subscription Page token.'),
      uncertain: t('Нет подтверждения операции. Сначала проверьте текущую привязку.', 'The change was not confirmed. Check the current binding first.'),
      unavailable: t('Не удалось получить привязку. Повторите проверку.', 'Could not load the binding. Try again.'),
    }[error];
    const mode = entry?.mode === 'agent' ? t('Агент ноды', 'Node agent')
      : entry?.mode === 'ssh' ? 'SSH' : t('Не выбран', 'Not selected');
    return `<div class="binding" data-binding="${entry?.state || (loading ? 'loading' : 'error')}">
      <div class="row"><div class="sub-heading">${title}
        ${label ? `<span class="pill ${hint ? 'warn' : 'ok'}">${label}</span>` : ''}
      </div><button type="button" data-binding-close>${t('Закрыть', 'Close')}</button></div>
      ${loading ? `<p role="status">${t('Сверяем ноду и DNS…', 'Checking the node and DNS…')}</p>` : ''}
      ${entry ? `<div class="delivery-info server-facts">
        ${this.metric(t('Управление', 'Control'), mode)}
        ${this.metric(t('Нода', 'Node'), entry.node?.name || '—')}
        ${this.metric(t('Сервер выдачи', 'Delivery server'), entry.target)}
        ${this.metric('Remnawave', entry.panel_url || '—')}
      </div>${hint ? `<p role="status">${hint}</p>` : ''}
      ${entry.mode === 'agent' && !entry.has_token ? `<p role="alert">${t(
        'В хранилище нет токена этой привязки. Чтобы указать новый токен, снимите привязку и создайте её заново.',
        'This binding has no saved token. To supply a new token, remove the binding and create it again.',
      )}</p>` : ''}` : ''}
      ${act === 'bind' && entry.setup_node ? `<div class="sub-source">
        <label class="binding-field">${t('IPv4 исходного сервера', 'Origin server IPv4')}
          <input data-sub-origin required autocomplete="off" value="${esc(entry.origin)}" ${entry.origin ? 'readonly' : ''}>
          <small>${t('Сюда Caddy отправляет подтверждения доменов партнёров. Укажите адрес основной площадки.', 'Caddy forwards partner domain confirmations here. Use your origin server address.')}</small></label>
        <label class="binding-field">${t('Префикс ссылки', 'Subscription prefix')}
          <input data-sub-prefix maxlength="100" placeholder="sub" value="${esc(entry.prefix || '')}" ${entry.origin ? 'readonly' : ''}>
          <small>${t('Укажите путь без слешей. Для ссылок в корне оставьте пустым.', 'Enter the path without slashes. Leave empty for links at the root.')}</small></label>
      </div>` : ''}
      ${act === 'bind' ? `<label class="binding-field">
        ${t('Токен Subscription Page', 'Subscription Page token')}
        <input type="password" data-binding-token autocomplete="off" spellcheck="false" maxlength="8192" required>
        <small>${t('Введите отдельный токен страницы подписок. Не используйте токен администратора.',
          'Use a dedicated subscription page token. Do not enter an administrator token.')}</small></label>`
        : act === 'unbind' ? `<p>${t('Вернётся исходный способ управления. Файлы роли и сохранённый токен останутся на месте.',
          'The original control mode will be restored. Role files and the saved token will be retained.')}</p>` : ''}
      ${problem ? `<div class="notice" role="alert">${problem}</div>` : ''}
      ${loading ? '' : `<div class="actions">
        <button type="button" data-binding-open data-icon="refresh">${t('Проверить привязку', 'Check binding')}</button>
        ${act ? `<button type="button" data-binding-save="${act}" ${act === 'bind' ? 'disabled data-variant="primary"' : ''}>
          ${act === 'bind' ? t('Привязать агента', 'Bind agent') : t('Отвязать агента', 'Unbind agent')}</button>` : ''}
      </div>`}
    </div>`;
  }
  async editBinding(save = false) {
    const { cid, project, t, server, binding } = this;
    const { signal } = this.cancel;
    if (!this.active(signal) || this.checking || this.busy || this.confirming ||
        this.inspecting || this.waitForInstall || this.waitForAdoption || this.adoptEditor || binding?.loading || !this.canBind()) return;
    const url = '/api/v1/subscription-page/server?' + new URLSearchParams({ connection_id: cid, view: 'binding', ...(this.setupNode ? {node_id:this.setupNode} : {}) });
    const headers = { 'X-Axottle-Project': project, 'Content-Type': 'application/json' };
    const current = () => this.active(signal) && this.cid === cid && this.server === server && this.canBind();
    if (!save) {
      const request = { loading: true, stale: binding?.stale, controller: new AbortController() };
      this.binding = request;
      this.bindingNotice = '';
      this.delivery();
      try {
        const result = await get(url, { method: 'GET', signal: request.controller.signal, headers }, 45000);
        if (!current() || this.binding !== request) return;
        if (result?.project_id !== project || result.connection_id !== cid ||
            !validBinding(result.binding, server)) throw Error();
        this.binding = { entry: result.binding, stale: binding?.stale };
      } catch (e) {
        if (!current() || this.binding !== request) return;
        if (rejected(e)) return this.denied();
        this.binding = e.status === 409 ? { error: 'changed', stale: true }
          : { error: 'unavailable', stale: binding?.stale };
      }
      this.delivery();
      return;
    }
    const b = binding?.entry;
    const action = bindingAction(b);
    const bind = action === 'bind';
    const input = this.querySelector('[data-binding-token]');
    if (!action || (bind && !input?.value.trim())) return;
    const setup = bind && b.setup_node ? {
      origin: this.querySelector('[data-sub-origin]')?.value.trim(),
      prefix: this.querySelector('[data-sub-prefix]')?.value.trim(),
    } : {};
    if (bind && b.setup_node && (!setup.origin || !/^[a-zA-Z0-9_-]{0,100}$/.test(setup.prefix))) return;
    const question = bind
      ? t('Привязать ноду «' + b.node.name + '» (' + b.target + ')? Установка и перенос DNS выполняются отдельно.',
          'Bind node “' + b.node.name + '” (' + b.target + ')? Installation and DNS changes are separate actions.')
      : t('Вернуть исходное управление сервером ' + b.target + '? Комплект, токен и DNS сохранятся.',
          'Restore original control of ' + b.target + '? The kit, token and DNS will remain unchanged.');
    if (!await this.confirm(question, bind ? t('Привязать', 'Bind') : t('Отвязать', 'Unbind'), b.domain, !bind)) return;
    if (!current() || this.busy || this.binding !== binding ||
        (bind && (this.querySelector('[data-binding-token]') !== input || !input.value.trim()))) return;
    const body = JSON.stringify({ action, domain: b.domain, revision: b.revision,
      ...(bind ? { node_id: b.node.id, token: input.value.trim(), ...setup } : {}) });
    if (input) input.value = '';
    this.lock('server');
    try {
      const result = await get(url, { method: 'POST', signal, headers, body }, 60000);
      if (!current() || this.binding !== binding) return;
      if (result?.ok !== true) throw Error();
      this.clearBinding();
      this.bindingNotice = action;
    } catch (e) {
      if (!current() || this.binding !== binding) return;
      if (rejected(e)) return this.denied();
      this.binding = e.status === 422 && bind ? { ...binding, error: 'invalid' }
        : { stale: true, error: e.status === 409 ? 'changed' : 'uncertain' };
    } finally {
      if (this.active(signal)) this.lock('');
    }
    if (this.binding) this.delivery();
    else await this.serverStatus();
  }
  deliveryTools(slot) {
    const { t, server: s } = this;
    const adopt = slot.querySelector('[data-adopt-open]');
    if (adopt) adopt.onclick = () => this.openAdopt();
    const verify = slot.querySelector('[data-adopt-verify]');
    if (verify) verify.onclick = () => this.verifyAdoption(s.adoption);
    const partners = s.partners || [];
    if (!partners.some((p) => p.id === this.partner)) this.partner = partners[0]?.id || '';
    const button = (kind) =>
      `<button type="button" data-delivery-inspect="${kind}" data-icon="refresh" ${this.inspecting ? 'disabled' : ''}>${kind === 'main' ? t('Проверить выдачу', 'Check delivery') : t('Проверить домен', 'Check domain')}</button>`;
    const guide = `<details class="instruction" data-block="delivery-guide">
        <summary>${t('Как проверить действующую выдачу', 'How to check an existing server')}</summary>
        <ol class="stack">
          <li>${t('На Core задайте AXOTTLE_SUBSCRIPTION_SERVER — путь к закрытому файлу JSON с правами 0600.', 'On Core, point AXOTTLE_SUBSCRIPTION_SERVER at a private JSON file with mode 0600.')}</li>
          <li>${t('Укажите Project, Connection, Domain и Prefix без слешей. В режиме CheckOnly без SSH проверку ссылки настраивают только в файле.', 'Set Project, Connection, Domain and Prefix without slashes. In CheckOnly mode without SSH, configure link checks in the file only.')}</li>
          <li>${t('Для проверки ссылки нужна служебная подписка без лимита устройств. Владелец может указать в ProbeUser логин без группы, а в PartnerProbes — домен и логин из группы партнёра.', 'To test a link, use a service account with no device limit. The owner can set ProbeUser to a username without a squad and map each domain to a user in its squad in PartnerProbes.')}</li>
          ${this.agent?.some(row => probeSource(row) === 'none')
            ? `<li>${t('Чтобы назначить тестовый аккаунт из панели, поставьте ему метку AXOTTLE_PROBE в Remnawave и откройте «Агент и домены».', 'To assign a test account from the panel, add the AXOTTLE_PROBE tag in Remnawave and open Agent and domains.')}</li>`
            : ''}
        </ol>
      </details>`;
    const partnerSection = partners.length
      ? `<div class="delivery-partner">
      ${select(
        'delivery-partner',
        t('Опубликованный домен', 'Published domain'),
        partners.map((p) => [p.id, p.domain]),
        this.partner,
        !!this.inspecting,
      )}
      ${button('partner')}</div>${this.report('partner')}`
      : s.partners_unavailable
        ? `<p role="alert">${t('Не удалось получить список доменов. Обновите данные.', 'Could not load domains. Refresh to try again.')}</p>`
        : `<p>${t('В этом подключении нет опубликованных доменов.', 'No published domains on this connection.')}</p>`;
    slot.insertAdjacentHTML('beforeend',this.canBind() ? this.bindingPanel()
      : s.server?.agent || this.adoption() ? '' : `<div class="row delivery-action">${agentSetupGuide(t)}</div>`);
    const links = this.poolEnabled && s.can_inspect === true && this.querySelector('[data-pool-links]');
    const tests = links ? links.querySelector('[data-pool-tests]') : slot;
    tests.insertAdjacentHTML(
      'beforeend', `
      ${s.can_inspect === true ? `<div class="row delivery-action">${button('main')}<p>${t('Отдельная проверка ответов по служебной ссылке для браузера и Happ. Ссылки и DNS не изменятся.', 'Check browser and Happ responses for the service link separately. Links and DNS stay unchanged.')}</p></div>${this.report('main')}${guide}` : s.can_inspect === false ? `<p>${t('Для проверки выдачи нужны права управления Remnawave.', 'Checking delivery requires permission to manage Remnawave.')}</p>` : ''}
      ${
        s.can_inspect === true && ((this.poolEnabled ? partners.length > 0 : Array.isArray(s.partners)) || s.partners_unavailable)
          ? `<div class="stack divider" data-delivery-partners>
      <div class="sub-heading"><h2>${t('Домены партнёров', 'Partner domains')}</h2>${s.partners_unavailable ? '' : `<span class="pill">${partners.length}</span>`}</div>
      ${partnerSection}</div>`
          : ''
      }`,
    );
    if (links) {
      decoratePanel(tests);
      links.hidden = slot.hidden;
    }
    const open = slot.querySelector('[data-binding-open]');
    if (open) open.onclick = () => void this.editBinding();
    const close = slot.querySelector('[data-binding-close]');
    if (close) close.onclick = () => this.closeBinding();
    const save = slot.querySelector('[data-binding-save]');
    const token = slot.querySelector('[data-binding-token]');
    if (save) save.onclick = () => void this.editBinding(true);
    if (save && token) {
      const origin = slot.querySelector('[data-sub-origin]');
      const prefix = slot.querySelector('[data-sub-prefix]');
      token.oninput = () => {
        save.disabled = !token.value.trim() || !!origin && (!origin.value.trim() || !/^[a-zA-Z0-9_-]{0,100}$/.test(prefix.value.trim()));
      };
      if (origin && prefix) origin.oninput = prefix.oninput = token.oninput;
      token.onkeydown = (event) => {
        if (event.key === 'Enter' && !event.isComposing && !save.disabled) {
          event.preventDefault();
          save.click();
        }
      };
    }
    const picker = tests.querySelector('[name=delivery-partner]');
    if (picker)
      picker.onchange = () => {
        if (this.inspecting || this.binding) return;
        this.partner = picker.value;
        delete this.results.partner;
        this.delivery();
        tests.querySelector('[name=delivery-partner]')?.focus();
      };
    for (const button of tests.querySelectorAll('button[data-delivery-inspect]'))
      button.onclick = () => void this.inspect(button.dataset.deliveryInspect);
    if (this.binding) {
      if (picker) picker.disabled = true;
      tests.querySelectorAll('button[data-delivery-inspect]').forEach((button) => (button.disabled = true));
    }
    if (this.inspecting || this.binding)
      slot.querySelectorAll('[data-server-action]').forEach((button) => (button.disabled = true));
  }
  async inspect(kind) {
    const { cid, project, server, data } = this;
    const { signal } = this.cancel;
    if (
      !this.active(signal) ||
      this.busy ||
      this.confirming ||
      this.checking ||
      this.inspecting ||
      this.binding ||
      this.waitForAdoption ||
      this.adoptEditor ||
      server?.can_inspect !== true ||
      !['main', 'partner'].includes(kind)
    )
      return;
    const partner = kind === 'partner' ? this.partner : '';
    const target = kind === 'partner' ? server.partners?.find((row) => row.id === partner) : server.delivery;
    if (kind === 'partner' && (!target || !partner)) return;
    this.inspecting = kind;
    delete this.results[kind];
    this.delivery();
    try {
      const params = new URLSearchParams({ connection_id: cid, view: 'inspect' });
      if (partner) params.set('partner', partner);
      const response = await get(
        '/api/v1/subscription-page/server?' + params,
        { method: 'GET', signal, headers: { 'X-Axottle-Project': project } },
        40000,
      );
      if (!this.active(signal)) return;
      const d = response?.inspection;
      if (
        data?.revision !== this.data?.revision ||
        response?.project_id !== project ||
        response.connection_id !== cid ||
        response.partner !== partner ||
        d?.domain !== (target?.domain || '') ||
        d.prefix !== (target?.prefix || '') ||
        !Number.isSafeInteger(d.checked) ||
        d.checked <= 0 ||
        !object(d.settings) ||
        !['checked', 'unset', 'unverified', 'denied'].includes(d.probe) ||
        (partner && typeof d.gateway !== 'boolean') ||
        (d.probe !== 'checked' && (d.status || d.public || d.direct)) ||
        (d.probe === 'checked' &&
          (!['ACTIVE', 'EXPIRED', 'LIMITED', 'DISABLED'].includes(d.status) ||
            !object(d.public) ||
            (partner ? !object(d.direct) || !d.gateway : d.direct !== undefined)))
      )
        throw Error();
      this.results[kind] = d;
    } catch (e) {
      if (!this.active(signal)) return;
      if (rejected(e)) return this.denied();
      this.results[kind] = false;
    } finally {
      if (this.active(signal)) {
        this.inspecting = '';
        this.delivery();
      }
    }
  }
  delivery() {
    const slot = this.querySelector('[data-delivery]');
    if (!slot) return;
    const links = this.poolEnabled && this.querySelector('[data-pool-links]');
    if (links) {
      links.hidden = true;
      links.querySelector('[data-pool-tests]').innerHTML = '';
    }
    if (this.poolEnabled && !this.poolServer()) {
      slot.innerHTML = '';
      return;
    }
    const t = this.t;
    const title = `<h2>${this.setupNode ? t('Сервер подписок · SUB', 'Subscription server · SUB') : t('Основная выдача', 'Main delivery')}</h2>`;
    const check = `<button type="button" data-server-action="" data-icon="refresh">${this.server?.delivery?.check_only ? t('Перечитать параметры', 'Reload settings') : t('Проверить', 'Check')}</button>`;
    const server = this.server?.server;
    if (this.serverError === 'node') {
      slot.innerHTML = `<div role="alert" class="notice">${t('Нода SUB недоступна в этом проекте. Откройте её из списка нод.', 'This SUB node is unavailable in this project. Open it from the node list.')}</div>`;
      return;
    }
    if ((this.checking && server?.installation !== 'running' && !(this.waitForAdoption && server)) || (!this.server && !this.serverError)) {
      slot.innerHTML = `${title}<p role="status">${
        this.busy === 'server'
          ? t('Ожидаем подтверждения…', 'Waiting for confirmation…')
          : t('Читаем параметры выдачи…', 'Loading delivery settings…')
      }</p>`;
    } else if (this.serverError) {
      const reason = this.waitForInstall || this.waitForAdoption ? 'waiting' : this.serverError;
      const problem = {
        verify: t('Итоговая проверка не подтверждена. Проверьте журнал ноды и обновите состояние выдачи.',
          'Final check not confirmed. Review the node log and refresh delivery status.'),
        waiting: t('Статус установки временно недоступен. Повторим проверку без повторного запуска.',
          'Installation status unavailable. We will check again without restarting the task.'),
        sub_90: t('Проверьте параметры выдачи и наличие Python 3.', 'Check delivery settings and Python 3 availability.'),
        sub_91: t('Данные выдачи на сервере отличаются от данных Core. Сверьте домен, адреса и префикс.', 'Check the domain, addresses and prefix against Core.'),
        sub_92: t('Проверьте владельца и права доступа к файлам выдачи.', 'Check delivery file ownership and permissions.'),
        sub_93: t('Файлы выдачи отличаются от штатной версии. Подключение остановлено.', 'Delivery files do not match the supported release. Connection stopped.'),
        sub_94: t('На сервере обнаружены другие службы или незавершённая установка.', 'Conflicting services or an incomplete installation were found.'),
        sub_95: t('Проверьте Docker, Compose и состав контейнеров выдачи.', 'Check Docker, Compose and the delivery containers.'),
        sub_96: t('Сервер занят. Повторите после завершения текущей операции.', 'The server is busy. Retry when the current operation finishes.'),
        sub_97: t('Проверьте HTTPS и синхронизацию страниц.', 'Check HTTPS and page synchronization.'),
        host_key: t('Ключ хоста SSH изменился. Перед повтором сверьте ключ с консолью сервера.',
          'The SSH host key changed. Verify the key in the server console before retrying.'),
        ssh_auth: t('Вход по SSH отклонён. Проверьте пользователя, способ входа и данные доступа.',
          'SSH sign-in was rejected. Check the user, sign-in method and credentials.'),
        adopt: t('Не удалось подключить ноду. Проверьте параметры SSH и обновите состояние сервера перед повтором.',
          'Could not connect the node. Check SSH settings and refresh the server status before retrying.'),
        inventory: t('Установка не запущена. Проверьте закрытый файл Subscription Page и адрес Remnawave на Core.',
          'Installation did not start. Check the private Subscription Page file and Remnawave URL on Core.'),
        changed: t('Состояние изменилось или сервер не готов.', 'The state changed or the server is not ready.'),
        pending: t('Результат операции неизвестен. Сверьте состояние сервера перед повтором.',
          'Result unknown. Check the server before retrying.'),
      }[reason] || t('Нет подтверждения от сервера выдачи.', 'No response from the delivery server.');
      slot.innerHTML = `<div class="row">${title}${check}</div><div role="alert" class="notice">${problem}</div>`;
    } else if (this.server.delivery?.check_only) {
      const { domain, prefix } = this.server.delivery;
      slot.innerHTML = `<div class="row"><div class="sub-heading">${title}<span class="pill">${t('Только проверка', 'Check only')}</span></div>${check}</div>
        <div class="delivery-info">${this.metric(t('Домен', 'Domain'), domain)}${this.metric(t('Префикс', 'Prefix'), '/' + prefix)}</div>
        <p>${t('Используется действующая Subscription Page. Установка и смена DNS отключены.', 'Checks use the existing Subscription Page. Installation and DNS changes are disabled.')}</p>`;
    } else if (!server && this.server.delivery) {
      const problem = this.server.binding_error === true;
      slot.innerHTML = `<div class="row"><div class="sub-heading">${title}
        <span class="pill warn">${problem ? t('Требуется проверка', 'Check required') : t('Нужна привязка', 'Binding required')}</span></div>${check}</div>
        ${problem ? `<p role="alert">${t(
          'Не удалось подтвердить настройки сервера. Откройте привязку агента и проверьте ноду и адрес в DNS.',
          'Could not confirm the server settings. Open agent binding to check the node and DNS address.',
        )}</p>` : !this.canBind() ? `<p>${t(
          'Для настройки сервера владелец панели должен привязать агент ноды.',
          'The panel owner needs to bind the node agent to set up this server.',
        )}</p>` : ''}
        <div class="delivery-info">${this.metric(t('Домен подписок', 'Subscription domain'), this.server.delivery.domain)}
        ${this.metric(t('Префикс', 'Prefix'), '/' + this.server.delivery.prefix)}</div>`;
    } else if (!server) {
      slot.innerHTML = `<div class="row"><div>${title}<p>${t(
        'Домен не задан на Core. Для проверки действующего сервера достаточно домена и префикса в режиме CheckOnly.',
        'No domain configured on Core. Use CheckOnly with the current domain and prefix to check an existing server.',
      )}</p></div>
        <a class="button" data-icon="open" target="_blank" rel="noopener noreferrer"
          href="https://github.com/looksmm/AxottleV2/blob/main/docs/subscription-page.md#сервер-выдачи">${t('Как подключить', 'Setup guide')}</a></div>`;
    } else if (this.server.setup_node) {
      const s = server;
      const ready = s.installed && s.synced && s.pages > 0 && s.https && s.days >= 1 && !s.problem && !s.installation && s.agent.state === 'ready';
      const status = s.installation === 'update' ? t('Доступно обновление комплекта','Kit update available')
        : s.installation === 'running' ? t('Идёт установка','Installing')
        : s.installation === 'staged' ? t('Можно установить','Ready to install')
        : ready ? t('Службы запущены','Services running') : t('Требуется проверка','Check required');
      slot.innerHTML = `<div class="row"><div class="sub-heading">${title}
        <span class="pill ${ready ? 'ok' : ''}" role="status" data-installation="${s.installation || ''}">${status}</span></div>
        <div class="actions">${check}${this.serverActions().install ? `<button type="button" data-server-action="install">${s.installation === 'update' ? t('Обновить комплект','Update kit') : t('Установить роль','Install role')}</button>` : ''}</div></div>
        ${this.roleAgent(s.agent)}
        <div class="delivery-info server-facts">
          ${this.metric(t('Домен','Domain'), s.domain)}
          ${this.metric(t('Адрес SUB','SUB address'), s.target)}
          ${this.metric('HTTPS', s.https ? t('Осталось ','Valid for ') + s.days + t(' дн.',' days') : '—')}
          ${this.metric(t('Страницы','Pages'), s.synced ? s.pages : '—')}
        </div>
        ${s.problem ? `<div role="alert" class="notice">${esc(t(s.problem,'Check the agent, service, certificate and page sync.'))}</div>` : ''}
        <p>${t('Агент устанавливает Subscription Page и Caddy. Публичный сертификат требует подтверждения домена. Основная выдача, DNS и входы партнёров остаются без изменений.',
          'The agent installs Subscription Page and Caddy. A public certificate requires domain validation. Main delivery, DNS and partner sign-in stay unchanged.')}</p>`;
    } else {
      const s = server;
      const agentBlocked = s.agent && s.agent.state !== 'ready';
      const stage = s.installation;
      const note = {
        update: t('Обновите скрипты проверки и синхронизации страниц.', 'Update the page health and refresh scripts.'),
        staged: s.agent
          ? t('Агент сам подготовит файлы и запустит Subscription Page, Caddy и синхронизацию страниц на выбранной ноде. Перенос DNS подтверждается отдельно.',
              'The agent will prepare the files and start Subscription Page, Caddy and page sync on the selected node. Switching DNS requires a separate confirmation.')
          : t('На сервере подготовлены файлы и настройки. Установка запустит Subscription Page, Caddy и обновление страниц. DNS останется прежним.',
              'Files and settings are staged. Installation starts Subscription Page, Caddy and page sync. DNS will stay unchanged.'),
        running: t('Можно закрыть вкладку. Установка продолжится на сервере. После неё проверьте HTTPS и синхронизацию страниц.',
          'You can close this tab. The server will continue installation. Check HTTPS and page sync when it finishes.'),
        failed: s.agent
          ? t('Проверьте журнал агента на ноде и устраните причину ошибки перед повтором.',
              'Check the agent log on the node and fix the error before retrying.')
          : t('Проверьте журнал axottle-subscription-bootstrap.service на сервере выдачи перед повтором.',
              'Check the axottle-subscription-bootstrap.service log on the delivery server before retrying.'),
      }[s.installation];
      const view = this.serverReadiness(s);
      const actions = this.serverActions(view);
      const button = (action, label) => actions[action] === true
        ? `<button type="button" data-server-action="${action}">${label}</button>`
        : '';
      const status = this.serverStatusLabel(s, view);
      const metric = this.metric;
      const problem = !stage && !agentBlocked && s.problem ? t(s.problem, 'Check the delivery service, certificate and sync.') : '';
      slot.innerHTML = `<div class="row"><div class="sub-heading">${title}<span data-server-status role="status" class="pill ${view.ready && s.origin_ready ? 'ok' : 'warn'}">${status}</span></div>
        <div class="actions">${check}
          ${button('update', t('Обновить службу', 'Update service'))}
          ${button('install', stage === 'update' ? t('Обновить комплект','Update kit') : stage || s.agent ? t('Установить роль', 'Install role') : t('Установить', 'Install'))}
          ${button('rollback', t('Вернуть выдачу', 'Restore delivery'))}
          ${button('move', t('Перенести', 'Switch server'))}
        </div></div>
        ${s.agent ? this.roleAgent(s.agent) : ''}
        ${note ? `<div class="delivery-verdict" data-installation="${s.installation}" data-delivery-state="${s.installation === 'failed' ? 'mismatch' : 'unchecked'}" role="${s.installation === 'failed' ? 'alert' : 'status'}"><strong>${t('Роль «Сервер подписок»', 'Subscription server role')}</strong><p>${note}</p></div>` : ''}
        <div class="delivery-info server-facts">
          ${metric(t('Домен подписок', 'Subscription domain'), s.domain)}
          ${metric(t('Префикс', 'Prefix'), '/' + (s.prefix || ''))}
          ${metric(t('Сейчас в DNS', 'Current DNS'), s.current)}
          ${metric(t('Сервер выдачи', 'Delivery server'), s.target)}
        </div>
        ${this.adoptionPanel()}
        <section data-server-checks data-monitor="${view.external}">${this.serverChecks(s, view)}</section>
        ${!s.agent && !this.canManageServer() ? `<p>${t('Только просмотр. Управление сервером доступно владельцу.',
          'Read only. Server management requires owner access.')}</p>` : ''}
        ${problem ? `<div class="notice" role="alert">${esc(problem)}</div>` : ''}
        ${
          s.origin_ready
            ? ''
            : `<div class="notice" role="alert">${t(
                'Исходный сервер не прошёл проверку. Изменение DNS приостановлено.',
                'The origin failed its check. DNS changes are paused.',
              )}</div>`
        }
        ${
          this.moved
            ? `<div role="status">${t(
                'DNS обновлён. До обновления кэша часть клиентов обращается к прежнему адресу.',
                'DNS updated. Some clients may still use the old address until caches expire.',
              )}</div>`
            : ''
        }
        <p>${t(
          'Перенос касается всех ссылок домена. Домены франшиз настраиваются отдельно.',
          'A switch affects every link on this domain. Franchise domains are configured separately.',
        )}</p>`;
    }
    if (this.server && !this.checking && !this.waitForAdoption) this.deliveryTools(slot);
    decoratePanel(slot);
    slot.querySelectorAll('button[data-server-action]').forEach((button) => {
      if (this.checking) button.disabled = true;
      button.onclick = () => {
        if (!button.disabled) void this.serverStatus(button.dataset.serverAction);
      };
    });
  }
  pollInstallation(signal) {
    clearTimeout(this.installTimer);
    if (!this.active(signal) || (!this.waitForInstall && !this.waitForAdoption) ||
        ((this.agentAllowed || this.waitForAdoption) && this.pane !== 'server')) return;
    this.installTimer = setTimeout(() => {
      if (document.hidden || this.busy || this.confirming || this.inspecting) this.pollInstallation(signal);
      else if (this.active(signal)) void this.serverStatus();
    }, this.serverError ? 20000 : 10000);
  }
  async serverStatus(action = '') {
    if (this.poolEnabled && (!this.poolServer() || this.poolBusy || this.poolError)) return;
    const { cid, project, t } = this;
    const { signal } = this.cancel;
    if (!this.active(signal) || this.checking || this.busy || this.inspecting || this.binding ||
        this.adoptEditor || this.serverError === 'node') return;
    const previous = this.server?.server;
    if (action) {
      if (this.serverActions()[action] !== true) return;
      const dns = action === 'move' || action === 'rollback';
      const prompts = {
        install: [
          previous.installation === 'update' ? t('Обновить скрипты проверки и синхронизации страниц на ноде? DNS и настройки выдачи сохранятся.', 'Update the health and refresh scripts on this node? DNS and delivery settings will stay unchanged.') : previous.agent ? t(
            'Агент ноды «' + previous.agent.name + '» (' + previous.target + ') подготовит файлы и установит роль «Сервер подписок». DNS не изменится. Продолжить?',
            'The agent on node “' + previous.agent.name + '” (' + previous.target + ') will prepare the files and install the subscription server role. DNS will stay unchanged. Continue?',
          ) : previous.installation ? t(
            'Установить роль «Сервер подписок» на ' + previous.target + '? DNS не изменится.',
            'Install the subscription server role on ' + previous.target + '? DNS will stay unchanged.',
          ) : t(
            'Запустить службу на подготовленном сервере? DNS не изменится.',
            'Start the service on the prepared server? DNS will stay unchanged.',
          ),
          t('Запустить', 'Start'),
        ],
        update: [
          t(
            'Обновить службу? Возможен короткий перерыв в выдаче.',
            'Update the service? Delivery may briefly be interrupted.',
          ),
          t('Обновить', 'Update'),
        ],
        move: [t('Перенести выдачу на ', 'Switch delivery to ') + previous.target + '?', t('Перенести', 'Switch')],
        rollback: [t('Вернуть выдачу на ', 'Restore delivery to ') + previous.origin + '?', t('Вернуть', 'Restore')],
      };
      if (!Object.hasOwn(prompts, action)) return;
      const [message, title] = prompts[action];
      if (
        !(await this.confirm(
          message +
            (dns ? t(' Изменится DNS для всех ссылок домена.', ' DNS will change for all links on this domain.') : ''),
          title,
          dns ? previous.domain : '',
          dns,
        ))
      )
        return;
      if (
        !this.active(signal) ||
        this.checking ||
        this.busy ||
        this.inspecting ||
        this.binding ||
        previous !== this.server?.server ||
        this.serverActions()[action] !== true
      )
        return;
      this.lock('server');
      if (action === 'install' && previous.installation) this.waitForInstall = true;
    }
    clearTimeout(this.installTimer);
    if (action) this.bindingNotice = '';
    this.serverError = '';
    if (previous?.installation !== 'running') this.results = {};
    this.checking = true;
    this.moved = false;
    this.delivery();
    const started = clock();
    // A slow SSH report for a single node must not block returning to the
    // pool or overwrite a second node. Never cancel a confirmed write here.
    const read = this.poolEnabled && !action ? new AbortController() : null;
    const abort = () => read.abort();
    if (read) {
      this.poolRead = read;
      signal.addEventListener('abort', abort, {once:true});
    }
    try {
      const response = await get(
        '/api/v1/subscription-page/server?' + new URLSearchParams({ connection_id: cid, ...(this.setupNode ? {node_id:this.setupNode} : {}) }),
        {
          method: action ? 'POST' : 'GET',
          signal: read?.signal || signal,
          headers: { 'X-Axottle-Project': project, 'Content-Type': 'application/json' },
          body: action ? JSON.stringify({ action, domain: previous.domain, revision: previous.revision }) : undefined,
        },
        140000,
      );
      if (!this.active(signal) || read?.signal.aborted) return;
      const s = response?.server;
      const selected = this.pool?.nodes.find(n => n.id === this.poolNode);
      if (
        response?.project_id !== project ||
        response.connection_id !== cid ||
        (s && selected && (s.target !== selected.ip || s.domain !== selected.domain)) ||
        (response.setup_node !== undefined && (!this.setupNode || response.setup_node !== this.setupNode)) ||
        (response.delivery !== undefined &&
          (!string(response.delivery?.domain) ||
            !response.delivery.domain ||
            !string(response.delivery.prefix) ||
            typeof response.delivery.check_only !== 'boolean' ||
            (response.delivery.check_only && (s !== null || response.manage !== false)))) ||
        (response.partners !== undefined &&
          (!Array.isArray(response.partners) ||
            response.partners.some(
              (row) => !string(row?.id) || !row.id || !string(row.domain) || !row.domain,
            ))) ||
        (s !== null &&
          (!object(s) ||
            !['target', 'origin', 'domain', 'revision'].every((k) => string(s[k]) && s[k]) ||
            (response.setup_node ? s.current !== '' || !s.agent || s.ready || s.origin_ready : ![s.target, s.origin].includes(s.current)) ||
            s.target === s.origin ||
            (s.agent !== undefined && (!object(s.agent) || !string(s.agent.name) ||
              !string(s.agent.state) || !Object.hasOwn(roleAgentStates, s.agent.state) ||
              (s.agent.state === 'ready' && !s.agent.name.trim()))) ||
            (s.installation !== undefined && (!['staged', 'running', 'failed', 'update'].includes(s.installation) || s.ready)) ||
            !['installed', 'ready', 'https', 'synced', 'healthy', 'origin_ready'].every(
              (k) => typeof s[k] === 'boolean',
            ))) ||
        (action &&
          (!s ||
            s.domain !== previous.domain ||
            (action === 'move' && s.current !== previous.target) ||
            (action === 'rollback' && s.current !== previous.origin)))
      )
        throw Error();
      const awaitingStatus = this.waitForInstall && !action && s && !s.installation && !s.installed &&
        (!previous || (previous.domain === s.domain && previous.target === s.target));
      if (awaitingStatus && !s.agent && s.problem) {
        this.server = null;
        this.serverError = 'pending';
        return;
      }
      this.waitForInstall = s?.installation === 'running' ||
        !!(awaitingStatus && s.agent && ['busy', 'offline', 'unavailable'].includes(s.agent.state));
      this.monitor = s ? monitorWindow(s, started) : null;
      this.server = response;
      this.reportReadAt = started;
      this.waitForAdoption = this.adoption()?.state === 'running';
      this.moved = action === 'move';
    } catch (e) {
      if (!this.active(signal) || read?.signal.aborted) return;
      if (rejected(e)) return this.denied();
      if (e.status >= 400 && e.status < 500 && e.status !== 429) this.waitForInstall = this.waitForAdoption = false;
      this.server = null;
      this.serverError = e.status === 422 && action === 'install' ? 'inventory' : e.status === 409 ? 'changed' : action ? 'pending' : 'unavailable';
    } finally {
      if (read) {
        signal.removeEventListener('abort', abort);
        if (this.poolRead === read) this.poolRead = null;
      }
      if (this.active(signal) && !read?.signal.aborted) {
        this.checking = false;
        if (action) this.lock('');
        if (action === 'rollback' && this.server) void this.serverStatus();
        else {
          if (!this.server) this.monitor = null;
          this.delivery();
          this.refreshReadiness();
          this.refreshPoolStatus();
        }
        this.pollInstallation(signal);
      }
    }
  }
}
customElements.define('axottle-subpage', Editor);
