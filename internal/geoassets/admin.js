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
  const style = `
 :host{display:block;color:var(--axo-text,inherit);--border:var(--axo-border,#8793aa45);--muted:var(--axo-text-muted,#8591a4);--primary:#306adc;--surface:var(--axo-surface-1,transparent);font-size:14px;line-height:1.55;max-width:1180px;width:100%;margin:auto;padding:clamp(12px,2.4vw,32px)}
 *, :host{box-sizing:border-box;min-width:0}h1,h2,h3,p{margin:0}h1{font-size:26px;letter-spacing:-.7px}h2{font-size:18px;letter-spacing:-.35px}h3{font-size:15px}p,small{font-size:13px;color:var(--muted);display:block}
 section{background:var(--surface);border:1px solid var(--border);border-radius:17px;padding:20px}
 .stack{display:flex;flex-direction:column;gap:15px}.line,.actions,.check{display:flex;align-items:center;gap:9px;flex-wrap:wrap}
 .line{justify-content:space-between}.grid{display:grid;grid-template-columns:minmax(0,1.35fr) minmax(295px,1fr);gap:17px;align-items:start}
 button,input,textarea,.link{background:transparent;color:inherit;font:inherit;border:1px solid var(--border);border-radius:10px;padding:9px 12px}
 a{color:var(--primary);text-decoration:none}a:hover{text-decoration:underline}
 button,.link{font-weight:550;font-size:13px;text-align:center;cursor:pointer;line-height:1.4}
 button:hover,.link:hover{border-color:var(--primary);text-decoration:none}button:disabled,fieldset[disabled]{opacity:.64;cursor:default}
 .primary{background:var(--primary);color:white;border-color:transparent}
 fieldset{margin:0;border:0;padding:0}
 textarea,input[type=text],input[list]{font:13px/1.6 ui-monospace,monospace;width:100%;background:var(--axo-bg,transparent)}
 textarea{display:block;resize:vertical;min-height:94px;margin-top:8px}label{font-size:13px;font-weight:600}
 input[type=checkbox]{accent-color:var(--primary);margin:0;width:17px;height:17px;flex-shrink:0}
 .check{flex-wrap:nowrap;cursor:pointer;font-weight:500;overflow-wrap:anywhere}
 .box{padding:14px;border:1px solid var(--border);border-radius:13px}
 .source{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:12px}
 .asset{display:flex;flex-direction:column;gap:7px;word-break:break-word}
 .asset a,code{font:12px/1.6 ui-monospace,monospace;overflow-wrap:anywhere}
 .asset b{font-size:16px}.asset button,.inline button{font-size:12px;padding:6px 9px}
 .badge{font-size:12px;background:#3575ea14;color:var(--primary);padding:4px 10px;border-radius:20px;font-weight:600}
 .notice,.hint{background:#3979e410;border-radius:10px;padding:12px 14px;font-size:13px;overflow-wrap:anywhere}
 .hint{background:#e6a23315}.notice:empty{display:none}.error{background:#d8504314;color:#d95046}
 .inline{display:flex;gap:7px;align-items:center}.inline input{flex:1}
 .choices{max-height:274px;overflow-y:auto;display:grid;gap:8px}
 .choices .check{border:1px solid var(--border);border-radius:10px;padding:10px 12px}
 .choices label:has(input:checked){background:#3270e70b;border-color:#3270e75e}
 .locked{color:var(--muted);font-size:12px}
 hr{border:0;border-top:1px solid var(--border);margin:0}
 summary{font-weight:550;font-size:13px;cursor:pointer}details[open] summary{margin-bottom:10px}
 pre{border:1px solid var(--border);padding:14px;border-radius:10px;font-size:12px;max-height:340px;overflow:auto}
 [hidden]{display:none!important}.compact{gap:7px}
 @media(max-width:890px){.grid{grid-template-columns:1fr}}
 @media(max-width:650px){.source{grid-template-columns:1fr}section{padding:14px}.actions{gap:7px}.line{align-items:flex-start}:host{padding:11px}}
 `;
  class Editor extends HTMLElement {
    constructor() {
      super();
      this.root = this.attachShadow({ mode: 'open' });
    }
    q(s) {
      return this.root.querySelector(s);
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
      this.root.innerHTML = `<style>${style}</style><h1>GeoAssets</h1><p>${this.project ? 'Загружаем настройки…' : 'Выберите проект в панели.'}</p>`;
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
          this.root.append(b);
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
      return `<div class="box asset"><div class="line"><div class="actions"><b>${escape(f.name)}</b><small>${(f.size / 1048576).toFixed(2)} МиБ</small></div><button data-copy="${name}">Копировать URL</button></div><a target="_blank" rel="noreferrer" href="${escape(f.url)}">${escape(f.url)}</a>
 <div class="line"><small>Группы · ${f.codes.length}</small><details><summary>SHA-256 ✓</summary><code>${escape(f.sha256)}</code></details></div></div>`;
    }
    source() {
      const rel = this.release;
      this.q('#files').innerHTML = this.asset(rel?.site, 'geosite') + this.asset(rel?.ip, 'geoip');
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
      if (!check && !this.release) {
        this.notify('Сначала проверьте версию баз Runet Freedom.', true);
        return;
      }
      if (!check && this.q('#tag').value.trim()) {
        this.notify('Проверьте указанную версию или очистите поле номера версии.', true);
        return;
      }
      this.busy = true;
      const form = this.q('fieldset');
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
        const body = {
          version: this.data.version,
          flows: Array.from(this.root.querySelectorAll('[name=flow]:checked'), (x) => x.value),
          site_hash: this.release.site.sha256,
          ip_hash: this.release.ip.sha256,
          policy: {
            tag: this.release.tag,
            domains: this.entries('domains'),
            ips: this.entries('ips'),
            torrent: this.q('#torrent').checked,
          },
        };
        const saving = action === 'save';
        const v = await this.call(saving ? 'PUT' : 'POST', saving ? '' : '/preview', body);
        if (signal.aborted) return;
        if (saving) {
          this.data = v;
          this.render();
          this.notify(
            'Сохранено. Проверьте базы в клиенте, пересоберите план и примените нужные Flow. Затем обновите подписку.',
          );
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
          form.disabled = !this.data.manage;
        }
      }
    }
    render() {
      const d = this.data;
      this.release = d.release;
      const groups = (key, name, hint) => `<div class="stack compact">
 <label>${name}<textarea rows="5" spellcheck="false" id="${key}"></textarea></label>
 <div class="inline"><input type="text" list="list-${key}" id="search-${key}" placeholder="Найти группу или ввести значение" aria-label="Добавить в ${name}"><datalist id="list-${key}"></datalist><button data-add="${key}">Добавить</button></div>
 <small>${hint}</small></div>`;
      this.root.innerHTML = `<style>${style}</style>
 <div class="stack">
 <header class="line"><div><h1>GeoAssets</h1><p>Правила прямого подключения на устройстве клиента</p></div><div class="actions">
 ${this.hasAttribute('legacy') ? '<a class="link" href="/new/geo-assets?view=profiles">Профили нод ↗</a>' : ''}
 <span class="badge" id="state">${d.updated ? 'Сохранено ' + stamp(d.updated) : 'Без изменений в Flow'}</span></div></header>
 <div class="notice" role="status"></div>
 ${d.manage ? '' : '<p class="hint">Только просмотр. Для редактирования требуется geo_assets.manage, для настроек привязанных Flow также connection_units.edit.</p>'}
 <fieldset class="stack">
 <section class="stack"><div class="line"><div><h2>Runet Freedom</h2><p id="version"></p></div>
 <div class="actions"><details><summary>Указать версию</summary><div class="inline"><input type="text" inputmode="numeric" id="tag" placeholder="202610071030" maxlength="12" aria-label="Номер версии"><button data-act="check">Проверить</button></div></details><button class="primary" data-act="latest">Проверить обновления</button></div></div>
 <div id="files" class="source"></div><small id="checked"></small></section>
 <div class="grid">
 <section class="stack">
 <div class="line"><h2>Правила Direct</h2><div class="actions"><button data-act="recommended">Рекомендуемые</button><button data-act="clear">Очистить</button></div></div>
 <p>Совпадения идут в интернет с устройства, минуя VPN. Остальной трафик обрабатывает Flow. У выбранных конфигов этот список заменит встроенные исключения Direct.</p>
 ${groups('domains', 'Домены и GeoSite', 'По одному условию на строку. Поддерживаются example.org, domain:ru, full:example.org и группы geosite:.')}
 ${groups('ips', 'Адреса и GeoIP', 'IP, сеть в CIDR или группа geoip:. В режиме injectHosts сохраняется блокировка IPv6.')}
 <label class="check"><input type="checkbox" id="torrent">BitTorrent напрямую с устройства</label>
 <div class="hint">Списки ru-blocked содержат заблокированные в России адреса. При добавлении в Direct они пойдут через вашего провайдера.</div>
 </section>
 <div class="stack">
 <section class="stack"><div><h2>Конфиги Flow</h2><p>Правила действуют только в отмеченных конфигурациях. Каскады и выбор серверов остаются в Flow.</p></div>
 <div class="choices">${d.available.map((f) => `<label class="check"><input type="checkbox" name="flow" value="${escape(f.id)}" ${d.flows.includes(f.id) ? 'checked' : ''} ${d.assign ? '' : 'disabled'}>${escape(f.name)}</label>`).join('') || '<small>Нет доступных конфигов проекта.</small>'}</div>
 ${d.assign ? '' : '<small>Для привязки требуется право connection_units.edit.</small>'}
 <hr><p>Сохранение не применяет Flow автоматически. Снимите отметку и заново примените конфиг, чтобы вернуть встроенные правила.</p>
 <div class="actions"><button class="primary" data-act="save">Сохранить</button><button data-act="preview">Предпросмотр</button><button data-act="reset">Отменить</button></div></section>
 <section class="stack"><h3>Как передать базы</h3><p>Перед применением Flow обновите обе базы в клиенте. Если в них нет выбранной группы, Xray может не запуститься.</p><p> После проверки откройте предпросмотр и скопируйте заголовок для Happ. В других клиентах укажите URL, если приложение поддерживает свои базы.</p>
 <p>В Happ профиль относится ко всей подписке. Добавьте заголовок только в нужное правило выдачи и обновляйте при изменениях. Общие правила Remnawave автоматически не меняются.</p></section>
 </div></div></fieldset>
 <section id="output" hidden class="stack">
 <h2>Подписка Happ</h2><small id="header-size"></small>
 <textarea readonly id="routing" aria-label="Заголовок routing" rows="3"></textarea>
 <div class="actions"><button data-copy="header">Копировать заголовок</button><button data-copy="happ">Только значение</button><button data-copy="remna">JSON для Remnawave</button></div>
 <details><summary>Правила Xray · Direct</summary><pre id="rules"></pre><button data-copy="rules">Копировать правила</button></details>
 </section></div>`;
      this.source();
      this.fill(d.policy);
      this.output(d);
      if (!d.manage) {
        this.root
          .querySelectorAll('fieldset input,fieldset button:not([data-copy])')
          .forEach((e) => (e.disabled = true));
        this.root.querySelectorAll('fieldset textarea').forEach((e) => (e.readOnly = true));
      }
      this.q('.stack').oninput = (e) => {
        if (e.target.matches('#domains,#ips,#torrent,[name=flow]')) this.change();
      };
      this.q('.stack').onclick = async (e) => {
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
