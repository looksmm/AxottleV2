// Subscription routing applies to matched apps across all endpoints.
// Template bindings are independent and are never inferred from this list.
function mountClients(editor, data, escape) {
  const root = editor.q('#clients');
  const q = (s) => root.querySelector(s);
  const rights = data.routing;
  const active = data.clients;
  const prefs = data.delivery || {};
  const conn = rights?.connections || [];
  const apps = [
    ['happ', 'Happ'],
    ['incy', 'INCY'],
    ['xray', 'Xray JSON'],
    ['mihomo', 'Mihomo'],
    ['stash', 'Stash'],
    ['clash', 'Clash'],
    ['singbox', 'sing-box'],
  ];
  const names = (keys) =>
    apps
      .filter(([k]) => keys.includes(k))
      .map(([, label]) => label)
      .join(' · ');
  editor.deliveryOptions = null;
  if (!rights?.allowed) {
    root.innerHTML =
      '<small>' +
      (data.client_auto
        ? 'При сохранении правила обновляются в подписках.'
        : 'Для подключения подписок нужны права управления Remnawave и публикации подписок.') +
      '</small>';
    return;
  }
  if (active) {
    const settings = active.options;
    const pending = active.pending;
    root.innerHTML = `<div class="line"><h3>Подписки</h3><span class="state ${active.current && settings.detect ? 'live' : ''}">${pending ? 'Не завершено' : !active.current ? 'Есть изменения' : settings.detect ? 'Подключены' : 'Вручную'}</span></div>
    <p>${escape(names(settings.clients))}</p>
    <small>${pending ? 'Откатите незавершённое подключение перед повтором.' : settings.auto ? 'Happ и INCY получают ссылки на геобазы вместе с подпиской. Правила Default встроены в полные JSON Axottle. Для других форматов публикуются списки Direct.' : 'Автообновление выключено. Для отправки сохранённых правил нажмите «Обновить подписки».'}</small>
    ${!pending && !active.current ? '<p class="hint">В подписке остались предыдущие настройки. Сохраните изменения или повторите обновление.</p>' : ''}
    ${active.note ? '<p class="hint">' + escape(active.note) + '</p>' : ''}
    ${!pending && (!settings.auto || !active.current) ? '<div class="actions"><button data-client="sync" data-icon="refresh">Обновить подписки</button></div>' : ''}
    <details ${pending ? 'open' : ''}><summary>Параметры подписок</summary><div class="stack">
    <small>${settings.updates ? 'Базы обновляются ежедневно.' : 'Клиенты используют выбранную версию баз.'}</small>
    ${(active.skipped || []).map((t) => '<small>' + escape(t) + '</small>').join('')}
    <div class="actions">
    ${!pending && settings.auto && active.current && data.policy.default ? `<button data-client="${settings.updates ? 'pin' : 'daily'}" data-size="sm">${settings.updates ? 'Закрепить выбранную версию' : 'Обновлять базы ежедневно'}</button>` : ''}
    ${!pending && settings.auto ? '<button data-client="pause" data-size="sm">Остановить обновление подписок</button>' : ''}
    ${!pending && !settings.auto ? '<button data-client="resume" data-size="sm">Обновлять при сохранении</button>' : ''}
    <button data-client="rollback" data-size="sm">${pending ? 'Откатить подключение' : 'Отключить выдачу профиля'}</button>
    </div></div></details>`;
  } else {
    const all = prefs.all ?? true;
    root.innerHTML = `<label class="check"><input type="checkbox" id="apps-all" ${all ? 'checked' : ''}>Все совместимые приложения</label>
    <div id="app-list" class="source" ${all ? 'hidden' : ''}>${apps.map(([k, label]) => `<label class="check"><input type="checkbox" id="app-${k}" ${all || prefs.clients?.includes(k) ? 'checked' : ''}>${label}</label>`).join('')}</div>
    <small>${conn.length ? 'Настройки действуют для всех точек в подписке.' : 'Для выдачи клиентам подключите Remnawave в проекте.'}</small>
    <label ${conn.length > 1 ? '' : 'hidden'}>Remnawave<select id="client-connection"><option value="">Выберите подключение</option>${conn.map((c) => `<option value="${escape(c.id)}">${escape(c.name)}</option>`).join('')}</select></label>
    <details><summary>Параметры подписок</summary><div class="stack">
    <label class="check"><input type="checkbox" id="client-auto" ${(prefs.auto ?? true) ? 'checked' : ''}>Обновлять подписки при сохранении</label>
    <label class="check"><input type="checkbox" id="client-updates" ${prefs.updates ? 'checked' : ''}>Ежедневно обновлять базы для клиентов</label>
    ${rights.link ? `<small>Подключено отдельное правило Happ. После подключения общей выдачи она получит приоритет.</small><div class="actions"><button data-client="legacy" data-size="sm">Отключить отдельное правило Happ</button></div>` : ''}
    </div></details>`;
    const connection = q('#client-connection');
    connection.value = conn.length === 1 ? conn[0].id : prefs.connection || '';
    editor.deliveryOptions = () => ({
      all: q('#apps-all').checked,
      clients: apps.filter(([k]) => q('#app-' + k).checked).map(([k]) => k),
      auto: q('#client-auto').checked,
      updates: q('#client-updates').checked,
      connection: connection.value,
      detect: true,
      inline: true,
      sources: connection.value === prefs.connection ? prefs.sources || {} : {},
    });
    root.onchange = (e) => {
      if (e.target.id === 'apps-all') {
        const all = e.target.checked;
        q('#app-list').hidden = all;
        if (all) for (const [k] of apps) q('#app-' + k).checked = true;
      }
    };
  }
  root.onclick = async (e) => {
    const button = e.target.closest('[data-client]');
    if (!button || editor.busy || editor.project !== sessionStorage.getItem('axo.workspace')) return;
    if (editor.directDirty) {
      editor.notify('Сначала сохраните или отмените изменения.', true);
      return;
    }
    const action = button.dataset.client;
    const prompts = {
      rollback:
        'Отключить добавленные правила и удалить их копии шаблонов? Прежние правила Remnawave сохранятся.',
      resume: 'Включить обновление подписок при следующем сохранении?',
      daily: 'Каждый день проверять обновления Runet Freedom и выдавать проверенную пару баз?',
      pin: 'Закрепить для клиентов версию баз, выбранную в панели?',
      pause: 'Остановить обновление подписок правил и баз? Клиенты продолжат получать текущую версию.',
      legacy: 'Убрать отдельную привязку Happ и восстановить исходное правило Remnawave?',
      sync: 'Отправить сохранённые правила во все подходящие подписки?',
    };
    if (!confirm(prompts[action])) return;
    const signal = editor.abort.signal;
    const fields = editor.q('#direct-settings');
    editor.busy = fields.disabled = true;
    try {
      if (action === 'legacy') {
        const call = (a, extra = {}) =>
          editor.call('POST', '/routing', {
            action: a,
            version: data.version,
            connection: rights.connection,
            ...extra,
          });
        const found = await call('inspect');
        if (signal.aborted) return;
        if (found.routing?.link)
          await call('rollback', { link: found.routing.link, revision: found.revision });
      } else {
        await editor.call('POST', '/clients', { action, version: data.version, link: active.link });
      }
      if (!signal.aborted) await editor.load();
    } catch (err) {
      if (!signal.aborted) editor.notify(err.message, true);
    } finally {
      if (!signal.aborted) {
        editor.busy = false;
        fields.disabled = !data.manage;
      }
    }
  };
}
