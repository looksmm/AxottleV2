// Client profiles use the saved Direct revision. Every change invalidates
// the previous preview, including a change of workspace or template.
function mountClients(editor, data, escape) {
  const root = editor.q('#clients'),
    q = (s) => root.querySelector(s);
  editor.deliveryOptions = null;
  const rights = data.routing;
  const prefs = data.delivery || data.clients?.options || {};
  const warning = editor.q('#client-warning');
  if (!rights) {
    root.innerHTML = '<small>Сохраните Direct для настройки выдачи клиентам.</small>';
    return;
  }
  warning.hidden = !data.client_auto;
  if (!rights.allowed) {
    root.innerHTML =
      '<small>Для публикации нужны права GeoAssets, управления Remnawave и публикации подписок.</small>';
    return;
  }
  const apps = [
    ['happ', 'Happ', 'Заголовок routing для JSON-подписки'],
    ['incy', 'INCY', 'Профиль в подписке'],
    ['stash', 'Stash', 'Правила YAML', 'STASH'],
    ['xray', 'Xray JSON', 'v2rayNG, v2rayN и v2rayTun · шаблоны Flow'],
    ['mihomo', 'Mihomo', 'Удалённый список правил YAML', 'MIHOMO'],
    ['clash', 'Clash', 'Классический Clash с rule-providers', 'CLASH'],
    ['singbox', 'sing-box', 'Удалённый набор правил JSON', 'SINGBOX'],
  ];
  let active = data.clients,
    catalog = null;
  const names = (keys) =>
    apps
      .filter(([k]) => keys.includes(k))
      .map((a) => a[1])
      .join(' · ');
  const options = () => ({
    origin: location.origin,
    all: q('#apps-all').checked,
    inline: true,
    clients: apps.filter(([k]) => q('#app-' + k).checked).map((a) => a[0]),
    detect: q('#client-detect').checked,
    auto: q('#client-auto').checked,
    updates: q('#client-updates').checked,
    connection: q('#client-connection').value,
    page:
      q('#client-page')?.value ??
      (prefs.connection === q('#client-connection').value ? prefs.page || '' : ''),
    sources: Object.fromEntries(
      apps
        .filter(([k, , , type]) => type && q('#app-' + k).checked && q('#client-detect').checked)
        .map(([k]) => [
          k,
          q('#src-' + k)?.value ??
            (prefs.connection === q('#client-connection').value ? prefs.sources?.[k] || '' : ''),
        ]),
    ),
  });
  function notice(text, failed = false) {
    const n = q('[role=status]');
    if (!n) return;
    n.className = failed ? 'error' : '';
    n.textContent = text;
  }
  function picker(items, placeholder, byDefault = false) {
    return (
      '<option value="">' +
      placeholder +
      '</option>' +
      items
        .map(
          (x) =>
            `<option value="${escape(x.id)}" ${byDefault && x.name === 'Default' ? 'selected' : ''}>${escape(x.name)}</option>`,
        )
        .join('')
    );
  }
  function sources() {
    const target = q('#client-sources');
    const detect = q('#client-detect').checked;
    target.hidden = !catalog;
    if (!catalog) {
      target.innerHTML = '';
      return;
    }
    const picked = options();
    target.innerHTML =
      apps
        .filter(([k, , , type]) => detect && type && picked.clients.includes(k))
        .map(
          ([k, name, , type]) =>
            `<label>Шаблон ${name}<select id="src-${k}">${picker(
              (catalog.templates || []).filter((t) => t.type === type),
              'Выберите шаблон',
              true,
            )}</select></label>`,
        )
        .join('') +
      `<label>Кнопка «Установить правила маршрутизации»<select id="client-page">${picker(catalog.configs || [], 'Не добавлять на страницу Remnawave')}</select></label>
  <small>Кнопка появится в инструкциях каждого приложения выбранной страницы. Ссылка на правила доступна и без кнопки.</small>`;
    if (catalog.templates_error || catalog.configs_error) {
      target.innerHTML += '<small>' + escape(catalog.templates_error || catalog.configs_error) + '</small>';
    }
    for (const [k, id] of Object.entries(picked.sources)) {
      if (id && q('#src-' + k)) q('#src-' + k).value = id;
    }
    if (picked.page) q('#client-page').value = picked.page;
    decoratePanel(target);
  }
  function render() {
    const settings = active?.options;
    warning.hidden = !settings?.auto;
    editor.q('#single-happ').hidden = !!(settings?.detect && settings?.clients.includes('happ'));
    editor.q('#sync-warning').hidden = editor.q('#single-happ').hidden || !rights.auto || rights.pending;
    editor.deliveryOptions = active ? null : options;
    editor.q('[data-act=publish]').hidden = !data.manage || !!active;
    editor.q('[data-act=save]').textContent = active?.options.auto ? 'Сохранить и обновить' : 'Сохранить';
    if (active) {
      root.innerHTML = `<div class="line"><h3>${escape(names(settings.clients))}</h3><span class="state">${active.pending ? 'Нужен откат' : settings.detect ? 'Автоопределение' : 'Ручная установка'}</span></div>
    ${(active.skipped || []).map((t) => '<small>' + escape(t) + '</small>').join('')}
    <details id="publication-info" ${active.pending ? 'open' : ''}><summary>Управление выдачей</summary><div class="stack">
    <p>Базы ${escape(active.tag)} · Синхронизация Direct ${settings.auto ? 'включена' : 'выключена'} · ${settings.updates ? 'Ежедневная проверка баз' : 'Версия закреплена'}</p>
    ${active.pending ? '<p class="hint">Публикация не завершена. Выполните откат и проверьте настройки.</p>' : `<label>Страница установки<input id="client-url" readonly value="${escape(active.url)}"></label><div class="actions"><a class="button" rel="noreferrer" target="_blank" href="${escape(active.url)}">Открыть страницу</a><button data-client="copy">Скопировать ссылку</button></div>`}
    ${active.version !== data.version ? '<p class="hint">После публикации настройки Direct изменились.</p>' : ''}
    ${active.note ? '<p class="hint">' + escape(active.note) + '</p>' : ''}
    ${
      settings.detect && !active.pending
        ? `<details id="client-verify"><summary>Проверить выдачу клиенту</summary>
 <div class="stack"><div class="inline-row srr-row"><label>Приложение<select id="verify-app">${apps
   .filter(([k]) => settings.clients.includes(k))
   .map(([k, label]) => '<option value="' + k + '">' + label + '</option>')
   .join('')}</select></label>
 <label>Платформа<select id="verify-os"><option value="android">Android</option><option value="ios">iOS</option><option value="windows">Windows</option><option value="macos">macOS</option></select></label>
 <label>Логин тестового пользователя<input type="text" id="verify-user" maxlength="64" autocomplete="off"></label>
 <button data-client="verify">Проверить выдачу</button></div><small>Проверяется публичный ответ с имитацией приложения без HWID. Запрос может попасть в историю подписки.</small></div></details>`
        : ''
    }
 <small>Для изменения списка клиентов или шаблонов сначала откатите публикацию. Переподключение подписки в приложении может потребоваться после отката.</small>
    <div class="actions">${active.pending ? '' : `<button data-client="sync" data-icon="refresh">Обновить профиль</button>${settings.auto || settings.updates ? '<button data-client="pause">Остановить обновления</button>' : ''}`}
    <button data-client="rollback">Откатить публикацию</button></div></div></details><div role="status" aria-live="polite"></div>`;
    } else {
      const conn = rights.connections || [];
      const all = prefs.all ?? true;
      root.innerHTML = `<label class="check"><input type="checkbox" id="apps-all" ${all ? 'checked' : ''}>Все совместимые приложения</label>
      <div id="app-list" class="source" ${all ? 'hidden' : ''}>${apps.map(([k, label, desc]) => `<label class="check"><input type="checkbox" id="app-${k}" ${all || prefs.clients?.includes(k) ? 'checked' : ''}><span>${label}<br><small>${desc}</small></span></label>`).join('')}</div>
      <small>Happ и INCY получат один профиль прямо в подписке. Панель подберёт формат для остальных приложений.</small>
      <label ${conn.length > 1 ? '' : 'hidden'}>Remnawave<select id="client-connection">${picker(conn, 'Выберите подключение')}</select></label>
      <details id="more-clients"><summary>Дополнительно</summary><div class="stack">
      <label class="check"><input type="checkbox" id="client-detect" ${conn.length && (prefs.connection ? prefs.detect : true) ? 'checked' : ''} ${conn.length ? '' : 'disabled'}>Определять приложение в Remnawave</label>
      <label class="check"><input type="checkbox" id="client-auto" ${(prefs.auto ?? true) ? 'checked' : ''}>Синхронизировать при сохранении Direct</label>
      <label class="check"><input type="checkbox" id="client-updates" ${prefs.updates ? 'checked' : ''}>Ежедневно обновлять базы для клиентов</label>
      <div class="actions"><button type="button" data-client="catalog" ${conn.length ? '' : 'hidden'}>Загрузить шаблоны и страницы</button></div>
      <div class="stack" id="client-sources" hidden></div>
      <small>По умолчанию используются шаблоны Default. При отключённом автоопределении доступны только файлы для ручной установки.</small>
      <div class="actions"><button data-client="preview" data-icon="refresh">Проверить совместимость</button></div>
      </div></details><div role="status" aria-live="polite"></div><div id="client-preview" hidden class="stack"></div>`;
      if (conn.length === 1) q('#client-connection').value = conn[0].id;
      else if (prefs.connection) q('#client-connection').value = prefs.connection;
      sources();
    }
    decoratePanel(root);
  }
  function result(v, opts) {
    const box = q('#client-preview');
    box.hidden = false;
    box.innerHTML = `<h3>План публикации</h3>
   <p>${escape(names(opts.clients))} · Базы ${escape(v.tag)}${v.count ? ' · ' + v.count.toLocaleString('ru') + ' условий для наборов правил' : ''}</p>
   ${(v.skipped || []).map((t) => '<small>' + escape(t) + '</small>').join('')}
   ${(v.steps || []).map((x) => '<small>' + escape(x) + '</small>').join('')}
   ${v.buttons ? '<p>Количество новых кнопок на странице Remnawave · ' + v.buttons + '.</p>' : ''}
   <div class="hint">Домены, адреса и выбранные правила будут доступны всем, у кого есть ссылка на страницу установки. ${opts.detect ? 'Новые правила могут получить приоритет над текущими правилами и шаблонами сквадов. Они действуют на все подходящие подписки, независимо от выбора Flow. Проверьте их порядок.' : 'Правила выдачи Remnawave останутся прежними.'}</div>
   <small>Для публикации нажмите «Сохранить и раздать».</small>`;
    decoratePanel(box);
    box.scrollIntoView({ block: 'nearest' });
  }
  root.onchange = (e) => {
    if (active) return;

    q('#client-preview').hidden = true;
    notice('');
    const id = e.target.id;
    if (id === 'apps-all') {
      const all = q('#apps-all').checked;
      q('#app-list').hidden = all;
      if (all) for (const [k] of apps) q('#app-' + k).checked = true;
    }
    editor.q('#state').textContent = 'Есть изменения';
    if (id === 'client-connection') catalog = null;
    if (id === 'apps-all' || id === 'client-connection' || id === 'client-detect' || id.startsWith('app-'))
      sources();
  };
  root.onclick = async (e) => {
    const button = e.target.closest('[data-client]');
    if (!button || editor.busy || editor.project !== sessionStorage.getItem('axo.workspace')) return;
    const action = button.dataset.client;
    if (action === 'copy') {
      try {
        await navigator.clipboard.writeText(active.url);
        notice('Ссылка скопирована.');
      } catch {
        q('#client-url').select();
        notice('Скопируйте выделенную ссылку.');
      }
      return;
    }
    if (
      action === 'rollback' &&
      !confirm(
        'Убрать добавленные правила, копии шаблонов и кнопки? Ссылка на профиль перестанет работать. Исходные шаблоны и Flow сохранятся.',
      )
    )
      return;
    if (action === 'sync' && !confirm('Обновить опубликованные правила из сохранённых настроек Direct?'))
      return;
    if (action === 'preview' && (!data.version || editor.directDirty)) {
      notice('Сохраните изменения Direct перед проверкой.', true);
      return;
    }
    const opts = active ? {} : options();
    const call = (action) =>
      editor.call('POST', '/clients', {
        action,
        version: data.version,
        options: opts,
        link: active?.link || '',
        ...(action === 'verify'
          ? {
              username: q('#verify-user').value.trim(),
              os: q('#verify-os').value,
              app: q('#verify-app').value,
            }
          : {}),
      });
    const signal = editor.abort.signal;
    const fields = editor.q('#direct-settings'),
      srr = editor.q('#srr');
    const disabled = fields.disabled;
    editor.busy = root.disabled = fields.disabled = srr.disabled = true;
    notice(
      action === 'preview' || action === 'sync'
        ? 'Проверяем профиль, группы и форматы. Загрузка баз может занять до двух минут…'
        : 'Выполняем операцию…',
    );
    try {
      if (
        action === 'preview' &&
        opts.detect &&
        apps.some(([k, , , type]) => type && opts.clients.includes(k)) &&
        !catalog
      ) {
        catalog = await call('catalog');
        if (signal.aborted) return;
        sources();
        Object.assign(opts, options());
      }
      const v = await call(action);
      if (signal.aborted) return;
      notice('');
      if (action === 'verify') {
        notice('HTTP ' + v.probe.http + ' · ' + v.probe.detail, !v.probe.matched);
        return;
      }
      if (action === 'catalog') {
        q('#client-preview').hidden = true;
        catalog = v;
        sources();
        notice('Настройки подключения загружены.');
        return;
      }
      if (action === 'preview') {
        result(v, opts);
        return;
      }
      active = data.clients = v.active;
      catalog = null;
      render();
      notice(
        {
          pause: 'Оба вида обновлений остановлены.',
          rollback: 'Публикация отменена.',
          sync: 'Профиль обновлён.',
        }[action],
      );
    } catch (err) {
      if (signal.aborted) return;
      if (['rollback', 'sync', 'pause'].includes(action)) {
        try {
          const state = await call('status');
          if (signal.aborted) return;
          active = data.clients = state.active;

          render();
        } catch {}
      }
      notice(err.message, true);
    } finally {
      if (!signal.aborted) {
        root.disabled = editor.busy = srr.disabled = false;
        fields.disabled = disabled;
      }
    }
  };
  render();
}
