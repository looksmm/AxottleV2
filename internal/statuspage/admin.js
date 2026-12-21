(() => {
  'use strict';
  if (customElements.get('axottle-statuspage')) return;
  const esc = value => String(value ?? '').replace(/[&<>"']/g,
    c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]);
  const disabled = enabled => enabled ? '' : 'disabled';
  const checked = enabled => enabled ? 'checked' : '';
  const workspace = () => {
    try { return sessionStorage.getItem('axo.workspace') || ''; } catch { return ''; }
  };
  const names = new Intl.DisplayNames('en', { type: 'region' });
  const fields = {
    draft: ['brand', 'description', 'countries', 'subscription', 'period', 'alerts'],
    incident: ['incident'], maintenance: ['maintenance'], origin: ['origin'],
  };
  const permissions = { draft: 'edit', incident: 'incidents', maintenance: 'maintenance',
    origin: 'deploy', publish: 'publish', unpublish: 'publish' };
  const permitted = (p, action) => p.access[permissions[action]] === true && (action === 'draft' || p.version > 0);
  const values = p => ({ ...p.draft, origin: p.origin });
  const same = (left, right) => JSON.stringify(left) === JSON.stringify(right);
  const validOrigin = v => !v || (v.length <= 261 &&
    /^https:\/\/(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/.test(v));
  function requireValid(valid) {
    if (!valid) throw Error('statuspage.invalid');
  }
  function countries(list) {
    requireValid(Array.isArray(list) && list.every(c => typeof c === 'string' && /^[a-z]{2}$/i.test(c)));
    const codes = list.map(k => k.toUpperCase());
    requireValid(new Set(codes).size === codes.length);
    return codes;
  }
  // Normalize optional fields from earlier panels. Comparing the canonical
  // shape avoids false changes from PostgreSQL JSON key order.
  function settings(d) {
    requireValid(typeof d?.brand === 'string' && [7, 30, 90].includes(d.period));
    for (const k of ['description', 'incident', 'maintenance'])
      requireValid(d[k] === undefined || typeof d[k] === 'string');
    for (const k of ['subscription', 'alerts'])
      requireValid(d[k] === undefined || typeof d[k] === 'boolean');
    return { brand: d.brand, description: d.description ?? '', countries: countries(d.countries),
      subscription: !!d.subscription, period: d.period, alerts: !!d.alerts,
      incident: d.incident ?? '', maintenance: d.maintenance ?? '' };
  }
  function parse(raw, project) {
    requireValid(raw?.project_id === project && Number.isSafeInteger(raw.version) && raw.version >= 0);
    requireValid(raw.access && typeof raw.access === 'object' && !Array.isArray(raw.access) && raw.options);
    for (const key of Object.values(permissions))
      requireValid(raw.access[key] === undefined || typeof raw.access[key] === 'boolean');
    for (const key of ['subscription', 'detailed'])
      requireValid(raw.options[key] === undefined || typeof raw.options[key] === 'boolean');
    requireValid(!raw.version || typeof raw.slug === 'string' && /^[a-z0-9][a-z0-9-]{2,62}$/.test(raw.slug));
    requireValid(raw.origin === undefined || typeof raw.origin === 'string' && validOrigin(raw.origin));
    requireValid(raw.published_at == null || typeof raw.published_at === 'string');
    const published = raw.published == null ? null : settings(raw.published);
    requireValid(!published || raw.version > 0);
    return { project_id: project, version: raw.version, slug: raw.version ? raw.slug : '',
      draft: settings(raw.draft), published, published_at: raw.published_at, origin: raw.origin || '',
      options: { ...raw.options, countries: countries(raw.options.countries) }, access: raw.access };
  }
  function bodyFor(p, local, action) {
    if (action === 'draft') {
      // Only the two notice endpoints have permission to change their text.
      const draft = { ...p.draft };
      for (const k of fields.draft) draft[k] = local[k];
      draft.brand = draft.brand.trim();
      draft.description = draft.description.trim();
      return { draft };
    }
    if (action === 'incident' || action === 'maintenance') return { text: local[action].trim() };
    if (action === 'origin') return { origin: local.origin.trim().replace(/\/$/, '') };
    return {};
  }
  function confirmed(p, next, action, body) {
    if (next.version !== p.version + 1 || p.version && p.slug !== next.slug) return false;
    const draft = body.draft || (body.text !== undefined ? { ...p.draft, [action]: body.text } : p.draft);
    const live = action === 'publish' ? p.draft : action === 'unpublish' ? null : p.published;
    return same(draft, next.draft) && same(live, next.published) && next.origin === (body.origin ?? p.origin);
  }
  function merge(previous, local, next, saved) {
    const current = values(next), base = values(previous);
    const edits = { ...current }, conflict = [];
    let revoked = false;
    for (const [action, keys] of Object.entries(fields)) {
      if (saved === action) continue;
      for (const key of keys) {
        if (same(local[key], base[key]) || same(local[key], current[key])) continue;
        if (!permitted(next, action)) {
          revoked = true;
          continue;
        }
        edits[key] = local[key];
        if (!same(base[key], current[key])) conflict.push(key);
      }
    }
    return { edits, conflict, revoked };
  }
  function validate(d, p, action, t) {
    const text = (v, max) => Array.from(v).length <= max && !/[\u0000-\u0009\u000b-\u001f\u007f-\u009f]/.test(v);
    if (action === 'origin')
      return validOrigin(bodyFor(p, d, action).origin) ? '' :
        t('Укажите HTTPS-адрес без порта, пути и параметров. Используйте строчные латинские буквы.',
          'Enter an HTTPS origin in lowercase ASCII, without a port, path or query.');
    if (action === 'incident' || action === 'maintenance')
      return text(d[action], 480) ? '' : t('Допустимо до 480 символов без табуляции.', 'Use up to 480 characters without tabs.');
    if (action === 'unpublish') return '';
    if (!d.brand.trim() || !text(d.brand.trim(), 40) || d.brand.includes('\n'))
      return t('Укажите название до 40 символов.', 'Enter a service name of up to 40 characters.');
    if (!text(d.description.trim(), 180)) return t('Описание должно быть до 180 символов без табуляции.',
      'Use up to 180 characters without tabs for the description.');
    if (d.countries.length > 64) return t('Выберите до 64 локаций.', 'Select up to 64 locations.');
    if (d.countries.some(k => !p.options.countries.includes(k) && !p.draft.countries.includes(k)))
      return t('Уберите недоступные локации.', 'Remove unavailable locations.');
    if (d.subscription && !p.options.subscription)
      return t('Снимите отметку с недоступного домена подписок.', 'Deselect the unavailable subscription domain.');
    if (!d.countries.length && !d.subscription) {
      if (p.options.countries.length || p.options.subscription)
        return t('Выберите хотя бы один источник данных.', 'Select at least one data source.');
      if (action === 'publish' && !d.description && !d.incident && !d.maintenance)
        return t('Добавьте описание или сообщение для посетителей.', 'Add a description or a visitor notice.');
    }
    return '';
  }

  const paths = {
    globe: 'M22 12a10 10 0 1 1-20 0 10 10 0 0 1 20 0M2 12h20M12 2c-6 6-6 14 0 20 6-6 6-14 0-20',
    sliders: 'M4 7h8m4 0h4M4 17h4m4 0h8M12 4h4v6h-4zM8 14h4v6H8z',
    bell: 'M18 8a6 6 0 0 0-12 0c0 7-3 7-3 9h18c0-2-3-2-3-9M10 21h4',
    pulse: 'M2 12h5l3-9 4 18 3-9h5',
    link: 'M10 13a5 5 0 0 0 7 0l4-4a5 5 0 0 0-7-7l-2 2M14 11a5 5 0 0 0-7 0l-4 4a5 5 0 0 0 7 7l2-2',
  };
  const heading = (icon, label) => `<h2 class="sp-title"><svg aria-hidden="true" width="19" height="19" viewBox="0 0 24 24"
    fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" stroke-width="1.8"><path d="${paths[icon]}"/></svg>${label}</h2>`;
  const button = (action, label, variant = 'outline', icon = '') =>
    `<button type="button" data-action="${action}" data-variant="${variant}" data-icon="${icon}">${label}</button>`;
  const link = (url, label, key) =>
    `<a target="_blank" rel="noopener noreferrer" data-action="${key}" href="${esc(url)}">${esc(label)} ↗</a>`;
  const stat = (title, value) => `<div><dt>${title}</dt><dd>${value}</dd></div>`;
  const inputLabel = t => ({
    brand: t('Название сервиса', 'Service name'), description: t('Описание', 'Description'),
    countries: t('Локации', 'Locations'), period: t('Период по умолчанию', 'Default period'),
    subscription: t('Домен подписок', 'Subscription domain'), alerts: t('Браузерные уведомления', 'Browser notifications'),
    incident: t('Сообщение об инциденте', 'Incident notice'), maintenance: t('Плановые работы', 'Planned maintenance'),
    origin: t('Внешняя ссылка', 'External URL'),
  });

  function publication(p, t) {
    const saved = p.version > 0, live = !!p.published;
    const changes = saved && !same(p.published, p.draft);
    const date = p.published_at && new Date(p.published_at);
    const time = date && Number.isFinite(date.getTime())
      ? `<time datetime="${date.toISOString()}">${date.toLocaleString(t('ru-RU', 'en-GB'), {dateStyle:'medium',timeStyle:'short'})}</time>` : '';
    const path = '/status/' + p.slug + '/';
    const label = live ? t('Опубликовано', 'Published') : t('Не опубликовано', 'Not published');
    const stage = !saved ? t('Не сохранён', 'Not saved') : live && changes ? t('Есть изменения', 'Unpublished changes')
      : live ? t('Совпадает с сайтом', 'Matches live page') : t('Сохранён', 'Saved');
    const help = !saved ? t('Сохраните первый черновик, чтобы открыть предпросмотр и добавить сообщения.',
      'Save the first draft to enable preview and notices.')
      : t('Предпросмотр открывает сохранённый черновик. Посетители видят только опубликованную версию.',
        'Preview opens the saved draft. Visitors only see the published version.');
    return `<section class="sp-publish" data-status-live="${live}">
      <div class="sp-line">${heading('globe', t('Публикация', 'Publication'))}
        <span class="state ${live ? 'live' : ''}">${label}</span>
      </div>
      <dl class="sp-facts">
        ${stat(t('На сайте', 'Live page'), live ? `<bdi>${esc(p.published.brand)}</bdi><small>${time}</small>`
          : t('Страница закрыта', 'Page offline'))}
        ${stat(t('Черновик', 'Draft'), `<bdi id="brand">${esc(p.draft.brand)}</bdi><small>${stage}</small>`)}
        ${stat(t('Локации в черновике', 'Draft locations'), p.draft.countries.length +
          `<small>${p.draft.period} ${t('дней истории', 'days of history')}</small>`)}
      </dl>
      ${live ? `<div class="sp-links">${link(path, location.origin + path, 'public')}
        ${p.origin ? link(p.origin + '/', p.origin, 'external') : ''}</div>` : ''}
      <p>${help}</p>
      <div class="sp-actions">${changes && p.access.publish ? button('publish', t('Опубликовать', 'Publish'), 'primary') : ''}
        ${saved ? `<a target="_blank" rel="noopener noreferrer" class="button" data-action="preview" data-icon="open"
          href="/api/v1/statuspage/preview/${encodeURIComponent(p.project_id)}/">${t('Предпросмотр', 'Preview')}</a>` : ''}
        ${button('reload', t('Обновить', 'Refresh'), 'outline', 'refresh')}
        ${live && p.access.publish ? button('unpublish', t('Снять с публикации', 'Unpublish'), 'danger') : ''}
      </div>
      <div class="sp-warning" data-unsaved-notice hidden>${t('Есть несохранённые правки. Сохраните или отмените их перед публикацией. В предпросмотр они пока не попали.',
        'Some edits are unsaved. Save or discard them before publishing. Preview does not include them yet.')}</div>
    </section>`;
  }
  // HTML consumes the first newline in a textarea. Supply that newline
  // separately so re-rendering a draft does not drop the user's line break.
  const multiline = v => '\n' + esc(v);
  function editorForms(p, d, t) {
    const o = p.options, labels = inputLabel(t);
    const codes = [...new Set([...p.draft.countries, ...o.countries, ...d.countries])];
    const off = disabled(p.access.edit);
    const count = (key, max) => `<span class="sp-count" aria-hidden="true" data-length="${key}">${Array.from(d[key]).length} / ${max}</span>`;
    const actions = (action, label) => permitted(p, action)
      ? `<div class="sp-actions"><button type="submit" data-variant="${action === 'draft' ? 'primary' : 'outline'}"
          data-icon="save">${label}</button>${button('reset', t('Отменить правки', 'Discard edits'), 'ghost')}</div>`
      : `<small>${!p.version && p.access[permissions[action]]
        ? t('Сначала сохраните черновик.', 'Save a draft first.') : t('Только просмотр', 'Read only')}</small>`;
    const notice = (k, hint) => `<form data-form="${k}" novalidate>
      <label><span class="sp-line"><span>${labels[k]}</span>${count(k, 480)}</span>
        <textarea name="text" rows="3" placeholder="${hint}" ${disabled(permitted(p, k))}>${multiline(d[k])}</textarea>
      </label>
      ${actions(k, k === 'incident' ? t('Сохранить сообщение', 'Save notice') : t('Сохранить работы', 'Save maintenance'))}
    </form>`;
    return `<div class="sp-grid"><div class="sp-column">
      <section>${heading('sliders', t('Настройки страницы', 'Page settings'))}
        <form data-form="draft" novalidate>
          <label><span class="sp-line"><span>${labels.brand}</span>${count('brand', 40)}</span>
            <input name="brand" required value="${esc(d.brand)}" ${off}>
          </label>
          <label><span class="sp-line"><span>${labels.description}</span>${count('description', 180)}</span>
            <textarea name="description" rows="3" placeholder="${t('Короткий текст для посетителей', 'A short description for visitors')}" ${off}>${multiline(d.description)}</textarea>
          </label>
          <fieldset>
            <legend>${labels.countries} <span class="sp-count" data-length="countries">${d.countries.length} / 64</span></legend>
            <p>${codes.length ? t('Посетители увидят страны в порядке списка, без имён и адресов нод.',
              'Visitors see countries in this order. Node names and addresses stay private.')
              : t('Активных нод с агентом и кодом страны пока нет.', 'No active managed nodes with a country code.')}</p>
            ${codes.length ? `<div class="countries">${codes.map(k => `<label class="option">
              <input type="checkbox" name="countries" value="${k}" ${checked(d.countries.includes(k))} ${off}>
              ${countryFlag(k)}<span class="name">${esc(t(countryName(k), names.of(k)))}
                ${o.countries.includes(k) ? '' : `<small>${t('Нет активных нод', 'No active nodes')}</small>`}</span>
            </label>`).join('')}</div>` : ''}
          </fieldset>
          ${o.subscription || p.draft.subscription || d.subscription ? `<label class="option">
            <input type="checkbox" name="subscription" ${checked(d.subscription)} ${off}>
            ${labels.subscription}${!o.subscription ? t(' · недоступен', ' · unavailable') : ''}
          </label>` : ''}
          <label>${labels.period}<select name="period" ${off}>${[7, 30, 90].map(days =>
            `<option value="${days}" ${d.period === days ? 'selected' : ''}>${days} ${t('дней', 'days')}</option>`).join('')}</select>
          </label>
          <label class="option"><input type="checkbox" name="alerts" ${checked(d.alerts)} ${off}>
            ${t('Предлагать браузерные уведомления', 'Offer browser notifications')}</label>
          ${actions('draft', t('Сохранить черновик', 'Save draft'))}
        </form>
      </section>
      <section>${heading('pulse', t('Источники данных', 'Data sources'))}
        <dl class="sp-facts">${stat(t('Обновление', 'Updates'), t('Раз в минуту', 'Every minute'))}
          ${stat(t('История', 'History'), t('90 дней', '90 days'))}</dl>
        <p>${o.detailed ? t('Мониторинг проверяет связь с агентами, входы нод и службы.',
          'Monitoring checks agent connectivity, node entry points and services.')
          : t('Учитывается только связь с агентами. Проверки входов и служб не подключены.',
            'Only agent connectivity is monitored. Entry point and service checks are unavailable.')}</p>
        ${o.subscription ? `<p>${t('Домен подписок проверяется отдельно по HTTPS.', 'The subscription domain has a separate HTTPS check.')}</p>` : ''}
      </section>
    </div><div class="sp-column">
      <section>${heading('bell', t('Сообщения для посетителей', 'Visitor notices'))}
        <p>${t('Сохраните сообщение и опубликуйте черновик. Чтобы убрать сообщение, очистите поле и повторите оба шага.',
          'Save the notice, then publish the draft. To remove it, clear the field and repeat both steps.')}</p>
        ${notice('incident', t('Что произошло и кого затронуло', 'What happened and who is affected'))}
        ${notice('maintenance', t('Время и влияние на пользователей', 'Schedule and impact on visitors'))}
      </section>
      ${p.version ? `<section>${heading('link', t('Свой домен', 'Custom domain'))}
        <p>${t('Для отдельного домена настройте DNS, TLS и проксирование на этот путь.',
          'Configure DNS, TLS and proxying to this path on your domain.')}</p>
        <code class="sp-path">/status/${p.slug}/</code>
        <form data-form="origin" novalidate>
          <label>${labels.origin}<input name="origin" type="url" autocomplete="off" placeholder="https://status.example.org"
            value="${esc(d.origin)}" ${disabled(p.access.deploy)}></label>
          <small>${t('Это ссылка для администратора. Сохранение не проверяет адрес и не настраивает домен.',
            'This is an admin shortcut. Saving does not test the address or configure the domain.')}</small>
          ${actions('origin', t('Сохранить ссылку', 'Save URL'))}
        </form>
      </section>` : ''}
    </div></div>`;
  }
  function conflictPanel(list, p, d, t) {
    if (!list.length) return '';
    const labels = inputLabel(t);
    const saved = values(p);
    const display = value => typeof value === 'boolean' ? value ? t('Вкл.', 'On') : t('Выкл.', 'Off')
      : esc((Array.isArray(value) ? value.join(', ') : value) || t('Пусто', 'Empty'));
    return `<section class="sp-conflict" data-status-conflict tabindex="-1">
      <h2>${t('Правки пересекаются', 'Conflicting changes')}</h2>
      <p>${t('Эти поля изменились и на сервере. Выберите значения для продолжения, затем проверьте и сохраните форму.',
        'These fields also changed on the server. Choose which values to keep, then review and save the form.')}</p>
      ${list.map(key => `<div><h3>${labels[key]}</h3>
        <dl class="sp-facts">${stat(t('На сервере', 'On server'), display(saved[key]))}
          ${stat(t('Ваш вариант', 'Your edits'), display(d[key]))}</dl></div>`).join('')}
      <div class="sp-actions">${button('keep', t('Оставить мои правки', 'Keep my edits'), 'primary')}
        ${button('discard', t('Принять версию сервера', 'Use server values'))}</div>
    </section>`;
  }

  class Editor extends HTMLElement {
    static get observedAttributes() { return ['lang', 'data-project']; }
    connectedCallback() {
      this.classList.add('axo-panel-editor');
      this.languageObserver = new MutationObserver(() => this.sync());
      this.languageObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['lang'] });
      this.sync();
    }
    attributeChangedCallback() {
      if (this.isConnected && this.languageObserver) this.sync();
    }
    disconnectedCallback() {
      this.languageObserver?.disconnect();
      this.languageObserver = null;
      this.cancel();
    }
    cancel() {
      this.request?.abort();
      this.request = null;
      this.workspace = this.data = this.local = this.pending = null;
      this.dirty = this.saving = this.confirming = false;
      this.conflicts = [];
      this.message = null;
    }
    sync() {
      const current = workspace();
      const key = !this.dataset.project || current === this.dataset.project ? current : '';
      const language = this.lang || document.documentElement.lang;
      const ru = !/^en/i.test(language);
      if (this.workspace === key && this.ru === ru) return;
      this.ru = ru;
      this.t = (r, e) => ru ? r : e;
      if (this.workspace === key) return this.render();
      this.cancel();
      this.workspace = key;
      if (key) void this.load();
      else {
        this.phase = 'missing';
        this.render();
      }
    }
    current() {
      return !!this.workspace && this.isConnected && workspace() === this.workspace &&
        (!this.dataset.project || this.dataset.project === this.workspace);
    }
    async call(action, body, ctrl) {
      const timer = setTimeout(() => ctrl.abort(), 15000);
      try {
        const response = await fetch('/api/v1/statuspage/' + action, {
          method: !body ? 'GET' : action === 'draft' ? 'PUT' : 'POST',
          headers: { 'X-Axottle-Project': this.workspace, 'Content-Type': 'application/json' },
          cache: 'no-store', signal: ctrl.signal,
          body: body && JSON.stringify({ ...body, version: this.data.version }),
        });
        if (!response.ok) throw Object.assign(Error('statuspage.request'), { status: response.status });
        const raw = await response.json();
        ctrl.signal.throwIfAborted();
        if (action === 'unpublish') requireValid(raw?.published === null);
        return parse(raw, this.workspace);
      } finally {
        clearTimeout(timer);
      }
    }
    revoked(error) {
      if (![401, 403, 404].includes(error.status)) return false;
      this.phase = 'denied';
      this.data = this.local = this.pending = this.message = null;
      this.conflicts = [];
      this.dirty = false;
      return true;
    }
    async load() {
      if (this.request || this.confirming || !this.current() || this.conflicts.length) return;
      const ctrl = this.request = new AbortController();
      this.phase = 'loading';
      this.message = null;
      this.render();
      try {
        const next = await this.call('page', undefined, ctrl);
        if (this.request !== ctrl || !this.current()) return;
        const old = this.data;
        requireValid(!old || next.version >= old.version && (!old.version || old.slug === next.slug));
        if (old?.version && next.version === old.version)
          requireValid(same(values(next), values(old)) && same(next.published, old.published));
        this.message = null;
        if (old) {
          const saved = this.pending && confirmed(old, next, this.pending.action, this.pending.body);
          const merged = merge(old, this.local, next, saved && this.pending.action);
          this.local = merged.edits;
          this.conflicts = merged.conflict;
          if (merged.revoked) this.message = 'revoked';
          else if (saved) this.message = 'confirmed';
          else if (this.pending) this.message = 'review';
          else this.message = 'updated';
        } else this.local = values(next);
        this.pending = null;
        this.data = next;
        this.phase = 'ready';
      } catch (e) {
        if (this.request !== ctrl || !this.current()) return;
        if (!this.revoked(e)) {
          this.phase = this.data ? 'ready' : 'error';
          this.message = 'failed';
        }
      } finally {
        this.finish(ctrl);
      }
    }
    finish(ctrl) {
      if (this.request !== ctrl) return;
      this.request = null;
      this.saving = false;
      if (!this.current()) return this.sync();
      this.render();
      const feedback = this.querySelector('[data-status-conflict]') || this.querySelector('[data-feedback]');
      if (feedback && !feedback.hidden) {
        feedback.focus({ preventScroll: true });
        feedback.scrollIntoView({ block: 'nearest' });
      }
    }
    async change(action) {
      const p = this.data;
      if (!p || !permitted(p, action) || this.confirming || this.request || this.pending ||
          this.conflicts.length || !this.current()) return;
      const t = this.t;
      const publishing = action === 'publish' || action === 'unpublish';
      if (publishing && (this.dirty || (action === 'unpublish' ? !p.published : same(p.draft, p.published)))) return;
      if (!publishing && !this.changed(action) && p.version) return;
      const invalid = validate(publishing ? p.draft : this.local, p, action, t);
      if (invalid) {
        this.message = null;
        this.feedback(invalid, true);
        return;
      }
      if (publishing) {
        if (!this.confirmAction) return;
        this.confirming = true;
        let ok;
        try {
          ok = action === 'publish'
            ? await this.confirmAction(t('Посетители увидят сохранённый черновик вместе с сообщениями.',
              'Visitors will see the saved draft, including both notices.'), t('Опубликовать страницу', 'Publish page'))
            : await this.confirmAction(t('Публичная страница станет недоступна. Черновик и история сохранятся.',
              'The page will go offline. Its draft and history will be kept.'), t('Закрыть страницу', 'Take page offline'), '', true);
        } finally {
          if (this.data === p) this.confirming = false;
        }
        if (!ok || this.data !== p || !this.current() || this.request || this.dirty) return;
      }
      const ctrl = this.request = new AbortController();
      const body = bodyFor(p, this.local, action);
      this.saving = true;
      this.message = 'saving';
      this.update();
      this.showMessage();
      try {
        const next = await this.call(action, body, ctrl);
        if (this.request !== ctrl || !this.current()) return;
        requireValid(confirmed(p, next, action, body));
        const merged = merge(p, this.local, next, action);
        this.data = next;
        this.local = merged.edits;
        this.message = merged.revoked ? 'revoked' : action;
      } catch (e) {
        if (this.request !== ctrl || !this.current()) return;
        if (!this.revoked(e)) {
          if (e.status === 400) this.message = 'invalid';
          else {
            this.pending = { action, body };
            this.message = e.status === 409 ? 'conflict' : 'unknown';
          }
        }
      } finally {
        this.finish(ctrl);
      }
    }
    changed(form) {
      const saved = values(this.data);
      return fields[form].some(k => !same(saved[k], this.local[k]));
    }
    read(form) {
      if (this.request || this.pending || this.conflicts.length || !this.current()) return;
      const action = form.dataset.form;
      if (!permitted(this.data, action)) return;
      const input = new FormData(form);
      if (action === 'draft') {
        Object.assign(this.local, { brand: input.get('brand'), description: input.get('description'),
          countries: input.getAll('countries'), subscription: input.has('subscription'),
          alerts: input.has('alerts'), period: Number(input.get('period')) });
      } else this.local[action] = input.get(action === 'origin' ? 'origin' : 'text');
      this.message = null;
      this.feedback('');
      this.update();
    }
    control(action, form) {
      if (!this.current() || this.request || this.confirming) return;
      if (action === 'reload' || action === 'check') return this.load();
      if (this.pending) return;
      if (action === 'keep' || action === 'discard') {
        if (action === 'discard') {
          const saved = values(this.data);
          for (const key of this.conflicts) this.local[key] = saved[key];
        }
        this.conflicts = [];
        this.message = null;
        this.render();
        return;
      }
      if (action === 'reset' && form && !this.conflicts.length) {
        const saved = values(this.data);
        for (const k of fields[form.dataset.form]) this.local[k] = saved[k];
        this.message = null;
        this.render();
        this.querySelector(`[data-form="${form.dataset.form}"] :is(input,textarea)`)?.focus({ preventScroll: true });
        return;
      }
      return this.change(action);
    }
    update() {
      if (!this.data) return;
      const blocked = !!this.request || !!this.pending || !!this.conflicts.length;
      this.dirty = Object.keys(fields).some(k => this.changed(k));
      this.setAttribute('aria-busy', String(!!this.request));
      for (const form of this.querySelectorAll('form')) {
        const action = form.dataset.form;
        const edited = this.changed(action);
        form.dataset.unsaved = String(edited);
        for (const el of form.elements) {
          el.disabled = blocked || !permitted(this.data, action) ||
            (el.type === 'submit' && !edited && !!this.data.version) ||
            (el.dataset.action === 'reset' && !edited);
        }
      }
      for (const btn of this.querySelectorAll('[data-action="publish"],[data-action="unpublish"]'))
        btn.disabled = blocked || this.dirty;
      for (const btn of this.querySelectorAll('[data-action="reload"],[data-action="check"]'))
        btn.disabled = !!this.request || btn.dataset.action === 'reload' && blocked;
      for (const label of this.querySelectorAll('[data-length]')) {
        const k = label.dataset.length;
        const size = Array.from(this.local[k]).length;
        const max = { brand: 40, description: 180, countries: 64, incident: 480, maintenance: 480 }[k];
        label.textContent = size + ' / ' + max;
        label.dataset.over = String(size > max);
      }
      const notice = this.querySelector('[data-unsaved-notice]');
      if (notice) notice.hidden = !this.dirty;
    }
    feedback(text, focus = false) {
      const area = this.querySelector('[data-feedback]');
      if (!area) return;
      area.hidden = !text;
      area.dataset.feedback = focus ? 'validation' : (this.message || '');
      area.querySelector('span').textContent = text;
      if (focus) {
        area.focus({ preventScroll: true });
        area.scrollIntoView({ block: 'nearest' });
      }
    }
    showMessage() {
      const t = this.t;
      const saved = t('Черновик сохранён. Публичная версия осталась прежней.', 'Draft saved. The live page is unchanged.');
      const messages = {
        draft: saved, maintenance: saved, incident: saved,
        origin: t('Ссылка сохранена.', 'URL saved.'),
        publish: t('Страница опубликована.', 'Page published.'),
        unpublish: t('Публикация снята.', 'Page unpublished.'),
        saving: t('Сохраняем изменения…', 'Saving changes…'),
        updated: t('Данные обновлены.', 'Page data refreshed.'),
        invalid: t('Проверьте значения полей и доступные локации.', 'Check the field values and available locations.'),
        conflict: t('Черновик уже изменили. Сверьте версии перед сохранением.',
          'Someone changed the draft. Check the latest version before saving.'),
        unknown: t('Сервер не подтвердил запись. Проверьте результат перед повтором.',
          'The server did not confirm the change. Check the result before retrying.'),
        review: t('Загружена последняя версия. Проверьте правки перед сохранением.',
          'Latest version loaded. Review your edits before saving.'),
        confirmed: t('На сервере уже сохранены эти изменения.', 'The server has saved these changes.'),
        revoked: t('Права изменились. Правки полей без доступа удалены.',
          'Permissions changed. Edits to fields you cannot access have been removed.'),
        failed: t('Не удалось получить свежие данные. Повторите проверку.', 'Could not load current data. Try again.'),
      };
      this.feedback(this.phase === 'loading' ? t('Обновляем…', 'Refreshing…') : messages[this.message] || '');
    }
    render() {
      const p = this.data, t = this.t;
      const text = this.phase === 'denied' ? t('Нет доступа к странице проекта.', 'This project page is unavailable.')
        : this.phase === 'missing' ? t('Выберите проект в панели.', 'Select a project in the panel.')
        : this.phase === 'loading' ? t('Загружаем настройки…', 'Loading settings…')
        : t('Не удалось загрузить настройки страницы.', 'Could not load page settings.');
      const heading = this.closest?.('[data-editor-page]') || this.parentElement?.querySelector('[data-section-art] h1');
      this.setAttribute('aria-busy', String(!!this.request));
      this.innerHTML = `<style>${panelStyle}</style>
        <div class="sp-editor" data-status-editor="${p ? 'ready' : this.phase}">
          ${heading ? '' : '<h1>Statuspage</h1>'}
          ${!p ? `<section role="${this.phase === 'loading' ? 'status' : 'alert'}">
            <h2>${text}</h2>${['denied','error'].includes(this.phase) ? button('reload', t('Повторить', 'Retry'), 'outline', 'refresh') : ''}
          </section>` :
            `<div tabindex="-1" role="status" data-feedback hidden><span></span>
              ${this.pending ? button('check', t('Сверить версию', 'Check version'), 'outline', 'refresh') : ''}</div>
            ${conflictPanel(this.conflicts, p, this.local, t)}
            ${publication(p, t)}
            ${editorForms(p, this.local, t)}`}
        </div>`;
      decoratePanel(this);
      for (const form of this.querySelectorAll('form')) {
        form.oninput = form.onchange = () => this.read(form);
        form.onsubmit = e => {
          e.preventDefault();
          this.read(form);
          void this.change(form.dataset.form);
        };
      }
      for (const btn of this.querySelectorAll('button[data-action]'))
        btn.onclick = () => this.control(btn.dataset.action, btn.form);
      this.update();
      this.showMessage();
    }
  }
  customElements.define('axottle-statuspage', Editor);
})();
