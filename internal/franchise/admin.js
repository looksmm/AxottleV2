if (customElements.get('axottle-franchises')) return;
const workspace = () => sessionStorage.getItem('axo.workspace') || '';
const esc = (x) =>
  String(x ?? '').replace(
    /[<>"'&]/g,
    (k) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[k],
  );
const map = (v, f) => (v || []).map(f).join('');
const fmt = (n) => new Intl.NumberFormat('ru-RU').format(n);
const date = (d) => new Date(d).toLocaleString('ru-RU', { dateStyle: 'short', timeStyle: 'short' });
const btn = (label, a, style = 'outline', size = 'sm', disabled = false) =>
  `<button type="button" data-do="${a}" ${a==='load'?'data-icon="refresh"':a==='create'?'data-icon="plus"':''} data-variant="${style}" data-size="${size}" ${disabled ? 'disabled' : ''}>${esc(label)}</button>`;
const heading = (t, d = '') => `<div><h2>${esc(t)}</h2>${d ? `<small>${esc(d)}</small>` : ''}</div>`;
const card = (...args) => `<section class="stack">${args.join('')}</section>`;
const row = (...args) => `<div class="row">${args.join('')}</div>`;
const group = (...args) => `<div class="actions">${args.join('')}</div>`;
const columns = (...args) => `<div class="fr-cols">${args.join('')}</div>`;
const field = (label, key, value, type = 'text') =>
  `<label>${esc(label)}${type === 'area' ? `<textarea rows="4" data-k="${key}" maxlength="640">${esc(value)}</textarea>` : `<input type="${type}" data-k="${key}" value="${esc(value)}" autocomplete="${type === 'password' ? 'new-password' : 'off'}">`}</label>`;
const select = (label, key, v, options) =>
  `<label>${esc(label)}<select data-k="${key}">${map(options, ([id, name]) => `<option value="${esc(id)}" ${v === id ? 'selected' : ''}>${esc(name)}</option>`)}</select></label>`;
const check = (label, key, v) =>
  `<label class="fr-check"><input type="checkbox" data-k="${key}" ${v ? 'checked' : ''}>${esc(label)}</label>`;
const badge = (label, ok = false) => `<span class="state ${ok ? 'live' : ''}">${esc(label)}</span>`;
let landscape;
const art = () => {
 if(!landscape){mountain();landscape=artCanvas.toDataURL('image/jpeg',.91);artCanvas=null}
 return `<img alt="" src="${landscape}" style="width:100%;height:100%;object-fit:cover;object-position:center 75%">`
}
const status = (x) =>
  x.Deleting ? badge(x.Fault ? 'Удаление остановлено' : 'Удаление…') : !x.Running
    ? badge(x.Published ? 'Приостановлен' : 'Черновик')
    : x.Fault
      ? badge('Ошибка Telegram')
      : x.Last && Date.now() - Date.parse(x.Last) < 75000
        ? badge('На связи', true)
        : badge('Ожидание агента');
const screens = {
  new: 'Новый клиент',
  active: 'Подписчик',
  expired: 'Срок истёк',
  servers: 'Серверы',
  about: 'О сервисе',
  help: 'Помощь',
};
const actions = {
  home: 'Главное меню',
  account: 'Моя подписка',
  trial: 'Пробный период',
  buy: 'Тарифы',
  invite: 'Пригласить друга',
  support: 'Поддержка',
  servers: 'Серверы',
  about: 'О сервисе',
  help: 'Помощь',
};
const iconEntries = Object.entries(iconDefaults);
const presets = [...new Map(iconEntries.filter(([, v]) => v.ID).map(([, v]) => [v.ID, v])).values()];
function iconField(label, path, value = '', inherit = 'По действию') {
  const options = [['', inherit], ['-', 'Без иконки'], ...presets.map(v => [v.ID, v.Glyph + ' ' + v.Name]), ['custom', 'Свой эмодзи или ID…']];
  const custom = !options.some(([id]) => id === value && id !== 'custom');
  const picker = select(label, path, custom ? 'custom' : value, options)
    .replace('<select ', '<select data-icon-choice ');
  return `<div class="fr-icon-field">${picker}<div ${custom ? '' : 'hidden'}>${field('Эмодзи или ID Telegram', path, custom ? value : '')}</div></div>`;
}
function iconPreview(config, button) {
  const preset = iconDefaults[button.Action];
  const value = button.Icon || config.Icons?.[button.Action] || preset?.ID || preset?.Glyph;
  if (!value || value === '-') return '';
  const glyph = /^\d+$/.test(value) ? (presets.find(v => v.ID === value)?.Glyph || '◈') : value;
  return esc(glyph) + ' ';
}
const button = (Label, Action, Pair = false) => ({ Label, Action, Pair });
function defaults() {
  const screen = (Text, Buttons) => ({ Text, Buttons, Image: '' });
  const menu = () => [
    button('Купить подписку', 'buy'),
    button('Серверы', 'servers'),
    button('Пригласить друга', 'invite'),
    button('О сервисе', 'about'),
    button('Поддержка', 'support', true),
  ];
  const back = () => [button('Главное меню', 'home')];
  return {
    Name: '',
    Node: '',
    Connection: '',
    External: '',
    Domain: '',
    Logo: '',
    Support: '',
    Plans: [plan()],
    Trial: { ...plan(), Name: 'Пробный период', Days: 3, GB: 10, Stars: 0 },
    Screens: {
      new: screen(
        'Добро пожаловать в {service}, {name}!\n\nЗдесь можно подключить VPN, управлять подпиской и пригласить друзей.',
        [button('Бесплатный пробный период', 'trial'), ...menu()],
      ),
      active: screen('С возвращением, {name}!\nВаша подписка действует до {date}.', [
        button('Моя подписка', 'account'),
        ...menu(),
      ]),
      expired: screen('{name}, срок подписки истёк. Выберите тариф для продления.', menu()),
      servers: screen(
        'Доступные точки зависят от вашего тарифа. Список появится в приложении после импорта подписки.',
        back(),
      ),
      about: screen('{service} · Управление VPN-подпиской', [button('Помощь', 'help'), ...back()]),
      help: screen('Откройте «Моя подписка» и выберите приложение на странице подключения.', [
        button('Поддержка', 'support'),
        ...back(),
      ]),
    },
  };
}
function plan() {
  return { Name: 'Стандарт', Days: 30, Stars: 200, Devices: 3, GB: 0, Squads: [], Extra: [], ExtraGB: 0 };
}
const tabs = ['Обзор', 'Бот', 'Подписки', 'Тарифы', 'Финансы', 'Аудитория', 'Управление'];
const css = `
axottle-franchises{scroll-margin-top:94px;--line:var(--axo-border);--mut:var(--axo-text-muted);--tone:var(--axo-accent);overflow-wrap:anywhere}
axottle-franchises .fr-cols,axottle-franchises .fr-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(224px,100%),1fr));gap:15px}
axottle-franchises .fr-grid{grid-template-columns:repeat(auto-fill,minmax(min(320px,100%),1fr))}
axottle-franchises section:has(> .fr-art){overflow:clip}
axottle-franchises .fr-check{display:flex;align-items:center;gap:8px;cursor:pointer;font-size:13px}
axottle-franchises .fr-art{background:linear-gradient(#8ac9fc,#ffefd8 62%,#8bbadc);height:138px;overflow:hidden;border-radius:22px 22px 0 0;margin:-20px -20px 0}
axottle-franchises .fr-logo{width:53px;height:53px;border-radius:16px;box-shadow:0 0 0 4px var(--axo-surface);background:var(--axo-surface-3);color:var(--tone);font-weight:600;display:grid;place-items:center;font-size:24px;overflow:hidden;margin-top:-44px;position:relative}
axottle-franchises .fr-logo img{height:100%;width:100%;object-fit:cover}
axottle-franchises .fr-label{font-size:20px;font-weight:600;letter-spacing:-.03em}
axottle-franchises .fr-tabs{display:flex;gap:6px;max-width:100%;overflow:auto;scrollbar-width:thin;padding-bottom:5px;border-bottom:1px solid var(--line)}
axottle-franchises .fr-tabs button{flex-shrink:0;white-space:nowrap;position:relative}
axottle-franchises .fr-tabs .current::after{content:'';position:absolute;bottom:-5px;height:2px;left:8px;right:8px;background:var(--tone)}
axottle-franchises .fr-nums{display:grid;grid-template-columns:repeat(4,1fr);gap:16px}
axottle-franchises .fr-nums b{font-size:24px;letter-spacing:-.025em}
axottle-franchises .fr-nums>div+div{border-left:1px solid var(--line);padding-left:16px}
axottle-franchises .fr-alert{background:var(--axo-status-warn-soft);color:var(--axo-status-warn);padding:12px 16px;border-radius:14px}
axottle-franchises .fr-chat{background:#101b26;border-radius:20px;padding:18px;color:white}
axottle-franchises .fr-chat .msg{padding:12px 14px;border-radius:16px 16px 16px 4px;background:#213345;white-space:pre-wrap}
axottle-franchises .fr-chat nav{display:flex;gap:5px;margin-top:5px}
axottle-franchises .fr-chat nav span{display:block;flex:1;background:#2c4154;text-align:center;padding:9px 5px;border-radius:9px;font-size:13px}
axottle-franchises .fr-chat [data-tg=buy]{background:#248057}
axottle-franchises .fr-chat [data-tg=account],axottle-franchises .fr-chat [data-tg=trial]{background:#277dcd}
axottle-franchises .fr-chat img{border-radius:11px;width:100%;margin-bottom:10px}
axottle-franchises .fr-chart{height:205px;display:flex;align-items:end;gap:3px;border-bottom:1px solid var(--line);background:repeating-linear-gradient(0deg,transparent 0,transparent 50px,var(--line) 50px,var(--line) 51px)}
axottle-franchises .fr-chart i{flex:1;background:var(--tone);border-radius:5px 5px 0 0}
axottle-franchises .fr-chart i:hover{background:var(--axo-status-ok)}
axottle-franchises .fr-icon-field{min-width:0}
axottle-franchises .fr-icon-field>div:not([hidden]){margin-top:8px}
axottle-franchises .fr-icon-field select{width:100%;text-overflow:ellipsis}
axottle-franchises .fr-icon-field [hidden]{display:none}
axottle-franchises .fr-line{border-top:1px solid var(--line);padding-top:14px}
axottle-franchises .fr-checks{display:flex;gap:12px;flex-wrap:wrap}
axottle-franchises .fr-config{background:var(--axo-surface-2);border-radius:14px;padding:13px;color:var(--mut);font-size:13px;white-space:pre-wrap}
axottle-franchises [role=status]{color:var(--axo-status-ok)}
axottle-franchises [role=status].bad{color:var(--axo-status-warn)}
axottle-franchises input,axottle-franchises select,axottle-franchises textarea{width:100%}
axottle-franchises .fr-check input{width:20px}
@media(max-width:850px){axottle-franchises{scroll-margin-top:132px}axottle-franchises .fr-nums{grid-template-columns:1fr 1fr}axottle-franchises .fr-nums>div:nth-child(3){border:0;padding:0}}
`;
class Franchises extends HTMLElement {
  connectedCallback() {
    this.classList.add('axo-panel-editor');
    this.sync();
    this.onclick = (e) => {
      const el = e.target.closest('button[data-do]');
      if (el && !this.busy) this.run(el.dataset.do);
    };
    this.oninput = (e) => this.input(e.target);
  }
  disconnectedCallback() {

    this.cancel?.abort();
    this.pid = null;
  }
  sync() {
    if (this.pid !== workspace()) {
      this.cancel?.abort();
      this.cancel = new AbortController();
      this.pid = workspace();
      this.list = null;
      this.item = this.removal = null;
      this.token = '';
      this.busy = false;
      this.view = 0;
      this.innerHTML = '<p>Загрузка…</p>';
      this.run('load');
    } else if (this.item?.Deleting && !this.item.Fault && !this.busy && !this.removal && Date.now() >= (this.pollAt || 0)) {
      this.pollAt = Date.now() + 2200;
      this.run('purge-status');
    }
  }
  async api(action = '', body) {
    if (!this.pid || workspace() !== this.pid) throw Error('Выберите проект.');
    const pid = this.pid;
    const res = await fetch('/api/v1/franchises' + (action ? '/' + action : ''), {
      headers: { 'X-Axottle-Project': pid, 'Content-Type': 'application/json' },
      cache: 'no-store',
      signal: this.cancel.signal,
      method: body ? 'POST' : 'GET',
      body: body ? JSON.stringify({ ...body, Project: pid }) : undefined,
    });
    const v = await res.json().catch(() => ({}));
    if (!res.ok) throw Error(v.error || 'Ошибка сервера. Обновите страницу.');
    if (v.project !== pid || pid !== workspace()) throw Error('Проект изменился.');
    return v;
  }
  notice(msg, err = false) {
    let bar = this.querySelector('[role=status]');
    if (bar) {
      bar.textContent = msg;
      bar.classList.toggle('bad', err);
      if (err) bar.scrollIntoView({ block: 'center' });
    }
  }
  async refresh() {
    this.list = await this.api();
    if (this.item?.ID) this.item = this.list.items.find((v) => v.ID === this.item.ID);
  }
  async catalog() {
    this.cat = null;
    this.warning = '';
    if (this.cfg.Connection)
      try {
        this.cat = (await this.api('catalog?connection=' + encodeURIComponent(this.cfg.Connection))).catalog;
      } catch (e) {
        this.warning = e.message;
      }
  }
  async open(x) {
    this.item = x;
    this.removal = null;
    this.cfg = structuredClone(x.Draft);
    this.cfg.Icons ??= {};
    this.cfg.Screens = { ...defaults().Screens, ...this.cfg.Screens };
    for (const screen of Object.values(this.cfg.Screens)) screen.Buttons ??= [];
    this.token = '';
    this.confirm = '';
    this.screen = 'new';
    this.tab = x.ID ? 0 : 1;
    this.range = 30;
    this.metric = 'Stars';
    this.dirty = false;
    this.report = null;
    if (x.Deleting) return;
    if (x.ID) this.report = (await this.api('report?id=' + x.ID)).report;
    await this.catalog();
  }
  async run(cmd) {
    const [action, v] = cmd.split(':'),
      i = Number(v),
      signal = this.cancel.signal;
    this.busy = true;
    this.inert = true;
    let msg = '',
      scroll = false;
    try {
      if (action === 'load') {
        await this.refresh();
        this.item = null;
      } else if (action === 'view') this.view = i;
      else if (action === 'open') {
        await this.open(this.list.items[i]);
        scroll = true;
      } else if (action === 'create') {
        const draft = defaults();
        draft.Connection = this.list.connections[0]?.id || '';
        await this.open({ ID: '', Revision: 0, Draft: draft });
        scroll = true;
      } else if (action === 'back') {
        if (this.dirty && !(await this.confirmAction('Несохранённые изменения будут потеряны.', 'Закрыть без сохранения', '', true))) return;
        this.token = '';
        await this.refresh();
        this.item = null;
        scroll = true;
      } else if (action === 'reload') {
        if (this.dirty && !(await this.confirmAction('Текущие правки будут заменены сохранённой версией.', 'Загрузить сохранённую версию', '', true))) return;
        await this.refresh();
        if (this.item) await this.open(this.item);
      } else if (action === 'purge-preview') {
        if (this.dirty) throw Error('Сохраните изменения или загрузите сохранённую версию.');
        const { ID, Revision } = this.item;
        this.notice('Проверяем состав франшизы и привязки…');
        this.removal = (await this.api('delete-preview', { ID, Revision })).preview;
        scroll = true;
      } else if (action === 'purge-cancel') {
        this.removal = null;
        scroll = true;
      } else if (action === 'purge-confirm') {
        const { ID, Revision } = this.item;
        const Name = this.querySelector('[data-k="purge-name"]').value;
        const Disconnect = !!this.querySelector('[data-k="purge-access"]')?.checked;
        if (Name !== this.removal.Name || (this.removal.Access && !Disconnect)) return;
        const { Digest } = this.removal;
        const result = await this.api('delete', { ID, Revision, Name, Digest, Disconnect });
        if (!result.accepted) throw Error('Обновите список франшиз и повторите проверку.');
        this.removal = this.report = null;
        this.token = '';
        this.item.Deleting = true;
        this.item.Fault = '';
        this.item.Running = false;
        this.pollAt = Date.now() + 1200;
        scroll = true;
      } else if (action === 'purge-status') {
        await this.refresh();
        if (!this.item) {
          this.cfg = this.cat = this.report = null;
          msg = 'Франшиза удалена. Все этапы очистки завершены.';
          scroll = true;
        }
      } else if (action === 'tab') {
        this.tab = i;
        this.confirm = '';
      } else if (action === 'range') this.range = i;
      else if (action === 'metric') this.metric = v;
      else if (action === 'screen') this.screen = v;
      else if (action === 'catalog') await this.catalog();
      else if (action === 'save' || action === 'publish' || action === 'pause' || action === 'bind' || action === 'provision' || action === 'restore') {
        const x = this.item;
        if (action !== 'save' && this.dirty) throw Error('Сначала сохраните черновик.');
        if (action !== 'save' && this.confirm !== cmd) {
          this.confirm = cmd;
          this.draw();
          this.querySelector('.fr-alert')?.scrollIntoView({ block: 'center' });
          return;
        }
        const data = { ID: x.ID, Revision: x.Revision };
        if (action === 'save') {
          data.Draft = this.cfg;
          data.Token = this.token;
        }
        if (action === 'restore') data.Restore = i;
        const result = await this.api(action, data);
        const page = this.tab;
        this.token = '';
        this.item = result.item;
        this.cfg = result.item.Draft;
        this.dirty = false;
        this.confirm = '';
        await this.open(result.item);
        this.tab = page;
        msg = {
          save: 'Черновик сохранён. Публикация выполняется отдельно.',
          publish: 'Опубликовано. Обновите статус после первого опроса агента.',
          bind: 'Домен и HTTPS проверены. Выдача привязана к скваду. Запуск бота выполняется отдельно.',
          provision: 'Сквад и страница готовы. Оформление доступно в разделе «Страница подписок».',
          restore: 'Версия восстановлена в черновик.',
          pause: 'Приём событий остановлен.',
        }[action];
      } else if (action === 'cancel') this.confirm = '';
      else {
        const s = this.cfg.Screens[this.screen];
        if (action === 'reloadimage') {
          if (!s.Image) throw Error('Сначала укажите HTTPS-адрес баннера.');
          const version = crypto.randomUUID();
          for (const screen of Object.values(this.cfg.Screens)) {
            if (screen.Image === s.Image) screen.ImageVersion = version;
          }
          msg = 'После публикации бот заново загрузит этот баннер при первом показе.';
        }
        if (action === 'addbutton') s.Buttons.push(button('Новая кнопка', 'support'));
        if (action === 'removebutton') s.Buttons.splice(i, 1);
        if (action === 'up' && i > 0) [s.Buttons[i - 1], s.Buttons[i]] = [s.Buttons[i], s.Buttons[i - 1]];
        if (action === 'newplan') this.cfg.Plans.push(plan());
        if (action === 'removeplan') this.cfg.Plans.splice(i, 1);
        if (action === 'trial') this.cfg.Trial = this.cfg.Trial ? null : defaults().Trial;
        this.dirty = true;
        this.confirm = '';
      }
      if (signal.aborted) return;
      this.draw();
      if (msg) this.notice(msg);
      if (scroll) this.scrollIntoView({ block: 'start' });
    } catch (e) {
      if (signal.aborted) return;
      if (!this.list) {
        this.innerHTML = `<style>${panelStyle}</style>${card(heading('Франшизы'), '<div role="status"></div>', btn('Обновить', 'load'))}`;
        decoratePanel(this);
      }
      this.notice(e.message, true);
    } finally {
      if (!signal.aborted) {
        this.inert = false;
        this.busy = false;
      }
    }
  }
  input(el) {
    const k = el.dataset.k;
    if (!k || this.busy) return;
    if (k === 'purge-name' || k === 'purge-access') {
      const match = this.querySelector('[data-k="purge-name"]').value === this.removal.Name;
      this.querySelector('[data-do="purge-confirm"]').disabled =
        !match || (!!this.removal.Access && !this.querySelector('[data-k="purge-access"]').checked);
      return;
    }
    if (k === 'screen') {
      this.run('screen:' + el.value);
      return;
    }
    const keys = k.split('.'),
      key = keys.pop();
    let target = this.cfg;
    for (const x of keys) target = target[x];
    if (el.hasAttribute('data-icon-choice')) {
      const box = el.closest('.fr-icon-field').querySelector('div');
      const input = box.querySelector('input');
      box.hidden = el.value !== 'custom';
      target[key] = box.hidden ? el.value : input.value;
      if (!box.hidden) input.focus();
    } else if (k === 'token') this.token = el.value;
    else if (el.dataset.squad) {
      const id = el.dataset.squad;
      target[key] = el.checked ? [...target[key], id] : target[key].filter((x) => x !== id);
    } else
      target[key] = el.type === 'checkbox' ? el.checked : el.type === 'number' ? Number(el.value) : el.value;
    this.dirty = true;
    this.confirm = '';
    this.querySelector('.fr-alert')?.remove();
    this.notice('Есть несохранённые изменения.');
    const bindButton = this.querySelector('[data-do="bind"]');
    if (bindButton) bindButton.disabled = true;
    if (['Domain', 'External', 'Connection'].includes(k)) this.querySelector('.fr-binding')?.replaceChildren();
    if (k === 'Connection') {
      this.cfg.External = '';
      for (const p of [...this.cfg.Plans, this.cfg.Trial].filter(Boolean)) {
        p.Squads = [];
        p.Extra = [];
      }
      this.run('catalog');
    }
    if (key === 'Image') {
      target.ImageVersion = Object.values(this.cfg.Screens).find(s => s !== target && s.Image === el.value)?.ImageVersion || '';
      const reload = this.querySelector('[data-do="reloadimage"]');
      if (reload) reload.disabled = !el.value;
    }
    if (k.startsWith('Screens.') || k.startsWith('Icons.')) {
      const node = this.querySelector('.fr-chat');
      if (node) node.innerHTML = this.chat();
    }
  }

  draw() {
    this.innerHTML = `<style>${panelStyle}${css}</style><div class="stack">${this.item ? this.detail() : this.home()}</div>`;
    decoratePanel(this);
    const current = this.querySelector('.fr-tabs .current');
    if (current) {
      const bar = current.parentElement;
      bar.scrollLeft = Math.max(
        0,
        current.getBoundingClientRect().right - bar.getBoundingClientRect().right + 10,
      );
    }
    if (this.dirty) this.notice('Есть несохранённые изменения.');
  }
  logo(c) {
    return `<span class="fr-logo">${this.image(c.Logo) || esc(c.Name[0] || 'F')}</span>`;
  }
  image(src) {
    try {
      let u = new URL(src);
      if (u.protocol === 'https:' && !u.username && !u.password)
        return `<img alt="" referrerpolicy="no-referrer" src="${esc(u.href)}">`;
    } catch {}
    return '';
  }
  home() {
    const list = this.list.items,
      nodes = this.list.nodes;
    const info = `<header><div><h1>Франшизы</h1><p>Боты, подписки и продажи сервисов проекта</p></div><div>${btn('Обновить', 'load', 'outline', 'md')}${btn('Добавить бота', 'create', 'primary', 'md')}</div></header>`;
    const nums = this.stats([
      ['Сервисы', list.length],
      ['Включено', list.filter((x) => x.Running).length],
      ['Черновики', list.filter((x) => !x.Published).length],
      ['Готовые ноды', nodes.filter((v) => v.Ready).length],
    ]);
    const views = row(
      heading('Сервисы'),
      group(
        btn('Карточки', 'view:0', this.view ? 'ghost' : 'subtle'),
        btn('Список', 'view:1', this.view ? 'subtle' : 'ghost'),
      ),
    );
    const cards = map(list, (x, i) => {
      let c = x.Draft,
        name = nodes.find((v) => v.ID === c.Node)?.Name || 'Не назначена';
      const title = `<div><div class="fr-label">${esc(c.Name)}</div><p>${esc(x.Username ? '@' + x.Username : 'Токен не добавлен')}</p></div>`;
      const label = heading(c.Domain || 'Домен Remnawave', 'Нода · ' + name) + (x.Running && x.Revision !== x.Published ? badge('Настройки черновика · запущена №' + x.Published) : '');
      return this.view
        ? card(row(title, status(x), label, btn('Открыть', 'open:' + i)))
        : card(
            `<div class="fr-art">${art()}</div>`,
            row(this.logo(c), status(x)),
            title,
            '<hr>',
            label,
            row(`<small>Тарифов · ${c.Plans.length}</small>`, btn('Открыть →', 'open:' + i)),
          );
    });
    const empty = card(
      `<div class="fr-art">${art()}</div>`,
      heading(
        'Подключите первого бота',
        'Начните с нового бота или сохраните настройки без токена. Запуск выполняется отдельно.',
      ),
      columns(
        heading('01 · Бот', 'Тексты, меню, поддержка и нода для запуска.'),
        heading('02 · Подписка', 'Подключение Remnawave, страница, домен и сквады.'),
        heading('03 · Тарифы', 'Пробный доступ и платные планы в Telegram Stars.'),
      ),
      group(btn('Создать франшизу', 'create', 'primary', 'md')),
    );
    return (
      info +
      '<div role="status"></div>' +
      nums +
      (list.length ? views + `<div class="${this.view ? 'stack' : 'fr-grid'}">${cards}</div>` : empty)
    );
  }
  stats(data) {
    return card(
      `<div class="fr-nums">${map(data, ([t, n]) => `<div><small>${t}</small><b>${esc(fmt(n))}</b></div>`)}</div>`,
    );
  }
  detail() {
    const x = this.item,
      c = this.cfg;
    if (this.removal || x.Deleting) return this.removalView(x);
    const head = `<header><div><h1>${esc(x.ID ? x.Draft.Name : 'Новая франшиза')}</h1><p>${x.Username ? '@' + esc(x.Username) + ' · ' : ''}${x.ID ? 'Черновик №' + x.Revision + (x.Published ? (x.Running ? ' · В работе №' : ' · Приостановлена №') + x.Published : '') : 'Создайте сервис по образцу HideNetrobot'}</p></div><div>${x.ID ? btn('Обновить', 'reload', 'outline', 'md') : ''}${btn('Сохранить черновик', 'save', 'primary', 'md')}</div></header>`;
    const bar = `<div class="fr-tabs">${map(tabs, (t, i) => btn(t, 'tab:' + i, 'ghost', 'md').replace('<button', '<button class="' + (this.tab === i ? 'current' : '') + '"'))}</div>`;
    const warning = this.confirm
      ? `<div class="fr-alert stack">${this.confirm === 'bind' ? 'Проверить и закрепить домен за выбранным сквадом? В управляемой зоне для свободного имени будет создана запись DNS. Бот не запустится.' : this.confirm === 'provision' ? 'Создать в Remnawave отдельную страницу и внешний сквад? Свяжем их с черновиком. Действующие сквады и страница Default сохранятся.' : this.confirm === 'publish' ? 'Запустить сохранённую версию на выбранной ноде? Для свободного домена в управляемой зоне будет создана запись DNS. Убедитесь, что прежний процесс Telegram остановлен. Нода получит токен этого бота.' : this.confirm === 'pause' ? 'Приостановить обработку сообщений и выдачу новых заказов? Существующие подписки останутся в Remnawave.' : 'Заменить черновик выбранной версией? Бот продолжит работать с опубликованными настройками.'}${group(btn('Отмена', 'cancel'), btn('Подтвердить', this.confirm, 'primary'))}</div>`
      : '';
    const body = [
      () => this.overview(),
      () => this.bot(),
      () => this.access(),
      () => this.plans(),
      () => this.finance(),
      () => this.people(),
      () => this.manage(),
    ][this.tab]();
    return (
      row(btn('← Все франшизы', 'back', 'ghost'), status(x)) +
      head +
      '<div role="status" aria-live="polite"></div>' +
      warning +
      bar +
      body
    );
  }
  chart() {
    let d = (this.report?.Days || []).slice(-this.range),
      metric = this.metric;
    const labels = { Stars: 'Stars', Orders: 'Оплаты', New: 'Клиенты', Trials: 'Пробные' };
    const max = Math.max(0, ...d.map((v) => v[metric]));
    const sum = (k) => d.reduce((s, v) => s + v[k], 0);
    return (
      row(
        heading('Статистика', 'По дням · МСК'),
        group(
          ...[7, 30, 90].map((t) => btn(t + ' дн.', 'range:' + t, this.range === t ? 'subtle' : 'ghost')),
        ),
      ) +
      this.stats([
        ['Новые клиенты', sum('New')],
        ['Пробные', sum('Trials')],
        ['Оплаты', sum('Orders')],
        ['Telegram Stars', sum('Stars')],
      ]) +
      card(
        row(
          heading(labels[metric], max ? 'Максимум за день · ' + fmt(max) : 'Нет событий за период'),
          group(
            ...Object.entries(labels).map(([k, t]) =>
              btn(t, 'metric:' + k, metric === k ? 'subtle' : 'ghost'),
            ),
          ),
        ),
        max
          ? `<div class="fr-chart">${map(d, (v) => `<i title="${esc(v.Day)} · ${v[metric]}" style="height:${(v[metric] * 100) / max}%"></i>`)}</div>${row('<small>' + esc(d[0].Day) + '</small>', '<small>' + esc(d.at(-1).Day) + '</small>')}`
          : '',
      )
    );
  }
  overview() {
    return this.report
      ? this.chart() + this.runtime()
      : card(heading('Статистика', 'Сохраните франшизу, чтобы открыть отчёт.'));
  }
  runtime() {
    const x = this.item;
    return card(
      row(
        heading(
          'Связь с Telegram',
          x.Fault || (x.Last ? 'Последний опрос · ' + date(x.Last) : 'Агент ещё не подтвердил опрос.'),
        ),
        status(x),
      ),
      group(btn('Управление запуском', 'tab:6'), btn('Настроить бота', 'tab:1')),
    );
  }
  chat() {
    const m = this.cfg.Screens[this.screen],
      c = this.cfg;
    const rows = [];
    for (const b of m.Buttons) {
      if (
        (b.Action === 'trial' && !c.Trial) ||
        (b.Action === 'buy' && !c.Plans.length) ||
        (b.Action === 'account' && this.screen === 'new')
      )
        continue;
      if (rows.length && b.Pair && rows.at(-1).length === 1) rows.at(-1).push(b);
      else rows.push([b]);
    }
    const text = (m.Text || 'Добро пожаловать в {service}, {name}!')
      .replaceAll('{name}', 'Алексей')
      .replaceAll('{service}', () => c.Name || 'Сервис')
      .replaceAll('{date}', '15.01.2027');
    return `<b>${esc(c.Name || 'Telegram')}</b><div style="font-size:12px;color:#99b2ca;margin-bottom:12px">бот · предпросмотр</div><div class="msg">${this.image(m.Image)}${esc(text)}</div>${map(rows, (r) => `<nav>${map(r, (b) => `<span data-tg="${esc(b.Action)}">${iconPreview(c,b)}${esc(b.Label)}</span>`)}</nav>`)}`;
  }
  bot() {
    const c = this.cfg,
      k = this.screen,
      m = c.Screens[k],
      prefix = 'Screens.' + k + '.';
    const connection = card(
      heading(
        'Подключение Telegram',
        'Для черновика достаточно названия. Токен проверяется через Telegram Bot API при сохранении.',
      ),
      columns(field('Название сервиса', 'Name', c.Name), field('Поддержка · HTTPS', 'Support', c.Support)),
      field('URL логотипа · HTTPS', 'Logo', c.Logo),
      this.item.Running
        ? '<small>Для замены токена приостановите бота.</small>'
        : field(
            this.token
              ? 'Новый токен введён · сохраните черновик'
              : this.item.HasToken
                ? 'Токен сохранён · для замены введите новый'
                : 'Токен BotFather',
            'token',
            '',
            'password',
          ),
      this.nodePicker(),
    );
    return (
      connection +
      `<div class="panel-grid">${card(
        heading('Тексты и меню'),
        select('Экран', 'screen', k, Object.entries(screens)),
        field('Баннер · URL HTTPS', prefix + 'Image', m.Image),
        group(btn('Обновить фото', 'reloadimage', 'outline', 'sm', !m.Image)),
        '<small>Нажмите, если заменили файл по прежнему адресу. Новый URL бот заметит сам.</small>',
        field('Текст сообщения', prefix + 'Text', m.Text, 'area'),
        '<p>Переменные · {name}, {service}, {date}</p>',
        row(heading('Кнопки'), btn('+ Кнопка', 'addbutton')),
        map(
          m.Buttons,
          (b, i) =>
            `<div class="stack fr-line">${columns(field('Подпись', prefix + 'Buttons.' + i + '.Label', b.Label), select('Действие', prefix + 'Buttons.' + i + '.Action', b.Action, Object.entries(actions)))}${iconField('Иконка', prefix + 'Buttons.' + i + '.Icon', b.Icon)}${row(check('В один ряд', prefix + 'Buttons.' + i + '.Pair', b.Pair), group(i ? btn('↑ Выше', 'up:' + i) : '', btn('Убрать', 'removebutton:' + i)))}</div>`,
        ),
        group(btn('Сохранить черновик', 'save', 'primary')),
      )}<div class="stack">${card(heading('Вид в Telegram', 'В предпросмотре значки Telegram показаны обычными эмодзи.'), `<div class="fr-chat">${this.chat()}</div>`)}${card(`<details><summary>Иконки по действиям</summary><div class="stack"><p>По умолчанию используются иконки HideNet. Здесь можно изменить их для всего бота, включая служебные кнопки. Настройка отдельной кнопки имеет приоритет.</p>${columns(...iconEntries.map(([id, v]) => iconField(v.Name, 'Icons.' + id, c.Icons[id], v.Glyph ? v.Glyph + ' По умолчанию' : 'По умолчанию')))}<small>Для своих значков вставьте один эмодзи или числовой ID Telegram. Если бот не может использовать особые эмодзи, меню останется доступно.</small></div></details>`)}${card(heading('Изменения меню', 'Приглашения учитываются без начисления бонусов. Пустое меню заменяется стандартными действиями.'), group(btn('К подпискам →', 'tab:2')))}</div></div>`
    );
  }
  nodePicker() {
    return select('Где запустить бота', 'Node', this.cfg.Node, [
      ['', 'Выберите ноду'],
      ...this.list.nodes.map((x) => [
        x.ID,
        x.Name + (x.Ready ? ' · готова' : ' · агент недоступен или требует обновления'),
      ]),
    ]);
  }
  access() {
    const c = this.cfg;
    const zones = this.list.zones?.[c.Connection] || [];
    const linked = this.item.Bound && c.Domain === this.item.Draft.Domain && c.External === this.item.Draft.External;
    const ready = this.item.ID && c.Domain && c.External && c.Connection && !this.dirty;
    return (
      card(
        heading(
          'Подключение Remnawave',
          'Нода бота и точки VPN выбираются независимо. На выдачу клиентам влияют сквады каждого тарифа.',
        ),
        select('Панель', 'Connection', c.Connection, [
          ['', 'Выберите подключение'],
          ...this.list.connections.map((v) => [v.id, v.name]),
        ]),
        this.warning ? `<p>${esc(this.warning)}</p>` : '',
        select('Внешний сквад', 'External', c.External, [
          ['', 'Выберите отдельный сквад'],
          ...(this.cat?.External || []).map((v) => [
            v.uuid,
            v.name + (v.subpageConfigUuid ? ' · своя страница' : ' · страница по умолчанию'),
          ]),
        ]),
        group(
          !this.item.Published && !c.External ? btn('Создать сквад и страницу', 'provision', 'primary', 'sm', !this.item.ID || !c.Connection) : '',
          btn('Обновить сквады', 'catalog'),
          '<a class="button" href="/new/subscription-page">Страница подписок ↗</a>',
        ),
        '<p>Сохраните черновик с подключением, чтобы создать отдельный сквад и страницу под одним именем. Можно выбрать готовый сквад. Первая публикация закрепляет подключение и внешний сквад.</p>',
      ) +
      card(
        heading('Адрес выдачи', 'Оставьте поле пустым для штатной ссылки из Remnawave.'),
        field('Собственный домен без https://', 'Domain', c.Domain),
        zones.length
          ? heading('Автоматическая привязка · ' + zones.join(', '), 'Укажите свободное имя, например vpn.' + zones[0] + '. При публикации панель создаст запись DNS, проверит HTTPS и закрепит адрес за сквадом. Существующие записи не заменяются.')
          : '',
        `<div class="fr-binding">${linked ? badge('Домен привязан', true) : ''}</div>`,
        group(btn(linked ? 'Проверить привязку' : 'Привязать домен', 'bind', 'outline', 'sm', !ready)),
        '<p>Для привязки без запуска бота сохраните черновик с подключением, сквадом и доменом. После привязки сквад закрепляется за сервисом. Старые адреса продолжают работать.</p>',
        `<details><summary>Домен вне управляемой зоны</summary><p>Настройте DNS, HTTPS и franchise-gate на сервере подписок. Затем проверьте привязку к внешнему скваду.</p><div class="fr-config">${esc(c.Domain || 'sub.example.org')} → ${esc(c.External || 'UUID внешнего сквада')}</div></details>`,
        group(btn('К тарифам →', 'tab:3'), btn('Сохранить черновик', 'save', 'primary')),
      )
    );
  }
  squads(p, key, name, title) {
    const items = this.cat?.Internal || [];
    const ids = new Map(items.map((v) => [v.uuid, v.name]));
    for (const v of p[name]) if (!ids.has(v)) ids.set(v, 'Недоступный сквад · ' + v.slice(0, 8));
    return `<div class="stack"><b>${title}</b><div class="fr-checks">${map([...ids], ([id, n]) => `<label class="fr-check"><input type="checkbox" data-k="${key}.${name}" data-squad="${esc(id)}" ${p[name].includes(id) ? 'checked' : ''}>${esc(n)}</label>`) || '<small>Выберите подключение в «Подписках».</small>'}</div></div>`;
  }
  plans() {
    const c = this.cfg;
    const block = (p, k, i) =>
      card(
        row(
          heading(i === -1 ? 'Пробный период' : 'Тариф ' + (i + 1)),
          i === -1 ? btn('Отключить', 'trial') : btn('Убрать тариф', 'removeplan:' + i),
        ),
        columns(field('Название', k + '.Name', p.Name), field('Срок, дней', k + '.Days', p.Days, 'number')),
        columns(
          field('Устройства', k + '.Devices', p.Devices, 'number'),
          field('Трафик в ГБ · 0 без лимита', k + '.GB', p.GB, 'number'),
          i !== -1 ? field('Цена в Stars', k + '.Stars', p.Stars, 'number') : '',
        ),
        this.squads(p, k, 'Squads', 'Основная подписка'),
        this.squads(p, k, 'Extra', 'Белые списки · отдельный ключ по желанию'),
        field('Лимит второго ключа в ГБ · 0 без лимита', k + '.ExtraGB', p.ExtraGB, 'number'),
      );
    return (
      row(
        heading('Доступ по тарифам', 'Оставьте белые списки пустыми для единой ссылки.'),
        group(c.Trial ? '' : btn('Добавить пробный', 'trial'), btn('+ Тариф', 'newplan')),
      ) +
      (c.Trial ? block(c.Trial, 'Trial', -1) : '') +
      map(c.Plans, (p, i) => block(p, 'Plans.' + i, i)) +
      group(btn('Сохранить черновик', 'save', 'primary', 'md'))
    );
  }

  finance() {
    const status = {
      pending: 'Ожидает оплаты',
      verify: 'Сверка с Telegram',
      paid: 'В очереди на выдачу',
      delivered: 'Выдано',
      refund_check: 'Сверка возврата',
      refunded: 'Возврат',
    };
    return (
      card(
        heading(
          'Telegram Stars',
          'Оплата цифровой подписки внутри Telegram. Бот выставляет счёт в XTR. Выдача происходит после сверки с Telegram.',
        ),
        row(badge('XTR'), btn('Изменить цены', 'tab:3')),
      ) +
      card(
        heading('Последние заказы', 'До 50 записей. Суммы в Stars и пробный доступ учитываются отдельно.'),
        map(
          this.report?.Orders,
          (o) =>
            `<div class="stack fr-line">${row(heading(o.Plan + ' · ' + (o.Currency === 'TRIAL' ? 'Пробный' : fmt(o.Amount) + ' ★'), date(o.At) + ' · Telegram ' + o.Chat), badge(status[o.Status] || o.Status, o.Status === 'delivered'))}<small>${esc(o.ID)} ${esc(o.Detail)}</small></div>`,
        ) || '<p>Заказов ещё нет.</p>',
      )
    );
  }
  people() {
    return this.report
      ? card(
          heading(
            'Аудитория',
            'Уникальные чаты бота и выданные основные подписки, срок которых ещё не истёк. Ручные изменения в Remnawave здесь не учитываются.',
          ),
          row(
            heading('Клиенты', fmt(this.report.Clients)),
            heading('В пределах срока', fmt(this.report.Active)),
          ),
        ) + this.chart()
      : card(heading('Клиенты', 'Сохраните бота, чтобы открыть отчёт.'));
  }
  removalView(x) {
    const p = this.removal;
    const notice = '<div role="status" aria-live="polite"></div>';
    if (!p) return notice + card(
      heading(x.Fault ? 'Удаление приостановлено' : 'Удаляем франшизу', x.Draft.Name),
      x.Fault ? `<p>${esc(x.Fault)}</p>` : '<p>Бот остановлен. Можно закрыть эту страницу. Очистка продолжится на сервере.</p>',
      x.Fault ? '<p>Часть данных уже могла быть удалена. После устранения причины повторите проверку. Панель продолжит с сохранённого шага.</p>' : '',
      group(btn('Все франшизы', 'back'), x.Fault ? btn('Продолжить удаление', 'purge-preview') : btn('Проверить статус', 'purge-status')),
    );
    const hosts = (p.Hosts || []).join(', ');
    const dns = (p.DNS || []).join(', ');
    return notice + card(
      heading(x.Deleting ? 'Продолжить удаление' : 'Удаление франшизы', p.Name + (p.Username ? ' · @' + p.Username : '')),
      `<div class="fr-alert">${x.Deleting ? 'Показан исходный список. Часть данных уже могла быть удалена.' : p.Running ? 'Бот остановится сразу после подтверждения.' : 'Франшиза будет удалена.'} Восстановить данные через панель будет нельзя.</div>`,
      heading('В панели', 'Настройки, токен, меню, история, статистика, заказы, очередь ответов и кэш фотографий.'),
      this.stats([['Клиенты', p.Clients], ['Заказы', p.Orders], ['Версии', p.History], ['Фото в кэше', p.Photos]]),
      heading('В Remnawave', 'Будут удалены только перечисленные ресурсы этой франшизы.'),
      this.stats([['Подписки', p.Access], ['Из них активны', p.Active], ['Внешние сквады', p.Squads], ['Страницы', p.Pages]]),
      p.Resources?.length ? heading('Сквады и страницы для удаления', p.Resources.join(', ')) : '',
      hosts ? heading('Освободятся домены', hosts) : '',
      dns ? heading('Будут удалены записи DNS', dns) : '',
      heading('Что сохранится', 'Сам бот в BotFather, сообщения в Telegram, исходные файлы по внешним ссылкам, ноды, общие настройки и добавленные вручную записи DNS.'),
      map(p.Preserved, text => `<p>${esc(text)}</p>`),
      p.Access ? check('Подтверждаю удаление подписок этой франшизы. Доступ клиентов прекратится.', 'purge-access', false) : '',
      field('Для подтверждения введите «' + p.Name + '»', 'purge-name', ''),
      group(btn('Отмена', 'purge-cancel'), btn('Удалить навсегда', 'purge-confirm', 'danger', 'md', true)),
    );
  }
  manage() {
    const x = this.item;
    return (
      card(
        heading('Размещение и публикация', 'Перенос бота не меняет состав клиентских подписок.'),
        this.nodePicker(),
        row(
          badge(x.HasToken ? 'Токен проверен' : 'Токен отсутствует', x.HasToken),
          badge(this.cfg.Domain || 'Домен Remnawave'),
        ),
        '<p>Запускайте только бота без другого получателя событий. Смена ноды занимает до минуты. Приостановка останавливает и обработку очереди выдачи.</p>',
        group(
          btn('Сохранить черновик', 'save'),
          x.Running ? btn('Приостановить', 'pause') : '',
          btn(
            x.Running ? 'Опубликовать' : 'Опубликовать и запустить',
            'publish',
            'primary',
            'md',
            !x.HasToken,
          ),
        ),
      ) +
      (x.ID ? card(
        heading('Удаление франшизы', 'Перед подтверждением вы увидите список данных и ресурсов, которые будут удалены.'),
        group(btn('Удалить франшизу', 'purge-preview', 'danger', 'md')),
      ) : '') +
      card(
        heading(
          'История изменений',
          'Восстановление создаёт новую версию черновика. Токены, оплаты и действующие подписки сохраняются.',
        ),
        map(this.report?.History, (h) =>
          row(
            heading(
              '№' +
                h.Revision +
                ' · ' +
                ({ save: 'Сохранение', provision: 'Настройка выдачи', restore: 'Восстановление', publish: 'Публикация', pause: 'Пауза' }[
                  h.Action
                ] || ''),
              date(h.At),
            ),
            h.Revision === x.Revision ? badge('Текущая') : btn('Восстановить', 'restore:' + h.Revision),
          ),
        ) || '<p>Версий пока нет.</p>',
      )
    );
  }
}
customElements.define('axottle-franchises', Franchises);
