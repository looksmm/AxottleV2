"use strict";
const { chromium } = require("playwright");
const assert = require("node:assert/strict");

(async () => {
  const b = await chromium.launch();
  try {
    const p = await b.newPage({ viewport: { width: 390, height: 844 } });
    p.setDefaultTimeout(5000);
    const errors = [];
    p.on("pageerror", (e) => errors.push(e.message));
    const host = "https://cabinet.example";
    const payment = "https://pay.example/invoice";
    const future = new Date(Date.now() + 86400000).toISOString();
    const state = {
      Revision: 1, ExtraSeats: 0, Keys: [], Orders: [],
      Trial: { Days: 3, Devices: 1, GB: 7, Extra: true, ExtraGB: 2 },
      Site: {
        Plans: [{ Name: "Семейный", ID: "family", Devices: 5, Days: 30, Price: "500 ₽" }],
        Methods: [{ ID: "cardlink", Name: "Cardlink" }, { ID: "cryptobot", Name: "CryptoBot" }],
      },
      Options: {
        SeatPrice: 10000, MaxDevices: 15,
        Methods: { devices: ["cryptobot"], subscription: ["cardlink"] },
      },
    };
    const calls = [];
    let blocked = false;
    const started = Promise.withResolvers(), release = Promise.withResolvers();
    await p.addInitScript(() => {
      Object.defineProperty(navigator, "clipboard", {
        value: { writeText: async () => { throw new DOMException("Denied"); } },
      });
      const timeout = window.setTimeout;
      window.setTimeout = (fn, delay, ...args) =>
        delay === 8000 ? (window.pollNow = fn, 0) : timeout(fn, delay, ...args);
    });
    await p.route("**/*", async r => {
      const req = r.request();
      // WebView consumes the link without replacing the current document.
      if (req.url() === payment) return r.fulfill({ status: 204 });
      if (!req.url().startsWith(host + "/")) {
        errors.push("unexpected request");
        return r.abort();
      }
      if (req.method() === "GET") {
        const response = await r.fetch({ url: process.argv[2] + req.url().slice(host.length) });
        return r.fulfill({ response });
      }
      const { Action, Selection } = req.postDataJSON();
      calls.push(Action);
      switch (Action) {
        case "state":
          if (blocked) {
            started.resolve();
            await release.promise;
          }
          return r.fulfill({ json: state });
        case "refresh":
          return r.fulfill({ json: state });
        case "poll":
          return r.fulfill({ json: state.Orders });
        case "share":
          return r.fulfill({ json: { URL: host + "/#gift=demo" } });
        case "quote":
          assert.equal(Selection.Provider, "cardlink");
          assert.equal(Selection.Seats, 0);
          return r.fulfill({ json: { Amount: 50000, Gross: 50000, Until: future } });
        case "invoice":
          state.Orders = [{ ID: "guest1", Status: "invoiced", URL: payment, Expires: future, Currency: "RUB", Amount: 50000 }];
          return r.fulfill({ json: { Order: "original1", URL: payment } });
        default:
          errors.push(Action);
          return r.abort();
      }
    });
    const click = a => p.locator('[data-a="' + a + '"]').first().click();
    const text = s => p.getByText(s, { exact: false }).first().waitFor();
    await p.goto(host + "/");
    await text("Основной ключ 7 ГБ");
    await text("Второй ключ 2 ГБ");
    delete state.Trial;
    state.HasExtra = true;
    state.Keys = [
      { Slot: "main", Name: "Основной", Status: "ACTIVE", Until: future, Devices: 3, URL: host + "/main" },
      { Slot: "wl", Status: "EXPIRED", Until: "2020-01-01", Devices: 0, URL: host + "/wl" },
    ];
    await click("refresh");
    await click("seats");
    assert.equal(await p.locator("#method").inputValue(), "cryptobot");
    await click("renew");
    assert.equal(await p.locator("[data-a=plus]").count(), 0);
    await click("share");
    await click("copyGift");
    await text("Скопируйте выделенную ссылку вручную");
    assert(await p.locator("#fund-url").evaluate(el => el.selectionStart === 0 && el.selectionEnd === el.value.length));
    await click("close");
    state.Keys[0].Devices = 15;
    state.ExtraSeats = 12;
    await click("refresh");
    await text("Устройств на ключ · 15");
    await text("Купленные места сохранятся");
    await click("quote");
    await text("устройств на ключ 15");
    await click("invoice");
    await p.waitForFunction(() => window.pollNow && !document.body.hasAttribute("aria-busy"));
    await text("Счёт готов");
    assert.equal(await p.locator("dialog a").getAttribute("href"), payment);
    await p.locator("dialog [data-a=refresh]").click();
    await p.waitForSelector("body:not([aria-busy]) dialog[open]");
    state.Orders = [{ ...state.Orders[0], Status: "delivered", URL: "" }];
    blocked = true;
    await p.evaluate(() => { void window.pollNow(); });
    await started.promise;
    const count = calls.length;
    await p.locator("dialog [data-a=refresh]").evaluate(el => el.click());
    assert.equal(await p.locator("body").getAttribute("aria-busy"), "true");
    release.resolve();
    await p.locator("dialog").waitFor({ state: "hidden" });
    await text("Подписка обновлена");
    assert.equal(calls.length, count);
    assert.deepEqual(errors, []);
  } finally {
    await b.close();
  }
})().catch(err => { console.error(err); process.exitCode = 1; });
