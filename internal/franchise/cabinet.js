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
    ["invoiced", "creating", "review", "verify", "paid"].includes(b.Status);
  const states = {
    invoiced: "Ожидает оплаты",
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
  let data = null,
    slot = sessionStorage.getItem("selected-key") || "main",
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
    method = "";
  const current = () => data.Keys.find((k) => k.Slot === slot);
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
    const res = await fetch("/account.html", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      cache: "no-store",
      body: JSON.stringify({ Action, ...body }),
      signal: AbortSignal.timeout(32000),
    });
    if (gen !== generation) throw new Error("Вход изменился.");
    const v = await res.json().catch(() => null);
    if (res.status === 401 && Action !== "login") {
      signedOut();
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
  function setMode(k) {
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
      list.find((m) => m.ID === localStorage.getItem("method-" + kind))?.ID ||
      list[0]?.ID ||
      "";
  }
  function keyPanel(k) {
    const tabs =
      data.Keys.length > 1
        ? `<nav class="tabs">${data.Keys.map((t) => btn("slot:" + t.Slot, esc(t.Name), t.Slot === slot ? "on" : "", t.Slot === "main" ? "earth" : "radio", "", `aria-pressed="${t.Slot === slot}"`)).join("")}</nav>`
        : `<h2>${esc(k.Name)} · ${esc(data.Tariff)}</h2>`;
    const left = Math.max(0, k.Limit - k.Used);
    const quota = !k.Limit
      ? `<div class="quota"><span>Трафик</span><b>${icon("infinity", 25)} Безлимит</b></div>`
      : k.Used == null
        ? `<div class="quota">Лимит ${gb(k.Limit)} ГБ</div>`
        : `<div class="quota"><span>Осталось</span><b>${gb(left)} <small>из ${gb(k.Limit)} ГБ</small></b></div><div class="meter"><div style="width:${Math.min(100, (100 * left) / k.Limit)}%"></div></div>`;
    const tools = active(k)
      ? `<div class="addr">${btn("copy", "<span>" + esc(k.URL.slice(8)) + "</span>", "url", "link", "copy", 'aria-label="Скопировать ссылку"')}${btn("qr", "", "qr", "qr-code", "", 'aria-label="Показать QR-код"')}</div>${btn("connect", "Добавить в приложение", "soft", "plus")}`
      : "";
    return `<section class="key card">${tabs}${quota}${tools}<div class="dev">${icon("monitor-smartphone")}${btn("devices", "Устройства", "link")}<b>${k.Devices ? "до " + k.Devices : "без лимита"}</b>${active(main()) && (data.Site.Methods || []).some((m) => enabled("devices", m.ID)) && data.Options.SeatPrice && data.Keys.every((x) => x.Devices > 0 && x.Devices < data.Options.MaxDevices) ? btn("seats", "Добавить", "link", "plus") : ""}</div></section>`;
  }
  function form() {
    if (!methods().some((m) => m.ID === method))
      method = methods()[0]?.ID || "";
    const open = data.Orders.find(pending);
    if (open)
      return `<h2>${esc(open.Name)}</h2><p>${esc(states[open.Status])}</p>${btn("history", "Открыть платежи", "primary")}`;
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
        ? "Купить трафик"
        : "Добавить устройства";
    const back = !plans ? btn("renew", "К тарифам", "link") : "";
    if (main()?.Status === "DISABLED")
      return "<h2>Доступ приостановлен</h2><p>Обратитесь в поддержку.</p>";
    if (!methods().length || (!item && kind !== "devices"))
      return (
        trial +
        "<p>Для этой покупки пока нет доступных способов оплаты.</p>" +
        back
      );
    let html = trial + `<div class="head"><h2>${title}</h2>${back}</div>`;
    if (plans || packs) {
      html += `<div class="pick">${options()
        .map((p, i) =>
          btn(
            "pick:" + i,
            `<b>${plans ? esc(p.Name) : p.GB + " ГБ"}</b><span>${plans ? p.Days + " дн. · " + esc(p.Price) : money(p.Kopecks)}</span>`,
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
      html += `<p>${esc(current().Name)} · +${item.GB} ГБ. Срок и лимит устройств сохранятся.</p>`;
    if (!packs && available() && canAdd()) {
      html += `<div class="row"><div><b>Доп. места</b><p>${money(data.Options.SeatPrice)} за место</p></div><div class="steps">${btn("minus", "", "", "minus", "", `aria-label="Уменьшить" ${qty <= (plans ? 0 : 1) ? "disabled" : ""}`)}<b>${qty}</b>${btn("plus", "", "", "plus", "", `aria-label="Увеличить" ${qty >= available() ? "disabled" : ""}`)}</div></div>`;
      if (qty)
        html += `<small>+${qty} на каждый включённый ключ за ${money(qty * data.Options.SeatPrice)}. Докупленные места сохраняются при продлении.</small>`;
    }
    if (data.Site.Promos && (plans || data.Options.DiscountExtras))
      html += `<label>Промокод<input name="promo" maxlength="100" value="${esc(promo)}" placeholder="Если есть"></label>`;
    return (
      html +
      `<div class="rule"></div><label>Способ оплаты<select id="method">${methods()
        .map(
          (m) =>
            `<option value="${esc(m.ID)}" ${m.ID === method ? "selected" : ""}>${esc(m.Name)}</option>`,
        )
        .join(
          "",
        )}</select></label>${btn("quote", "Проверить заказ", "primary", "", "arrow-right")}`
    );
  }
  function view() {
    if (!data) return;
    const k = current();
    el("#actions").innerHTML =
      help() +
      btn(
        "profile",
        "",
        "assist account",
        "user-round",
        "",
        'aria-label="Профиль"',
      );
    const text = k
      ? k.Status === "DISABLED"
        ? "Доступ приостановлен"
        : k.Status === "LIMITED"
          ? "Трафик исчерпан"
          : (active(k) ? "Активна до " : "Истекла ") + date(k.Until)
      : "Первое подключение";
    root.innerHTML =
      hero(branding.title, text, !k || (active(k) && k.Status === "ACTIVE")) +
      `<div class="${k ? "grid" : "compact"}">${k ? keyPanel(k) : ""}<section class="payment card">${form()}</section></div><footer>${btn("refresh", "Обновить", "link")}${btn("history", "Платежи", "link", "receipt-text")}</footer>`;
  }

  function historyView() {
    show(
      "Платежи",
      btn("refresh", "Обновить", "link") +
        data.Orders.map(
          (b) =>
            `<div class="bill"><div class="line"><strong>${esc(b.Name)}</strong><b>${b.Currency === "TRIAL" ? "Бесплатно" : b.Currency === "RUB" ? money(b.Amount) : b.Amount + " ★"}</b></div><small>${date(b.Created)} · ${esc(b.Provider || "")} · № ${esc(b.ID.slice(-8))}</small><div>${esc(states[b.Status] || "Уточняем статус")}${b.Returned ? " · возвращено " + money(b.Returned) : ""}</div>${b.URL ? href(b.URL, "К оплате") : ""}${b.Status === "invoiced" && b.Expires ? `<small data-until="${esc(b.Expires)}"></small>` : ""}</div>`,
        ).join("") +
        (data.Orders.length ? "" : "<p>Здесь появятся ваши покупки.</p>"),
      "history",
    );
    tick();
  }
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
      if (!left) x.parentNode.querySelector("a")?.remove();
    });
  }
  setInterval(tick, 1000);
  async function load(touch = false) {
    const v = await api(touch ? "refresh" : "state");
    data = v;
    if (!current()) slot = data.Keys[0]?.Slot || "main";
    setMode(
      slot === "wl" && active(current()) && active(main()) && current().Limit
        ? "traffic"
        : "subscription",
    );
    view();
    if (screen === "history") historyView();
    schedule();
  }
  function schedule() {
    clearTimeout(pollTimer);
    if (!data?.Orders.some(pending)) return;
    pollTimer = setTimeout(async () => {
      if (document.hidden || busy) {
        schedule();
        return;
      }
      try {
        const orders = await api("poll");
        if (JSON.stringify(orders) !== JSON.stringify(data.Orders)) {
          const paid = orders.some(
            (v) =>
              v.Status === "delivered" &&
              data.Orders.find((x) => x.ID === v.ID && pending(x)),
          );
          await load();
          if (paid) hint("Готово. Подписка обновлена.");
        }
      } catch (e) {
        if (e.message) hint(e.message);
      }
      schedule();
    }, 8000);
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
        ? esc(p.Name) + " · " + p.Days + " дн."
        : kind === "traffic"
          ? esc(current().Name) + " · +" + q.GB + " ГБ"
          : "Места для устройств";
    show(
      "Проверьте заказ",
      `<b>${desc}</b>${kind === "subscription" ? '<p class="hint">' + esc(p.Description) + "</p><p>До " + date(result.Until) + " · устройств на ключ " + (p.Devices + qty + data.ExtraSeats) + "</p>" : ""}${qty ? "<p>Дополнительные места · " + qty + "</p>" : ""}<p>${esc(methods().find((m) => m.ID === method).Name)}</p>${result.Gross > result.Amount ? "<p>Скидка " + money(result.Gross - result.Amount) + "</p>" : ""}${btn("invoice", "Оплатить " + money(result.Amount), "primary")}`,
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
      case "refresh":
        await load(true);
        return;
      case "profile":
        show(
          "Мой кабинет",
          btn("history", "Платежи", "choice", "receipt-text") +
            btn("logout", "Выйти на этом устройстве", "soft") +
            btn("logoutAll", "Выйти везде", "link"),
        );
        return;
      case "logout":
      case "logoutAll":
        await api(a);
        signedOut();
        return;
      case "history":
        historyView();
        return;
      case "slot":
        slot = v;
        sessionStorage.setItem("selected-key", slot);
        setMode(
          v === "wl" && active(current()) && active(main()) && current().Limit
            ? "traffic"
            : "subscription",
        );
        break;
      case "seats":
        setMode("devices");
        break;
      case "renew":
        setMode("subscription");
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
        historyView();
        return;
      case "invoice": {
        if (!order) return;
        const b = await api("invoice", { Selection: order });
        localStorage.setItem("method-" + order.Kind, order.Provider);
        order = null;
        close();
        if (b.URL) {
          location.assign(b.URL);
          return;
        }
        await load();
        historyView();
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
                `<div class="row"><div>${esc(d.Name)}</div>${btn("remove:" + i, "Удалить", "link")}</div>`,
            ).join("") +
            btn("reissue", "Заменить ссылку и ключ", "soft"),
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
      run(() => load());
  });
  if (el("#mark")) {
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
          `<div class="compact">${btn("refresh", "Повторить", "soft")}${btn("logout", "Выйти", "link")}</div>`;
        throw e;
      }
    }
  });
})();
