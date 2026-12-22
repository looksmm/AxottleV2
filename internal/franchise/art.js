import {
  markFonts,
  isMarkFont,
  loadMarkFonts,
  scenes,
  themes,
  canvas,
  renderAsset,
  landscape,
  blobOf,
  icoFile,
  save,
  zip,
  readLogo,
  asData,
} from "/assets/franchise/renderer.js?v=195";
const $ = (q) => document.querySelector(q);
const icon = (i) =>
  `<svg class="ic" aria-hidden="true"><use href="#i-${i}"/></svg>`;
for (const i of document.querySelectorAll("i[data-icon]"))
  i.outerHTML = icon(i.dataset.icon);
let state = {
  format: "axottle-style-1",
  brand: "Мой сервис",
  letter: "М",
  font: "",
  theme: "horizon",
  color: "#2568DE",
  variation: 0,
  logo: "",
};
let custom = null,
  backdrop,
  manual = false,
  available = [];
const family = () =>
  state.brand.replace(/[^\p{L}\p{N}-]+/gu, "-").slice(0, 40) || "bot";
const files = { avatar: "avatar.jpeg", icon: "favicon.ico", logo: "logo.png" };
const getCanvas = (k) => $("#" + k);
function say(message) {
  $("#notify").hidden = false;
  $("#notify").textContent = message;
  clearTimeout(say.t);
  say.t = setTimeout(() => ($("#notify").hidden = true), 3300);
}
function renderSamples() {
  $("#fontChoice").hidden = !!custom;
  if (custom) return;
  for (const button of document.querySelectorAll("[data-mark-font]")) {
    const font = button.dataset.markFont;
    button.setAttribute("aria-pressed", String(font === state.font));
    if (!button.disabled)
      renderAsset(
        button.querySelector("canvas"),
        "logo",
        { ...state, font },
        backdrop,
      );
  }
}
function render(newBG) {
  if (newBG || !backdrop)
    backdrop = landscape(themes[state.theme], state.variation);
  for (const key of Object.keys(files))
    renderAsset(getCanvas(key), key, state, backdrop, custom);
  $("#crumb").textContent = $("#name").textContent = state.brand || "Бот";
  for (const el of document.querySelectorAll("[data-theme]"))
    el.setAttribute(
      "aria-pressed",
      el.dataset.theme === state.theme ? "true" : "false",
    );
  $("#color").value = state.color;
  $("#code").value = state.color.toUpperCase();
  $("#remove").hidden = !custom;
  $("#initial").disabled = !!custom;
  $("#upload").hidden = !!custom;
  renderSamples();
}
function replaceLetter(v) {
  let next = (v
    .trim()
    .toUpperCase()
    .match(/[\p{L}\p{N}]/u) || ["H"])[0];
  state.letter = next;
  $("#initial").value = next;
  for (const k of ["start", "avatar", "icon", "logo"])
    renderAsset(getCanvas(k), k, state, backdrop, custom);
  renderSamples();
}
function getPreview(key) {
  const box = $("#large");
  box.replaceChildren();
  let orig = getCanvas(key);
  let out = canvas(orig.width, orig.height);
  out.getContext("2d").drawImage(orig, 0, 0);
  box.append(out);
  $("#modalTitle").textContent = scenes.find((s) => s[0] === key)[1];
  $("#modal").style.width = "min(92vw,940px)";
  $("#modal").showModal();
}
function telegram() {
  let b = $("#large");
  b.replaceChildren();
  let box = document.createElement("div");
  box.style =
    "color:white;border-radius:15px;overflow:hidden;padding-bottom:14px;background:#0f1822;font:15px/1.4 Onest,sans-serif;";
  box.innerHTML = `<div style="padding:10px 14px;background:#1d2b3a;display:flex;align-items:center;gap:12px"><img style="width:39px;border-radius:50%" src="${$("#avatar").toDataURL()}"><div><strong style="display:block;overflow-wrap:anywhere"></strong><small style="color:#acbdcd">бот</small></div></div><div style="margin:12px 14px 5px;background:#203143;border-radius:14px;overflow:hidden"><img style="width:100%;display:block" src="${$("#start").toDataURL()}"><div style="padding:12px 14px"><b style="overflow-wrap:anywhere"></b><p style="margin-top:7px">Подписка активна до 19.01.2027<br>Устройства · 2 из 3</p></div></div>`;
  box.querySelector("strong").textContent = box.querySelector("b").textContent =
    state.brand;
  [
    "Моя подписка",
    "Продлить подписку",
    "Пригласить друзей",
    "Поддержка",
  ].forEach((t, i) => {
    let d = document.createElement("div");
    d.style =
      "display:flex;align-items:center;justify-content:center;gap:8px;font-size:14px;font-weight:550;padding:10px;margin:4px 14px 0;border-radius:8px;background:" +
      ([state.color, "#197657"][i] || "#263a4d");
    d.innerHTML =
      icon(["key-round", "calendar-plus", "gift", "headphones"][i]) + t;
    box.append(d);
  });
  b.append(box);
  $("#modalTitle").textContent = "Предпросмотр Telegram";
  $("#modal").style.width = "min(92vw,440px)";
  $("#modal").showModal();
}
function styleFile() {
  return new Blob([JSON.stringify(state, null, 2)], {
    type: "application/json",
  });
}
const output = async (k) =>
  k === "icon"
    ? icoFile($("#icon"))
    : blobOf(getCanvas(k), k === "logo" ? "image/png" : "image/jpeg");
