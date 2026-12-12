(() => {
  'use strict';
  if (customElements.get('axottle-statuspage')) return;
  const esc = (s) =>
    String(s ?? '').replace(
      /[&<>"']/g,
      (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c],
    );
  const region = new Intl.DisplayNames('ru', { type: 'region' });
  const lock = (v) => (v ? '' : 'disabled');
  const checked = (v) => (v ? 'checked' : '');
  const workspace = () => sessionStorage.getItem('axo.workspace') || '';
  const style = `
  :host{display:block;color:var(--axo-text,inherit);--sp-b:var(--axo-border,#8884);--sp-m:var(--axo-text-muted,#8995a8);--sp-s:var(--axo-surface-1,transparent);--sp-a:#3270e7;--sp-g:#159673;font-size:14px;line-height:1.55;max-width:1180px;margin:0 auto;width:100%;padding:clamp(12px,2.4vw,32px);box-sizing:border-box}
  *{box-sizing:border-box;min-width:0}h1,h2,h3,p{margin:0}h1{font-size:26px;letter-spacing:-.7px}h2{font-size:18px;letter-spacing:-.35px}h3{font-size:15px}
  header,.row,.actions,label.option{display:flex;align-items:center;gap:12px;flex-wrap:wrap}
  header,.row{justify-content:space-between}header{margin-bottom:20px}
  small,.note{font-size:13px;color:var(--sp-m);display:block}.note{margin:6px 0}
  button,input,textarea,select,.button{font:inherit;color:inherit;border:1px solid var(--sp-b);border-radius:10px;padding:9px 13px;background:var(--sp-s)}
  button,.button{font-size:13px;font-weight:600;cursor:pointer;display:inline-flex;align-items:center;justify-content:center;text-decoration:none;min-height:39px;gap:6px}
  button:hover,.button:hover{border-color:var(--sp-a)}button:disabled,input:disabled,textarea:disabled,select:disabled{opacity:.6;cursor:default}
  .primary{background:var(--sp-a);border-color:transparent;color:#fff}.danger,.err{color:#e15e53}
  .grid{display:grid;grid-template-columns:minmax(0,1.36fr) minmax(290px,1fr);gap:20px;align-items:start}
  .col,form{display:flex;flex-direction:column;gap:16px}
  section{border:1px solid var(--sp-b);padding:21px;border-radius:17px;background:var(--sp-s)}
  section h2+small{margin-top:5px}label{font-weight:550;font-size:13px;display:block}
  input:not([type=checkbox]),textarea,select{margin-top:6px;width:100%;font-size:14px;font-weight:400;background:var(--axo-bg,transparent)}
  textarea{display:block;resize:vertical;min-height:77px}
  input[type=checkbox]{width:17px;height:17px;accent-color:var(--sp-a);margin:0;flex-shrink:0}
  label.option{gap:9px;font-weight:500;cursor:pointer;flex-wrap:nowrap}
  label:has(input:checked) .name{color:var(--sp-a)}
  .countries{display:grid;grid-template-columns:repeat(auto-fit,minmax(145px,1fr));gap:8px;margin-top:12px;max-height:300px;overflow:auto}
  .countries label{border:1px solid var(--sp-b);padding:10px;border-radius:10px}
  .countries label:has(input:checked){background:#3270e70b;border-color:#3270e759}
  form[inert]{opacity:.65}
  hr{border:0;border-top:1px solid var(--sp-b);width:100%;margin:1px 0}
  .state{display:inline-flex;align-items:center;font-size:12px;padding:4px 10px;border-radius:18px;background:#8882;font-weight:600;gap:7px}
  .state:before{content:'';border-radius:50%;width:7px;height:7px;background:currentColor}
  .state.live{background:#15967316;color:var(--sp-g)}
  .link{font-size:13px;overflow-wrap:anywhere;display:block;color:var(--sp-a);margin:8px 0;text-decoration:none}.link:hover{text-decoration:underline}
  .banner{padding:21px 16px 27px;background:linear-gradient(180deg,#b2d8fa,#ecf6ff 59%,#fff5d5);border-radius:13px;text-align:center;position:relative;overflow:hidden;color:#163356;margin:15px 0}
  .banner:after,.banner:before{content:'';position:absolute;inset:auto 0 0;height:71%;background:linear-gradient(165deg,#88b8e3,#4976a2);clip-path:polygon(0 28%,6% 40%,11% 18%,24% 84%,31% 68%,45% 100%,74% 100%,90% 30%,95% 49%,100% 20%,100% 100%,0 100%)}
  .banner:after{background:linear-gradient(145deg,#345a88,#203d63);transform:scaleX(-1) translateY(28%)}
  .banner b,.banner span{position:relative;z-index:1;display:block;overflow-wrap:anywhere}.banner b{font-size:19px;max-width:82%;margin:auto}.banner span{font-size:12px;letter-spacing:1px;text-transform:uppercase;margin-bottom:8px}
  .toast:not(:empty){border-radius:10px;background:#3270e710;padding:12px 15px;margin-bottom:16px;overflow-wrap:anywhere}.toast.err{background:#d9564910}
  .actions{gap:8px}.hint{border-radius:11px;background:#f1a34012;padding:11px;font-size:13px}
  details summary{cursor:pointer;font-size:14px;font-weight:600}
  details[open] summary{margin-bottom:12px}
  [hidden]{display:none}code{overflow-wrap:anywhere;white-space:pre-wrap;display:block;font-size:12px}
  @media(max-width:900px){.grid{grid-template-columns:1fr}section{padding:16px}.actions{gap:7px}:host{padding:12px}}
  `;
  class Editor extends HTMLElement {
    constructor() {
      super();
      this.root = this.attachShadow({ mode: 'open' });
    }
    connectedCallback() {
      this.sync();
      this.timer = setInterval(() => this.sync(), 400);
    }
    disconnectedCallback() {
      clearInterval(this.timer);
      this.abort?.abort();
    }
    sync() {
      const key = workspace();
      if (this.workspace === key) return;
      this.workspace = key;
      this.load();
    }
    async call(action, body) {
      const res = await fetch('/api/v1/statuspage/' + action, {
        method: body ? (action === 'draft' ? 'PUT' : 'POST') : 'GET',
        headers: { 'X-Axottle-Project': this.workspace, 'Content-Type': 'application/json' },
        cache: 'no-store',
        signal: this.abort.signal,
        body: body ? JSON.stringify({ ...body, version: this.data.version }) : undefined,
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) throw Error(data.error || 'Запрос не выполнен. Код ' + res.status);
      if (data.project_id !== this.workspace) throw Error('Выбран другой проект. Обновите страницу.');
      return data;
    }
    async load() {
      this.abort?.abort();
      this.abort = new AbortController();
      this.busy = false;
      this.root.innerHTML =
        '<style>' +
        style +
        '</style><h1>Statuspage</h1><p class="note">' +
        (this.workspace ? 'Загружаем настройки…' : 'Выберите проект в панели.') +
        '</p>';
      if (!this.workspace) return;
      try {
        this.data = await this.call('page');
        this.render();
      } catch (e) {
        if (e.name !== 'AbortError') {
          this.root.querySelector('p').textContent = e.message;
          const btn = document.createElement('button');
          btn.textContent = 'Повторить';
          btn.onclick = () => this.load();
          this.root.append(btn);
        }
      }
    }
    show(message, error = false) {
      const out = this.root.querySelector('.toast');
      out.className = 'toast' + (error ? ' err' : '');
      out.textContent = message;
      out.scrollIntoView({ block: 'nearest' });
    }
    async change(action, body, message) {
      if (this.busy || workspace() !== this.workspace) return;
      if (this.dirty && this.dirty !== action) {
        this.show('Сохраните изменения в открытой форме перед другой операцией.', true);
        return;
      }
      if (action === 'unpublish' && !confirm('Закрыть публичную страницу? Черновик и история сохранятся.'))
        return;
      if (
        action === 'publish' &&
        !confirm('Опубликовать сохранённый черновик вместе с сообщениями для посетителей?')
      )
        return;
      this.busy = true;
      const signal = this.abort.signal;
      this.root
        .querySelectorAll(
          'button:not(:disabled),input:not(:disabled),textarea:not(:disabled),select:not(:disabled)',
        )
        .forEach((el) => {
          el.disabled = true;
          el.dataset.busy = '1';
        });
      try {
        const data = await this.call(action, body);
        if (signal.aborted) return;
        this.data = data;
        this.render();
        this.show(message);
      } catch (e) {
        if (!signal.aborted) this.show(e.message, true);
      } finally {
        if (!signal.aborted) {
          this.busy = false;
          this.root.querySelectorAll('[data-busy]').forEach((el) => {
            el.disabled = false;
            delete el.dataset.busy;
          });
        }
      }
    }
    render() {
      const p = this.data,
        d = p.draft,
        o = p.options,
        r = p.access;
      this.dirty = '';
      const saved = p.version > 0,
        live = !!p.published;
      const changes = saved && JSON.stringify(p.published) !== JSON.stringify(d);
      const path = '/status/' + p.slug + '/';
      const link = location.origin + path;
      const codes = [...new Set([...d.countries, ...o.countries])];
      const message = (k, title, allowed, desc) =>
        `<section><form data-form="` +
        k +
        `"><label>` +
        title +
        `<textarea name="text" maxlength="480" ` +
        lock(allowed && saved) +
        ` placeholder="` +
        desc +
        `">` +
        esc(d[k]) +
        `</textarea></label>
        <small>Очистите текст и опубликуйте черновик, чтобы снять сообщение.</small>
        ` +
        (allowed && saved
          ? '<div><button>Сохранить сообщение</button> <button type="button" data-action="reset">Отменить</button></div>'
          : '') +
        `</form></section>`;
      this.root.innerHTML =
        `<style>` +
        style +
        `</style>
      <header><div><h1>Statuspage</h1><small>Публичная страница состояния сети</small></div>
        <div class="actions">` +
        (saved
          ? '<a target="_blank" rel="noopener" class="button" href="/api/v1/statuspage/preview/' +
            encodeURIComponent(p.project_id) +
            '/">Предпросмотр ↗</a>'
          : '') +
        (r.publish && changes ? '<button class="primary" data-action="publish">Опубликовать</button>' : '') +
        `</div></header>
      <div class="toast" role="status"></div>
      <div class="grid"><div class="col">
      <section><form data-form="draft">
        <div class="row"><h2>Настройки страницы</h2><span class="state">Горизонт</span></div>
        ` +
        (!r.edit
          ? '<div class="hint">Редактирование доступно пользователям с правом statuspage.edit.</div>'
          : '') +
        `
        <label>Название сервиса<input name="brand" required maxlength="40" value="` +
        esc(d.brand) +
        `" ` +
        lock(r.edit) +
        `></label>
        <label>Описание<textarea name="description" maxlength="180" placeholder="Короткий текст для посетителей" ` +
        lock(r.edit) +
        `>` +
        esc(d.description) +
        `</textarea></label>
        <hr><div><h3>Локации</h3><small>Выберите страны для публикации. Порядок соответствует списку ниже.</small>
          <div class="countries">` +
        codes
          .map(
            (k) =>
              '<label class="option"><input type="checkbox" name="countries" value="' +
              esc(k) +
              '" ' +
              checked(d.countries.includes(k)) +
              ' ' +
              lock(r.edit) +
              '><span class="name">' +
              esc(region.of(k)) +
              (o.countries.includes(k) ? '' : ' · нет нод') +
              '</span></label>',
          )
          .join('') +
        `</div>
          ` +
        (!codes.length
          ? '<p class="hint">В проекте нет активных управляемых нод с кодом страны. Можно опубликовать страницу с описанием и объявлениями.</p>'
          : '') +
        `</div>
        ` +
        (o.subscription
          ? '<label class="option"><input type="checkbox" name="subscription" ' +
            checked(d.subscription) +
            ' ' +
            lock(r.edit) +
            '>Домен подписок</label>'
          : '') +
        `
        <label>Период по умолчанию<select name="period" ` +
        lock(r.edit) +
        `>` +
        [7, 30, 90]
          .map(
            (i) =>
              '<option value="' + i + '" ' + (i === d.period ? 'selected' : '') + '>' + i + ' дней</option>',
          )
          .join('') +
        `</select></label>
        <label class="option"><input type="checkbox" name="alerts" ` +
        checked(d.alerts) +
        ' ' +
        lock(r.edit) +
        `>Предлагать браузерные уведомления</label>
        ` +
        (r.edit
          ? '<div class="actions"><button class="primary">Сохранить черновик</button><button type="button" data-action="reset">Отменить правки</button></div>'
          : '') +
        `
        </form></section>
        ` +
        message(
          'incident',
          'Сообщение об инциденте',
          r.incidents,
          'Что произошло и какие локации затронуты',
        ) +
        message(
          'maintenance',
          'Плановые работы',
          r.maintenance,
          'Укажите время и ожидаемое влияние на пользователей',
        ) +
        `
      </div>
      <div class="col">
        <section><div class="row"><h2>Публикация</h2><span class="state ` +
        (live ? 'live' : '') +
        `">` +
        (live ? 'Опубликовано' : 'Черновик') +
        `</span></div>
        <div class="banner"><span>Горизонт</span><b id="brand">` +
        esc(d.brand) +
        `</b></div>
        ` +
        (changes
          ? '<p class="hint">Есть неопубликованные изменения. Проверьте сохранённый черновик перед публикацией.</p>'
          : '') +
        (live
          ? '<p class="note">Опубликовано ' +
            esc(new Date(p.published_at).toLocaleString('ru-RU')) +
            '</p><a class="link" href="' +
            path +
            '" target="_blank" rel="noopener">' +
            esc(link) +
            ' ↗</a>'
          : '<p class="note">Публичная ссылка появится после публикации.</p>') +
        (live && p.origin
          ? '<a class="link" target="_blank" rel="noreferrer" href="' +
            esc(p.origin) +
            '/">' +
            esc(p.origin) +
            ' ↗</a>'
          : '') +
        (live && r.publish
          ? '<button class="danger" data-action="unpublish">Снять с публикации</button>'
          : '') +
        `
        </section>
        <section><h2>Источники данных</h2>
          <p class="note">` +
        (o.detailed
          ? 'Мониторинг проверяет связь с агентами, службы и входы нод проекта.'
          : 'Сводка показывает связь с агентами нод. Проверки входов и служб для проекта пока не подключены.') +
        `</p>
          <p class="note">Обновляем сводку раз в минуту. История хранится 90 дней. Посетители видят страны без адресов и имён нод.</p>
          ` +
        (o.subscription ? '<p class="note">Домен подписок проверяется отдельным HTTPS-запросом.</p>' : '') +
        `
        </section>
        ` +
        (saved
          ? `<section><details><summary>Свой домен</summary>
          <form data-form="origin"><small>Страница уже работает по адресу панели после публикации. Для отдельного домена настройте DNS, TLS и проксирование только на указанный ниже путь.</small>
            <code>` +
            esc(path) +
            `</code>
            <label>Внешняя ссылка<input name="origin" type="url" placeholder="https://status.example.org" value="` +
            esc(p.origin) +
            `" ` +
            lock(r.deploy) +
            `></label>
            <small>Сохранение ссылки не изменяет настройки домена и не запускает проверку URL.</small>
            ` +
            (r.deploy
              ? '<div><button>Сохранить ссылку</button> <button type="button" data-action="reset">Отменить</button></div>'
              : '') +
            `
          </form></details></section>`
          : '') +
        `
      </div></div>`;
      for (const form of this.root.querySelectorAll('form')) {
        const action = form.dataset.form;
        form.oninput = () => {
          this.dirty = action;
          this.root.querySelectorAll('form').forEach((f) => {
            if (f !== form) f.inert = true;
          });
          this.root.getElementById('brand').textContent = this.root.querySelector('[name=brand]').value;
        };
        form.onsubmit = (e) => {
          e.preventDefault();
          const fields = new FormData(form);
          const body =
            action === 'draft'
              ? {
                  draft: {
                    ...d,
                    brand: fields.get('brand'),
                    description: fields.get('description'),
                    countries: fields.getAll('countries'),
                    period: Number(fields.get('period')),
                    alerts: fields.has('alerts'),
                    subscription: fields.has('subscription'),
                  },
                }
              : action === 'origin'
                ? { origin: fields.get('origin').trim().replace(/\/$/, '') }
                : { text: fields.get('text') };
          this.change(
            action,
            body,
            action === 'origin'
              ? 'Ссылка сохранена.'
              : 'Черновик сохранён. Публичная версия осталась прежней.',
          );
        };
      }
      this.root.querySelectorAll('[data-action]').forEach(
        (btn) =>
          (btn.onclick = () => {
            if (btn.dataset.action === 'reset') this.render();
            else
              this.change(
                btn.dataset.action,
                {},
                btn.dataset.action === 'publish' ? 'Страница опубликована.' : 'Публикация снята.',
              );
          }),
      );
    }
  }
  customElements.define('axottle-statuspage', Editor);
})();
