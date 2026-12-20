// Run against the local compiled UI. All requests, including saves, are intercepted.
const { chromium } = require("playwright");
const fs = require("node:fs"),
  path = require("node:path"),
  assert = require("node:assert/strict");
const origin = "https://panel.example";
const root = path.resolve(__dirname, "../../internal/coreui/static");
const defaults = require("../../internal/franchise/defaults.json");
(async () => {
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage({
      locale: "ru-RU",
      viewport: { width: 1440, height: 1040 },
    });
    page.setDefaultTimeout(7500);
    const errors = [],
      sent = [];
    const template = {
      Text: "Не заменять",
      Buttons: [],
      Image: "",
      ImageVersion: "",
    };
    const Draft = {
      Name: "Пример",
      Domain: "bot.example",
      Node: "n1",
      Connection: "rw",
      Support: "",
      External: "test",
      Business: { Theme: "north", Accent: "", Partner: "", Rate: 0 },
      Screens: {
        new: { ...template, Image: "https://example.org/old.jpg" },
        active: template,
        expired: template,
        about: template,
        help: template,
      },
      Plans: [],
      Trial: null,
      Icons: {},
      Logo: "",
    };
    const item = {
      ID: "fr",
      Username: "example_bot",
      Revision: 9,
      Published: 5,
      Draft,
      Running: true,
      HasToken: true,
      Bound: true,
    };
    const base = {
      project: "p",
      canBill: true,
      items: [item],
      defaults,
      nodes: [],
      connections: [],
      zones: {},
      icons: {},
      catalog: { Internal: [], External: [] },
      summary: { Clients: 2, Active: 1, Merchants: [], Balances: [] },
      report: { Days: [] },
    };
    let published = 0,
      rejectPublish = false,
      saved,
      fail = false;
    page.on("pageerror", (e) => {
      errors.push(e.message);
      console.error(e.message.slice(0, 200));
    });
    await page.route("**/*", async (r) => {
      const req = r.request(),
        url = new URL(req.url());
      if (url.origin !== origin) return r.abort();
      const p = url.pathname;
      if (p.endsWith("/typography.css")) {
        const dir = path.resolve(__dirname, "../../internal/statuspage/web");
        const css = fs
          .readFileSync(path.join(dir, "horizon.css"), "utf8")
          .split("* {")[0]
          .replace(
            /url\(\.\/([a-z-]+\.woff2)\)/g,
            (_, name) =>
              "url(data:font/woff2;base64," +
              fs.readFileSync(path.join(dir, name)).toString("base64") +
              ")",
          );
        return r.fulfill({ contentType: "text/css", body: css });
      }
      if (p.startsWith("/api/v1/")) {
        if (p.endsWith("/auth/me"))
          return r.fulfill({
            json: {
              permissions: ["global.admin"],
              username: "Admin",
              id: "u",
              is_bootstrap_superuser: true,
            },
          });
        if (p.endsWith("/projects"))
          return r.fulfill({
            json: { projects: [{ id: "p", name: "Тестовый проект" }] },
          });
        if (p.endsWith("/banner")) {
          assert.equal(req.method(), "POST");
          assert.equal(url.searchParams.get("id"), "fr");
          assert.equal(url.searchParams.get("revision"), String(item.Revision));
          assert.equal(req.headers()["x-axottle-project"], "p");
          const bytes = req.postDataBuffer();
          const icon = req.headers()["content-type"] === "image/x-icon";
          if (icon)
            assert.equal(bytes.subarray(0, 6).toString("hex"), "000001000400");
          else assert.equal(bytes.readUInt16BE(0), 0xffd8);
          assert(bytes.length < 2097152);
          sent.push(bytes.length);
          if (fail)
            return r.fulfill({
              status: 409,
              json: { error: "Тестовая ошибка загрузки" },
            });
          return r.fulfill({
            json: {
              project: "p",
              url:
                "https://bot.example/banner-" +
                sent.length +
                (icon ? ".ico" : ".jpg"),
            },
          });
        }
        if (p.endsWith("/save")) {
          assert.equal(req.postDataJSON().Revision, item.Revision);
          saved = req.postDataJSON().Draft;
          item.Draft = saved;
          item.Revision++;
          return r.fulfill({
            json: { project: "p", item: { ...item, Draft: saved } },
          });
        }
        if (p.endsWith("/publish")) {
          assert.equal(req.postDataJSON().Revision, item.Revision);
          assert.equal(req.postDataJSON().ID, item.ID);
          if (rejectPublish)
            return r.fulfill({
              status: 422,
              json: { error: "Тестовый отказ публикации" },
            });
          item.Published = ++item.Revision;
          published++;
          return r.fulfill({ json: { project: "p", item } });
        }
        return r.fulfill({
          json: p.startsWith("/api/v1/franchises") ? base : {},
        });
      }
      const file = path.join(root, p === "/new/franchises" ? p + ".html" : p);
      if (
        file.startsWith(root + path.sep) &&
        fs.existsSync(file) &&
        fs.statSync(file).isFile()
      )
        return r.fulfill({ path: file });
      return r.fulfill({ status: 200, body: "", contentType: "text/css" });
    });
    const btn = (name) =>
      page.getByRole("button", { name, exact: true }).first();
    const preview = async (name) => {
      if (process.env.AXOTTLE_PREVIEW_DIR)
        await page.screenshot({
          path: process.env.AXOTTLE_PREVIEW_DIR + "/" + name + ".png",
          fullPage: true,
        });
      assert(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
      );
    };
    try {
      await page.goto(origin + "/new/franchises");
      await btn("Пример").click();
      await btn("Оформление").click();
      const save = () => btn("Сохранить черновик");
      await page.waitForFunction(() => {
        const el = document.querySelector('[data-art="avatar"]');
        return el && el.getContext("2d").getImageData(30, 40, 1, 1).data[3] > 0;
      });
      assert.equal(await page.locator("[data-art]").count(), 12);
      assert.equal(
        await page.locator("a[href*='franchise-art.html']").count(),
        0,
      );
      assert(
        await page.evaluate(
          () =>
            document.fonts.check("800 116px Manrope", "Б") &&
            document.fonts.check("500 15px Onest", "Я"),
        ),
      );
      assert(
        (
          await page
            .locator('[data-art="avatar"]')
            .evaluate((el) => getComputedStyle(el).fontFamily)
        ).includes("Onest"),
      );
      await btn("Янтарь").click();
      await btn("Другой пейзаж").click();
      await page.getByLabel("Буква", { exact: true }).fill("Б");
      await btn("Telegram").click();
      await btn("Оформление").click();
      assert.equal(
        await page.getByLabel("Буква", { exact: true }).inputValue(),
        "Б",
      );
      await page.waitForFunction(
        () =>
          document
            .querySelector('[data-art="avatar"]')
            .getContext("2d")
            .getImageData(30, 40, 1, 1).data[3] > 0,
      );
      await btn("В Telegram").click();
      await page.locator('dialog[open] [aria-label="Закрыть"]').click();
      await preview("art-panel");
      await page.setViewportSize({ width: 375, height: 840 });
      await preview("art-mobile");
      await page.setViewportSize({ width: 320, height: 800 });
      await preview("art-small");
      await page.setViewportSize({ width: 1440, height: 1040 });
      const waiting = page.waitForEvent("download", { timeout: 30000 });
      await btn("Скачать комплект").click();
      const archive = await waiting;
      assert.equal(archive.suggestedFilename(), "bot-design.zip");
      const contents = fs.readFileSync(await archive.path());
      for (const name of [
        "favicon.ico",
        "avatar.jpeg",
        "style.json",
        "images/start.jpeg",
        "images/traffic.jpeg",
      ])
        assert(contents.includes(Buffer.from(name)));
      fail = true;
      await save().click();
      await page.getByText("Тестовая ошибка загрузки").waitFor();
      assert(!saved);
      fail = false;
      await save().click();
      await page
        .getByText("Черновик сохранён. Чтобы", { exact: false })
        .first()
        .waitFor();
      assert.equal(published, 0);
      assert(await save().isDisabled());
      assert.equal(saved.Business.Theme, "forma");
      assert.equal(saved.Business.BrandMark, "Б");
      assert.equal(saved.Business.ArtVariation, 1);
      assert.equal(saved.Screens.new.Image, Draft.Screens.new.Image);
      assert.equal(saved.Screens.active.Text, template.Text);
      assert.equal(saved.Screens.about.Image, saved.Screens.active.Image);
      assert.match(saved.Screens.account.Image, /bot\.example\/banner/);
      assert.equal(sent.length, 7);
      assert.equal(saved.BotAvatar, saved.Logo);
      assert.match(saved.BotAvatar, /\.jpg$/);
      assert.match(saved.Favicon, /\.ico$/);
      assert.equal(saved.Screens.active.ArtScene, "start");
      page.on("dialog", (d) => d.accept());
      const publish = () => btn("Опубликовать бота").click();
      await publish();
      await page
        .getByText("Все изменения опубликованы", { exact: false })
        .first()
        .waitFor();
      assert.equal(published, 1);
      assert.equal(sent.length, 7);
      await btn("Север").click();
      rejectPublish = true;
      await publish();
      await page
        .getByText("Тестовый отказ публикации", { exact: false })
        .first()
        .waitFor();
      assert.equal(published, 1);
      assert.equal(saved.Business.Theme, "north");
      assert(await save().isDisabled());
      rejectPublish = false;
      await publish();
      await page
        .getByText("Все изменения опубликованы", { exact: false })
        .first()
        .waitFor();
      assert.equal(published, 2);
      assert.equal(sent.length, 13);
      await btn("Снять выбор").click();
      await btn("Выбрать все экраны").waitFor();
      await btn("Выбрать все экраны").click();
      assert.equal(await btn("Выбрать все экраны").count(), 0);
      assert.deepEqual(errors, []);
      console.log(
        "Artwork previews, upload failure, deduplication, draft mapping and preservation OK.",
      );
    } catch (e) {
      console.log((await page.locator("body").innerText()).slice(-450));
      throw e;
    }
  } finally {
    await browser.close();
  }
})().catch((err) => {
  console.error(err.message.slice(0, 480));
  process.exitCode = 1;
});