async function collect() {
  const preset = styleFile();
  const entries = await Promise.all(
    Object.entries(files).map(async ([k, name]) => [name, await output(k)]),
  );
  entries.push(["style.json", preset]);
  return zip(entries);
}
async function restore(f) {
  if (f.size > 8000000) throw Error();
  let a = JSON.parse(await f.text());
  if (
    a.format !== "axottle-style-1" ||
    typeof a.brand !== "string" ||
    a.brand.length > 48 ||
    typeof a.letter !== "string" ||
    (a.font !== undefined && !isMarkFont(a.font)) ||
    !/^[\p{L}\p{N}]$/u.test(a.letter) ||
    !Object.hasOwn(themes, a.theme) ||
    typeof a.color !== "string" ||
    !/^#[0-9a-f]{6}$/i.test(a.color) ||
    !Number.isInteger(a.variation) ||
    a.variation < 0 ||
    a.variation >= 10000 ||
    typeof a.logo !== "string"
  )
    throw Error();
  a.font ??= "";
  if (!available.includes(a.font)) {
    say("Шрифт значка не загрузился. Обновите страницу.");
    return;
  }
  const next = a.logo ? await readLogo(a.logo) : null;
  state = Object.fromEntries(Object.keys(state).map((k) => [k, a[k]]));
  custom = next;
  $("#brand").value = a.brand;
  $("#initial").value = a.letter;
  manual = true;
  render(true);
  say("Стиль загружен");
}
function setup() {
  for (const { id, family } of markFonts) {
    const button = document.createElement("button");
    button.type = "button";
    button.dataset.markFont = id;
    button.disabled = !available.includes(id);
    const sample = canvas(96, 96);
    sample.setAttribute("aria-hidden", "true");
    button.append(sample, id ? family : "Классика");
    button.onclick = () => {
      state.font = id;
      render(false);
    };
    $("#fonts").append(button);
  }
  for (const [k, t] of Object.entries(themes)) {
    let el = document.createElement("button");
    el.className = "theme";
    el.dataset.theme = k;
    el.style.setProperty("--dot", t.color);
    el.innerHTML = `<img alt=""><span><i></i>${t.name}</span>`;
    $("#themes").append(el);
  }
  for (const [k, title] of scenes) {
    files[k] = "images/" + k + ".jpeg";
    $("#gallery").insertAdjacentHTML(
      "beforeend",
      `<div class="tile"><button data-large="${k}" aria-label="Увеличить · ${title}"><canvas id="${k}" width="1920" height="1080"></canvas></button><div class="tilefoot">${title}<button class="quiet" data-save="${k}" aria-label="Скачать · ${title}">${icon("download")}</button></div></div>`,
    );
  }
  $("#close").onclick = () => $("#modal").close();
  $("#preview").onclick = telegram;
  $("#brand").oninput = (e) => {
    state.brand = e.target.value.trim();
    $("#crumb").textContent = $("#name").textContent = state.brand || "Бот";
    if (!manual) replaceLetter(state.brand);
  };
  $("#initial").oninput = (e) => {
    manual = !!e.target.value;
    if (manual) replaceLetter(e.target.value);
  };
  $("#initial").onblur = (e) => {
    if (!e.target.value) replaceLetter(state.brand);
  };
  $("#remove").onclick = () => {
    custom = null;
    state.logo = "";
    render(false);
  };
  $("#file").onchange = async (e) => {
    const f = e.target.files[0];
    if (!f) return;
    try {
      if (f.size > 8000000 || f.type !== "image/png") throw Error();
      custom = await readLogo(await asData(f));
      state.logo = custom.toDataURL();
      render(false);
    } catch {
      say("Выберите PNG до 8 МБ и 5 000 пикселей по каждой стороне");
    } finally {
      e.target.value = "";
    }
  };
  $("#load").onchange = async (e) => {
    let f = e.target.files[0];
    if (!f) return;
    try {
      await restore(f);
    } catch {
      say("Выберите файл стиля из генератора");
    } finally {
      e.target.value = "";
    }
  };
  $("#store").onclick = () => save(family() + "-style.json", styleFile());
  $("#shuffle").onclick = () => {
    state.variation = (state.variation + 1) % 10000;
    render(true);
  };
  $("#restore").onclick = () => {
    state.color = themes[state.theme].color;
    render(false);
  };
  $("#color").onchange = (e) => {
    state.color = e.target.value.toUpperCase();
    render(false);
  };
  $("#code").onchange = (e) => {
    if (/^#[0-9a-f]{6}$/i.test(e.target.value))
      state.color = e.target.value.toUpperCase();
    else say("Введите цвет в формате #2568DE");
    render(false);
  };
  $("#zip").onclick = async (e) => {
    let button = e.currentTarget,
      original = button.innerHTML;
    button.disabled = true;
    button.textContent = "Готовим архив…";
    let name = family();
    try {
      save(name + "-bot.zip", await collect());
    } catch {
      say("Не удалось создать архив");
    } finally {
      button.disabled = false;
      button.innerHTML = original;
    }
  };
  document.addEventListener("click", async (e) => {
    let btn = e.target.closest("button");
    if (!btn) return;
    let { theme, save: key, large } = btn.dataset;
    if (theme) {
      state.theme = theme;
      state.color = themes[theme].color;
      render(true);
    }
    if (large) getPreview(large);
    if (key) save(files[key].split("/").pop(), await output(key));
  });
}
async function init() {
  const [fonts] = await Promise.all([
    loadMarkFonts(),
    document.fonts.load("500 15px GS", "H Я"),
    document.fonts.load("500 15px Onest", "H Я"),
  ]);
  available = fonts;
  if (!available.includes(state.font)) throw Error();
  setup();
  render(true);
  const thumb = canvas(236, 106);
  for (const [k, t] of Object.entries(themes)) {
    let s = k === state.theme ? backdrop : landscape(t, 0);
    thumb.getContext("2d").drawImage(s, 0, 0, 236, 106);
    document.querySelector('[data-theme="' + k + '"] img').src =
      thumb.toDataURL("image/jpeg", 0.9);
    if (s !== backdrop) s.width = 1;
  }
  $("main").inert = false;
  document.documentElement.dataset.loaded = 1;
}
const initial = new URLSearchParams(location.hash.slice(1));
state.brand = (initial.get("brand") || "Мой сервис").trim().slice(0, 48);
state.letter = (state.brand.toUpperCase().match(/[\p{L}\p{N}]/u) || ["М"])[0];
if (/^[\p{L}\p{N}]$/u.test(initial.get("letter") || ""))
  state.letter = initial.get("letter");
if (isMarkFont(initial.get("font"))) state.font = initial.get("font");
if (/^\d{1,4}$/.test(initial.get("variation") || ""))
  state.variation = Number(initial.get("variation"));
state.theme = Object.hasOwn(themes, initial.get("theme"))
  ? initial.get("theme")
  : "horizon";
state.color = /^#[0-9a-f]{6}$/i.test(initial.get("color"))
  ? initial.get("color")
  : themes[state.theme].color;
$("#brand").value = state.brand;
$("#initial").value = state.letter;
init().catch(() => {
  say("Оформление не загрузилось. Обновите страницу.");
  clearTimeout(say.t);
});
