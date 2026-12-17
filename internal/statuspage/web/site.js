'use strict';
const shapes = {
  check: '<path d="m5 12 4.5 4.5L19 7"/>',
  issue: '<path d="M12 5v9m0 4v.5"/>',
  off: '<path d="M8.8 8a3.3 3.3 0 1 1 4.8 3c-1.6.9-1.6 1.4-1.6 2.8m0 4.2v.2"/>',
  bell: '<path d="M18 9a6 6 0 0 0-12 0c0 6-2 6-2 8h16c0-2-2-2-2-8M10 20c1 1.5 3 1.5 4 0M12 2v1"/>',
  arrow: '<path d="m9 6 6 6-6 6"/>',
  history: '<path d="M3 11a9 9 0 1 1 2.4 7M3 5v6h6M12 7v5l3 2"/>',
  close: '<path d="M6 6l12 12M6 18 18 6"/>',
  link: '<path d="M10 13.8a4.2 4.2 0 0 0 6.4 0l3.2-3.3a4.4 4.4 0 1 0-6.2-6.2L11.6 6M14 10a4.4 4.4 0 0 0-6.3.1l-3.3 3.3a4.4 4.4 0 0 0 6.3 6.2l1.8-1.9"/>',
  tower: '<path d="M4 20v-3m5 3v-7m5 7V9m5 11V4"/>',
};
const ico = (k, n = 18) =>
  `<svg width="${n}" height="${n}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${shapes[k]}</svg>`;

const $ = (q) => document.querySelector(q);
const modal = $('#modal');
const labels = { up: 'Работает', partial: 'Перебои', down: 'Недоступно', unknown: 'Нет данных' };
const colors = { up: 'good', partial: 'bad', down: 'bad', unknown: 'stale' };
let period = 30,
  snapshot = null,
  stale = true,
  loading = false,
  alerts = false;
const timeOpts = { timeZone: 'Europe/Moscow' };
const time = (t) =>
  new Date(t).toLocaleTimeString('ru-RU', { ...timeOpts, hour: '2-digit', minute: '2-digit' });
const date = (t) =>
  new Date(t).toLocaleDateString('ru-RU', { ...timeOpts, day: 'numeric', month: 'short' }).replace(/\.$/, '');
const day = (t) => new Date(t).toLocaleDateString('sv-SE', timeOpts);
const known = (k) => k === 'subscription' || /^[A-Z]{2}$/.test(k);
const nameOf = (k) => (k === 'subscription' ? 'Домен подписок' : countryName(k));
const statusOf = (c) => (stale ? 'unknown' : c.state);
const source = (c) =>
  c.key === 'subscription'
    ? 'Проверяем HTTPS-ответ домена подписок. Эта проверка не обращается к вашим личным ссылкам.'
    : snapshot?.detailed === false
      ? 'Проверяем, поступают ли данные от агентов. Доступность VPN через эту локацию проверяйте отдельно.'
      : 'Проверяем связь с агентами, состояние служб и сетевые входы в этой стране. Доступность из вашей сети может отличаться.';
function badge(s) {
  return `<span class="badge ${colors[s]}"><span class="dot ${colors[s]}"></span>${labels[s]}</span>`;
}
const sign = (k) =>
  `<span class="sign ${{ check: 'good', issue: 'bad', off: 'stale' }[k]}">${ico(k, 32)}</span>`;
