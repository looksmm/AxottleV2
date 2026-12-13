(() => {
  'use strict';
  if (customElements.get('axottle-geo-assets')) return;
  const workspace = () => sessionStorage.getItem('axo.workspace') || '';
  const escape = (s) =>
    String(s ?? '').replace(
      /[<>"'&]/g,
      (k) => ({ '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;', '&': '&amp;' })[k],
    );
  const stamp = (t) => new Date(t).toLocaleString('ru-RU', { dateStyle: 'short', timeStyle: 'short' });
  const unique = (list) => [...new Set(list.map((s) => s.trim().toLowerCase()).filter(Boolean))];
  const matchers = ['domains', 'ips', 'proxy_domains', 'proxy_ips', 'block_domains', 'block_ips'];
  const dnsDefaults = { direct_dns: 'yandex', proxy_dns: 'cloudflare', fallback_dns: 'google' };
  class Editor extends HTMLElement {
    q(s) {
      return this.querySelector(s);
    }
    connectedCallback() {
      this.classList.add('axo-panel-editor');
      this.sync();
      this.timer = setInterval(() => this.sync(), 400);
    }
    disconnectedCallback() {
      clearInterval(this.timer);
      this.abort?.abort();
    }
    sync() {
      if (this.project !== workspace()) {
        this.project = workspace();
        this.load();
      }
    }
    async call(method, path = '', data) {
      const res = await fetch('/api/v1/geo-assets/direct' + path, {
        method,
        signal: this.abort.signal,
        cache: 'no-store',
        headers: { 'X-Axottle-Project': this.project, 'Content-Type': 'application/json' },
        body: JSON.stringify(data),
      });
      const v = await res.json().catch(() => ({}));
      if (!res.ok) throw Error(v.error || 'Ошибка запроса · HTTP ' + res.status);
      if (!v.tag && v.project_id !== this.project) throw Error('Выбран другой проект, обновите страницу.');
      return v;
    }
    async load() {
      this.abort?.abort();
      this.abort = new AbortController();
      this.busy = false;
      this.innerHTML = `<style>${panelStyle}</style><h1>Маршрутизация</h1><p>${this.project ? 'Загружаем настройки…' : 'Выберите проект в панели.'}</p>`;
      decoratePanel(this);
      if (!this.project) return;
      try {
        this.data = await this.call('GET');
        this.render();
      } catch (e) {
        if (e.name !== 'AbortError') {
          this.q('p').textContent = e.message;
          let b = document.createElement('button');
          b.textContent = 'Повторить';
          b.onclick = () => this.load();
          this.append(b);
          decorateActions(this);
        }
      }
    }
    notify(s, failed = false) {
      const n = this.q('.notice');
      n.textContent = s;
      n.className = 'notice' + (failed ? ' error' : '');
      n.scrollIntoView({ block: 'nearest' });
    }
    entries(key) {
      return unique(this.q('#' + key).value.split(/[\s,;]+/));
    }
    change() {
      this.directDirty = true;
      this.q('#state').textContent = 'Есть изменения';
    }
    fill(policy) {
      for (const key of matchers) this.q('#' + key).value = (policy[key] || []).join('\n');
      for (const [key, value] of Object.entries(dnsDefaults)) this.q('#' + key).value = policy[key] || value;
      if (this.q('#torrent')) this.q('#torrent').checked = policy.torrent;
    }
    asset(f, name) {
      if (!f)
        return `<div class="box asset"><b>${name}.dat</b><p>${name === 'geosite' ? 'Домены и группы сайтов' : 'IP-адреса и подсети'}</p><small>Версия не выбрана</small></div>`;
      const boundary = f.url.lastIndexOf('/') + 1;
      return `<div class="box asset"><div class="line"><div class="actions"><b>${escape(f.name)}</b><small>${(f.size / 1048576).toFixed(2)} МиБ</small></div><button data-size="sm" data-copy="${name}">Копировать URL</button></div><a target="_blank" rel="noreferrer" href="${escape(f.url)}">${escape(f.url.slice(0, boundary))}<wbr>${escape(f.url.slice(boundary))}</a>
 <div class="line"><small>Группы · ${f.codes.length}</small><details><summary>SHA-256 ✓</summary><code>${escape(f.sha256)}</code></details></div></div>`;
    }
    source() {
      const rel = this.release;
      this.q('#files').innerHTML = this.asset(rel?.site, 'geosite') + this.asset(rel?.ip, 'geoip');
      decorateActions(this.q('#files'));
      this.q('#version').textContent = rel ? 'Версия ' + rel.tag : 'Версия не выбрана';
      this.q('#checked').textContent = rel
        ? 'Выпуск ' + stamp(rel.published) + ' · SHA-256 проверены ' + stamp(rel.verified)
        : 'Проверка загрузит на сервер панели две базы до 128 МиБ каждая. Файлы обрабатываются в памяти по частям.';
      for (const [key, f, prefix] of [
        ['domains', rel?.site, 'geosite:'],
        ['ips', rel?.ip, 'geoip:'],
      ]) {
        this.q('#list-' + key).innerHTML = (f?.codes || [])
          .map((k) => '<option value="' + escape(prefix + k) + '"></option>')
          .join('');
      }
    }
    async act(action) {
      if (this.busy || workspace() !== this.project) return;
      if (action === 'reset') {
        this.render();
        return;
      }
      if (action === 'recommended') {
        this.fill(this.data.recommended);
        this.q('#domain-strategy').value = 'IPIfNonMatch';
        this.describeStrategy();
        this.change();
        return;
      }
      if (action === 'clear') {
        for (const key of matchers) this.q('#' + key).value = '';
        this.q('#torrent').checked = false;
        this.change();
        return;
      }
      const signal = this.abort.signal;
      const check = action === 'check' || action === 'latest';
      const publishing = action === 'publish';
      const delivery = this.deliveryOptions?.();
      if (publishing) {
        if (!delivery?.clients.length) {
          this.notify('Выберите приложения.', true);
          return;
        }
        if (!delivery.connection) {
          this.notify('Выберите подключение Remnawave.', true);
          return;
        }
        if (
          !confirm(
            'Обновить все подходящие подписки Remnawave? Новые правила получат приоритет для выбранных приложений. Файлы с адресами Direct будут доступны по ссылке.',
          )
        )
          return;
      }
      if (!check && this.q('#tag').value.trim()) {
        this.notify('Проверьте указанную версию или очистите поле номера версии.', true);
        return;
      }
      this.busy = true;
      const form = this.q('#direct-settings');

      form.disabled = true;
      this.notify(
        check
          ? 'Проверяем размер, SHA-256 и группы в обеих базах. Это может занять до 90 секунд…'
          : 'Проверяем настройки…',
      );
      try {
        if (check) {
          const tag = action === 'latest' ? '' : this.q('#tag').value.trim();
          if (action === 'check' && !tag) throw Error('Введите номер версии из ссылки GitHub.');
          const next = await this.call('POST', '/check', { tag });
          if (signal.aborted) return;
          this.release = next;
          this.q('#tag').value = '';
          this.source();
          this.change();
          this.notify(
            'Версия ' + next.tag + ' проверена. Сохраните настройки, чтобы закрепить эту пару файлов.',
          );
          return;
        }
        if (!this.release) {
          this.notify('Проверяем базы Runet Freedom…');
          this.release = await this.call('POST', '/check', { tag: '' });
          if (signal.aborted) return;
          this.source();
        }
        const body = {
          version: this.data.version,
          profile: {
            name: this.q('#profile-name').value.trim(),
            domain_strategy: this.q('#domain-strategy').value,
          },
          all_flows: true,
          save_only: publishing,
          delivery,
          site_hash: this.release.site.sha256,
          ip_hash: this.release.ip.sha256,
          policy: {
            tag: this.release.tag,
            default: true,
            ...Object.fromEntries(matchers.map((key) => [key, this.entries(key)])),
            ...Object.fromEntries(Object.keys(dnsDefaults).map((key) => [key, this.q('#' + key).value])),
            torrent: this.q('#torrent')?.checked ?? this.data.policy.torrent,
          },
        };
        const v = await this.call('PUT', '', body);
        if (signal.aborted) return;
        this.data = v;
        let message =
          v.routing?.message || (delivery ? 'Настройки выдачи сохранены.' : 'Default сохранён.');
        let failed = !!v.routing?.failed;
        if (publishing && !failed) {
          this.notify('Настройки сохранены. Обновляем выдачу…');
          try {
            const result = await this.call('POST', '/clients', { action: 'publish', version: v.version });
            if (signal.aborted) return;
            v.clients = result.active;
            v.client_auto = result.active.options.auto;
            message = 'Правила подключены. Обновите подписку в приложении.';
            if (result.skipped?.length) message += ' ' + result.skipped.join(' ');
          } catch (err) {
            if (signal.aborted) return;
            failed = true;
            message = 'Настройки сохранены. Выдача не подтверждена. ' + err.message;
            try {
              v.clients = (
                await this.call('POST', '/clients', { action: 'status', version: v.version })
              ).active;
            } catch {}
            if (signal.aborted) return;
          }
        }
        this.render();
        this.notify(message, failed);
      } catch (e) {
        if (!signal.aborted) this.notify(e.message, true);
      } finally {
        if (!signal.aborted) {
          this.busy = false;

          form.disabled = !this.data.manage;
        }
      }
    }
    describeStrategy() {
      this.q('#strategy-help').textContent = {
        IPIfNonMatch:
          'Сначала проверяются домены. Если ни одно правило не подошло, клиент может запросить IP через DNS и проверить его по GeoIP.',
        AsIs: 'Клиент использует известный домен или IP без дополнительных DNS-запросов для маршрутизации.',
        IPOnDemand: 'Клиент запрашивает IP через DNS при первом правиле по IP. Это может увеличить задержку.',
      }[this.q('#domain-strategy').value];
    }
    render() {
      const d = this.data;
      this.directDirty = false;
      this.release = d.release;
      const publish = d.manage && !d.clients && d.routing?.allowed && d.routing.connections.length > 0;
      const editable = d.manage && d.assign && d.routing?.allowed;
      const dnsSelect = (key, name) => `<label>${name}<select id="${key}">
 <option value="yandex">Яндекс DNS</option><option value="cloudflare">Cloudflare</option><option value="google">Google</option>
 </select></label>`;
      const groups = (key, name, hint) => `<div class="stack compact">
 <label>${name}<textarea rows="6" spellcheck="false" id="${key}"></textarea></label>
 <div class="inline-row"><input type="text" list="list-${key.endsWith('ips') ? 'ips' : 'domains'}"  id="search-${key}" placeholder="Найти группу или ввести значение" aria-label="Добавить в ${name}"><button data-icon="plus" data-add="${key}">Добавить</button></div>
 <small>${hint}</small></div>`;
      this.innerHTML = `<style>${panelStyle}</style>
 <header><div><h1>Маршрутизация</h1><p>Default · Все текущие и новые конфигурации Xray проекта</p></div><div>
 <span class="badge" id="state">${d.updated ? 'Сохранено ' + stamp(d.updated) : 'Ещё не сохранено'}</span></div></header>
 <div class="notice" role="status"></div>
 ${editable ? '' : '<p class="hint">Только просмотр. Для сохранения нужны права изменения Flow, управления геобазами и Remnawave, публикации подписок.</p>'}
 <div class="stack"><fieldset class="stack" id="direct-settings">
 <datalist id="list-domains"></datalist><datalist id="list-ips"></datalist>
 <div class="panel-grid"><div class="stack">
 <section class="stack">
 <div class="line"><h2>Direct</h2><div class="actions"><button data-size="sm" data-act="recommended">Рекомендуемые</button><button data-variant="ghost" data-size="sm" data-act="clear">Очистить правила</button></div></div>
 <p>Выбранные сайты и IP-адреса будут открываться напрямую, минуя VPN.</p>
 ${groups('domains', 'Домены и GeoSite', 'По одному условию на строку. Примеры — example.org, full:example.org, geosite:private.')}
 ${groups('ips', 'Адреса и GeoIP', 'Укажите IP, подсеть в CIDR или группу, например geoip:private.')}
 <label class="check"><input type="checkbox" id="torrent">BitTorrent напрямую</label>
 <small>«Рекомендуемые» сбросит все списки, DNS и стратегию. Останутся локальная сеть и BitTorrent.</small>
 </section>
 ${[['proxy', 'Proxy', 'Всегда через VPN, даже при совпадении с Direct. Для AI сохраняется выход из Flow.'],
    ['block', 'Block', 'Запретить соединение. Эти правила имеют приоритет над Proxy и Direct.']].map(([key,title,description]) => `<section class="stack">
 <details ${d.policy[key + '_domains']?.length || d.policy[key + '_ips']?.length ? 'open' : ''}><summary>${title}</summary><div class="stack">
 <p>${description}</p>
 ${groups(key + '_domains', 'Домены и GeoSite', 'Домены, точные имена или группы GeoSite.')}
 ${groups(key + '_ips', 'Адреса и GeoIP', 'IP, подсети или группы GeoIP.')}
 </div></details></section>`).join('')}
 </div>
 <div class="stack">
 <section class="stack"><h2>Default</h2>
 <p>Сохранение обновляет клиентские JSON в Remnawave. Применять Flow не нужно.</p>
 ${d.templates ? (d.templates.current ? `<small>При последнем сохранении проверено шаблонов — ${d.templates.total}, изменено — ${d.templates.changed}.</small>` : '<p class="hint">Обновление шаблонов не подтверждено. Повторите сохранение для сверки.</p>') : '<small>При первом сохранении правила будут применены ко всем управляемым шаблонам проекта.</small>'}
 <label>Название в Happ и INCY<input type="text" id="profile-name" maxlength="64" required autocomplete="off"></label>
 <label>Стратегия доменов<select id="domain-strategy">
 <option value="IPIfNonMatch">IPIfNonMatch · Рекомендуется</option><option value="AsIs">AsIs</option><option value="IPOnDemand">IPOnDemand</option>
 </select></label>
 <small id="strategy-help"></small>
 <div class="actions">${publish ? '<button data-variant="primary" data-icon="save" data-act="publish">Сохранить и подключить подписки</button>' : ''}
 <button data-variant="${publish ? 'outline' : 'primary'}" data-icon="save" data-act="save">Сохранить и обновить</button>
 <button data-variant="ghost" data-act="reset">Отменить</button></div></section>
 <section class="stack"><h2>DNS</h2><p>DNS через HTTPS для клиентских конфигураций Xray</p>
 ${dnsSelect('direct_dns', 'Домены Direct · напрямую')}
 ${dnsSelect('proxy_dns', 'Остальные домены · через VPN')}
 ${dnsSelect('fallback_dns', 'Резервный DNS · через VPN')}
 <small>Для geosite:private в Direct используется системный DNS.</small>
 </section>
 <section class="stack"><fieldset id="clients" class="stack"></fieldset></section>
 </div></div>
  <section class="stack"><div class="line"><div><h2>Геобазы · Runet Freedom</h2><p id="version"></p></div>
 <div class="actions"><details><summary>Указать версию</summary><div class="inline-row"><input type="text" inputmode="numeric" id="tag" placeholder="202610071030" maxlength="12" aria-label="Номер версии"><button data-act="check">Проверить</button></div></details><button data-icon="refresh" data-act="latest">Проверить обновления</button></div></div>
 <div id="files" class="source"></div><small id="checked"></small></section>
 </fieldset></div>`;
      this.q('#profile-name').value = d.profile.name;
      this.q('#domain-strategy').value = d.profile.domain_strategy;
      this.q('#domain-strategy').onchange = () => this.describeStrategy();
      this.describeStrategy();
      this.source();
      this.fill(d.policy);
      mountClients(this, d, escape);
      decoratePanel(this);
      if (!editable) this.q('#direct-settings').disabled = true;
      this.q('#direct-settings').oninput = (e) => {
        if (!e.target.matches('#tag,[id^="search-"]')) this.change();
      };
      this.q(':scope > .stack').onclick = async (e) => {
        const button = e.target.closest('button');
        if (!button || button.disabled) return;
        const { act, add, copy } = button.dataset;
        if (act) this.act(act);
        if (add) {
          let box = this.q('#search-' + add);
          this.q('#' + add).value = unique([...this.entries(add), box.value]).join('\n');
          box.value = '';
          this.change();
        }
        if (copy) {
          button.dataset.original ||= button.textContent;
          const text = copy === 'geosite' ? this.release.site.url : this.release.ip.url;
          try {
            await navigator.clipboard.writeText(text);
            button.textContent = 'Скопировано';
            setTimeout(() => {
              if (button.isConnected) button.textContent = button.dataset.original;
            }, 1600);
          } catch {
            this.notify('Браузер запретил копирование. Выделите текст вручную.', true);
          }
        }
      };
    }
  }
  customElements.define('axottle-geo-assets', Editor);
})();
