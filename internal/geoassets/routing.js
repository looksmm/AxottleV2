// Runs in the GeoAssets route closure. Keep subscription actions scoped to
// the last saved revision, even when a draft is visible in the editor.
function mountRouting(editor, data, escape) {
  const root = editor.q('#srr');
  const q = (s) => root.querySelector(s);
  let info = data.routing;
  let view = null;
  let connection = info?.connection || (info?.connections?.length === 1 ? info.connections[0].id : '');
  let selected = '';
  const notice = (message, failed = false) => {
    const el = q('[role=status]');
    if (!el) return;
    el.textContent = message;
    el.classList.toggle('error', failed);
  };
  function render() {
    if (!info) {
      root.innerHTML = '<p>Сохраните настройки GeoAssets, чтобы подключить профиль к Remnawave.</p>';
      return;
    }
    editor.q('#sync-warning').hidden = !info.auto || info.pending;
    if (!info.allowed) {
      root.innerHTML =
        '<p>' +
        escape(
          info.message ||
            'Для управления выдачей нужны права geo_assets.manage, remnawave.manage и subscription_page.deploy.',
        ) +
        '</p>';
      return;
    }
    if (!info.connections.length && !info.link) {
      root.innerHTML = '<p>В проекте нет подключения Remnawave. Добавьте его в разделе Remnawave.</p>';
      return;
    }
    const bound = !!info.link;
    const attached = info.connections.some((c) => c.id === connection);
    const ready = view && !view.drift && !info.pending;
    const options = (view?.rules || [])
      .map(
        (rule, i) =>
          `<option value="rule-${i}" ${rule.selectable ? '' : 'disabled'}>${rule.position} · ${escape(rule.name)}${rule.selectable ? '' : ' · требуется проверка'}</option>`,
      )
      .join('');
    root.innerHTML = `<div class="line"><h3>Выдача через Remnawave</h3><span class="state ${info.auto && !info.pending ? 'live' : ''}">${info.pending ? 'Нужна сверка' : info.auto ? 'Автосинхронизация включена' : bound ? 'Ручное обновление' : 'Нет привязки'}</span></div>
  ${bound ? `<p>Правило <b>${escape(info.rule)}</b> · ${info.pending ? 'обновите правила для сверки' : info.current ? 'последняя запись соответствует профилю' : 'профиль изменился после записи'}.</p>` : ''}
  <div class="inline-row srr-row"><label>Подключение<select id="rw-connection" ${bound ? 'disabled' : ''}>
  <option value="">${bound ? 'Подключение недоступно' : 'Выберите подключение'}</option>
  ${info.connections.map((c) => `<option value="${escape(c.id)}">${escape(c.name)}</option>`).join('')}</select></label>
  <button type="button" data-srr="inspect" data-icon="refresh" ${attached ? '' : 'disabled'}>${view ? 'Обновить правила' : 'Загрузить правила'}</button></div>
  ${view?.global ? '<p class="hint">В общих заголовках Remnawave уже есть routing. Проверьте фактический ответ подписки.</p>' : ''}
  ${view?.drift ? '<p class="hint">Правило изменилось в Remnawave. Запись и откат остановлены, чтобы сохранить внешние изменения.</p>' : ''}
  ${
    ready
      ? `<label>Правило выдачи Happ<select id="rw-rule" ${bound ? 'disabled' : ''}>
    <option value="">Выберите активное правило XRAY_JSON</option>${options}
    ${!bound && view.insert ? `<option value="create">Создать отдельное правило Happ · позиция ${view.insert}</option>` : ''}
  </select></label>
  <div id="rw-detail" hidden class="stack">
   <p id="rw-scope"></p>
   <label class="check" id="rw-wide"><input type="checkbox" id="rw-accept">Понимаю, что правило может затронуть и другие приложения</label>
   <label class="check"><input type="checkbox" id="rw-auto" ${info.auto ? 'checked' : ''}>Обновлять routing при сохранении изменений Direct и версии баз</label>
   <small>Заголовок получат все подписки, попавшие под это правило. Выбор Flow выше влияет только на шаблоны Xray. Применяется первое подходящее правило в Remnawave.</small>
   <div class="actions"><button type="button" data-srr="apply" data-variant="primary" data-icon="save">Применить к подписке</button>
    ${bound ? '<button type="button" data-srr="rollback" data-variant="outline">Откатить выдачу</button>' : ''}
   </div>
  </div>`
      : ''
  }
  ${
    bound
      ? `<div class="actions">${info.auto && !info.pending ? '<button data-size="sm" data-srr="pause">Выключить синхронизацию</button>' : ''}
  <button data-size="sm" data-variant="ghost" data-srr="forget">Снять привязку</button></div>`
      : ''
  }
  <div role="status" aria-live="polite"></div>
  ${
    attached
      ? `<hr><h3>Проверка выдачи</h3>
  <div class="inline-row srr-row">
   <label>Тестовый пользователь Remnawave<input type="text" id="rw-user" autocomplete="off" placeholder="Логин пользователя" maxlength="64"></label>
   <label>Платформа<select id="rw-os"><option value="android">Android</option><option value="ios">iOS</option><option value="windows">Windows</option><option value="macos">macOS</option></select></label>
   <button type="button" data-srr="verify">Проверить выдачу</button>
  </div>
  <small>Core запросит публичную подписку от имени Happ без HWID и сравнит заголовок с сохранённым. Запрос может попасть в историю подписки.</small>
  <div id="rw-result" aria-live="polite"></div>`
      : ''
  }`;
    q('#rw-connection').value = connection;
    q('#rw-connection').onchange = (e) => {
      connection = e.target.value;
      view = null;
      selected = '';
      render();
    };
    if (ready) {
      const select = q('#rw-rule');
      if (bound) selected = 'rule-' + (view.rules || []).findIndex((r) => r.name === info.rule);
      select.value = selected;
      select.onchange = () => {
        selected = select.value;
        detail();
      };
      q('#rw-accept').onchange = enable;
      detail();
    }
    decoratePanel(root);
    if (info.message) notice(info.message, info.failed);
  }
  function rule() {
    return selected.startsWith('rule-') ? view?.rules?.[Number(selected.slice(5))] : null;
  }
  function enable() {
    q('[data-srr=apply]').disabled = !q('#rw-wide').hidden && !q('#rw-accept').checked;
  }
  function detail() {
    const choice = rule(),
      create = selected === 'create';
    q('#rw-detail').hidden = !selected || (!create && !choice?.selectable);
    if (q('#rw-detail').hidden) return;
    q('#rw-wide').hidden = create || choice.happ_only;
    q('#rw-accept').checked = false;
    q('#rw-scope').textContent = create
      ? 'Будет создано правило «Axottle · Happ Direct» для User-Agent, начинающегося с Happ. Ответ будет в формате XRAY_JSON. Другие правила сохранятся.'
      : (choice.matches
          ? 'Заголовок совпадает с текущим профилем.'
          : choice.header
            ? 'Существующий routing будет заменён.'
            : 'Заголовок routing будет добавлен.') +
        (choice.happ_only ? ' Правило для Happ.' : ' Условие может включать другие клиенты.');
    enable();
  }
  root.onclick = async (e) => {
    const button = e.target.closest('[data-srr]');
    if (
      !button ||
      button.disabled ||
      editor.busy ||
      !editor.isConnected ||
      editor.project !== sessionStorage.getItem('axo.workspace')
    )
      return;
    const action = button.dataset.srr;
    const body = {
      action,
      connection,
      version: data.version,
      revision: view?.revision || '',
      link: info.link || '',
    };
    if (action === 'apply') {
      body.create = selected === 'create';
      body.rule = body.create ? '' : rule().name;
      body.shared = q('#rw-accept').checked;
      body.auto = q('#rw-auto').checked;
      if (
        !confirm(
          (body.create ? 'Создать отдельное правило Happ' : 'Обновить «' + body.rule + '»') +
            ' для всех подходящих подписок? ' +
            (body.auto
              ? 'При сохранении Direct заголовок будет обновляться автоматически.'
              : 'Автосинхронизация будет выключена.'),
        )
      )
        return;
    }
    if (
      action === 'rollback' &&
      !confirm(
        (info.created ? 'Удалить созданное правило Happ' : 'Вернуть правило до первой привязки') +
          ' и выключить синхронизацию? Сохранённые настройки Direct останутся.',
      )
    )
      return;
    if (
      action === 'forget' &&
      !confirm(
        'Удалить привязку и резервную копию без изменения Remnawave? Откат через панель больше не будет доступен.',
      )
    )
      return;
    if (action === 'verify') {
      body.username = q('#rw-user').value.trim();
      body.os = q('#rw-os').value;
      if (!body.username) {
        q('#rw-user').focus();
        return;
      }
      q('#rw-result').textContent = 'Проверяем ответ подписки…';
    }
    const signal = editor.abort.signal;
    const fields = editor.q('#direct-settings');
    const wasDisabled = fields.disabled;
    editor.busy = true;
    root.disabled = true;
    fields.disabled = true;
    if (action !== 'verify') notice('Сверяем настройки Remnawave…');
    try {
      const v = await editor.call('POST', '/routing', body);
      if (signal.aborted || !root.isConnected) return;
      if (action === 'verify') {
        const el = q('#rw-result');
        el.textContent = 'HTTP ' + v.probe.http + ' · ' + v.probe.detail;
        el.className = v.probe.matched ? 'note' : 'hint';
        return;
      }
      info = data.routing = v.routing;
      view = action === 'inspect' ? v : null;
      selected = '';
      render();
      const messages = {
        apply:
          'Remnawave подтвердил запись. Проверьте выдачу тестовому пользователю и обновите подписку в Happ.',
        rollback: 'Выдача восстановлена. Автосинхронизация выключена.',
        pause: 'Автосинхронизация выключена. Выдача не изменена.',
        forget: 'Привязка снята. Выдача не изменена.',
      };
      if (messages[action] && q('[role=status]')) notice(messages[action]);
    } catch (error) {
      if (signal.aborted) return;
      if (action === 'verify') q('#rw-result').textContent = error.message;
      else {
        view = null;
        render();
        notice(error.message, true);
      }
    } finally {
      if (!signal.aborted) {
        root.disabled = false;
        fields.disabled = wasDisabled;
        editor.busy = false;
      }
    }
  };
  render();
}