// Align all visible components to the same Moscow dates. Days before
// monitoring began are outside the series, not missing measurements.
function timeline() {
  const first = snapshot?.items
    .map((c) => c.days[0]?.date)
    .filter(Boolean)
    .sort()[0];
  if (!first) return [];
  const end = stale ? Date.now() : Date.parse(snapshot.updated);
  return Array.from({ length: period }, (_, i) => end - (period - i - 1) * 86400000).filter(
    (t) => day(t) >= first,
  );
}
function stats(c, days, compact = false) {
  const observed = c.days.length ? days.filter((t) => day(t) >= c.days[0].date) : [];
  const dates = new Map(c.days.map((d) => [d.date, d]));
  let bars = '',
    total = 0,
    passed = 0,
    missed = 0,
    details = '';
  for (const t of observed) {
    const d = dates.get(day(t));
    const samples = d ? d.ok + d.failed : 0;
    const missing = d?.missing || 0;
    const cls = d?.failed ? 'fail' : !samples ? 'missing' : '';
    const text = samples
      ? `Успешно ${d.ok} · Сбои ${d.failed} · Пропуски ${missing}`
      : missing
        ? `Нет данных · Пропуски ${missing}`
        : 'Нет данных';
    const lost =
      missing && samples
        ? `<svg width="100%" height="100%"><rect width="100%" height="${(100 * missing) / (samples + missing)}%"/></svg>`
        : '';
    bars += `<i class="${cls}" title="${date(t)} · ${text}">${lost}</i>`;
    if (missing || d?.failed || !samples)
      details = `<li><b>${date(t)}</b><span>${text}</span></li>` + details;
    total += samples;
    passed += d?.ok || 0;
    missed += missing;
  }
  const value =
    total < 60
      ? '—'
      : (passed === total
          ? '100'
          : (Math.floor((10000 * passed) / total) / 100).toFixed(2).replace('.', ',')) + '%';
  const start = observed[0];
  if (!observed.length) {
    bars = '<span class="waiting">Ждём первую проверку</span>';
  } else if (compact && observed.length < days.length) {
    bars = `<span class="observing"><span>С ${date(start)}</span></span>` + bars;
  }
  return {
    value,
    total,
    missed,
    details,
    start,
    bars: `<span class="bars${(compact ? days : observed).length > 45 ? ' len90' : ''}">${bars}</span>`,
  };
}
function row(c, days) {
  const k = c.key,
    r = stats(c, days, true);
  const icon = k === 'subscription' ? `<span class="service-icon">${ico('link', 18)}</span>` : countryFlag(k);
  return `<button class="line" data-pop="${k}"><span class="id">${icon}<span class="nme">${nameOf(k)}</span></span>${badge(statusOf(c))}${r.bars}<strong title="${r.total < 60 ? 'Меньше 60 проверок' : 'Доля успешных проверок'}">${r.value}</strong>${ico('arrow', 17)}</button>`;
}
function history(limit = 50) {
  if (snapshot && Date.parse(snapshot.since) <= 0) return '<p class="empty">Ожидаем первую проверку.</p>';
  if (!snapshot) return '<p class="hint">Не удалось получить историю проверок.</p>';
  const records = [...(snapshot.events || [])].reverse().filter((e) => known(e.key));
  if (!records.length) {
    const days = Math.min(
      90,
      1 + (Date.parse(day(snapshot.updated)) - Date.parse(day(snapshot.since))) / 86400000,
    );
    return (
      '<p class="empty">' +
      (days < 90 ? 'С начала наблюдений' : 'За последние 90 дней') +
      ' перебоев не зафиксировано.</p>'
    );
  }
  return (
    `<div class="journal">${records
      .slice(0, limit)
      .map((e) => {
        const end = e.ended
          ? day(e.started) === day(e.ended)
            ? time(e.ended)
            : `${date(e.ended)} ${time(e.ended)}`
          : '';
        const item = snapshot.items.find((c) => c.key === e.key);
        const unsure = !item || statusOf(item) === 'unknown';
        return `<button class="event" data-pop="${e.key}"><span class="when">${date(e.started)}<small>${time(e.started)}${end ? ' – ' + end : ''}</small></span><span class="desc"><b>${nameOf(e.key)}</b><small>Перебои в работе</small></span><span class="etype ${e.ended ? 'good' : unsure ? 'stale' : 'bad'}">${e.ended ? 'Устранено' : unsure ? 'Нет данных' : 'Продолжается'}</span>${ico('arrow', 15)}</button>`;
      })
      .join('')}</div>` +
    (records.length > limit ? `<button class="about" data-pop="history">Вся история за 90 дней</button>` : '')
  );
}
function render() {
  const settings = snapshot?.settings || {};
  const brand = settings.brand || (snapshot ? 'HideNet' : '');
  $('#brand').textContent = brand;
  $('.logo').hidden = brand !== 'HideNet';
  $('#foot-brand').textContent = brand ? brand + ' · Состояние сети' : 'Состояние сети';
  $('.bell').hidden = settings.alerts === false;
  if (settings.alerts === false) {
    alerts = false;
    if (modal.open && modal.dataset.view === 'bell') modal.close();
  }
  $('#description').textContent = settings.description || '';
  $('#description').hidden = !settings.description;
  const notices = $('#notices');
  notices.replaceChildren();
  for (const [text, heading, cls] of [
    [settings.incident, 'Инцидент', 'incident'],
    [settings.maintenance, 'Плановые работы', 'maintenance'],
  ]) {
    if (!text) continue;
    const div = document.createElement('div'),
      label = document.createElement('b'),
      body = document.createElement('p');
    label.textContent = heading;
    body.textContent = text;
    div.className = cls;
    div.append(label, body);
    notices.append(div);
  }
  notices.hidden = !notices.childElementCount;
  const items = snapshot?.items || [];
  const failures = items.filter((c) => ['partial', 'down'].includes(statusOf(c)));
  const missing = items.filter((c) => statusOf(c) === 'unknown');
  const delay = stale || !items.length || missing.length === items.length;
  let title = 'Все системы работают',
    icon = 'check';
  let detail = snapshot ? `Обновлено в ${time(snapshot.updated)} МСК` : 'Повторим запрос автоматически';
  if (delay) {
    title = 'Нет свежих данных';
    icon = 'off';
    detail =
      snapshot && Date.parse(snapshot.updated) > 0
        ? `Последний опрос ${date(snapshot.updated)}, ${time(snapshot.updated)} МСК`
        : 'Повторим запрос автоматически';
  } else if (failures.length) {
    icon = 'issue';
    title = 'Есть перебои';
    detail = failures.map((c) => nameOf(c.key)).join(', ') + ` · ${time(snapshot.updated)} МСК`;
  } else if (missing.length) {
    title = 'Часть проверок задерживается';
    icon = 'off';
    detail = missing.map((c) => nameOf(c.key)).join(', ') + ` · ${time(snapshot.updated)} МСК`;
  }
  const announcementsOnly = !!snapshot?.settings && items.length === 0;
  if (announcementsOnly) {
    title = 'Объявления сервиса';
    detail = '';
    icon = 'off';
  }
  for (const node of document.querySelectorAll(
    '.cloudCard .hrow, #items, .about[data-pop=about], .legend, .history-area, .hist-link',
  ))
    node.hidden = announcementsOnly;
  $('.cloudCard').hidden = announcementsOnly && !settings.description;
  if (announcementsOnly) $('.bell').hidden = true;
  if (settings.incident) {
    title = 'Есть перебои';
    icon = 'issue';
  }
  if (icon === 'check' && snapshot?.detailed === false && items.some((c) => c.key !== 'subscription'))
    title = 'Все агенты на связи';
  document.title = title + (brand ? ' — ' + brand : '');
  document.body.dataset.state = icon === 'check' ? '0' : '1';
  const hero =
    sign(icon) +
    `<h1>${title}</h1><p>${detail}</p>` +
    (icon === 'check' || announcementsOnly || (settings.incident && !failures.length)
      ? ''
      : `<button class="callout" data-pop="${failures[0]?.key || 'about'}">${ico('tower', 16)}Подробнее${ico('arrow', 15)}</button>`);
  const box = $('.cloudHero');
  if (box.innerHTML !== hero) box.innerHTML = hero;
  document
    .querySelectorAll('[data-period]')
    .forEach((x) => x.setAttribute('aria-pressed', String(+x.dataset.period === period)));
  const days = timeline();
  const range = $('#range');
  range.hidden = days.length === 0 || days.length === period;
  range.textContent = range.hidden ? '' : `История с ${date(days[0])} · ${days.length} из ${period} дней`;
  let list = '';
  for (const [name, subset] of [
    ['Локации', items.filter((c) => c.key !== 'subscription')],
    ['Сервисы', items.filter((c) => c.key === 'subscription')],
  ]) {
    if (subset.length)
      list +=
        `<div class="category ${list ? 'sep' : ''}">${name}</div>` + subset.map((c) => row(c, days)).join('');
  }
  const focus = document.activeElement?.dataset.pop;
  // Keep the same width per calendar day across rows without placeholder cells.
  $('#items').style.setProperty('--days', Math.max(days.length, 1));
  $('#items').innerHTML = list || '<p class="hint">Связь с мониторингом временно недоступна.</p>';
  $('#events').innerHTML = history(4);
  if (focus && known(focus) && !modal.open)
    document.querySelector('.line[data-pop="' + focus + '"]')?.focus({ preventScroll: true });
  if (!announcementsOnly && snapshot && Date.parse(snapshot.since) > 0)
    $('#since').textContent = 'Наблюдаем с ' + date(snapshot.since) + ' · МСК';
}
const available = () =>
  window.isSecureContext && 'Notification' in window && typeof Notification.requestPermission === 'function';
