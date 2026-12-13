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
      this.innerHTML = `<style>${panelStyle}</style><h1>GeoAssets</h1><p>${this.project ? 'Загружаем настройки…' : 'Выберите проект в панели.'}</p>`;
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
      this.q('#output').hidden = true;

      this.q('#state').textContent = 'Есть изменения';
    }
    fill(policy) {
      for (const key of ['domains', 'ips']) this.q('#' + key).value = policy[key].join('\n');
      this.q('#torrent').checked = policy.torrent;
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
    output(data) {
      if (!data.happ) return;
      this.q('#output').hidden = false;

      this.q('#rules').textContent = JSON.stringify(data.rules, null, 2);
      this.q('#routing').value = 'routing: ' + data.happ;
      mountRouting(this, data, escape);

      this.q('#header-size').textContent =
        data.happ.length > 7500
          ? 'Большой заголовок. Проверьте лимиты прокси или сократите список.'
          : 'Для Happ с JSON-подпиской передайте этот заголовок в ответе подписки. BitTorrent задаётся только в шаблоне Xray.';
      this.clip = {
        happ: data.happ,
        header: 'routing: ' + data.happ,
        remna: JSON.stringify({ key: 'routing', value: data.happ }, null, 2),
        rules: this.q('#rules').textContent,
      };
    }
    async act(action) {
      if (this.busy || workspace() !== this.project) return;
      if (action === 'reset') {
        this.render();
        return;
      }
      if (action === 'recommended') {
        this.fill(this.data.recommended);
        this.change();
        return;
      }
      if (action === 'clear') {
        this.fill({ domains: [], ips: [], torrent: false });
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
        if (delivery.detect && !delivery.connection) {
          this.notify('Выберите подключение Remnawave.', true);
          return;
        }
        if (
          !confirm(
            (delivery.detect
              ? 'Обновить выдачу для всех подходящих подписок Remnawave? Новые правила получат приоритет над прежними для этих приложений.'
              : 'Создать страницу установки?') +
              ' Файлы с адресами Direct будут доступны по ссылке. Flow не применяются.',
          )
        )
          return;
      }
      if (!check && !this.release && !['save', 'publish'].includes(action)) {
        this.notify('Сначала проверьте версию баз Runet Freedom.', true);
        return;
      }
      if (!check && this.q('#tag').value.trim()) {
        this.notify('Проверьте указанную версию или очистите поле номера версии.', true);
        return;
      }
      this.busy = true;
      const form = this.q('#direct-settings');
      const srr = this.q('#srr');
      srr.disabled = true;
      this.q('#clients').disabled = true;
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
          all_flows: this.q('#flows-all').checked,
          save_only: publishing,
          delivery,
          flows: Array.from(this.querySelectorAll('[name=flow]:checked'), (x) => x.value),
          site_hash: this.release.site.sha256,
          ip_hash: this.release.ip.sha256,
          policy: {
            tag: this.release.tag,
            domains: this.entries('domains'),
            ips: this.entries('ips'),
            torrent: this.q('#torrent').checked,
          },
        };
        const saving = action === 'save' || publishing;
        const v = await this.call(saving ? 'PUT' : 'POST', saving ? '' : '/preview', body);
        if (signal.aborted) return;
        if (saving) {
          this.data = v;
          let message =
            v.routing?.message || (delivery ? 'Direct и настройки выдачи сохранены.' : 'Direct сохранён.');
          let failed = !!v.routing?.failed;
          if (publishing) {
            this.notify('Настройки сохранены. Обновляем выдачу…');
            try {
              const result = await this.call('POST', '/clients', { action: 'publish', version: v.version });
              if (signal.aborted) return;
              v.clients = result.active;
              v.client_auto = result.active.options.auto;
              message = delivery.detect
                ? 'Профиль передан в Remnawave. Обновите подписку в приложении.'
                : 'Страница установки опубликована.';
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
        } else {
          this.output(v);
          this.notify('Предпросмотр готов. Настройки не изменены.');
          this.q('#output').scrollIntoView({ block: 'nearest' });
        }
      } catch (e) {
        if (!signal.aborted) this.notify(e.message, true);
      } finally {
        if (!signal.aborted) {
          this.busy = false;
          srr.disabled = false;
          this.q('#clients').disabled = false;
          form.disabled = !this.data.manage;
        }
      }
    }
    render() {
      const d = this.data;
      this.directDirty = false;
      this.release = d.release;
      const groups = (key, name, hint) => `<div class="stack compact">
 <label>${name}<textarea rows="6" spellcheck="false" id="${key}"></textarea></label>
 <div class="inline-row"><input type="text" list="list-${key}" id="search-${key}" placeholder="Найти группу или ввести значение" aria-label="Добавить в ${name}"><datalist id="list-${key}"></datalist><button data-icon="plus" data-add="${key}">Добавить</button></div>
 <small>${hint}</small></div>`;
      this.innerHTML = `<style>${panelStyle}</style>
 <header><div><h1>GeoAssets</h1><p>Правила прямого подключения на устройстве клиента</p></div><div>
 ${this.hasAttribute('legacy') ? '<a class="button link" data-icon="open" href="/new/geo-assets?view=profiles">Профили нод</a>' : ''}
 <span class="badge" id="state">${d.updated ? 'Сохранено ' + stamp(d.updated) : 'Без изменений в Flow'}</span></div></header>
 <div class="notice" role="status"></div>
 ${d.manage ? '' : '<p class="hint">Только просмотр. Для редактирования требуется geo_assets.manage, для настроек привязанных Flow также connection_units.edit.</p>'}
 <div class="stack"><fieldset class="stack" id="direct-settings">
 <section class="stack"><div class="line"><div><h2>Runet Freedom</h2><p id="version"></p></div>
 <div class="actions"><details><summary>Указать версию</summary><div class="inline-row"><input type="text" inputmode="numeric" id="tag" placeholder="202610071030" maxlength="12" aria-label="Номер версии"><button data-act="check">Проверить</button></div></details><button data-variant="primary" data-icon="refresh" data-act="latest">Проверить обновления</button></div></div>
 <div id="files" class="source"></div><small id="checked"></small></section>
 <div class="panel-grid">
 <section class="stack">
 <div class="line"><h2>Правила Direct</h2><div class="actions"><button data-size="sm" data-act="recommended">Рекомендуемые</button><button data-variant="ghost" data-size="sm" data-act="clear">Очистить</button></div></div>
 <p>Совпадения идут в интернет с устройства, минуя VPN. Остальной трафик обрабатывает Flow. У выбранных конфигов этот список заменит встроенные исключения Direct.</p>
 ${groups('domains', 'Домены и GeoSite', 'По одному условию на строку. Поддерживаются example.org, domain:ru, full:example.org и группы geosite:.')}
 ${groups('ips', 'Адреса и GeoIP', 'IP, сеть в CIDR или группа geoip:. В режиме injectHosts сохраняется блокировка IPv6.')}
 <label class="check"><input type="checkbox" id="torrent">BitTorrent напрямую с устройства</label>
 <div class="hint">Списки ru-blocked содержат заблокированные в России адреса. При добавлении в Direct они пойдут через вашего провайдера.</div>
 </section>
 <div class="stack">
 <section class="stack"><h2>Маршрутизация клиентов</h2>
 <fieldset id="clients" class="stack"></fieldset>
 <hr><h3>Шаблоны Xray</h3>
 <label class="check"><input id="flows-all" type="checkbox" ${d.assign && (d.all_flows || !d.version) ? 'checked' : ''} ${d.assign ? '' : 'disabled'}>Все Flow проекта</label>
 <div class="choices">${d.available.map((f) => `<label class="check"><input type="checkbox" name="flow" value="${escape(f.id)}" ${d.flows.includes(f.id) ? 'checked' : ''} ${d.assign ? '' : 'disabled'}>${escape(f.name)}</label>`).join('') || '<small>Нет доступных конфигов проекта.</small>'}</div>
 ${d.assign ? '' : '<small>Для привязки требуется право connection_units.edit.</small>'}
 <small>Примените Flow отдельно для записи правил в шаблоны Xray. Выбор Flow не ограничивает выдачу подписок.</small>
 <p id="client-warning" hidden class="hint">Включена синхронизация. Изменения Direct при сохранении обновят опубликованный профиль клиентов.</p>
 <p id="sync-warning" hidden class="hint">Включена автосинхронизация. При сохранении изменённый routing будет отправлен в Remnawave для всех подписок связанного правила.</p>
 <div class="actions"><button hidden data-variant="primary" data-icon="save" data-act="publish">Сохранить и раздать</button><button data-act="save">Сохранить</button><button data-act="preview">Предпросмотр</button><button data-variant="ghost" data-act="reset">Отменить</button></div></section>
 </div></div></fieldset>
 <section id="output" hidden class="stack">
 <details id="single-happ"><summary>Отдельное правило Happ и проверка выдачи</summary><fieldset id="srr" class="stack"></fieldset></details>
 <details id="manual"><summary>Заголовок Happ для ручной настройки</summary><div class="stack"><small id="header-size"></small>
 <textarea readonly id="routing" aria-label="Заголовок routing" rows="3"></textarea>
 <div class="actions"><button data-size="sm" data-copy="header">Копировать заголовок</button><button data-size="sm" data-copy="happ">Только значение</button><button data-size="sm" data-copy="remna">JSON для Remnawave</button></div></div></details>
 <details><summary>Правила Xray · Direct</summary><pre id="rules"></pre><button data-size="sm" data-copy="rules">Копировать правила</button></details>
 </section></div>`;
      this.source();
      decoratePanel(this);
      this.fill(d.policy);
      this.output(d);
      mountClients(this, d, escape);
      const all = this.q('#flows-all');
      const flows = Array.from(this.querySelectorAll('[name=flow]'));
      if (all.checked) flows.forEach((f) => (f.checked = true));
      all.onchange = () => {
        flows.forEach((f) => (f.checked = all.checked));
        this.change();
      };
      flows.forEach(
        (f) =>
          (f.onchange = () => {
            if (!f.checked) all.checked = false;
          }),
      );

      if (!d.manage) {
        this.querySelectorAll(
          '#direct-settings input:not(#clients input),#direct-settings button:not([data-copy],#clients button)',
        ).forEach((e) => (e.disabled = true));
        this.querySelectorAll('#direct-settings textarea').forEach((e) => (e.readOnly = true));
      }
      this.q(':scope > .stack').oninput = (e) => {
        if (e.target.matches('#domains,#ips,#torrent,[name=flow]')) this.change();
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
          const text =
            copy === 'geosite'
              ? this.release.site.url
              : copy === 'geoip'
                ? this.release.ip.url
                : this.clip[copy];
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
