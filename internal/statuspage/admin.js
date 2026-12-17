(() => {
  'use strict';
  if (customElements.get('axottle-statuspage')) return;
  const esc = (s) =>
    String(s ?? '').replace(
      /[&<>"']/g,
      (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c],
    );
  const lock = (v) => (v ? '' : 'disabled');
  const checked = (v) => (v ? 'checked' : '');
  const workspace = () => sessionStorage.getItem('axo.workspace') || '';
  class Editor extends HTMLElement {
    connectedCallback() {
      this.classList.add('axo-panel-editor');
      this.sync();
    }
    disconnectedCallback() {
      this.workspace = null;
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
      this.innerHTML =
        '<style>' +
        panelStyle +
        '</style><h1>Statuspage</h1><p class="note">' +
        (this.workspace ? 'Загружаем настройки…' : 'Выберите проект в панели.') +
        '</p>';
      decoratePanel(this);
      if (!this.workspace) return;
      try {
        this.data = await this.call('page');
        this.render();
      } catch (e) {
        if (e.name !== 'AbortError') {
          this.querySelector('p').textContent = e.message;
          const btn = document.createElement('button');
          btn.textContent = 'Повторить';
          btn.onclick = () => this.load();
          this.append(btn);
          decorateActions(this);
        }
      }
    }
    show(message, error = false) {
      const out = this.querySelector('.toast');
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
      if (action === 'unpublish' && !(await this.confirmAction('Публичная страница станет недоступна. Черновик и история сохранятся.', 'Закрыть страницу', '', true)))
        return;
      if (
        action === 'publish' &&
        !(await this.confirmAction('Посетители увидят сохранённый черновик вместе с сообщениями.', 'Опубликовать страницу'))
      )
        return;
      this.busy = true;
      const signal = this.abort.signal;
      this.querySelectorAll(
        'button:not(:disabled),input:not(:disabled),textarea:not(:disabled),select:not(:disabled)',
      ).forEach((el) => {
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
          this.querySelectorAll('[data-busy]').forEach((el) => {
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
          ? '<div class="actions"><button>Сохранить сообщение</button> <button type="button" data-variant="ghost" data-action="reset">Отменить</button></div>'
          : '') +
        `</form></section>`;
      this.innerHTML =
        `<style>` +
        panelStyle +
        `</style>
      <header><div><h1>Statuspage</h1><p>Публичная страница состояния сети</p></div>
        <div>` +
        (saved
          ? '<a target="_blank" rel="noopener" class="button" data-icon="open" href="/api/v1/statuspage/preview/' +
            encodeURIComponent(p.project_id) +
            '/">Предпросмотр</a>'
          : '') +
        (r.publish && changes
          ? '<button data-variant="primary" data-action="publish">Опубликовать</button>'
          : '') +
        `</div></header>
      <div class="toast" role="status"></div>
      <div class="panel-grid"><div class="col">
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
              '>' +
              countryFlag(k) +
              '<span class="name">' +
              esc(countryName(k)) +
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
          ? '<div class="actions"><button data-variant="primary" data-icon="save">Сохранить черновик</button><button type="button" data-variant="ghost" data-action="reset">Отменить правки</button></div>'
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
          ? '<button data-variant="danger" data-action="unpublish">Снять с публикации</button>'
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
              ? '<div class="actions"><button>Сохранить ссылку</button> <button type="button" data-variant="ghost" data-action="reset">Отменить</button></div>'
              : '') +
            `
          </form></details></section>`
          : '') +
        `
      </div></div>`;
      decoratePanel(this);
      for (const form of this.querySelectorAll('form')) {
        const action = form.dataset.form;
        form.oninput = () => {
          this.dirty = action;
          this.querySelectorAll('form').forEach((f) => {
            if (f !== form) f.inert = true;
          });
          this.querySelector('#brand').textContent = this.querySelector('[name=brand]').value;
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
      this.querySelectorAll('[data-action]').forEach(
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
