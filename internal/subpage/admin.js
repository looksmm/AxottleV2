if (customElements.get('axottle-subpage')) return;
const workspace = () => sessionStorage.getItem('axo.workspace') || '';
const esc = (value) =>
  String(value ?? '').replace(
    /[&<>"']/g,
    (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c],
  );
const styles = `
axottle-subpage .preview{margin:auto;padding:16px;border:1px solid var(--axo-border);border-radius:20px;background:var(--axo-card,var(--axo-bg,#fafafa));color:var(--axo-text);width:min(1150px,96vw);max-height:96dvh}
axottle-subpage .preview::backdrop{background:#12141d82;backdrop-filter:blur(4px)}
axottle-subpage .preview .tools{display:flex;align-items:center;gap:12px;flex-wrap:wrap;justify-content:space-between;margin-bottom:12px}
axottle-subpage .preview iframe{display:block;margin:auto;border:1px solid var(--axo-border);border-radius:14px;width:100%;height:min(78dvh,820px);background:#f4f8fc}
axottle-subpage .preview.mobile iframe{max-width:390px}

axottle-subpage .delivery-info{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(158px,100%),1fr));gap:12px;overflow-wrap:anywhere}
axottle-subpage .split{display:grid;grid-template-columns:minmax(265px, .8fr) minmax(0,1.35fr);gap:20px;align-items:start}
axottle-subpage .field{display:grid;gap:6px;min-width:0}
axottle-subpage input:not([type=checkbox]),axottle-subpage select,axottle-subpage textarea{width:100%}
axottle-subpage .pickers{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:16px}
axottle-subpage .app-list{margin:0;padding:0;list-style:none}
axottle-subpage .app-list li{display:flex;align-items:center;gap:9px;min-height:53px;border-bottom:1px solid var(--axo-border);padding:7px 0;flex-wrap:wrap}
axottle-subpage .app-list li:last-child{border-bottom:none}
axottle-subpage .app-list .name{display:flex;align-items:center;flex:1;min-width:110px;gap:9px;overflow-wrap:anywhere}
axottle-subpage .app-list .name b{font-weight:550}
axottle-subpage .app-list .name small{min-width:18px}
axottle-subpage .changes{font-size:13px;color:var(--axo-text-muted);line-height:1.55}
axottle-subpage .block{border-top:1px solid var(--axo-border);padding-top:12px}
axottle-subpage .block summary{overflow-wrap:anywhere}
axottle-subpage .block textarea{min-height:84px;resize:vertical}
@media(max-width:1090px){axottle-subpage .split{grid-template-columns:1fr}}
@media(max-width:650px){axottle-subpage .pickers{grid-template-columns:1fr} axottle-subpage .app-list li .name{flex-basis:100%}}
`;
const osNames = {
  ios: 'iOS',
  android: 'Android',
  macos: 'macOS',
  windows: 'Windows',
  linux: 'Linux',
  androidTV: 'Android TV',
  appleTV: 'Apple TV',
};
const info = { cards: 'Карточки', expanded: 'Подробно', collapsed: 'Свёрнуто', hidden: 'Скрыть' };
const guides = {
  cards: 'Карточки',
  accordion: 'Раскрывающиеся блоки',
  minimal: 'Компактно',
  timeline: 'Шаги',
};
function select(key, label, items, current, disabled = false) {
  return `<label class="field">${label}<select name="${key}" ${disabled ? 'disabled' : ''}>${items.map(([v, t]) => `<option value="${esc(v)}" ${String(current) === String(v) ? 'selected' : ''}>${esc(t)}</option>`).join('')}</select></label>`;
}
const check = (k, label, v) =>
  `<label class="check"><input name="${k}" type="checkbox" ${v ? 'checked' : ''}>${label}</label>`;
class Editor extends HTMLElement {
  connectedCallback() {
    this.classList.add('axo-panel-editor');
    this.sync();
  }
  disconnectedCallback() {

    this.cancel?.abort();
    this.project = null;
  }
  sync() {
    if (this.project !== workspace()) {
      this.project = workspace();
      this.load('', '');
    }
  }
  async request(connection, page, save, signal) {
    const q = new URLSearchParams();
    if (connection) q.set('connection_id', connection);
    if (page) q.set('page_id', page);
    const response = await fetch('/api/v1/subscription-page/remnawave?' + q, {
      headers: { 'X-Axottle-Project': this.project, 'Content-Type': 'application/json' },
      method: save ? 'PUT' : 'GET',
      cache: 'no-store',
      signal,
      body: save ? JSON.stringify({ revision: this.data.revision, settings: this.settings }) : undefined,
    });
    const result = await response.json().catch(() => ({}));
    if (!response.ok) throw Error(result.error || 'Запрос не выполнен. Код ' + response.status);
    if (
      result.project_id !== this.project ||
      workspace() !== this.project ||
      (connection && connection !== result.connection_id) ||
      (page && page !== result.page_id)
    )
      throw Error('Выбран другой проект или страница. Перечитайте данные.');
    return result;
  }
  shell(body) {
    this.innerHTML = `<style>${panelStyle}${styles}</style><div class="stack">
   <header><div><h1>Страница подписок</h1><p>Настройки Remnawave и предпросмотр «Горизонта»</p></div><div class="actions">
   ${this.data ? '<button type="button" data-preview>Предпросмотр</button>' : ''}
   <button type="button" data-refresh data-icon="refresh">Обновить</button>
   ${this.data?.deploy ? '<button type="button" data-save data-icon="save" data-variant="primary" disabled>Сохранить в Remnawave</button>' : ''}
   </div></header>
   <div role="status"></div>
   ${
     this.connections?.length
       ? `<section class="pickers">
    ${select(
      'connection',
      'Подключение',
      this.connections.map((x) => [x.id, x.name]),
      this.cid,
    )}
    ${
      this.pages?.length
        ? select(
            'page',
            'Страница',
            this.pages.map((p) => [p.uuid, p.name]),
            this.pid,
          )
        : ''
    }
   </section>`
       : ''
   }
   ${this.cid ? '<section class="stack" data-delivery></section>' : ''}
   ${body}</div>`;
    decoratePanel(this);
    const delivery = this.querySelector('[data-delivery]');
    if (delivery) this.serverStatus(delivery);
    this.querySelector('[data-refresh]').onclick = async () => {
      if (await this.leave()) this.load(this.cid, this.pid);
    };
    this.querySelector('[data-save]')?.addEventListener('click', () => this.save());
    this.querySelector('[data-preview]')?.addEventListener('click', () => this.preview());
    for (const key of ['connection', 'page']) {
      const pick = this.querySelector('[name="' + key + '"]');
      if (pick)
        pick.onchange = async () => {
          if (!(await this.leave())) {
            pick.value = key === 'connection' ? this.cid : this.pid;
            return;
          }
          this.load(key === 'connection' ? pick.value : this.cid, key === 'connection' ? '' : pick.value);
        };
    }
  }
  async serverStatus(slot, action, previous) {
    const { signal } = this.cancel;
    const project = this.project;
    const connection = this.cid;
    if (signal.aborted || workspace() !== project || !this.contains(slot)) return;
    if (action) {
      const prompts = {
        install: 'Запустить службу на подготовленном сервере? DNS останется без изменений.',
        update: 'Применить подготовленную сборку? Во время обновления возможен короткий перерыв в выдаче.',
        move: 'Перенести выдачу на ' + previous.target + '? Это изменит DNS для всех ссылок домена.',
        rollback: 'Вернуть выдачу на ' + previous.origin + '? Это изменит DNS для всех ссылок домена.',
      };
      const titles={install:'Запустить службу',update:'Обновить сервер',move:'Перенести выдачу',rollback:'Вернуть выдачу'};
      const dns=['move','rollback'].includes(action);
      if(!titles[action] || (dns && !previous.domain))return;
      if(!(await this.confirmAction(prompts[action],titles[action],dns?previous.domain:'',dns)))return;
      if(signal.aborted||workspace()!==project||connection!==this.cid||!this.contains(slot))return;
    }
    const display = (content) => {
      slot.innerHTML = content;
      decoratePanel(slot);
      for (const button of slot.querySelectorAll('button[data-server-action]')) {
        button.onclick = () => this.serverStatus(slot, button.dataset.serverAction, current);
      }
    };
    let current;
    const check = '<button type="button" data-server-action="" data-icon="refresh">Проверить</button>';
    slot.innerHTML = '<h2>Сервер выдачи</h2><p role="status">' +
      (action ? 'Выполняется операция. Дождитесь подтверждения…' : 'Проверяем DNS, HTTPS и синхронизацию…') + '</p>';
    try {
      const response = await fetch('/api/v1/subscription-page/server?' + new URLSearchParams({ connection_id: connection }), {
        method: action ? 'POST' : 'GET',
        headers: { 'X-Axottle-Project': project, 'Content-Type': 'application/json' },
        body: action ? JSON.stringify({ action, domain: previous.domain, revision: previous.revision }) : undefined,
        signal, cache: 'no-store',
      });
      const result = await response.json().catch(() => ({}));
      if (signal.aborted || !this.contains(slot) || project !== workspace() || connection !== this.cid) return;
      if (!response.ok) throw Error(result.error || 'Служба не ответила. Повторите проверку.');
      if (result.project_id !== project || result.connection_id !== connection) throw Error('Выберите подключение заново.');
      const s = current = result.server;
      if (!s) {
        display(`<div class="row"><div><h2>Сервер выдачи</h2><p>Внешний сервер не подключён. Действует текущая выдача Remnawave.</p></div>
          <a class="button" target="_blank" rel="noopener noreferrer" href="https://github.com/looksmm/AxottleV2/blob/main/docs/subscription-page.md#сервер-выдачи">Как подключить</a></div>`);
        return;
      }
      if (action === 'rollback') return this.serverStatus(slot);
      const active = s.current === s.target;
      const button = (op, text, disabled = false) =>
        `<button type="button" data-server-action="${op}" ${disabled ? 'disabled' : ''}>${text}</button>`;
      const status = s.ready ? (active ? 'Выдача активна' : 'Готов к переносу') : 'Требуется проверка';
      display(`<div class="row"><div class="actions"><h2>Сервер выдачи</h2><span class="state ${s.ready ? 'live' : ''}">${status}</span></div>
        <div class="actions">${check}${result.manage ? (
          (s.installed ? button('update', 'Обновить службу') : !active ? button('install', 'Установить') : '') +
          (active ? button('rollback', 'Вернуть на ' + esc(s.origin), !s.origin_ready) :
            button('move', 'Перенести', !s.ready || !s.origin_ready))) : ''}</div></div>
        <div class="delivery-info">
          <div><small>Домен подписок</small><strong>${esc(s.domain)}</strong></div>
          <div><small>Сейчас в DNS</small>${esc(s.current)}</div>
          <div><small>Сервер выдачи</small>${esc(s.target)}</div>
          <div><small>HTTPS</small>${s.https ? 'Сертификат · ' + esc(s.days) + ' дн.' : 'Нет подтверждения'}</div>
          <div><small>Remnawave</small>${s.synced ? 'Синхронизировано · ' + esc(s.pages) : 'Нет синхронизации'}</div>
        </div>
        <p>Проверка с исходного сервера · ${s.checked ? (s.healthy ? 'Страница и выдача доступны' : 'Ошибка') + ' · ' + new Date(s.checked * 1000).toLocaleString('ru-RU') : 'Нет свежих данных'}</p>
        ${s.problem ? '<p class="err">' + esc(s.problem) + '</p>' : ''}
        ${!s.origin_ready ? '<p class="err">Проверка прежнего сервера не прошла. Изменение DNS приостановлено.</p>' : ''}
        <p>${action === 'move' ? 'Запись DNS обновлена. Пока обновляется кэш, часть клиентов обращается к прежнему адресу. ' : ''}
        Перенос касается всех ссылок этого домена. Домены франшиз настраиваются отдельно.</p>`);
    } catch (e) {
      if (!signal.aborted && this.contains(slot))
        display(`<div class="row"><div><h2>Сервер выдачи</h2><p class="err">${esc(e.message)}</p></div>${check}</div>`);
    }
  }
  async preview() {
    const data = this.data;
    const template = this.querySelector('[data-preview]');
    template.disabled = true;
    try {
      const res = await fetch('/axottle-assets/subscription-preview.txt', {
        cache: 'no-store',
        signal: this.cancel.signal,
      });
      const doc = await res.text();
      if (!res.ok || !doc.includes('@@SAMPLE@@')) throw Error();
      if (data !== this.data || !this.isConnected) return;
      const dialog = document.createElement('dialog');
      dialog.className = 'preview';
      dialog.setAttribute('aria-label', 'Предпросмотр «Горизонта»');
      dialog.innerHTML = `<div class="tools"><div><h2>Горизонт</h2><p>Демонстрационные данные · ${esc(data.name)}</p></div><div class="actions">
        <button type="button" data-width>Телефон</button><button type="button" data-close>Закрыть</button></div></div>
        <iframe title="Предпросмотр страницы подписки" sandbox="allow-scripts" referrerpolicy="no-referrer"></iframe>`;
      const mobile = dialog.querySelector('[data-width]');
      mobile.onclick = () => {
        mobile.textContent = dialog.classList.toggle('mobile') ? 'На всю ширину' : 'Телефон';
      };
      dialog.querySelector('[data-close]').onclick = () => dialog.close();
      dialog.onclose = () => dialog.remove();
      decoratePanel(dialog);
      // Data stays in a sandboxed preview. Never interpolate untrusted strings into executable code.
      const sample = JSON.stringify({ settings: this.settings, platform: this.os || '' }).replaceAll(
        '<',
        '\\u003c',
      );
      dialog.querySelector('iframe').srcdoc = doc.replace('@@SAMPLE@@', () => sample);
      this.append(dialog);
      dialog.showModal();
    } catch {
      if (this.isConnected && this.data === data)
        this.show('Не удалось открыть предпросмотр. Обновите страницу и повторите попытку.', true);
    } finally {
      template.disabled = false;
    }
  }
  leave() {
    return !this.saving && (!this.dirty || this.confirmAction('Несохранённые изменения страницы будут потеряны.', 'Продолжить без сохранения', '', true));
  }
  async load(cid, pid) {
    this.cancel?.abort();
    this.cancel = new AbortController();
    const { signal } = this.cancel;
    this.dirty = false;
    this.saving = false;
    this.data = null;
    this.connections = [];
    this.pages = [];
    this.cid = '';
    this.pid = '';
    this.shell('<p class="note">' + (this.project ? 'Загрузка…' : 'Выберите проект в панели.') + '</p>');
    if (!this.project) return;
    try {
      const first = await this.request('', '', false, signal);
      if (signal.aborted) return;
      this.connections = first.connections;
      if (!this.connections.length) {
        this.shell('<p class="note">Добавьте подключение в разделе Remnawave.</p>');
        return;
      }
      this.cid = this.connections.some((c) => c.id === cid) ? cid : this.connections[0].id;
      const list = await this.request(this.cid, '', false, signal);
      if (signal.aborted) return;
      this.pages = list.pages;
      if (!this.pages.length) {
        this.shell('<p class="note">В Remnawave ещё нет страниц.</p>');
        return;
      }
      this.pid = (
        this.pages.find((p) => p.uuid === pid) ||
        this.pages.find((p) => p.uuid === '00000000-0000-0000-0000-000000000000') ||
        this.pages[0]
      ).uuid;
      const data = await this.request(this.cid, this.pid, false, signal);
      if (signal.aborted) return;
      this.render(data);
    } catch (e) {
      if (!signal.aborted) {
        this.shell('');
        this.show(e.message, true);
      }
    }
  }
  show(message, error = false) {
    const out = this.querySelector('[role=status]');
    out.classList.toggle('err', error);
    out.textContent = message;
    if (message) out.scrollIntoView({ block: 'nearest' });
  }
  async save() {
    if (!this.data?.deploy || this.saving || !this.dirty || this.project !== workspace()) return;
    if (!this.querySelector('form').reportValidity()) return;
    if (!(await this.confirmAction('Страница «' + this.data.name + '» обновится в Remnawave.', 'Сохранить страницу'))) return;
    const { signal } = this.cancel;
    this.saving = true;
    this.querySelector('.stack').inert = true;
    try {
      const data = await this.request(this.cid, this.pid, true, signal);
      if (signal.aborted) return;
      this.render(data);
      this.show(
        'Страница «' +
          data.name +
          '» сохранена и перечитана из Remnawave. При включённой синхронизации изменения появятся после следующей проверки.',
      );
    } catch (e) {
      if (!signal.aborted) this.show(e.message, true);
    } finally {
      if (!signal.aborted) {
        this.saving = false;
        this.querySelector('.stack').inert = false;
      }
    }
  }
  changed() {
    this.dirty = JSON.stringify(this.settings) !== JSON.stringify(this.data.settings);
    const save = this.querySelector('[data-save]');
    if (save) save.disabled = !this.dirty;
    this.querySelector('[data-changes]').textContent = this.dirty ? 'Есть несохранённые изменения.' : '';
  }
  render(data) {
    this.data = data;
    this.settings = structuredClone(data.settings);
    this.dirty = false;
    const d = this.settings;
    const platforms = Object.keys(d.apps);
    if (!platforms.includes(this.os)) this.os = platforms.includes('ios') ? 'ios' : platforms[0];
    this.app = 0;
    const field = (k, label, t = 'text') =>
      `<label class="field">${label}<input type="${t}" name="${k}" value="${esc(d[k])}" ${k === 'brand' || k === 'support' ? 'required' : ''}></label>`;
    this.shell(`<form class="split">
   <div class="stack"><section class="stack"><h2>Оформление</h2>
   ${field('brand', 'Название сервиса')}${field('logo', 'Ссылка на логотип', 'url')}${field('support', 'Ссылка на поддержку', 'url')}
   ${field('title', 'Заголовок вкладки')}${field('description', 'Описание страницы')}
   </section><section class="stack"><h2>Блоки страницы</h2>
   ${select('info', 'Сведения о подписке', Object.entries(info), d.info)}
   ${select('guide', 'Инструкции по установке', Object.entries(guides), d.guide)}
   ${check('hide_link', 'Скрыть кнопку получения ссылки', d.hide_link)}
   ${check('show_keys', 'Показывать ключи подключения', d.show_keys)}
   </section></div>
   <div class="stack">
   <section class="stack"><div><h2>Приложения</h2><p>Первое приложение открывается по умолчанию. Отметка рекомендации отображается отдельно.</p></div>
    ${select(
      'platform',
      'Платформа',
      platforms.map((os) => [os, osNames[os] || os]),
      this.os,
    )}
    <div data-apps></div></section>
   <section class="stack"><div><h2>Инструкции и кнопки</h2><p>Здесь можно изменить текст и внешние ссылки. Адреса импорта сохраняются из Remnawave.</p></div><div data-blocks></div></section>
   </div></form><div class="changes" data-changes></div>
   <p class="note">${data.deploy ? 'Изменения записываются только в выбранную страницу. Служба Remnawave загружает настройки при запуске. После сохранения перезапустите её.' : 'Только просмотр. Для сохранения нужны права на изменение Remnawave и публикацию страницы.'}</p>`);
    const form = this.querySelector('form');
    form.onsubmit = (e) => e.preventDefault();
    form.querySelectorAll('input,select').forEach((input) => {
      const k = input.name;
      if (k === 'platform') {
        input.onchange = () => {
          this.os = input.value;
          this.app = 0;
          this.renderApps();
        };
        return;
      }
      input.disabled = !data.deploy;
      input.oninput = () => {
        d[k] = input.type === 'checkbox' ? input.checked : input.value;
        this.changed();
      };
    });
    this.renderApps();
  }
  renderApps() {
    const target = this.querySelector('[data-apps]');
    const apps = this.settings.apps[this.os] || [];
    const enabled = this.data.deploy;
    const move = (idx, up) =>
      `<button type="button" data-size="sm" data-index="${idx}" data-step="${up ? -1 : 1}" aria-label="${up ? 'Выше' : 'Ниже'} · ${esc(apps[idx].name)}" ${!enabled || (up ? !idx : idx === apps.length - 1) ? 'disabled' : ''}>${up ? '↑' : '↓'}</button>`;
    target.innerHTML = apps.length
      ? `<ol class="app-list">${apps.map((app, i) => `<li><div class="name"><small>${i + 1}</small><b>${esc(app.name)}</b></div>${check('feature-' + i, 'Рекомендовать', app.featured)}<div class="actions">${move(i, true)}${move(i, false)}</div></li>`).join('')}</ol>`
      : '<p>Приложения не настроены.</p>';
    decoratePanel(target);
    target.querySelectorAll('button').forEach(
      (b) =>
        (b.onclick = () => {
          if (!enabled) return;
          const i = Number(b.dataset.index),
            j = i + Number(b.dataset.step),
            selected = apps[this.app];
          [apps[i], apps[j]] = [apps[j], apps[i]];
          this.app = apps.indexOf(selected);
          this.renderApps();
          this.changed();
        }),
    );
    target.querySelectorAll('input').forEach((input, i) => {
      input.disabled = !enabled;
      input.onchange = () => {
        apps[i].featured = input.checked;
        this.changed();
      };
    });
    this.renderBlocks();
  }
  renderBlocks() {
    const target = this.querySelector('[data-blocks]');
    const apps = this.settings.apps[this.os] || [],
      current = apps[this.app];
    if (!current) {
      target.textContent = 'Выберите другую платформу.';
      return;
    }
    const langs = [...new Set(current.blocks.flatMap((b) => Object.keys(b.title)))];
    if (!langs.includes(this.lang)) this.lang = langs.includes('ru') ? 'ru' : langs[0];
    const lang = this.lang;
    const edits = [];
    const field = (obj, k, label, type = 'text') => {
      if (!Object.hasOwn(obj, k)) return '';
      const idx = edits.push({ obj, k }) - 1;
      return `<label class="field">${esc(label)}${type === 'area' ? `<textarea data-edit="${idx}" rows="4">${esc(obj[k])}</textarea>` : `<input data-edit="${idx}" type="${type}" value="${esc(obj[k])}">`}</label>`;
    };
    target.innerHTML = `<div class="stack"><div class="pickers">${select(
      'app',
      'Приложение',
      apps.map((a, i) => [i, a.name]),
      this.app,
    )}${select(
      'lang',
      'Язык',
      langs.map((x) => [x, x.toUpperCase()]),
      lang,
    )}</div>
  ${current.blocks
    .map(
      (b, i) => `<details class="block"><summary>${i + 1}. ${esc(b.title[lang] || 'Инструкция')}</summary>
  <div class="stack">${field(b.title, lang, 'Заголовок')}${field(b.description, lang, 'Описание', 'area')}
  ${b.buttons.map((button, j) => field(button.text, lang, 'Кнопка ' + (j + 1)) + (button.url ? field(button, 'url', 'Ссылка для всех языков', 'url') : '')).join('')}</div></details>`,
    )
    .join('')}</div>`;
    decoratePanel(target);
    target.querySelector('[name=app]').onchange = (e) => {
      this.app = Number(e.target.value);
      this.renderBlocks();
    };
    target.querySelector('[name=lang]').onchange = (e) => {
      this.lang = e.target.value;
      this.renderBlocks();
    };
    target.querySelectorAll('[data-edit]').forEach((input) => {
      input.disabled = !this.data.deploy;
      const { obj, k } = edits[Number(input.dataset.edit)];
      input.oninput = () => {
        obj[k] = input.value;
        this.changed();
      };
    });
  }
}
customElements.define('axottle-subpage', Editor);
