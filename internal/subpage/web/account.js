const html = (value) =>
  String(value ?? '').replace(
    /[&<>"']/g,
    (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c],
  );
function https(value) {
  try {
    const u = new URL(value);
    if (u.protocol === 'https:' && !u.username && !u.password) return u.href;
  } catch {}
  return '';
}
const paths = {
  check: 'M5 12l5 5L20 6',
  plus: 'M5 12h14M12 5v14',
  arrow: 'M6 18 18 6M6 6h12v12',
  close: 'M6 6l12 12M18 6 6 18',
  down: 'M6 9l6 6 6-6',
  copy: 'M9 9h11v12H9zM15 5V3H4v12h1',
  traffic: 'M7 3v18m-4-4 4 4 4-4M17 21V3m-4 4 4-4 4 4',
  phone: 'M7 2h10q2 0 2 2v16q0 2-2 2H7q-2 0-2-2V4q0-2 2-2M11 18h2',
  desktop: 'M2 4h20v13H2zM12 17v4M7 21h10',
  network: 'M2 12h5l3-9 4 18 3-9h5',
  help: 'M22 12a10 10 0 1 1-20 0 10 10 0 1 1 20 0M9 9a3 3 0 1 1 4.5 2.6Q12 12 12 14M12 17h.01',
  qr: 'M3 3h6v6H3zM15 3h6v6h-6zM3 15h6v6H3zM14 14h2v3h5m-6 4h-1m7 0h-1m1-8v1',
  more: 'M5 12h1m5 0h1m5 0h1',
  lock: 'M5 10h14v11H5zM8 10V7a4 4 0 0 1 8 0v3M12 15v2',
};
const ico = (name) =>
  `<svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round"><path d="${paths[name]}"/></svg>`;
const osLabels = {
  ios: 'iPhone / iPad',
  android: 'Android',
  windows: 'Windows',
  macos: 'macOS',
  linux: 'Linux',
  androidTV: 'Android TV',
  appleTV: 'Apple TV',
};
function platform() {
  const ua = navigator.userAgent;
  if (/Android/i.test(ua)) return /TV|AFT|BRAVIA/i.test(ua) ? 'androidTV' : 'android';
  if (/iPhone|iPod|iPad/.test(ua) || (/Macintosh/.test(ua) && navigator.maxTouchPoints > 1)) return 'ios';
  if (/Windows/.test(ua)) return 'windows';
  return /Mac/.test(ua) ? 'macos' : 'linux';
}
function deepLink(template, url, username) {
  // Never send the private URL to a web redirect service or downgrade a
  // protected import to a raw URL. Unsupported schemes use the stock page.
  if (typeof template !== 'string') return '';
  try {
    const s = template.replace(/\{\{(\w+)\}\}/g, (token, key) => {
      switch (key) {
        case 'USERNAME':
          return encodeURIComponent(username);
        case 'SUBSCRIPTION_LINK':
          return url;
        case 'INCY_CRYPT1_LINK':
          return widgets.incy(url);
        case 'HAPP_CRYPT3_LINK':
        case 'HAPP_CRYPT4_LINK':
          return widgets.happ(url, key.includes('3') ? 'v3' : 'v4', true) || token;
        default:
          return token;
      }
    });
    return !s.includes('{{') &&
      /^(happ|incy|shadowrocket|stash|streisand|flclashx|koala-clash|prizrak-box|clashmeta|v2rayng|hiddify|sing-box|clash|v2raytun|v2box|nekoray|karing):\/\//i.test(
        s,
      )
      ? s
      : '';
  } catch {
    return '';
  }
}
function textOf(value) {
  if (typeof value === 'string') return value;
  return String(value?.ru || value?.en || '');
}
function addArtwork() {
  if (!document.fonts || typeof FontFace !== 'function') return;
  for (const name of ['Manrope', 'Onest']) {
    const family = 'Horizon ' + name;
    if (Array.from(document.fonts).some((f) => f.family === family)) continue;
    for (const lang of ['ru', 'latin']) {
      const src = artwork[name.toLowerCase() + '-' + lang + '.woff2'];
      document.fonts.add(
        new FontFace(family, 'url(' + src + ')', {
          weight: '400 800',
          display: 'swap',
          unicodeRange: lang === 'ru' ? 'U+0400-052F,U+2116' : 'U+0000-00FF,U+2000-206F,U+20AC,U+2190-21FF',
        }),
      );
    }
  }
}

