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
                textMap(b?.title) &&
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
async function get(url, options, timeout) {
  const cancel = new AbortController();
  const abort = () => cancel.abort();
  const timer = setTimeout(abort, timeout);
  const parent = options.signal;
  if (parent.aborted) abort();
  parent.addEventListener('abort', abort, { once: true });
  try {
    const response = await fetch(url, { ...options, signal: cancel.signal, cache: 'no-store' });
    if (!response.ok) throw Object.assign(Error(), { status: response.status });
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
function showSample(frame, signal, sample) {
  const view = frame.ownerDocument.defaultView;
  return new Promise((resolve, reject) => {
    let port;
    const failed = () => finish(false);
    const timer = setTimeout(failed, 16000);
    function finish(ok) {
      clearTimeout(timer);
      view.removeEventListener('message', ready);
      signal.removeEventListener('abort', failed);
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

class Editor extends HTMLElement {
  static get observedAttributes() {
    return ['lang', 'data-project'];
  }
  t = (ru, en) => (/^en\b/i.test(this.lang || document.documentElement.lang || 'ru') ? en : ru);
  connectedCallback() {
    this.classList.add('axo-panel-editor');
    this.language = new MutationObserver(() => {
      if (!this.lang) this.translate();
    });
    this.language.observe(document.documentElement, { attributes: true, attributeFilter: ['lang'] });
    this.sync();
  }
  disconnectedCallback() {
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
    void this.load('', '');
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
    this.cancel?.abort();
    this.cancel = new AbortController();
    this.state = state;
    this.cid = this.pid = '';
    this.connections = this.pages = [];
    this.data = this.settings = this.latest = this.server = null;
    this.note = this.serverError = this.problem = this.busy = '';
    this.dirty = this.saving = this.confirming = this.checking = this.previewing = false;
    this.app = 0;
  }
  denied() {
    this.clear('denied');
    this.draw();
  }
  async load(connection, page) {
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
      void this.serverStatus();
    } catch (e) {
      if (!this.active(signal)) return;
      if (rejected(e)) return this.denied();
      this.state = 'error';
      this.draw();
    }
  }
  empty() {
    this.state = 'empty';
    this.draw();
    if (this.cid) void this.serverStatus();
  }
  accept(data) {
    this.state = 'ready';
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
    if ((await this.leave()) && this.active(signal)) void this.load(connection, page);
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
    if (this.problem && !this.latest) return this.load(this.cid, this.pid);
    this.accept(this.latest || this.data);
    this.draw();
  }
  changed() {
    this.querySelector('[data-alert]').hidden = true;
    this.dirty = !equal(this.data.settings, this.settings);
    this.note = '';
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
    const { state, t, data, settings: d } = this;
    const opened = new Set([...this.querySelectorAll('details[open]')].map((el) => el.dataset.block));
    const message =
      state === 'error'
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
      <div class="stack" data-subpage="${state}">
        ${this.closest('[data-editor-page]') ? '' : `<h1 class="legacy-name">${t('Страница подписок', 'Subscription page')}</h1>`}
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
                ? `<button type="button" data-save data-icon="save" data-variant="primary" ${!this.dirty || this.problem ? 'disabled' : ''}>${t('Сохранить', 'Save')}</button>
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
        ${data ? this.form(d) : ''}
        ${this.cid && state !== 'error' ? '<section class="stack" data-delivery></section>' : ''}
      </div>`;
    decoratePanel(this);
    this.lock(this.busy);
    this.feedback();
    this.querySelector('[data-refresh]').onclick = () => this.switchTo(this.cid, this.pid);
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
    this.delivery();
    if (!data) return;
    const form = this.querySelector('form');
    form.onsubmit = (e) => e.preventDefault();
    form.querySelectorAll('input,select,textarea').forEach((input) => {
      const key = input.name;
      if (key === 'platform') {
        input.onchange = () => {
          this.platform = input.value;
          this.app = 0;
          this.renderApps();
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
  }
  form(d) {
    const t = this.t;
    const field = (key, label, type = 'text') =>
      `<label>${label}<input type="${type}" name="${key}" value="${esc(d[key])}" ${key === 'brand' ? 'required' : ''}></label>`;
    const title = (i, label) => `<div class="sub-heading"><b aria-hidden="true">0${i}</b><h2>${label}</h2></div>`;
    const options = (choices, key) =>
      Object.hasOwn(choices, d[key])
        ? Object.entries(choices)
        : [[d[key], t('Выберите оформление', 'Choose layout')], ...Object.entries(choices)];
    const platforms = Object.keys(d.apps);
    return `<form class="split" novalidate>
      <div class="stack">
        <section class="stack">${title(1, t('Оформление', 'Branding'))}
          ${field('brand', t('Название сервиса', 'Service name'))}
          ${field('logo', t('Логотип · HTTPS', 'Logo · HTTPS'), 'url')}
          ${field('support', t('Поддержка · HTTPS', 'Support · HTTPS'), 'url')}
          ${field('title', t('Заголовок вкладки', 'Browser tab title'))}
          ${field('description', t('Описание страницы', 'Page description'))}
        </section>
        <section class="stack">${title(2, t('Блоки страницы', 'Page sections'))}
          ${select('info', t('Сведения о подписке', 'Subscription details'), options(info(t), 'info'), d.info)}
          ${select('guide', t('Инструкции по установке', 'Installation guides'), options(guides(t), 'guide'), d.guide)}
          ${check('hide_link', t('Скрыть кнопку получения ссылки', 'Hide the get link button'), d.hide_link)}
          ${check('show_keys', t('Показывать ключи подключения', 'Show connection keys'), d.show_keys)}
        </section>
      </div>
      <div class="stack">
        <section class="stack">${title(3, t('Приложения', 'Applications'))}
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
        <section class="stack">${title(4, t('Инструкции и кнопки', 'Instructions and buttons'))}<div data-blocks></div></section>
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
            const fields =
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
        return {settings: this.settings, platform: this.platform || ''};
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
    return this.server?.manage === true && (!this.data || this.data.deploy === true);
  }
  delivery() {
    const slot = this.querySelector('[data-delivery]');
    if (!slot) return;
    const t = this.t;
    const title = `<h2>${t('Сервер выдачи', 'Delivery server')}</h2>`;
    const check = `<button type="button" data-server-action="" data-icon="refresh">${t('Проверить', 'Check')}</button>`;
    const server = this.server?.server;
    if (this.checking || (!this.server && !this.serverError)) {
      slot.innerHTML = `${title}<p role="status">${
        this.busy === 'server'
          ? t('Ожидаем подтверждения…', 'Waiting for confirmation…')
          : t('Проверяем DNS, HTTPS и синхронизацию…', 'Checking DNS, HTTPS and sync…')
      }</p>`;
    } else if (this.serverError) {
      const problem =
        this.serverError === 'changed'
          ? t('Состояние изменилось или сервер не готов.', 'The state changed or the server is not ready.')
          : this.serverError === 'pending'
            ? t(
                'Результат операции неизвестен. Сверьте состояние сервера перед повтором.',
                'Result unknown. Check the server before retrying.',
              )
            : t('Нет подтверждения от сервера выдачи.', 'No response from the delivery server.');
      slot.innerHTML = `<div class="row">${title}${check}</div><div role="alert" class="notice">${problem}</div>`;
    } else if (!server) {
      slot.innerHTML = `<div class="row"><div>${title}<p>${t(
        'Выдачу обслуживает Remnawave. Внешний сервер не подключён.',
        'Remnawave handles delivery. No external server is configured.',
      )}</p></div>
        <a class="button" data-icon="open" target="_blank" rel="noopener noreferrer"
          href="https://github.com/looksmm/AxottleV2/blob/main/docs/subscription-page.md#сервер-выдачи">${t('Как подключить', 'Setup guide')}</a></div>`;
    } else {
      const s = server;
      const active = s.current === s.target;
      const button = (action, label, disabled = false) =>
        `<button type="button" data-server-action="${action}" ${disabled ? 'disabled' : ''}>${label}</button>`;
      const status = !s.ready
        ? t('Требуется проверка', 'Check required')
        : active
          ? t('Выдача активна', 'Delivery active')
          : s.origin_ready
            ? t('Готов к переносу', 'Ready to switch')
            : t('Перенос приостановлен', 'Switch paused');
      const metric = (label, value) => `<div><small>${label}</small><strong>${esc(value)}</strong></div>`;
      const checked = Number.isFinite(s.checked) && s.checked > 0 ? new Date(s.checked * 1000) : null;
      const problem = s.problem ? t(s.problem, 'Check the delivery service, certificate and sync.') : '';
      slot.innerHTML = `<div class="row"><div class="sub-heading">${title}<span class="pill ${s.ready && (active || s.origin_ready) ? 'ok' : 'warn'}">${status}</span></div>
        <div class="actions">${check}${
          this.canManageServer()
            ? (s.installed
                ? button('update', t('Обновить службу', 'Update service'))
                : !active
                  ? button('install', t('Установить', 'Install'))
                  : '') +
              (active
                ? button('rollback', t('Вернуть выдачу', 'Restore delivery'), !s.origin_ready)
                : button('move', t('Перенести', 'Switch server'), !s.ready || !s.origin_ready))
            : ''
        }</div></div>
        <div class="delivery-info">
          ${metric(t('Домен подписок', 'Subscription domain'), s.domain)}
          ${metric(t('Сейчас в DNS', 'Current DNS'), s.current)}
          ${metric(t('Сервер выдачи', 'Delivery server'), s.target)}
          ${metric('HTTPS', s.https ? s.days + t(' дн.', ' days') : t('Не подтверждён', 'Unconfirmed'))}
          ${metric('Remnawave', s.synced ? t('Синхронизировано · ', 'Synced · ') + s.pages : t('Нет синхронизации', 'Not synced'))}
        </div>
        <div class="row divider"><span>${t('Проверка с исходного сервера', 'Origin check')}</span><span class="pill">
          ${
            checked
              ? (s.healthy ? t('Доступно', 'Available') : t('Ошибка', 'Failed')) +
                ' · ' +
                esc(checked.toLocaleString(t('ru-RU', 'en-GB')))
              : t('Нет свежих данных', 'No current data')
          }</span></div>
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
    decoratePanel(slot);
    slot.querySelectorAll('button[data-server-action]').forEach((button) => {
      button.onclick = () => {
        if (!button.disabled) void this.serverStatus(button.dataset.serverAction);
      };
    });
  }
  async serverStatus(action = '') {
    const { cid, project, t } = this;
    const { signal } = this.cancel;
    if (!this.active(signal) || this.checking || this.busy) return;
    const previous = this.server?.server;
    if (action) {
      if (!previous || !this.canManageServer()) return;
      const dns = action === 'move' || action === 'rollback';
      const prompts = {
        install: [
          t(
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
      if (!this.active(signal) || this.checking || this.busy || previous !== this.server?.server) return;
      this.lock('server');
    }
    this.serverError = '';
    this.checking = true;
    this.moved = false;
    this.delivery();
    try {
      const response = await get(
        '/api/v1/subscription-page/server?' + new URLSearchParams({ connection_id: cid }),
        {
          method: action ? 'POST' : 'GET',
          signal,
          headers: { 'X-Axottle-Project': project, 'Content-Type': 'application/json' },
          body: action ? JSON.stringify({ action, domain: previous.domain, revision: previous.revision }) : undefined,
        },
        action ? 140000 : 50000,
      );
      if (!this.active(signal)) return;
      const s = response?.server;
      if (
        response?.project_id !== project ||
        response.connection_id !== cid ||
        (s !== null &&
          (!object(s) ||
            !['target', 'origin', 'current', 'domain', 'revision'].every((k) => string(s[k]) && s[k]) ||
            ![s.target, s.origin].includes(s.current) ||
            s.target === s.origin ||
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
      this.server = response;
      this.moved = action === 'move';
    } catch (e) {
      if (!this.active(signal)) return;
      if (rejected(e)) return this.denied();
      this.server = null;
      this.serverError = e.status === 409 ? 'changed' : action ? 'pending' : 'unavailable';
    } finally {
      if (this.active(signal)) {
        this.checking = false;
        if (action) this.lock('');
        if (action === 'rollback' && this.server) void this.serverStatus();
        else this.delivery();
      }
    }
  }
}
customElements.define('axottle-subpage', Editor);
