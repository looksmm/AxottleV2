if (customElements.get('axottle-subpage')) return;
const workspace = () => sessionStorage.getItem('axo.workspace') || '';
const editorStyle = `
axottle-subpage .split{display:grid;grid-template-columns: minmax(255px,300px) minmax(0,1fr);gap:20px;align-items:start}
axottle-subpage .controls [aria-pressed=true]{border-color:var(--axo-accent);color:var(--axo-accent)}
axottle-subpage .frame{overflow:hidden;isolation:isolate;border:1px solid var(--axo-border);border-radius:var(--axo-radius-lg,20px)}
axottle-subpage .mobile{max-width:390px;margin:0 auto}
axottle-subpage .frame>div{display:block}
axottle-subpage .field{display:grid;gap:6px}
axottle-subpage input:not([type=checkbox]),axottle-subpage select{width:100%}
axottle-subpage .controls{display:flex;align-items:center;gap:10px;justify-content:space-between;flex-wrap:wrap}
axottle-subpage .controls label{max-width:100%}
axottle-subpage .controls select{width:auto;max-width:100%}
axottle-subpage .titlebar{margin-bottom:20px}
axottle-subpage .editor-actions{display:flex;align-items:center;gap:10px;flex-wrap:wrap}
axottle-subpage pre{overflow-wrap:anywhere;white-space:pre-wrap;word-break:break-word}
@media(max-width:1060px){axottle-subpage .split{grid-template-columns:1fr}}
`;
const demoApps = ['Happ', 'INCY', 'Stash'].map((name) => ({
  name,
  blocks: [
    {
      title: { ru: 'Установите ' + name },
      description: { ru: 'Скачайте приложение и вернитесь к подписке.' },
      buttons: [
        { text: { ru: 'Скачать' }, type: 'external', link: 'https://demo.invalid/' },
        { text: { ru: 'Добавить подписку' }, type: 'subscriptionLink', link: '' },
      ],
    },
  ],
}));
const demoConfig = {
  platforms: Object.fromEntries(Object.keys(osLabels).map((k) => [k, { apps: demoApps }])),
  baseSettings: { hideGetLinkButton: false },
};
class Editor extends HTMLElement {
  connectedCallback() {
    this.classList.add('axo-panel-editor');
    this.sync();
    this.timer = setInterval(() => this.sync(), 400);
  }
  disconnectedCallback() {
    clearInterval(this.timer);
    clearTimeout(this.previewTimer);
    this.controller?.abort();
    this.project = null;
  }
  sync() {
    if (this.project === workspace()) return;
    this.project = workspace();
    this.load();
  }
  async call(action, body) {
    const response = await fetch('/api/v1/subscription-page/horizon/' + action, {
      method: action === 'page' ? 'GET' : action === 'draft' ? 'PUT' : 'POST',
      cache: 'no-store',
      headers: { 'X-Axottle-Project': this.project, 'Content-Type': 'application/json' },
      signal: this.controller.signal,
      body: body ? JSON.stringify(body) : undefined,
    });
    const data = await response.json().catch(() => ({}));
    if (!response.ok) throw Error(data.error || 'Запрос не выполнен. Код ' + response.status);
    if (data.project_id !== this.project || workspace() !== this.project)
      throw Error('Выбран другой проект.');
    return data;
  }
  async load() {
    this.controller?.abort();
    clearTimeout(this.previewTimer);
    this.controller = new AbortController();
    const { signal } = this.controller;
    this.busy = false;
    this.data = null;
    this.innerHTML = `<style>${panelStyle}</style><h1>Страница подписок</h1><p class="note">${this.project ? 'Загрузка…' : 'Выберите проект.'}</p>`;
    decoratePanel(this);
    if (!this.project) return;
    try {
      const data = await this.call('page');
      if (signal.aborted) return;
      this.data = data;
      this.render();
    } catch (err) {
      if (signal.aborted) return;
      this.querySelector('p').textContent = err.message;
      const retry = document.createElement('button');
      retry.textContent = 'Повторить';
      retry.onclick = () => this.load();
      this.append(retry);
      decorateActions(this);
    }
  }
  show(message, error = false) {
    const notice = this.querySelector('[role=status]');
    notice.textContent = message;
    notice.classList.toggle('err', error);
  }
  settings() {
    const out = { ...this.data.draft };
    for (const input of this.querySelectorAll('form [name]'))
      out[input.name] = input.type === 'checkbox' ? input.checked : input.value.trim();
    return out;
  }
  preview() {
    const state = this.querySelector('[data-state]').value;
    const settings = this.settings();
    account(
      this.querySelector('[data-preview]'),
      settings,
      demoConfig,
      {
        username: 'Алексей',
        daysLeft: 30,
        expiresAt: new Date(Date.now() + (state === 'EXPIRED' ? -1 : 30) * 86400000).toISOString(),
        userStatus: state,
        isActive: state === 'ACTIVE',
        trafficLimit: '100 ГБ',
        trafficLimitBytes: '100000000000',
        trafficUsed: state === 'LIMITED' ? '100 ГБ' : '18,4 ГБ',
        trafficUsedBytes: state === 'LIMITED' ? '100000000000' : '18400000000',
        hwidDeviceLimit: 5,
        devices: [
          { platform: 'ios', name: 'iPhone 15 Pro' },
          { platform: 'macos', name: 'MacBook Air' },
        ],
      },
      'https://demo.invalid/sub/example',
    );
  }
  async action(action) {
    if (this.busy || !this.data.deploy || this.project !== workspace()) return;
    const body = { version: this.data.version };
    if (action === 'draft') {
      if (!this.querySelector('form').reportValidity()) return;
      body.draft = this.settings();
    } else {
      if (action === 'publish' && this.dirty) {
        this.show('Сначала сохраните черновик.', true);
        return;
      }
      if (
        !confirm(
          action === 'publish'
            ? 'Опубликовать сохранённый черновик на подключённой странице Remnawave?'
            : 'Вернуть обычную страницу Remnawave? Несохранённые правки будут потеряны.',
        )
      )
        return;
    }
    this.busy = true;
    const { signal } = this.controller;
    this.querySelector('.split').inert = true;
    this.querySelector('header').inert = true;
    try {
      const data = await this.call(action, body);
      if (signal.aborted) return;
      this.data = data;
      this.render();
      this.show(
        {
          draft: 'Черновик сохранён.',
          publish:
            'Настройки опубликованы. На подключённом сайте они появятся при следующем открытии страницы.',
          unpublish: 'Оформление отключено. Черновик сохранён.',
        }[action],
      );
    } catch (err) {
      if (!signal.aborted) this.show(err.message, true);
    } finally {
      if (!signal.aborted) {
        this.busy = false;
        this.querySelector('.split').inert = false;
        this.querySelector('header').inert = false;
      }
    }
  }
  render() {
    const data = this.data,
      d = data.draft;
    const field = (k, label, type = 'url', hint = 'https://') =>
      `<label class="field">${label}<input type="${type}" name="${k}" placeholder="${hint}" value="${html(d[k])}" ${type === 'text' ? 'maxlength="40" required' : 'maxlength="512"'}></label>`;
    const toggle = (k, label) =>
      `<label class="check"><input type="checkbox" name="${k}" ${d[k] ? 'checked' : ''}>${label}</label>`;
    const snippet =
      '<script src="/assets/axottle-horizon.js" data-settings="' +
      location.origin +
      '/subscription-theme/' +
      data.slug +
      '" referrerpolicy="no-referrer"></script>';
    this.dirty = false;
    this.innerHTML = `<style>${panelStyle}${editorStyle}</style>
   <header class="titlebar"><div><h1>Страница подписок</h1><p>«Горизонт» · Личный кабинет Remnawave</p></div>
    <div class="editor-actions"><span class="state ${data.published ? 'live' : ''}">${data.published ? 'Опубликовано' : 'Черновик'}</span>
    ${
      data.deploy
        ? `${data.published ? '<button data-op="unpublish">Отключить</button>' : ''}
    <button data-op="draft" data-icon="save">Сохранить</button>
    <button data-variant="primary" data-op="publish" ${data.version ? '' : 'disabled'}>Опубликовать</button>`
        : ''
    }</div>
   </header>
   <div role="status"></div>
   <div class="split"><div class="stack"><section><form>
   <h2>Оформление</h2>
   ${field('brand', 'Название сервиса', 'text', 'Название проекта')}
   <label class="field">Приложение по умолчанию<select name="preferred">${['', 'Happ', 'INCY'].map((app) => `<option value="${app}" ${app === d.preferred ? 'selected' : ''}>${app || 'Из Remnawave'}</option>`).join('')}</select></label>
   ${toggle('traffic', 'Расход трафика')}${toggle('devices', 'Устройства при наличии данных')}${toggle('qr', 'QR-код подписки')}
   ${field('status_url', 'Состояние сети')}${field('help_url', 'Помощь', 'url', 'Из Remnawave')}${field('renew_url', 'Продление подписки')}
   <small>Без ссылки продления кнопка скрыта. Список приложений и инструкции зависят от платформы в Remnawave.</small>
   </form></section>
   ${
     data.deploy
       ? `<section><details><summary>Подключение к Remnawave</summary>
   <p>Один раз подключите оформление на домене подписок. Публикация изменяет настройки уже подключённого сайта.</p>
   ${
     data.slug
       ? `<p><a download="axottle-horizon.js" href="/axottle-assets/subscription-horizon.js">Скачать axottle-horizon.js</a></p>
    <p>Поместите файл в /assets/ и вставьте тег после блока #sbpg перед закрытием body. Сохраните исходный шаблон.</p>
    <pre>${html(snippet)}</pre>`
       : '<p>Сохраните черновик, чтобы получить код подключения.</p>'
   }
   </details></section>`
       : ''
   }
   </div><div class="stack"><div class="controls"><div class="actions">
     <button data-view="wide" aria-pressed="true" data-size="sm">Компьютер</button>
     <button data-view="mobile" aria-pressed="false" data-size="sm">Телефон</button></div>
     <select data-state aria-label="Состояние для предпросмотра"><option value="ACTIVE">Активна</option><option value="EXPIRED">Истекла</option><option value="LIMITED">Лимит исчерпан</option></select>
   </div>
   <div><div class="frame"><div data-preview></div></div></div>
   <small>Предпросмотр на примере. При отсутствии данных об устройствах блок не появится у клиента.</small>
   </div></div>`;
    decoratePanel(this);
    const form = this.querySelector('form');
    if (!data.deploy) form.querySelectorAll('input,select').forEach((x) => (x.disabled = true));
    form.onsubmit = (e) => {
      e.preventDefault();
      this.action('draft');
    };
    form.oninput = () => {
      this.dirty = true;
      this.show('Есть несохранённые изменения.');
      clearTimeout(this.previewTimer);
      this.previewTimer = setTimeout(() => this.preview(), 180);
    };
    this.querySelector('[data-state]').onchange = () => this.preview();
    this.querySelectorAll('[data-op]').forEach((x) => (x.onclick = () => this.action(x.dataset.op)));
    const setView = (mobile) => {
      this.mobile = mobile;
      this.querySelector('.frame').classList.toggle('mobile', mobile);
      this.querySelectorAll('[data-view]').forEach((x) =>
        x.setAttribute('aria-pressed', String((x.dataset.view === 'mobile') === mobile)),
      );
    };
    this.querySelectorAll('[data-view]').forEach(
      (x) => (x.onclick = () => setView(x.dataset.view === 'mobile')),
    );
    setView(!!this.mobile);
    this.preview();
  }
}
customElements.define('axottle-subpage', Editor);