function popup(k) {
  let title, body;
  if (k === 'history') {
    title = 'История событий';
    body = '<p>За последние 90 дней · Время московское</p>' + history(Infinity);
  } else if (k === 'bell') {
    title = 'Уведомления';
    const denied = available() && Notification.permission === 'denied';
    body =
      '<p>Пока страница открыта, браузер может сообщать о перебоях и восстановлении работы. Настройка действует до закрытия или перезагрузки вкладки.</p>';
    body += !available()
      ? '<p class="hint">В этом браузере уведомления недоступны.</p>'
      : denied
        ? '<p class="hint">Уведомления отключены в настройках браузера.</p>'
        : `<button class="toggle" id="toggle">${alerts ? 'Отключить уведомления' : 'Включить уведомления'}</button>`;
  } else if (k === 'about') {
    title = 'Как устроены проверки';
    body = `<p>Раз в минуту обновляем сводку. ${snapshot?.detailed === false ? 'Для локаций проверяем связь с агентами. Это не подтверждает подключение через VPN.' : 'Для локаций проверяем связь с агентами, состояние служб и сетевые входы. Проверки входов проводятся отдельно, раз в несколько минут.'}</p>
  <div class="detail">Каждое деление — один день наблюдений. Зелёный цвет означает, что сбоев не зафиксировано. Оранжевый отмечает день с перебоями. Серая часть деления показывает долю пропущенных проверок. Дни до начала наблюдений не учитываем. Выберите строку, чтобы увидеть подробности.</div>
  <p>Процент показывает долю успешных проверок за выбранный период. Пропуски не учитываем. До накопления 60 проверок показываем прочерк.</p>
  <p>Если данные перестают поступать, показываем это отдельно. Отсутствие данных само по себе не подтверждает сбой.</p>`;
  } else {
    const c = snapshot?.items.find((i) => i.key === k);
    if (!c) {
      modal.close();
      return;
    }
    title = countryFlag(k) + nameOf(k);
    const days = timeline(),
      r = stats(c, days);
    body = `<p>${source(c)}</p><div class="d-head">${badge(statusOf(c))}<b>${r.value}</b></div>${r.bars}
    ${r.start === undefined ? '' : `<div class="d-foot"><span>${date(r.start)}</span>${r.start === days.at(-1) ? '' : '<span>Сегодня</span>'}</div>`}
    <div class="detail">Проверок с результатом — ${r.total}. Пропущено — ${r.missed}.${r.total < 60 ? ' Процент появится после 60 проверок.' : ''}</div>
    ${r.details ? `<ul class="breakdown">${r.details}</ul>` : ''}`;
    if (['down', 'partial'].includes(statusOf(c)) && c.key !== 'subscription') {
      const good = snapshot.items.filter((x) => x.key !== 'subscription' && statusOf(x) === 'up');
      if (good.length)
        body += '<p>Сейчас доступны другие локации — ' + good.map((x) => nameOf(x.key)).join(', ') + '.</p>';
    }
    if (statusOf(c) === 'unknown') body += '<p>Пока недостаточно свежих данных для оценки.</p>';
  }
  modal.innerHTML = `<div class="dialogBody"><div class="hrow"><h2 id="modalName">${title}</h2><button class="x" data-close aria-label="Закрыть">${ico('close', 20)}</button></div>${body}</div>`;
  modal.dataset.view = k;
  if (!modal.open) modal.showModal();
}
async function refresh() {
  if (loading) return;
  loading = true;
  const ctrl = new AbortController(),
    timer = setTimeout(() => ctrl.abort(), 9000);
  try {
    const res = await fetch('./api/status', { cache: 'no-store', signal: ctrl.signal });
    if (res.status === 404 || res.status === 401 || res.status === 403) {
      snapshot = null;
      if (modal.open) modal.close();
      $('#since').textContent = '';
    }
    if (!res.ok) throw Error();
    const next = await res.json(),
      serverTime = Date.parse(res.headers.get('Date')) || Date.now();
    if (
      !Array.isArray(next.items) ||
      !Number.isFinite(Date.parse(next.updated)) ||
      next.items.some(
        (c) =>
          !known(c.key) ||
          !Object.hasOwn(colors, c.state) ||
          !Array.isArray(c.days) ||
          c.days.some(
            (d) =>
              !/^\d{4}-\d\d-\d\d$/.test(d.date) ||
              ![d.ok, d.failed, d.missing].every((n) => Number.isSafeInteger(n) && n >= 0),
          ),
      )
    )
      throw Error();
    const delta = serverTime - Date.parse(next.updated);
    const late = delta > 180000 || delta < -60000;
    if (!late && !stale && alerts && next.settings?.alerts !== false && snapshot)
      for (const c of next.items) {
        const prev = snapshot.items.find((x) => x.key === c.key);
        if (
          prev &&
          prev.state !== c.state &&
          c.state !== 'unknown' &&
          !(c.state === 'up' && prev.state === 'unknown')
        ) {
          try {
            new Notification((next.settings?.brand || 'HideNet') + ' · ' + nameOf(c.key), {
              body: labels[c.state],
              tag: 'status-' + location.pathname + c.key,
            });
          } catch {
            alerts = false;
          }
        }
      }
    if (!snapshot && [7, 30, 90].includes(next.settings?.period)) period = next.settings.period;
    snapshot = next;
    stale = late;
  } catch {
    stale = true;
  } finally {
    clearTimeout(timer);
    loading = false;
    render();
    if (modal.open && modal.dataset.view !== 'bell') popup(modal.dataset.view);
  }
}
document.addEventListener('click', async (ev) => {
  const b = ev.target.closest('button');
  if (!b) {
    if (ev.target === modal) modal.close();
    return;
  }
  if (b.hasAttribute('data-close')) {
    modal.close();
    return;
  }
  if (b.dataset.period) {
    period = Number(b.dataset.period);
    render();
    return;
  }
  if (b.dataset.pop) {
    popup(b.dataset.pop);
    return;
  }
  if (b.id === 'toggle') {
    if (alerts) alerts = false;
    else {
      try {
        alerts = (await Notification.requestPermission()) === 'granted';
      } catch {
        alerts = false;
      }
    }
    if (modal.open && modal.dataset.view === 'bell') popup('bell');
  }
});
$('.domain').textContent = location.hostname;
$('.bell').insertAdjacentHTML('afterbegin', ico('bell', 17));
$('.hist-link').insertAdjacentHTML('afterbegin', ico('history', 17));
refresh();
// Continue background checks only for visitors who requested alerts.
setInterval(() => {
  if (alerts || !document.hidden) refresh();
}, 30000);
document.addEventListener('visibilitychange', () => {
  if (!document.hidden) refresh();
});