function account(host, theme, cfg, user, url, restore) {
  const preview = !restore;
  const raw = cfg.platforms;
  const systems = Object.keys(osLabels).filter(
    (key) => Array.isArray(raw[key]?.apps) && raw[key].apps.length,
  );
  if (!systems.length) throw Error('Missing apps');
  const preferred = (app) => app.name.toLowerCase() === theme.preferred?.toLowerCase();
  const status = user.userStatus;
  const active = status === 'ACTIVE' && user.isActive !== false && Date.parse(user.expiresAt) > Date.now();
  const hidden = cfg.baseSettings.hideGetLinkButton;
  const help = https(theme.help_url) || https(cfg.brandingSettings?.supportUrl);
  const network = https(theme.status_url),
    renew = https(theme.renew_url);
  let os = systems.includes(platform()) ? platform() : systems[0],
    index = 0,
    apps = [];
  const compact = (os) => (['ios', 'android'].includes(os) ? 'phone' : 'desktop');
  const date = new Date(user.expiresAt);
  const expiry = Number.isFinite(date.getTime())
    ? date.getFullYear() >= 2099
      ? 'Без срока окончания'
      : (date <= new Date() ? 'Истекла ' : 'До ') +
        date.toLocaleDateString('ru-RU', { year: 'numeric', month: 'long', day: 'numeric' })
    : '';
  const statusLabel = active
    ? 'Подписка активна'
    : status === 'LIMITED'
      ? 'Лимит исчерпан'
      : status === 'DISABLED'
        ? 'Подписка отключена'
        : status === 'EXPIRED' || date <= new Date()
          ? 'Подписка истекла'
          : 'Подписка неактивна';
  const buttons = () => apps[index].blocks.flatMap((b) => b.buttons || []);
  const pick = () => {
    apps = raw[os].apps.filter((app) => typeof app.name === 'string' && Array.isArray(app.blocks));
    if (!apps.length) throw Error();
    index = apps.findIndex(preferred);
    if (index < 0)
      index = Math.max(
        0,
        apps.findIndex((a) => a.featured),
      );
  };
  pick();
  const root = host.shadowRoot || host.attachShadow({ mode: 'open' });
  const el = (sel) => root.querySelector(sel);
  const button = (act, body, cl = '', attrs = '') =>
    `<button type="button" class="${cl}" data-action="${act}" ${attrs}>${body}</button>`;
  const external = (link, body, cl = '', attr = '') =>
    link
      ? `<a href="${html(link)}" target="_blank" rel="noopener noreferrer" referrerpolicy="no-referrer" class="${cl}" ${attr}>${body}</a>`
      : '';
  const qr = () =>
    `<div class="qr" role="img" aria-label="QR-код подписки">${widgets.qr(url, { border: 4, ecc: 'M', blackColor: '#142d50' })}</div>`;
  const traffic = () => {
    if (!theme.traffic || user.trafficUsed == null || user.trafficLimit == null) return '';
    const used = Number(user.trafficUsedBytes),
      limit = Number(user.trafficLimitBytes);
    const pct = Number.isFinite(used) && limit > 0 ? Math.max(0, Math.min(100, (100 * used) / limit)) : null;
    const value = String(user.trafficLimit) === '0' || limit === 0 ? 'без лимита' : 'из ' + user.trafficLimit;
    return `<div class="stat"><div class="row"><small>${ico('traffic')}Трафик</small><b>${html(user.trafficUsed)} ${html(value)}</b></div>
      ${pct === null ? '' : `<div class="track"><i style="width:${pct}%"></i></div>`}</div>`;
  };
  const deviceRows = () => {
    if (!theme.devices || !Array.isArray(user.devices)) return '';
    const items = user.devices.filter((d) => typeof d?.name === 'string');
    if (!items.length) return '';
    const count =
      Number(user.hwidDeviceLimit) > 0 ? items.length + ' из ' + Number(user.hwidDeviceLimit) : items.length;
    return `<div class="stat"><div class="row"><h3>Мои устройства</h3><small>${count}</small></div>
     ${items.map((d) => `<div class="dev"><span class="symbol">${ico(compact(d.platform))}</span><div>${html(d.name)}<small>${html(osLabels[d.platform] || '')}</small></div></div>`).join('')}</div>`;
  };
  const days = Math.max(0, Math.trunc(Number(user.daysLeft)));
  const dayWord =
    { one: 'день', few: 'дня', many: 'дней' }[new Intl.PluralRules('ru').select(days)] || 'дней';
  const remaining =
    active && Number.isFinite(days) && date.getFullYear() < 2099
      ? days
        ? 'Осталось ' + days + ' ' + dayWord
        : 'Менее суток'
      : '';
  const label = html(user.username);
  const initial = html(Array.from(user.username)[0]?.toUpperCase());
  addArtwork();
  root.innerHTML = `<style>${style}</style><main lang="ru" dir="ltr">
    <div class="scenery"><canvas aria-hidden="true"></canvas></div>
    <header><div class="logo"><img alt="" src="${artwork['mark.svg']}"><span>${html(theme.brand)}</span></div>
    ${external(network, ico('network') + '<span>Состояние сети</span>', 'network', 'aria-label="Состояние сети"')}
    ${button('help', ico('help') + '<span>Помощь</span>', 'help', 'aria-label="Помощь"')}</header>
    <div class="hero"><h1>Моя подписка</h1><span class="badge ${active ? '' : 'warn'}">${statusLabel}</span></div>
    <div class="columns"><section>
      <div class="person"><div class="avatar">${initial}</div><div><h2>${label}</h2><small>${html(expiry)}</small></div></div>
      ${traffic()}${deviceRows()}
      ${remaining || renew ? `<div class="stat row"><small>${remaining}</small>${external(renew, 'Продлить' + ico('arrow'), 'link')}</div>` : ''}
    </section>
    <section class="connect" aria-live="polite"></section></div>
    <footer>${button('original', 'Обычная страница')}${button('privacy', ico('lock') + 'Безопасность')}</footer>
    <dialog aria-label="Подробности"></dialog></main>`;
  drawSky(el('canvas'));
  const dialog = el('dialog');
  function show(title, body) {
    dialog.innerHTML = `<div class="row"><h2>${html(title)}</h2>${button('close', ico('close'), 'close', 'aria-label="Закрыть"')}</div>${body}`;
    dialog.setAttribute('aria-label', title);
    if (!dialog.open) dialog.showModal();
  }
  function launch(item) {
    if (preview) return show('Предпросмотр', '<p>В режиме предпросмотра импорт отключён.</p>');
    const target = deepLink(item?.link, url, user.username);
    if (target) location.href = target;
    else
      show(
        'Подключение',
        '<p>Для этого приложения воспользуйтесь инструкцией Remnawave.</p>' +
          button('original', 'Обычная страница', 'choice'),
      );
  }
  const sources = () => buttons().filter((b) => b.type === 'external' && https(b.link));
  const appTab = (i) => {
    const a = apps[i];
    const logo = ['happ', 'incy'].includes(a.name.toLowerCase())
      ? `<span class="app ${a.name.toLowerCase()}" aria-hidden="true">${a.name.toLowerCase() === 'happ' ? 'H' : 'i'}</span>`
      : '';
    return button(
      'app-' + i,
      logo + html(a.name) + (i === index ? ico('check') : ''),
      i === index ? 'selected' : '',
      'aria-pressed="' + (i === index) + '"',
    );
  };
  function render() {
    const area = el('.connect');
    if (!active) {
      area.innerHTML = `<h2>${statusLabel}</h2><p class="muted">${status === 'LIMITED' ? 'Дождитесь обновления лимита или уточните условия тарифа.' : 'Для подключения нужна действующая подписка.'}</p>${external(renew, 'Продлить подписку' + ico('arrow'), 'primary') || external(help, 'Обратиться за помощью' + ico('arrow'), 'primary') || button('original', 'Открыть Remnawave', 'primary')}`;
      return;
    }
    const a = apps[index];
    const first = apps.findIndex(preferred);
    const alt = apps.findIndex(
      (x) => x.name.toLowerCase() === (theme.preferred === 'INCY' ? 'happ' : 'incy'),
    );
    const shown = Array.from(
      new Set([index, first, alt, 0, 1].filter((i) => i >= 0 && i < apps.length)),
    ).slice(0, 2);
    if (first >= 0 && shown.includes(first)) shown.sort((a, b) => Number(b === first) - Number(a === first));
    else shown.sort((a, b) => a - b);
    const hasImport = buttons().some((b) => b.type === 'subscriptionLink');
    const device = `<label class="device">${ico(compact(os))}${osLabels[os]}${ico('down')}<select aria-label="Платформа">${systems.map((s) => `<option value="${s}" ${s === os ? 'selected' : ''}>${osLabels[s]}</option>`).join('')}</select></label>`;
    area.innerHTML = `<div class="row"><h2>Подключить</h2>${device}</div>
      <div class="apps">${shown.map(appTab).join('')}${apps.length > 2 ? button('more', ico('more'), 'more', 'aria-label="Все приложения"') : ''}</div>
      ${button(hasImport ? 'import' : 'help', hasImport ? ico('plus') + 'Добавить в ' + html(a.name) : 'Инструкция', 'primary')}
      ${theme.qr && !hidden ? button('qr', qr() + '<span><strong>На другом устройстве</strong><small>Откройте QR-код и отсканируйте его в приложении.</small></span>', 'qrlink') : ''}
      <div class="actions"><div>${hidden ? '' : button('copy', ico('copy') + 'Ссылка') + (theme.qr ? button('qr', ico('qr') + 'QR-код', 'mini') : '')}</div>
      ${sources().length ? button('install', 'Скачать ' + html(a.name) + ico('arrow')) : ''}</div>`;
  }
  function guide() {
    const blocks = active
      ? apps[index].blocks
          .map((b) => {
            const links = (b.buttons || [])
              .map((item) =>
                item.type === 'external'
                  ? external(https(item.link), html(textOf(item.text)) + ico('arrow'), 'choice')
                  : item.type === 'subscriptionLink'
                    ? button('launch-' + buttons().indexOf(item), html(textOf(item.text)), 'choice')
                    : '',
              )
              .join('');
            return `<div class="stat"><h3>${html(textOf(b.title))}</h3><p class="muted">${html(textOf(b.description))}</p>${links}</div>`;
          })
          .join('')
      : '';
    show(
      active ? apps[index].name : 'Помощь',
      external(help, 'Связаться с поддержкой' + ico('arrow'), 'choice') +
        blocks +
        button('original', 'Обычная страница', 'choice'),
    );
  }
  render();
  el('main').onchange = (e) => {
    if (e.target.matches('select')) {
      os = e.target.value;
      pick();
      render();
      el('select').focus();
    }
  };
  el('main').onclick = async (e) => {
    if (e.target === dialog) {
      const rect = dialog.getBoundingClientRect();
      if (e.clientX < rect.left || e.clientX > rect.right || e.clientY < rect.top || e.clientY > rect.bottom)
        dialog.close();
      return;
    }
    const target = e.target.closest('button,a');
    if (!target) return;
    const act = target.dataset.action;
    if (preview && (target.matches('a') || ['original', 'copy'].includes(act))) {
      e.preventDefault();
      show('Предпросмотр', '<p>В предпросмотре переходы и копирование отключены.</p>');
      return;
    }
    if (!act) return;
    if (act === 'original') {
      dialog.close();
      restore();
      return;
    }
    if (act === 'close') {
      dialog.close();
      return;
    }
    if (act === 'privacy')
      show(
        'Безопасность',
        '<p>Ссылка и QR-код дают доступ к вашей подписке. Не публикуйте их и не отправляйте скриншоты посторонним.</p>',
      );
    if (act === 'help') guide();
    if (act === 'more')
      show(
        'Выберите приложение',
        apps
          .map((a, i) => button('app-' + i, html(a.name) + (index === i ? ico('check') : ''), 'choice'))
          .join(''),
      );
    if (act.startsWith('app-')) {
      index = Number(act.slice(4));
      dialog.close();
      render();
      el('.selected')?.focus({ preventScroll: true });
    }
    if (!active) return;
    if (act === 'import') launch(buttons().find((b) => b.type === 'subscriptionLink'));
    if (act.startsWith('launch-')) launch(buttons()[Number(act.slice(7))]);
    if (act === 'install') {
      const items = sources();
      show(
        'Скачать ' + apps[index].name,
        items
          .map((b) =>
            external(
              https(b.link),
              html(textOf(b.text) || new URL(b.link).hostname) + ico('arrow'),
              'choice',
            ),
          )
          .join(''),
      );
    }
    if (!hidden && act === 'qr' && theme.qr)
      show('QR-код подписки', qr() + '<p class="muted">Отсканируйте в приложении на другом устройстве.</p>');
    if (!hidden && act === 'copy') {
      try {
        await navigator.clipboard.writeText(url);
        target.innerHTML = ico('check') + 'Скопировано';
        setTimeout(() => (target.innerHTML = ico('copy') + 'Ссылка'), 2200);
      } catch {
        show('Скопируйте ссылку', `<input readonly aria-label="Ссылка на подписку" value="${html(url)}">`);
        el('input').select();
      }
    }
  };
}
