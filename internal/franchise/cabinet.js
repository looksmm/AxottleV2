(() => {
  "use strict";
  const el = (x) => document.querySelector(x),
    dlg = el("#pop"),
    root = el("#view"),
    branding = document.body.dataset;
  const esc = (x) =>
    String(x ?? "").replace(
      /[<>"'&]/g,
      (k) =>
        ({
          "&": "&amp;",
          "<": "&lt;",
          ">": "&gt;",
          '"': "&quot;",
          "'": "&#39;",
        })[k],
    );
  const icon = (name, size = 18) =>
    name
      ? `<svg width="${size}" height="${size}" class="ic" aria-hidden="true"><use href="#i-${name}"/></svg>`
      : "";
  const btn = (a, t, c = "", i = "", right = "", attr = "") =>
    `<button type="button" class="${c}" data-a="${a}" ${attr}>${icon(i)}${t}${icon(right)}</button>`;
  const href = (url, t, cl = "soft") =>
    `<a href="${esc(url)}" class="${cl}" rel="noreferrer noopener" target="_blank">${t}</a>`;
  const money = (x) =>
    (x / 100).toLocaleString("ru-RU", { maximumFractionDigits: 2 }) + " ₽";
  const date = (x) =>
    new Date(x).toLocaleDateString("ru-RU", {
      day: "numeric",
      month: "long",
      year: "numeric",
      timeZone: "Europe/Moscow",
    });
  const gb = (x) =>
    (x / 1073741824).toLocaleString("ru-RU", { maximumFractionDigits: 2 });
  const pending = (b) =>
    ["invoiced", "cancelling", "creating", "review", "verify", "paid"].includes(
      b.Status,
    );
  const states = {
    invoiced: "Ожидает оплаты",
    cancelling: "Проверяем оплату перед отменой",
    closed: "Закрыт в кабинете",
    cancelled: "Отменён",
    creating: "Создаём счёт",
    review: "На сверке",
    verify: "Проверяем платёж",
    paid: "Оплачено · выдаём подписку",
    delivered: "Готово",
    refunded: "Возврат",
    failed: "Отменён или истёк",
    refund_check: "Проверяем возврат",
    pending: "Ожидает оплаты",
  };
  const access = branding.access || "";
  const gift = new URLSearchParams(location.hash.slice(1)).get("gift") || "";
  // Embedded browsers can disable web storage. Access to an existing invoice
  // is derived on the server and never depends on these preferences.
  function remember(store, key, value) {
    try {
      if (value === undefined) return window[store].getItem(key);
      window[store].setItem(key, value);
    } catch {}
  }
  const requestKey =
    "last-checkout-" +
    (access ? access.split(".")[0] : gift ? "gift" : "owner");
  let request =
      remember("localStorage", requestKey) ||
      remember("sessionStorage", requestKey) ||
      remember("sessionStorage", "last-checkout") ||
      "",
    initial = true;
  const extra = () => data.Keys.find((k) => k.Slot === "wl");
  const trafficReady = () =>
    active(main()) &&
    data.HasExtra &&
    data.Options.Packs?.length &&
    (!extra() || (active(extra()) && extra().Limit));
  const titleExtra = () => data.Options.ExtraName || "Белые списки";
  let data = null,
    slot = "main",
    kind = "subscription",
    idx = 0,
    qty = 0,
    busy = false,
    promo = "",
    order = null,
    devices = null,
    noticeTimer,
    pollTimer,
    screen = "",
    generation = 0,
    cancelStarted = 0,
    method = "";
  const current = () => data?.Keys.find((k) => k.Slot === slot);
  const main = () => data.Keys.find((k) => k.Slot === "main");
  const active = (k) =>
    k &&
    ["ACTIVE", "LIMITED"].includes(k.Status) &&
    Date.parse(k.Until) > Date.now();
  const enabled = (category, id) =>
    !data.Options.Methods?.[category] ||
    data.Options.Methods[category].includes(id);
  const methods = () =>
    (data.Site.Methods || []).filter(
      (m) => enabled(kind, m.ID) && (!qty || enabled("devices", m.ID)),
    );
  const canAdd = () =>
    (data.Site.Methods || []).some(
      (m) =>
        enabled("devices", m.ID) &&
        (kind !== "subscription" || enabled(kind, m.ID)),
    );
  const options = () =>
    (kind === "traffic" ? data.Options.Packs : data.Site.Plans) || [];
  const available = () =>
    data.Options.SeatPrice > 0
      ? Math.max(
          0,
          data.Options.MaxDevices -
            (kind === "subscription"
              ? (options()[idx]?.Devices || 0) + data.ExtraSeats
              : Math.max(...data.Keys.filter(active).map((k) => k.Devices), 0)),
        )
      : 0;
  function hint(t) {
    const area = dlg.open ? el(".sheet .error") : el(".notice");
    area.textContent = t;
    area.hidden = false;
    clearTimeout(noticeTimer);
    if (!dlg.open) noticeTimer = setTimeout(() => (area.hidden = true), 5000);
  }
  function show(title, html, name = "") {
    screen = name;
    dlg.innerHTML = `<section class="sheet"><div class="head"><h2>${esc(title)}</h2>${btn("close", "", "close", "x", "", 'aria-label="Закрыть"')}</div>${html}<div class="error" role="alert" hidden></div></section>`;
    if (!dlg.open) dlg.showModal();
    dlg.scrollTop = 0;
  }
  function close() {
    screen = "";
    dlg.close();
    dlg.innerHTML = "";
  }
  async function api(Action, body = {}) {
    const gen = generation;
    const res = await fetch("/", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      cache: "no-store",
      body: JSON.stringify({
        Action,
        Access: access,
        Gift: gift,
        Request: request,
        ...body,
      }),
      signal: AbortSignal.timeout(32000),
    });
    if (gen !== generation) throw new Error("Вход изменился.");
    const v = await res.json().catch(() => null);
    if (res.status === 401 && Action !== "login" && !access && !gift) {
      signedOut();
      throw new Error("");
    }
    if (res.status === 403 && (access || gift)) {
      clear();
      const text = gift
        ? "Срок ссылки для оплаты истёк или её отозвали."
        : "Ссылка недействительна. Откройте актуальную ссылку в боте.";
      root.innerHTML = hero(text) + help();
      throw new Error("");
    }
    if (v?.OpenOrder && res.status === 409) {
      close();
      await load(true);
      if (!data.Gift) historyView();
      throw new Error("");
    }
    if (!res.ok || !v)
      throw new Error(
        v?.Error ||
          "Данные временно недоступны. Проверьте состояние в платежах.",
      );
    return v;
  }
  const hero = (title, sub = "", ok = true) =>
    `<div class="hero"><h1>${esc(title)}</h1>${sub ? `<span class="state ${ok ? "" : "warn"}"><i></i>${esc(sub)}</span>` : ""}</div>`;
  const help = () =>
    branding.support ? href(branding.support, "Поддержка", "assist") : "";
  function signedOut() {
    generation++;
    data = null;
    order = null;
    devices = null;
    promo = "";
    clearTimeout(pollTimer);
    close();
    el("#actions").innerHTML = help();
    root.innerHTML =
      hero(branding.title) +
      `<div class="compact"><section class="card"><h2>Вход через Telegram</h2><p>Откройте бота, нажмите «Запустить» и скопируйте код. Если бот уже открыт, отправьте /login.</p>${href("https://t.me/" + encodeURIComponent(branding.bot) + "?start=cabinet", "Получить код в Telegram", "primary")}<form id="login"><label>Одноразовый код<input name="code" required autocomplete="one-time-code" maxlength="24" placeholder="Из сообщения бота"></label><button class="soft">Войти</button></form><small>Код действует 5 минут. Ссылку подписки вводить не нужно.</small></section></div>`;
  }
  // Tariffs and packages always own their respective key tabs. Devices are
  // an add-on for both keys and return to the tab they were opened from.
  function setMode(k) {
    if (k === "subscription") slot = "main";
    if (k === "traffic") slot = "wl";
    kind = k;
    idx = 0;
    qty = k === "devices" ? 1 : 0;
    promo = "";
    order = null;
    if (k === "subscription")
      idx = Math.max(
        0,
        options().findIndex((p) => p.Days === 30),
      );
    const list = methods();
    method =
      list.find((m) => m.ID === remember("localStorage", "method-" + kind))
        ?.ID ||
      list[0]?.ID ||
      "";
  }
  function botLink() {
    return branding.bot
      ? href(
          "https://t.me/" + encodeURIComponent(branding.bot) + "?start=account",
          "Моя подписка в боте",
          "soft",
        )
      : "";
  }
  function cancelButton(b) {
    if (!b.Cancel || b.Status !== "invoiced") return "";
    return btn(
      "cancel:" + b.Cancel,
      b.Provider === "rollypay" ? "Закрыть в кабинете" : "Отменить счёт",
      "link",
    );
  }
  function keyPanel(k) {
    const tabs = data.HasExtra
      ? `<nav class="tabs">${[
          ["main", "Основная подписка"],
          ["wl", titleExtra()],
        ]
          .map(([id, name]) =>
            btn(
              "slot:" + id,
              esc(name),
              id === slot ? "on" : "",
              id === "main" ? "earth" : "radio",
              "",
              `aria-pressed="${id === slot}"`,
            ),
          )
          .join("")}</nav>`
      : `<h2>Основная подписка</h2>`;
    const desc = (title, message) =>
      `<div class="summary"><b>${title}</b><p>${message}</p></div>`;
    const limits = main() || k;
    const seats = limits
      ? `<div class="dev">${icon("monitor-smartphone")}${k?.URL ? btn("devices", "Устройства", "link") : "Устройства"}<b>${k?.Devices || limits.Devices ? "до " + (k?.Devices || limits.Devices) : "без лимита"}</b>${active(main()) && canAdd() && data.Options.SeatPrice && data.Keys.every((x) => x.Devices > 0 && x.Devices < data.Options.MaxDevices) ? btn("seats", "Добавить", "link", "plus") : ""}</div>`
      : "";
    if (!k)
      return `<section class="key card">${tabs}${desc("Второй ключ ещё не создан", trafficReady() ? "После покупки ссылка появится в боте в разделе «Моя подписка». Срок до " + date(main().Until) : "Выберите тариф со вторым ключом, чтобы подключить трафик.")}${botLink()}${seats}</section>`;
    if (data.Guest && !k.URL)
      return `<section class="key card">${tabs}${desc(esc(k.Name), "Ссылка для подключения доступна владельцу в боте. Откройте «Моя подписка» и выберите нужный ключ.")}${botLink()}${seats}</section>`;
    const left = Math.max(0, k.Limit - k.Used);
    const quota = !k.Limit
      ? `<div class="quota"><span>Трафик</span><b>${icon("infinity", 25)} Безлимит</b></div>`
      : k.Used == null
        ? `<div class="quota">Лимит ${gb(k.Limit)} ГБ</div>`
        : `<div class="quota"><span>Осталось</span><b>${gb(left)} <small>из ${gb(k.Limit)} ГБ</small></b></div><div class="meter"><div style="width:${Math.min(100, (100 * left) / k.Limit)}%"></div></div>`;
    const tools = active(k)
      ? `<div class="addr">${btn("copy", "<span>" + esc(k.URL.slice(8)) + "</span>", "url", "link", "copy", 'aria-label="Скопировать ссылку"')}${btn("qr", "", "qr", "qr-code", "", 'aria-label="Показать QR-код"')}</div>${btn("connect", "Добавить в приложение", "soft", "plus")}`
      : "";
    return `<section class="key card">${tabs}${quota}${tools}${seats}</section>`;
  }
  function form() {
    if (!methods().some((m) => m.ID === method))
      method = methods()[0]?.ID || "";
    const open = data.Orders.find(pending);
    if (open) {
      const caption =
        open.Kind === "traffic"
          ? "Пакет трафика"
          : open.Kind === "devices"
            ? "Дополнительные устройства"
            : "Подписка";
      const head = `<h2>${caption}</h2><b>${esc(open.Name)}</b>`;
      return (
        `${head}<p>${esc(states[open.Status])}${open.Currency === "RUB" ? " · " + money(open.Amount) : ""}</p>` +
        (open.URL ? href(open.URL, "Вернуться к оплате", "primary") : "") +
        (open.Status === "invoiced" && open.Expires
          ? `<small data-until="${esc(open.Expires)}"></small>`
          : "") +
        (open.Status === "review"
          ? "<p>Нужна сверка с поддержкой. Назовите номер заказа " +
            esc(open.ID.slice(-8)) +
            ". Повторно платить не нужно.</p>"
          : "") +
        btn("refresh", "Проверить оплату", "soft") +
        cancelButton(open)
      );
    }
    const trial = data.Trial
      ? `<p>Пробный период · ${data.Trial.Days} дн. · устройств до ${data.Trial.Devices}${data.Trial.Extra ? " · " + esc(data.Options.ExtraName || "Второй ключ") + " " + (data.Trial.GB ? data.Trial.GB + " ГБ" : "без лимита") : ""}</p>${btn("trial", "Попробовать бесплатно", "soft")}`
      : "";
    const plans = kind === "subscription",
      packs = kind === "traffic",
      item = options()[idx];
    const title = plans
      ? main()
        ? "Продлить подписку"
        : "Выбрать тариф"
      : packs
        ? current()
          ? "Купить трафик"
          : "Подключить трафик"
        : "Добавить устройства";
    const back =
      plans || (kind === "devices" && slot === "wl")
        ? main() && data.HasExtra
          ? btn("traffic", "К трафику", "link")
          : ""
        : btn("renew", "К тарифам", "link");
    const header = `<div class="head"><h2>${title}</h2>${back}</div>`;
    if (main()?.Status === "DISABLED" || current()?.Status === "DISABLED")
      return header + "<p>Доступ приостановлен. Обратитесь в поддержку.</p>";
    if (packs && !trafficReady())
      return (
        header +
        `<p>${!active(main()) ? "Сначала продлите основную подписку." : !data.Options.Packs?.length ? "Пакеты трафика пока недоступны." : !active(extra()) ? "Срок дополнительной подписки истёк. Выберите тариф с трафиком." : "У этой подписки безлимитный трафик."}</p>`
      );
    if (!methods().length || (!item && kind !== "devices"))
      return (
        trial +
        header +
        "<p>Для этой покупки пока нет доступных способов оплаты.</p>"
      );
    let html = trial + header;
    if (plans || packs) {
      html += `<div class="pick">${options()
        .map((p, i) =>
          btn(
            "pick:" + i,
            `<b>${plans ? esc(p.Name) : p.GB + " ГБ"}</b><span>${plans ? (p.Name === p.Days + " дней" ? esc(p.Price) : p.Days + " дн. · " + esc(p.Price)) : money(p.Kopecks)}</span>`,
            i === idx ? "chosen" : "",
            "",
            "",
            `aria-pressed="${idx === i}"`,
          ),
        )
        .join("")}</div>`;
    }
    if (plans) {
      const next =
        Math.max(Date.now(), Date.parse(main()?.Until) || 0) +
        item.Days * 86400000;
      html += `<div class="changes"><p class="hint">${esc(item.Description)}</p><div>${icon("calendar-days")}<span>До ${date(next)} · ${item.GB ? item.GB + " ГБ" : "безлимит"}</span></div><div>${icon("monitor-smartphone")}<span>Устройств на ключ · ${item.Devices + data.ExtraSeats + qty}</span></div>${item.Extra ? `<div>${icon("database")}<span>${esc(data.Options.ExtraName || "Второй ключ")} · ${item.ExtraGB ? "+" + item.ExtraGB + " ГБ" : "безлимит"}</span></div>` : data.Keys.some((k) => k.Slot === "wl") ? "<p>Срок второго ключа останется прежним.</p>" : ""}</div>`;
    }
    if (packs)
      html += `<p>${esc(titleExtra())} · +${item.GB} ГБ. Срок и лимит устройств сохранятся.</p>`;
    if (!packs && available() && canAdd()) {
      html += `<div class="row"><div><b>Доп. места</b><p>${money(data.Options.SeatPrice)} за место</p></div><div class="steps">${btn("minus", "", "", "minus", "", `aria-label="Уменьшить" ${qty <= (plans ? 0 : 1) ? "disabled" : ""}`)}<b>${qty}</b>${btn("plus", "", "", "plus", "", `aria-label="Увеличить" ${qty >= available() ? "disabled" : ""}`)}</div></div>`;
      if (qty)
        html += `<small>+${qty} на каждый включённый ключ за ${money(qty * data.Options.SeatPrice)}. Докупленные места сохраняются при продлении.</small>`;
    }
    if (data.Site.Promos && (plans || data.Options.DiscountExtras))
      html += `<label>Промокод<input name="promo" maxlength="100" value="${esc(promo)}" placeholder="Если есть"></label>`;
    const total = plans
      ? main()
        ? "Проверить продление"
        : "Проверить тариф"
      : packs
        ? "Проверить пакет · " + item.GB + " ГБ"
        : "Проверить места · " + money(qty * data.Options.SeatPrice);
    return (
      html +
      `<div class="rule"></div><label>Способ оплаты<select id="method">${methods()
        .map(
          (m) =>
            `<option value="${esc(m.ID)}" ${m.ID === method ? "selected" : ""}>${esc(m.Name)}</option>`,
        )
        .join(
          "",
        )}</select></label>${btn("quote", total, "primary", "", "arrow-right")}`
    );
  }
  function view() {
    if (!data) return;
    const k = current();
    el("#actions").innerHTML =
      help() +
      (data.Guest
        ? ""
        : btn(
            "profile",
            "",
            "assist account",
            "user-round",
            "",
            'aria-label="Профиль"',
          ));
    const text = k
      ? k.Status === "DISABLED"
        ? "Доступ приостановлен"
        : k.Status === "LIMITED"
          ? "Трафик исчерпан"
          : (active(k) ? "Активна до " : "Истекла ") + date(k.Until)
      : main()
        ? "До " + date(main().Until)
        : "Первое подключение";
    root.innerHTML =
      hero(
        branding.title,
        text,
        !k ? !main() || active(main()) : active(k) && k.Status === "ACTIVE",
      ) +
      (data.Guest
        ? '<div class="funding">Оплата зачислится владельцу открытой подписки.</div>'
        : "") +
      (data.Partner
        ? btn("partner", "Кабинет партнёра", "soft", "user-round")
        : "") +
      `<div class="${main() || k ? "grid" : "compact"}">${main() || k ? keyPanel(k) : ""}<section class="payment card">${form()}</section></div><footer>${data.Orders.some(pending) ? "" : btn("refresh", "Обновить", "link")}${data.Gift ? "" : btn("history", "Платежи", "link", "receipt-text")}${!data.Guest && main() ? btn("share", "Попросить оплатить", "link", "link") : ""}</footer>`;
    tick();
  }

  function partnerView(v) {
    const amount = (n, cur) => (cur === "RUB" ? money(n) : n + " ★");
    let html = `<p>Базовая доля ${v.Rate / 100}% · ожидание ${v.Hold} дн. с оплаты. Скидка вычитается из вашей доли.</p>`;
    if (!v.Balances?.length) html += "<p>Начислений пока нет.</p>";
    for (const b of v.Balances || []) {
      const format = (n) => amount(n, b.Currency);
      html += `<div class="bill"><b>Доступно ${format(b.Available)}</b><p>Ожидает ${format(b.Waiting)} · в заявках ${format(b.Reserved)} · выплачено ${format(b.Paid)}</p>`;
      if (b.Available > 0 && !b.Reserved)
        html += `<form data-withdraw="${esc(b.Currency)}" data-amount="${b.Available}"><label>Telegram для связи<input name="contact" required maxlength="33" placeholder="@username" autocomplete="off"></label><button class="primary">Запросить вывод ${format(b.Available)}</button><small>Владелец свяжется с вами для перевода вручную.</small></form>`;
      html += "</div>";
    }
    const states = {
      reserved: "На рассмотрении",
      paid: "Оплачено",
      cancelled: "Отменено",
    };
    for (const p of v.Payouts || [])
      html += `<div class="bill"><b>${amount(p.Amount, p.Currency)} · ${states[p.State]}</b><small>${date(p.Created)} · ${esc(p.Contact || p.Reference)}</small></div>`;
    html += "<h3>Промокоды</h3>";
    if (v.MaxDiscount)
      html += `<form id="partner-code"><p>До ${v.MaxDiscount}%. ${v.PromoUses ? "Активаций в месяц — " + v.PromoUses + "." : "Без лимита активаций."} Скидка вычитается из вашей доли и не может превышать долю тарифа.</p><label>Код<input name="code" maxlength="32" required placeholder="SUMMER" autocomplete="off"></label><label>Скидка, %<input name="percent" type="number" min="1" max="${v.MaxDiscount}" required></label><button class="primary">Добавить промокод</button></form>`;
    else html += "<p>Владелец пока не разрешил промокоды.</p>";
    for (const p of v.Promos || [])
      html += `<div class="bill"><b>${esc(p.Code)} · ${p.Percent}%${p.Enabled === false ? " · на паузе" : p.Percent > v.MaxDiscount ? " · недоступен" : ""}</b>${btn("promoRemove:" + esc(p.Code), "Удалить", "soft")}</div>`;
    show("Кабинет партнёра", html, "partner");
  }
  function historyView() {
    show(
      "Платежи",
      btn("refresh", "Обновить", "link") +
        data.Orders.map(
          (b) =>
            `<div class="bill"><div class="line"><strong>${esc(b.Name)}</strong><b>${b.Currency === "TRIAL" ? "Бесплатно" : b.Currency === "RUB" ? money(b.Amount) : b.Amount + " ★"}</b></div><small>${date(b.Created)} · ${esc(b.Provider || "")} · № ${esc(b.ID.slice(-8))}</small><div>${esc(states[b.Status] || "Уточняем статус")}${b.Returned ? " · возвращено " + money(b.Returned) : ""}</div>${b.URL ? href(b.URL, "К оплате") : ""}${cancelButton(b)}${b.Status === "invoiced" && b.Expires ? `<small data-until="${esc(b.Expires)}"></small>` : ""}</div>`,
        ).join("") +
        (data.Orders.length ? "" : "<p>Здесь появятся ваши покупки.</p>"),
      "history",
    );
    tick();
  }
  let lastExpiryCheck = 0;
  function tick() {
    document.querySelectorAll("[data-until]").forEach((x) => {
      const left = Math.max(
        0,
        Math.ceil((Date.parse(x.dataset.until) - Date.now()) / 1000),
      );
      x.textContent = left
        ? "Счёт действует ещё " +
          Math.floor(left / 60) +
          ":" +
          String(left % 60).padStart(2, "0")
        : "Сверяем состояние счёта";
      if (!left) {
        x.parentNode.querySelector("a")?.remove();
        x.parentNode.querySelector('[data-a^="cancel:"]')?.remove();
        if (!x.dataset.requested && !busy && !document.hidden) {
          x.dataset.requested = "yes";
          if (Date.now() - lastExpiryCheck > 30000) {
            lastExpiryCheck = Date.now();
            run(() => load(true));
          }
        }
      }
    });
  }
  setInterval(tick, 1000);
  async function load(touch = false) {
    const v = await api(touch ? "refresh" : "state");
    data = v;
    // Keep an acknowledged checkout after a lost response or a return
    // from a pre-upgrade tab that only had session storage.
    if (request && v.Orders.some((b) => b.Cancel))
      remember("localStorage", requestKey, request);
    const target = initial
      ? location.hash === "#renew"
        ? "main"
        : location.hash === "#traffic"
          ? "wl"
          : v.Opened
      : slot;
    setMode(
      target === "wl" && data.HasExtra && (main() || extra())
        ? "traffic"
        : "subscription",
    );
    view();
    if (initial && ["#renew", "#traffic"].includes(location.hash))
      requestAnimationFrame(() =>
        el(".payment")?.scrollIntoView({ block: "start" }),
      );
    initial = false;
    if (screen === "cashier") close();
    if (screen === "history" && !data.Gift) historyView();
    schedule();
  }
  function schedule() {
    clearTimeout(pollTimer);
    if (!data?.Orders.some(pending)) return;
    const cancelling = data.Orders.find((v) => v.Status === "cancelling");
    if (!cancelling) cancelStarted = 0;
    else if (!cancelStarted) cancelStarted = Date.now();
    const delay = cancelling && Date.now() - cancelStarted < 15000 ? 900 : 8000;
    pollTimer = setTimeout(async () => {
      if (document.hidden || busy) {
        schedule();
        return;
      }
      try {
        const previous = data;
        const orders = await api("poll");
        if (busy || previous !== data) {
          schedule();
          return;
        }
        if (JSON.stringify(orders) !== JSON.stringify(data.Orders)) {
          const paid = orders.some(
            (v) =>
              v.Status === "delivered" &&
              data.Orders.find((x) => x.ID === v.ID && pending(x)),
          );
          if (screen === "cancel") close();
          // A closed invoice changes no subscription details. The confirmed
          // orders already have everything needed to restore the checkout.
          const after =
            cancelling && orders.find((v) => v.ID === cancelling.ID);
          if (
            !paid &&
            after &&
            ["closed", "cancelled", "failed"].includes(after.Status)
          ) {
            data = { ...previous, Orders: orders };
            order = null;
            view();
            if (screen === "history") historyView();
            hint(
              after.Status === "closed"
                ? "Счёт закрыт в кабинете."
                : "Счёт отменён. Можно создать новый.",
            );
            schedule();
            return;
          }
          await load();
          if (cancelling) {
            if (after?.Status === "invoiced")
              hint(
                "Отмена не подтверждена. Если уже платили, дождитесь результата или напишите в поддержку.",
              );
            else if (after) hint(states[after.Status] || "Статус обновлён.");
          }
          if (paid) hint("Готово. Подписка обновлена.");
        }
      } catch (e) {
        if (e.message) hint(e.message);
      }
      schedule();
    }, delay);
  }
  async function preview() {
    const p = options()[idx];
    const q = {
      Kind: kind,
      Request: crypto.randomUUID().replaceAll("-", ""),
      Revision: data.Revision,
      Provider: method,
      Promo: promo.trim(),
      Seats: qty,
      GB: kind === "traffic" ? p.GB : 0,
      Product: kind === "subscription" ? p.ID : "",
    };
    const result = await api("quote", { Selection: q });
    order = { ...q, Amount: result.Amount };
    const desc =
      kind === "subscription"
        ? "Основная подписка · " +
          esc(p.Name) +
          (p.Name.startsWith(p.Days + " ") ? "" : " · " + p.Days + " дн.")
        : kind === "traffic"
          ? esc(titleExtra()) + " · +" + q.GB + " ГБ"
          : "Места для устройств";
    show(
      q.Kind === "traffic"
        ? "Покупка трафика"
        : q.Kind === "devices"
          ? "Дополнительные устройства"
          : main()
            ? "Продление подписки"
            : "Покупка подписки",
      `<b>${desc}</b>${q.Kind === "traffic" ? "<p>Срок подписки останется прежним.</p>" : ""}${kind === "subscription" ? '<p class="hint">' + esc(p.Description) + "</p><p>До " + date(result.Until) + " · устройств на ключ " + (p.Devices + qty + data.ExtraSeats) + "</p>" : ""}${qty ? "<p>Дополнительные места · " + qty + "</p>" : ""}<p>${esc(methods().find((m) => m.ID === method).Name)}</p>${result.Gross > result.Amount ? "<p>Скидка " + money(result.Gross - result.Amount) + "</p>" : ""}${btn("invoice", "Оплатить " + money(result.Amount), "primary")}`,
      "quote",
    );
  }
  async function handle(action) {
    const [a, v] = action.split(":");
    const k = current();
    switch (a) {
      case "close":
        close();
        return;
      case "cancel": {
        const bill = data.Orders.find((x) => x.Cancel === v);
        if (!bill) return;
        const local = bill.Provider === "rollypay";
        show(
          local ? "Закрыть счёт в кабинете?" : "Отменить счёт?",
          `<b>${esc(bill.Name)} · ${money(bill.Amount)}</b><p>${local ? "Ссылка кассы может остаться активной. Не оплачивайте её после закрытия. " : ""}Проверим статус в кассе. Если деньги поступили, покупка будет зачислена. Возврата средств не будет.</p>` +
            btn(
              "confirmCancel:" + v,
              local ? "Закрыть счёт" : "Да, отменить счёт",
              "primary",
            ) +
            btn("close", "Оставить счёт", "link"),
          "cancel",
        );
        return;
      }
      case "confirmCancel": {
        const bill = data.Orders.find((x) => x.Cancel === v);
        if (!bill) return;
        try {
          await api("cancelInvoice", { Order: v });
        } catch (e) {
          close();
          if (data) await load();
          throw e;
        }
        close();
        order = null;
        data = {
          ...data,
          Orders: data.Orders.map((x) =>
            x !== bill
              ? x
              : { ...x, Status: "cancelling", URL: "", Cancel: "" },
          ),
        };
        view();
        schedule();
        return;
      }
      case "refresh": {
        const was = data?.Orders.find(pending);
        await load(true);
        if (was) {
          const now = data.Orders.find((x) => x.ID === was.ID);
          if (now?.Status === "invoiced")
            hint("Проверяем оплату. Статус обновится автоматически.");
          else if (now) hint(states[now.Status] || "Статус обновлён.");
        }
        return;
      }
      case "share": {
        const giftLink = await api("share");
        show(
          "Попросить оплатить",
          `<p>Ссылка на 24 часа даёт право оплатить подписку. Ключи и история остаются у вас. Предыдущая ссылка для оплаты отключена.</p><input readonly id="fund-url" value="${esc(giftLink.URL)}">${btn("copyGift", "Скопировать", "primary", "copy")}${btn("unshare", "Отозвать ссылку", "link")}`,
        );
        return;
      }
      case "copyGift":
        el("#fund-url").select();
        await navigator.clipboard.writeText(el("#fund-url").value);
        close();
        hint("Ссылка скопирована");
        return;
      case "unshare":
        await api("unshare");
        close();
        hint("Ссылка отозвана");
        return;
      case "partner":
        partnerView(await api("partner"));
        return;
      case "promoRemove":
        if (confirm("Удалить промокод " + v + "?"))
          partnerView(await api(a, { Code: v }));
        return;
      case "profile":
        show(
          "Мой кабинет",
          btn("history", "Платежи", "choice", "receipt-text") +
            (main()
              ? btn("unshare", "Отозвать ссылку для оплаты", "choice", "link")
              : "") +
            btn("logout", "Выйти на этом устройстве", "soft") +
            btn("logoutAll", "Выйти везде", "link"),
        );
        return;
      case "logout":
      case "logoutAll":
        await api(a);
        if (access || gift) {
          location.replace("/");
          return;
        }
        signedOut();
        return;
      case "history":
        historyView();
        return;
      case "slot":
        setMode(v === "wl" ? "traffic" : "subscription");
        break;
      case "seats":
        setMode("devices");
        requestAnimationFrame(() =>
          el(".payment")?.scrollIntoView({ block: "start" }),
        );
        break;
      case "renew":
      case "traffic":
        setMode(a === "traffic" ? "traffic" : "subscription");
        requestAnimationFrame(() =>
          el(".payment")?.scrollIntoView({ block: "nearest" }),
        );
        break;
      case "pick":
        idx = Number(v);
        qty = Math.min(qty, available());
        break;
      case "minus":
        qty = Math.max(kind === "devices" ? 1 : 0, qty - 1);
        break;
      case "plus":
        qty = Math.min(available(), qty + 1);
        break;
      case "quote":
        await preview();
        return;
      case "trial":
        await api("trial");
        await load();
        if (!data.Gift) historyView();
        return;
      case "invoice": {
        if (!order) return;
        request = order.Request;
        remember("sessionStorage", requestKey, request);
        let b;
        try {
          b = await api("invoice", { Selection: order });
        } catch (e) {
          // The provider may have accepted an invoice before a network error.
          if (data && screen === "quote" && e.message) {
            try {
              await load();
              if (data.Orders.some(pending)) {
                close();
                if (!data.Gift) historyView();
                return;
              }
            } catch {}
          }
          throw e;
        }
        remember("localStorage", requestKey, request);
        remember("localStorage", "method-" + order.Kind, order.Provider);
        order = null;
        close();
        // Keep the cabinet usable when Telegram intercepts the external link.
        if (b.URL) {
          show(
            "Счёт готов",
            href(b.URL, "Перейти к оплате", "primary") +
              btn("refresh", "Проверить оплату", "soft"),
            "cashier",
          );
          location.assign(b.URL);
        }
        await load();
        return;
      }
      case "connect": {
        let links = "";
        try {
          links += href(widgets.incy(k.URL), "Добавить в INCY", "primary");
        } catch {}
        try {
          links += href(widgets.happ(k.URL, "v4", true), "Добавить в Happ");
        } catch {}
        show(
          k.Name,
          links +
            btn("copy", "Скопировать ссылку", "link", "copy") +
            btn("qr", "QR-код", "link", "qr-code"),
        );
        return;
      }
      case "copy":
        try {
          await navigator.clipboard.writeText(k.URL);
          hint("Ссылка скопирована");
        } catch {
          show("Ссылка", `<input readonly value="${esc(k.URL)}">`);
        }
        return;
      case "qr":
        show(
          k.Name,
          '<div class="qrcode">' +
            widgets.qr(k.URL, { border: 4, ecc: "M", blackColor: "#142d50" }) +
            "</div><p>QR даёт доступ к этому ключу. Не пересылайте его посторонним.</p>",
        );
        return;
      case "devices": {
        devices = await api("devices", { Slot: slot });
        show(
          k.Name,
          `<p>Устройства · ${devices.Devices.length} из ${k.Devices || "∞"}</p>` +
            devices.Devices.map(
              (d, i) =>
                `<div class="row"><div>${esc(d.Name)}</div>${data.Guest ? "" : btn("remove:" + i, "Удалить", "link")}</div>`,
            ).join("") +
            (devices.Devices.length
              ? ""
              : "<p>Пока нет подключённых устройств.</p>") +
            (data.Guest
              ? "<p>Удалить устройство или заменить ссылку можно в боте, в разделе «Моя подписка».</p>" +
                (branding.bot
                  ? href(
                      "https://t.me/" + encodeURIComponent(branding.bot),
                      "Открыть бота",
                      "soft",
                    )
                  : "")
              : btn("reissue", "Заменить ссылку и ключ", "soft")),
        );
        return;
      }
      case "remove":
        show(
          "Отключить устройство?",
          `<p>${esc(devices.Devices[Number(v)].Name)} · ${esc(k.Name)}. Если ссылка сохранена, устройство может зарегистрироваться снова.</p>` +
            btn("deleteDevice:" + v, "Подтвердить удаление", "primary"),
        );
        return;
      case "reissue":
        show(
          "Заменить ключ?",
          `<p>Старый ключ «${esc(k.Name)}» и ссылка перестанут работать. На устройствах понадобится новое подключение.</p>` +
            btn("revoke", "Заменить", "primary"),
        );
        return;
      case "revoke":
      case "deleteDevice":
        await api(a, {
          Slot: slot,
          Current: devices.Current,
          Device: a === "deleteDevice" ? devices.Devices[Number(v)].Token : "",
        });
        close();
        await load();
        hint("Готово");
        return;
    }
    view();
  }
  async function run(fn) {
    if (busy) return;
    busy = true;
    document.body.setAttribute("aria-busy", "true");
    try {
      await fn();
    } catch (err) {
      if (err.message)
        hint(
          err instanceof TypeError
            ? "Не удалось связаться с сервером. Проверьте раздел «Платежи» перед повтором."
            : err.message,
        );
    } finally {
      busy = false;
      document.body.removeAttribute("aria-busy");
    }
  }
  document.addEventListener("input", (e) => {
    if (e.target.name === "promo") promo = e.target.value;
    if (e.target.id === "method") method = e.target.value;
  });
  document.addEventListener("click", (e) => {
    const b = e.target.closest("[data-a]");
    if (b) run(() => handle(b.dataset.a));
  });
  dlg.addEventListener("cancel", (e) => {
    e.preventDefault();
    if (!busy) close();
  });
  document.addEventListener("submit", (e) => {
    e.preventDefault();
    const form = e.target;
    if (form.id === "partner-code")
      run(async () =>
        partnerView(
          await api("promoAdd", {
            Code: form.elements.code.value.trim(),
            Percent: Number(form.elements.percent.value),
          }),
        ),
      );
    if (form.dataset.withdraw)
      run(async () =>
        partnerView(
          await api("withdraw", {
            Currency: form.dataset.withdraw,
            Amount: Number(form.dataset.amount),
            Contact: form.elements.contact.value.trim(),
            Request: crypto.randomUUID().replaceAll("-", ""),
          }),
        ),
      );
    if (e.target.id === "login")
      run(async () => {
        await api("login", { Code: e.target.elements.code.value });
        e.target.reset();
        await load();
      });
  });
  function clear() {
    generation++;
    data = null;
    order = null;
    devices = null;
    close();
    el("#actions").innerHTML = "";
    root.replaceChildren();
    clearTimeout(pollTimer);
  }
  window.addEventListener("pagehide", clear);
  window.addEventListener("pageshow", (e) => {
    if (e.persisted) location.reload();
  });
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden && data && !busy && data.Orders.some(pending))
      run(() => load(true));
  });
  if (el("#mark") && el("link[rel=icon]").href.startsWith("data:")) {
    const cv = document.createElement("canvas");
    cv.width = cv.height = 64;
    const c = cv.getContext("2d");
    c.fillStyle = getComputedStyle(document.body).getPropertyValue("--blue");
    c.fillRect(0, 0, 64, 64);
    c.fillStyle = "white";
    c.font = "bold 44px sans-serif";
    c.textAlign = "center";
    c.fillText(el("#mark").textContent, 32, 49);
    el("link[rel=icon]").href = cv.toDataURL();
  }
  run(async () => {
    try {
      await load();
    } catch (e) {
      if (e.message) {
        root.innerHTML =
          hero("Не удалось загрузить данные") +
          `<div class="compact"><p>${esc(e.message)}</p><a class="soft" href="/">Открыть свой кабинет</a></div>` +
          `<div class="compact">${btn("refresh", "Повторить", "soft")}</div>`;
        throw e;
      }
    }
  });
})();
