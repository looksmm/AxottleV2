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
  check: 'm5 12 4.5 4.5L19 7',
  issue: 'M12 5v9m0 4v.5',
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
const ico = (name, size = 17) =>
  `<svg aria-hidden="true" width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round"><path d="${paths[name]}"/></svg>`;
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
function formatLink(template, url, username) {
  // Never send the private URL to a web redirect service or downgrade a
  // protected import to a raw URL. Unknown templates fail closed.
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
    return s.includes('{{') || /[\r\n\0]/.test(s) ? '' : s;
  } catch {
    return '';
  }
}
function deepLink(template, url, username) {
  const s = formatLink(template, url, username);
  return /^(happ|incy|shadowrocket|stash|streisand|flclashx|koala-clash|prizrak-box|clashmeta|v2rayng|hiddify|sing-box|clash|v2raytun|v2box|nekoray|karing):\/\//i.test(
    s,
  )
    ? s
    : '';
}
function translation(value, language) {
  if (typeof value === 'string') return value;
  return String(
    value?.[language] || value?.ru || value?.en || Object.values(value ?? {})[0] || '',
  );
}
function subscriptionURL(location, id) {
  const u = new URL(location);
  if (u.protocol !== 'https:' || !/^[a-zA-Z0-9_-]{1,128}$/.test(id || '')) throw Error();
  u.pathname = u.pathname.replace(/[^/]+\/?$/, id);
  u.username = u.password = u.search = u.hash = '';
  return u.href;
}
function unavailable() {
  const main = document.querySelector('#horizon');
  main.setAttribute('aria-busy', 'false');
  main.querySelector('.sign').innerHTML = ico('issue', 32);
  main.querySelector('[role=status]').textContent = 'Нет данных';
  main.querySelector('.columns').innerHTML =
    '<section class="cloudCard error"><h2>Не удалось загрузить подписку</h2><p class="muted">Обновите страницу. Если ошибка повторится, откройте ссылку из сообщения о подписке.</p><button class="primary" type="button">Повторить</button></section>';
  main.querySelector('.error button').onclick = () => location.reload();
}
function action(item) {
  if (item.type !== 'external' || !https(item.link)) return '';
  const labels = [item.text?.ru, item.text?.en];
  if (labels.includes('Продлить подписку') || labels.includes('Renew subscription')) return 'renew';
  if (labels.includes('Статус сети') || labels.includes('Network status')) return 'network';
  return '';
}
function buttonText(color) {
  const [r, g, b] = color.slice(1).match(/../g).map(hex => {
    const n = parseInt(hex, 16) / 255;
    return n <= 0.04045 ? n / 12.92 : ((n + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b > 0.179 ? '#000' : '#fff';
}

// The page editor and the franchise cabinet use the same Horizon palette.
function tint(theme, accent) {
  const palette = { orbit: '#6750c6', forma: '#ad461d', north: '#087569' };
  const color = guideColor(accent) || (Object.hasOwn(palette, theme) ? palette[theme] : '#2568de');
  const style = document.body.style;
  const text = buttonText(color);
  style.setProperty('--accent', color);
  style.setProperty('--hot', 'color-mix(in srgb, var(--accent) 84%, black)');
  style.setProperty('--hover', 'color-mix(in srgb, var(--accent) 6%, white)');
  style.setProperty('--bg', 'color-mix(in srgb, var(--accent) 5%, white)');
  style.setProperty('--button-text', text);
  style.setProperty('--ink-accent', text === '#000' ? 'color-mix(in srgb, var(--accent) 48%, #0c1932)' : color);
  const [r, g, b] = color.slice(1).match(/../g).map(hex => parseInt(hex, 16));
  const hue = (Math.atan2(Math.sqrt(3) * (g - b), 2 * r - g - b) * 180) / Math.PI;
  style.setProperty('--horizon-hue', hue + 145 + 'deg');
}
function account(cfg, response, url, previewOS, partner, previewApp, language) {
  const textOf = value => translation(value, language || navigator.language?.slice(0, 2));
  const preview = previewOS !== undefined;
  const { user } = response;
  const raw = cfg.platforms;
  const systems = Object.keys(osLabels).filter(
    (key) => Array.isArray(raw[key]?.apps) && raw[key].apps.length,
  );
  const target = previewOS || platform();
  const info = cfg.uiConfig?.subscriptionInfoBlockType;
  const guideType = cfg.uiConfig?.installationGuidesBlockType;
  const keys =
    cfg.baseSettings.showConnectionKeys === true && Array.isArray(response.links)
      ? response.links.filter((x) => typeof x === 'string' && x.length)
      : [];
  const status = user.userStatus;
  const active = status === 'ACTIVE' && user.isActive !== false && Date.parse(user.expiresAt) > Date.now();
  const hidden = cfg.baseSettings.hideGetLinkButton;
  const help = https(cfg.brandingSettings?.supportUrl);
  const brand = cfg.brandingSettings?.title || document.title;
  let os = systems.includes(target) ? target : systems[0],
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
  const buttons = () => (apps[index]?.blocks || []).flatMap((b) => b.buttons || []);
  const pick = () => {
    apps = (raw[os]?.apps || []).filter((app) => typeof app.name === 'string' && Array.isArray(app.blocks));
    index = 0;
  };
  pick();
  if (preview && apps[previewApp]) index = previewApp;
  const main = document.querySelector('#site');
  const el = (sel) => main.querySelector(sel);
  const button = (act, body, cl = '', attrs = '') =>
    `<button type="button" class="${cl}" data-action="${act}" ${attrs}>${body}</button>`;
  const external = (link, body, cl = '', attr = '') =>
    link
      ? `<a href="${html(link)}" target="_blank" rel="noopener noreferrer" referrerpolicy="no-referrer" class="${cl}" ${attr}>${body}</a>`
      : '';
  const qr = () =>
    `<div class="qr" role="img" aria-label="QR-код подписки">${widgets.qr(url, { border: 4, ecc: 'M', blackColor: '#142d50' })}</div>`;
  const traffic = () => {
    if (user.trafficLimit == null) return '';
    if (user.trafficUsed == null) return `<div class="stat row"><small>${ico('traffic')}Трафик</small><b>${html(user.trafficLimit)}</b></div>`;
    const used = Number(user.trafficUsedBytes),
      limit = Number(user.trafficLimitBytes);
    const pct = Number.isFinite(used) && limit > 0 ? Math.max(0, Math.min(100, (100 * used) / limit)) : null;
    const value = String(user.trafficLimit) === '0' || limit === 0 ? 'без лимита' : 'из ' + user.trafficLimit;
    return `<div class="stat"><div class="row"><small>${ico('traffic')}Трафик</small><b>${html(user.trafficUsed)} ${html(value)}</b></div>
      ${pct === null ? '' : `<div class="track"><i style="width:${pct}%"></i></div>`}</div>`;
  };
  const deviceRows = () => {
    if (!Array.isArray(user.devices)) return '';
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
  const logo = https(cfg.brandingSettings?.logoUrl);
  if (logo && logo !== 'https://docs.rw/img/logo.svg') {
    const img = el('img.logo'),
      mark = img.src;
    img.onerror = () => {
      img.onerror = null;
      img.src = mark;
    };
    img.referrerPolicy = 'no-referrer';
    img.src = logo;
  }
  el('#brand').textContent = brand;
  el('.domain').textContent = preview ? 'Страница подписки' : location.hostname;
  el('#foot-brand').textContent = brand + ' · Моя подписка';
  const sign = el('.sign');
  const redacted = info === 'hidden';
  sign.className = 'sign ' + (redacted ? 'private' : active ? 'good' : 'bad');
  sign.innerHTML = ico(redacted ? 'lock' : active ? 'check' : 'issue', 32);
  el('.cloudHero p').textContent = redacted ? 'Подключение устройств' : statusLabel;
  el('#horizon').setAttribute('aria-busy', 'false');
  el('footer').insertAdjacentHTML('beforeend', button('privacy', ico('lock') + 'Безопасность'));
  function summary() {
    const feature = (role) => https(buttons().find((b) => action(b) === role)?.link);
    const network = feature('network');
    const url = feature('renew');
    const renew = (text, style) => partner?.Proof
      ? button('renew', text + ico('arrow'), style)
      : external(url, text + ico('arrow'), style);
    const link = renew('Продлить', 'link');
    el('header .network')?.remove();
    el('header .help')?.remove();
    el('.tools').insertAdjacentHTML(
      'beforeend',
      external(
        network,
        ico('network') + '<span>Состояние сети</span>',
        'network hist-link',
        'aria-label="Состояние сети"',
      ) + button('help', ico('help') + '<span>Помощь</span>', 'help bell', 'aria-label="Помощь"'),
    );
    const person = `<div class="person"><div class="avatar">${initial}</div><div><h2>${label}</h2><small>${html(expiry)}</small></div></div>`;
    const details =
      traffic() +
      deviceRows() +
      (partner?.Devices > 0 ? `<div class="stat row"><small>${ico('phone')}Устройств по тарифу</small><b>${Number(partner.Devices)}</b></div>` : '') +
      (partner?.Bot ? `<div class="stat">${external('https://t.me/'+encodeURIComponent(partner.Bot), 'Открыть бота'+ico('arrow'),'link')}</div>` : '') +
      (remaining || link
        ? `<div class="stat row"><small>${remaining}</small>${link}</div>`
        : '');
    const card = el('.summary');
    card.hidden = info === 'hidden';

    if (!card.hidden) {
      card.innerHTML =
        info === 'collapsed' ? `<details><summary>${person}</summary>${details}</details>` : person + details;
      card.classList.toggle('expanded', info === 'expanded');
      card.classList.toggle('cards', info === 'cards');
    }
    return renew;
  }
  const dialog = el('dialog');
  function show(title, body) {
    dialog.innerHTML = `<div class="dialogBody"><div class="hrow"><h2>${html(title)}</h2>${button('close', ico('close'), 'close x', 'aria-label="Закрыть"')}</div>${body}</div>`;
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
        '<p>Приложение не поддерживает этот формат автоматического импорта. Проверьте инструкцию или обратитесь в поддержку.</p>' +
          external(help, 'Поддержка', 'choice'),
      );
  }
  const sources = () => buttons().filter((b) => b.type === 'external' && https(b.link) && !action(b));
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
    if (!partner) tint('', apps[index]?.blocks[0]?.svgIconColor);
    const renew = summary();
    const directActions = () =>
      `<div class="actions"><div>${hidden ? '' : button('copy', ico('copy') + 'Ссылка') + button('qr', ico('qr') + 'QR-код')}</div></div>`;
    const keyLink = keys.length ? button('keys', 'Ключи подключения', 'link') : '';
    if (!active) {
      area.innerHTML = `<h2>${statusLabel}</h2><p class="muted">${status === 'LIMITED' ? 'Дождитесь обновления лимита или уточните условия тарифа.' : 'Для подключения нужна действующая подписка.'}</p>${renew('Продлить подписку', 'primary') || external(help, 'Обратиться за помощью' + ico('arrow'), 'primary')}`;
      return;
    }
    if (!apps.length) {
      area.innerHTML =
        '<h2>Подключить</h2>' + directActions() + keyLink + external(help, 'Поддержка', 'choice');
      return;
    }
    const a = apps[index];
    const shown = apps.length === 1 ? [0] : [0, Math.max(index, 1)];
    const hasImport = buttons().some((b) => b.type === 'subscriptionLink');
    const device = `<label class="device">${ico(compact(os))}${osLabels[os]}${ico('down')}<select aria-label="Платформа">${systems.map((s) => `<option value="${s}" ${s === os ? 'selected' : ''}>${osLabels[s]}</option>`).join('')}</select></label>`;
    area.innerHTML = `<div class="row"><h2>Подключить</h2>${device}</div>
      <div class="apps period">${shown.map(appTab).join('')}${apps.length > 2 ? button('more', ico('more'), 'more', 'aria-label="Все приложения"') : ''}</div>
      ${button(hasImport ? 'import' : 'help', hasImport ? ico('plus') + 'Добавить в ' + html(a.name) : 'Инструкция', 'primary')}
      ${!hidden ? button('qr', qr() + '<span><strong>На другом устройстве</strong><small>Откройте QR-код и отсканируйте его в приложении.</small></span>', 'qrlink') : ''}
      <div class="actions"><div>${hidden ? '' : button('copy', ico('copy') + 'Ссылка') + button('qr', ico('qr') + 'QR-код', 'mini')}</div>
      ${sources().length ? button('install', 'Скачать ' + html(a.name) + ico('arrow')) : ''}</div>${keyLink}`;
    if (!partner && a.blocks.length) {
      area.insertAdjacentHTML('beforeend', `<div class="guide-steps">${guideSteps()}</div>`);
    }
  }
  function guideSteps() {
    return (
      active && apps[index]
        ? apps[index].blocks
            .map((b, step) => {
              const links = (b.buttons || [])
                .map((item) =>
                  item.type === 'external'
                    ? external(https(item.link), html(textOf(item.text)) + ico('arrow'), 'choice')
                    : item.type === 'subscriptionLink'
                      ? button('launch-' + buttons().indexOf(item), html(textOf(item.text)), 'choice')
                      : item.type === 'copyButton'
                        ? button('copyitem-' + buttons().indexOf(item), html(textOf(item.text)), 'choice')
                        : '',
                )
                .join('');
              const heading = html(textOf(b.title)),
                body = `<p class="muted">${html(textOf(b.description))}</p>${links}`;
              const accent = guideColor(b.svgIconColor) || 'var(--accent)';
              const style = `style="--step:${accent}"`;
              if (guideType === 'accordion')
                return `<details class="stat" ${style}><summary>${heading}</summary>${body}</details>`;
              const layout = ['minimal','timeline'].includes(guideType) ? guideType : 'guide-card';
              return `<div class="stat ${layout}" ${style}><h3>${guideType === 'timeline' ? step + 1 + '. ' : ''}${heading}</h3>${body}</div>`;
            })
            .join('')
        : ''
    );
  }
  function guide() {
    show(
      active && apps[index] ? apps[index].name : 'Помощь',
      external(help, 'Связаться с поддержкой' + ico('arrow'), 'choice') + guideSteps(),
    );
  }
  render();
  main.onchange = (e) => {
    if (e.target.matches('select')) {
      os = e.target.value;
      pick();
      render();
      el('select').focus();
    }
  };
  main.onclick = async (e) => {
    if (e.target === dialog) {
      const rect = dialog.getBoundingClientRect();
      if (e.clientX < rect.left || e.clientX > rect.right || e.clientY < rect.top || e.clientY > rect.bottom)
        dialog.close();
      return;
    }
    const target = e.target.closest('button,a');
    if (!target) return;
    const act = target.dataset.action;
    if (
      preview &&
      (target.matches('a') || act === 'renew' || act === 'copy' || act?.startsWith('copyitem-') || act?.startsWith('key-'))
    ) {
      e.preventDefault();
      show('Предпросмотр', '<p>В предпросмотре переходы и копирование отключены.</p>');
      return;
    }
    if (partner?.Proof && act === 'renew') {
      e.preventDefault();
      const f=document.createElement('form');
      f.method="post"; f.action="/shop";
      for (const [name,value] of Object.entries({action:"renew",proof:partner.Proof})){
        const field=document.createElement('input'); field.type='hidden';field.name=name;field.value=value;f.append(field);
      }
      document.body.append(f);f.submit();return;
    }
    if (!act) return;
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
          .map((a, i) =>
            button(
              'app-' + i,
              html(a.name) +
                (a.featured ? '<small>Рекомендуем</small>' : '') +
                (index === i ? ico('check') : ''),
              'choice',
            ),
          )
          .join(''),
      );
    if (act.startsWith('app-')) {
      index = Number(act.slice(4));
      dialog.close();
      render();
      el('.selected')?.focus({ preventScroll: true });
    }
    if (!active) return;
    if (act === 'keys' && keys.length)
      show(
        'Ключи подключения',
        keys.map((_, i) => button('key-' + i, 'Скопировать ключ ' + (i + 1), 'choice')).join(''),
      );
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
    if (!hidden && act === 'qr')
      show('QR-код подписки', qr() + '<p class="muted">Отсканируйте в приложении на другом устройстве.</p>');
    if ((!hidden && act === 'copy') || act.startsWith('copyitem-') || act.startsWith('key-')) {
      const item = buttons()[Number(act.slice(9))];
      const value =
        act === 'copy'
          ? url
          : act.startsWith('key-')
            ? keys[Number(act.slice(4))]
            : item?.type === 'copyButton'
              ? formatLink(item.link, url, user.username)
              : '';
      if (!value) return;
      const previous = target.innerHTML;
      try {
        await navigator.clipboard.writeText(value);
        target.innerHTML = ico('check') + 'Скопировано';
        setTimeout(() => (target.innerHTML = previous), 2200);
      } catch {
        show('Скопируйте ссылку', `<input readonly aria-label="Ссылка на подписку" value="${html(value)}">`);
        el('input').select();
      }
    }
  };
}
