import { useEffect, useRef, useState } from "react";
import { Download, RefreshCw, RotateCcw, Upload, Eye, X } from "lucide-react";
import { Button } from "@/components/new/button";
import { Input } from "@/components/new/input";
import { Select } from "@/components/new/select";
import {
  scenes,
  themes,
  renderAsset,
  canvas,
  landscape,
  blobOf,
  save,
  icoFile,
  readLogo,
  asData,
  zip,
} from "@/components/new/franchise-art/renderer";
import { screenNames, type Config } from "./model";
import s from "./panel.module.css";
import a from "./artwork.module.css";

const defaults: Record<string, string> = {
  new: "start",
  active: "start",
  expired: "buy",
  account: "subscriptions",
  help: "support",
  about: "start",
};
const firstLetter = (v: string) =>
  v
    .trim()
    .toUpperCase()
    .match(/[\p{L}\p{N}]/u)?.[0] || "";
export type ArtDraft = {
  selected: Record<string, string>;
  custom: HTMLCanvasElement | null;
  avatar: boolean;
  changed: boolean;
};
export function artDraft(config: Config): ArtDraft {
  return {
    custom: null,
    avatar:
      !!config.BotAvatar ||
      (!config.Favicon &&
        (!config.Logo ||
          config.Logo.startsWith(
            "https://" + config.Domain + "/assets/franchise/banners/",
          ))),
    changed: false,
    selected: Object.fromEntries(
      Object.entries(defaults).map(([k, d]) => {
        const cur = config.Screens[k];
        return [
          k,
          cur?.Image
            ? scenes.find(([id]) => id === cur.ArtScene)?.[0] || ""
            : d,
        ];
      }),
    ),
  };
}
function style(c: Config) {
  const theme = c.Business.Theme || "horizon";
  return {
    theme,
    letter: c.Business.BrandMark || firstLetter(c.Name) || "A",
    color: c.Business.Accent || themes[theme].color,
    variation: c.Business.ArtVariation || 0,
  };
}
async function fonts() {
  const sheet = document.querySelector<HTMLLinkElement>(
    'link[href="/assets/franchise/typography.css"]',
  );
  if (sheet && !sheet.sheet)
    await new Promise<void>((resolve) => {
      const finish = () => {
        clearTimeout(timer);
        sheet.removeEventListener("load", finish);
        sheet.removeEventListener("error", finish);
        resolve();
      };
      const timer = setTimeout(finish, 6000);
      sheet.addEventListener("load", finish);
      sheet.addEventListener("error", finish);
    });
  const fonts = await Promise.all(
    ["800 116px Manrope", "500 15px Onest"].map((f) =>
      document.fonts.load(f, "H Я"),
    ),
  );
  if (fonts.some((f) => !f.length))
    throw Error("Шрифты оформления не загрузились. Повторите попытку.");
}
function surface(c: Config, d: ArtDraft, bg: HTMLCanvasElement, key: string) {
  const size =
    ({ avatar: 1080, icon: 512, logo: 1024 } as Record<string, number>)[key] ||
    0;
  const el = canvas(size || 1920, size || 1080);
  renderAsset(el, key, style(c), bg, d.custom);
  return el;
}
async function file(
  c: Config,
  d: ArtDraft,
  bg: HTMLCanvasElement,
  key: string,
) {
  const el = surface(c, d, bg, key);
  try {
    return await (key === "icon"
      ? icoFile(el)
      : blobOf(el, key === "logo" ? "image/png" : "image/jpeg"));
  } finally {
    el.width = 1;
  }
}
export async function materializeArt(
  config: Config,
  d: ArtDraft,
  upload: (f: Blob) => Promise<string>,
): Promise<Config> {
  if (!d.changed) return config;
  const targets = Object.entries(d.selected).filter(([, v]) => v);
  const Screens = { ...config.Screens };
  for (const k of Object.keys(defaults)) {
    if (!d.selected[k] && Screens[k]?.ArtScene)
      Screens[k] = { ...Screens[k], ArtScene: undefined };
  }
  await fonts();
  const { theme, variation } = style(config),
    bg = landscape(themes[theme], variation);
  const cache = new Map<string, string>();
  try {
    for (const [k, scene] of targets) {
      if (!cache.has(scene))
        cache.set(scene, await upload(await file(config, d, bg, scene)));
      const Image = cache.get(scene)!,
        prev = Screens[k];
      Screens[k] = {
        ...(prev || { Text: "", Buttons: [] }),
        Image,
        ArtScene: scene,
        ImageVersion:
          prev?.Image === Image ? prev.ImageVersion : String(Date.now()),
      };
    }
    const Logo = d.avatar
      ? await upload(await file(config, d, bg, "avatar"))
      : config.Logo;
    const Favicon = await upload(await file(config, d, bg, "icon"));
    return {
      ...config,
      Screens,
      Logo,
      Favicon,
      BotAvatar: d.avatar ? Logo : undefined,
    };
  } finally {
    bg.width = 1;
  }
}
type Props = {
  config: Config;
  ready: boolean;
  draft: ArtDraft;
  change: (config: Partial<Config>, draft: ArtDraft) => void;
  onWork: (v: boolean) => void;
};
export function Artwork({ config, ready, draft, change, onWork }: Props) {
  const { theme, letter, color, variation } = style(config);
  const { selected, custom, avatar } = draft;
  const [message, tell] = useState(""),
    [working, work] = useState(false),
    [rendered, drawn] = useState(false);
  const [caption, title] = useState(""),
    [preview, display] = useState(""),
    [loaded, redraw] = useState(0);
  const root = useRef<HTMLDivElement>(null),
    art = useRef<HTMLCanvasElement | null>(null),
    dialog = useRef<HTMLDialogElement>(null);
  const [initial, edit] = useState(letter);
  useEffect(() => edit(letter), [letter]);
  const [hex, setHex] = useState(color);
  useEffect(() => setHex(color), [color]);
  const count = Object.values(selected).filter(Boolean).length;
  function patch(
    b: Partial<Config["Business"]>,
    p: Partial<ArtDraft> = {},
    name?: string,
  ) {
    tell("");
    change(
      {
        Business: { ...config.Business, ...b },
        ...(name !== undefined ? { Name: name } : {}),
      },
      { ...draft, ...p, changed: ready },
    );
  }
  useEffect(() => {
    drawn(false);
    let disposed = false;
    const frame = requestAnimationFrame(async () => {
      try {
        await fonts();
        if (disposed) return;
        const bg = landscape(themes[theme], variation);
        art.current = bg;
        redraw((n) => n + 1);
      } catch {
        if (!disposed)
          tell(
            "Не удалось загрузить шрифты. Проверьте соединение и откройте вкладку ещё раз.",
          );
      }
    });
    return () => {
      disposed = true;
      cancelAnimationFrame(frame);
      if (art.current) art.current.width = 1;
      art.current = null;
    };
  }, [theme, variation]);
  useEffect(() => {
    const bg = art.current;
    if (!bg) return;
    root.current
      ?.querySelectorAll<HTMLCanvasElement>("canvas[data-art]")
      .forEach((el) =>
        renderAsset(el, el.dataset.art!, { letter, color }, bg, custom),
      );
    drawn(true);
  }, [loaded, custom, letter, color]);
  useEffect(() => {
    const cards = Array.from(
      root.current?.querySelectorAll<HTMLCanvasElement>("canvas[data-theme]") ||
        [],
    );
    let id = 0;
    function draw() {
      const el = cards.shift();
      if (!el) return;
      const bg = landscape(themes[el.dataset.theme!], 0);
      el.getContext("2d")?.drawImage(bg, 0, 0, el.width, el.height);
      bg.width = 1;
      id = requestAnimationFrame(draw);
    }
    id = requestAnimationFrame(draw);
    return () => cancelAnimationFrame(id);
  }, []);
  async function run(fn: () => Promise<void>) {
    if (working) return;
    tell("");
    work(true);
    onWork(true);
    try {
      await fn();
    } catch (err) {
      tell(
        err instanceof Error && err.message
          ? err.message
          : "Проверьте формат и размер файла.",
      );
    } finally {
      work(false);
      onWork(false);
    }
  }
  function background() {
    if (!art.current) throw Error("Дождитесь загрузки предпросмотра.");
    return art.current;
  }
  function output(k: string) {
    return file(config, draft, background(), k);
  }
  function styleFile() {
    return new Blob(
      [
        JSON.stringify({
          format: "axottle-style-1",
          brand: config.Name.slice(0, 48),
          theme,
          letter,
          color,
          variation,
          logo: custom?.toDataURL() || "",
        }),
      ],
      { type: "application/json" },
    );
  }
  async function download() {
    const data: [string, Blob][] = [];
    for (const [k, name] of [
      ["icon", "favicon.ico"],
      ["avatar", "avatar.jpeg"],
      ["logo", "logo.png"],
      ...scenes.map(([id]) => [id, "images/" + id + ".jpeg"]),
    ])
      data.push([name, await output(k)]);
    data.push(["style.json", styleFile()]);
    save("bot-design.zip", await zip(data));
  }
  async function restore(f: File) {
    if (f.size > 8000000) throw Error("Файл стиля больше 8 МБ.");
    let v: Record<string, unknown>;
    try {
      v = JSON.parse(await f.text());
    } catch {
      throw Error("Нужен файл style.json из комплекта оформления.");
    }
    if (
      !v ||
      v.format !== "axottle-style-1" ||
      typeof v.theme !== "string" ||
      !Object.hasOwn(themes, v.theme) ||
      typeof v.letter !== "string" ||
      !/^[\p{L}\p{N}]$/u.test(v.letter) ||
      typeof v.color !== "string" ||
      !/^#[0-9a-f]{6}$/i.test(v.color) ||
      typeof v.variation !== "number" ||
      !Number.isInteger(v.variation) ||
      v.variation < 0 ||
      v.variation >= 10000 ||
      typeof v.logo !== "string"
    )
      throw Error("Нужен файл style.json из комплекта оформления.");
    const custom = v.logo ? await readLogo(v.logo) : null;
    patch(
      {
        Theme: v.theme,
        Accent: v.color,
        ArtVariation: v.variation,
        BrandMark: v.letter,
      },
      { custom },
    );
    tell("Стиль загружен. Название франшизы сохранено.");
  }
  function uploadInput(type: "png" | "json") {
    const text = type === "png" ? "Свой логотип · PNG" : "Импорт стиля";
    return (
      <label className={a.picker}>
        <Upload size={16} />
        {text}
        <input
          type="file"
          accept={type === "png" ? "image/png" : ".json"}
          aria-label={text}
          disabled={working}
          onChange={(e) => {
            const f = e.target.files?.[0];
            e.target.value = "";
            if (!f) return;
            void run(async () => {
              if (type === "json") return restore(f);
              if (f.size > 8000000) throw Error("Логотип больше 8 МБ.");
              patch({}, { custom: await readLogo(await asData(f)) });
            });
          }}
        />
      </label>
    );
  }
  function open(key: string, name: string) {
    title(name);
    display(
      surface(config, draft, background(), key).toDataURL("image/jpeg", 0.92),
    );
    dialog.current?.showModal();
  }
  const link = (key: string, name: string, ext: string) => (
    <button
      type="button"
      className={a.link}
      disabled={!rendered || working}
      aria-label={"Скачать · " + name}
      onClick={() => run(async () => save(key + "." + ext, await output(key)))}
    >
      {key === "avatar" ? "Скачать аватар" : null}
      <Download size={16} />
    </button>
  );
  const tg = caption === "В Telegram";
  return (
    <div ref={root} className={a.design}>
      <div className={s.spread}>
        <div>
          <h2>Оформление бота</h2>
          <p>Одна тема для сайта, аватара и сообщений в Telegram.</p>
        </div>
        <div className={s.row}>
          <Button
            variant="outline"
            leftIcon={<RefreshCw size={16} />}
            disabled={working}
            onClick={() => patch({ ArtVariation: (variation + 1) % 10000 })}
          >
            Другой пейзаж
          </Button>
          <Button
            variant="outline"
            leftIcon={<Download size={16} />}
            disabled={!rendered || working}
            onClick={() => run(download)}
          >
            {working ? "Готовим файлы…" : "Скачать комплект"}
          </Button>
        </div>
      </div>
      {ready && count === 0 && (
        <div className={s.note}>
          <div className={s.spread}>
            <span>
              Баннеры в боте сохранятся. Выберите экраны ниже или обновите все
              шесть.
            </span>
            <Button
              variant="outline"
              size="sm"
              onClick={() => patch({}, { selected: { ...defaults } })}
            >
              Выбрать все экраны
            </Button>
          </div>
        </div>
      )}
      {message && (
        <div className={s.note} role="status">
          {message}
        </div>
      )}
      <div className={a.layout}>
        <section className={s.card}>
          <div className={a.identity}>
            <canvas
              width="420"
              height="420"
              data-art="avatar"
              aria-label="Аватар бота"
            />
            <div>
              <h3>{config.Name || "Мой сервис"}</h3>
              <small>бот</small>
              {link("avatar", "Аватар", "jpeg")}
            </div>
          </div>
          <div className={a.inputs}>
            <label>
              Название
              <Input
                value={config.Name}
                maxLength={48}
                onChange={(e) => patch({}, {}, e.target.value)}
              />
            </label>
            <label>
              Буква
              <Input
                value={initial}
                disabled={!!custom}
                maxLength={2}
                onChange={(e) => {
                  const v = firstLetter(e.target.value);
                  edit(v);
                  if (v) patch({ BrandMark: v });
                }}
                onBlur={() => edit(letter)}
              />
            </label>
          </div>
          {custom ? (
            <Button
              variant="outline"
              onClick={() => patch({}, { custom: null })}
            >
              Убрать логотип
            </Button>
          ) : (
            uploadInput("png")
          )}
          <h3 className={a.divider}>Тема подписки</h3>
          <div className={a.variants}>
            {Object.entries(themes).map(([id, t]) => (
              <button
                type="button"
                key={id}
                aria-pressed={id === theme}
                onClick={() => patch({ Theme: id, Accent: t.color })}
              >
                <canvas data-theme={id} width={236} height={106} />
                <span>
                  <i style={{ background: t.color }} />
                  {t.name}
                </span>
              </button>
            ))}
          </div>
          <div>
            <small>Цвет значка</small>
            <div className={a.color}>
              <input
                type="color"
                aria-label="Цвет значка"
                value={color}
                onChange={(e) => patch({ Accent: e.target.value })}
              />
              <input
                aria-label="Код цвета"
                maxLength={7}
                value={hex}
                onBlur={() => setHex(color)}
                onChange={(e) => {
                  const v = e.target.value;
                  setHex(v);
                  if (/^#[0-9a-f]{6}$/i.test(v)) patch({ Accent: v });
                }}
              />
              <button
                type="button"
                aria-label="Цвет темы"
                onClick={() => patch({ Accent: themes[theme].color })}
              >
                <RotateCcw size={16} />
              </button>
            </div>
          </div>
          <label className={s.check}>
            <input
              type="checkbox"
              checked={avatar}
              disabled={!ready}
              onChange={(e) => patch({}, { avatar: e.target.checked })}
            />
            Обновлять аватар в Telegram и в кабинете
          </label>
          <div className={a.divider}>{uploadInput("json")}</div>
          <small>
            Значок вкладки обновляется при публикации. Баннеры появятся при
            следующем открытии меню. Черновик виден только в панели.
          </small>
        </section>
        <div className={s.stack}>
          <section className={s.card}>
            <div className={s.spread}>
              <h3>Баннеры меню</h3>
              <small>9 изображений · 1920 × 1080</small>
            </div>
            <div className={a.gallery}>
              {scenes.map(([key, name]) => (
                <div key={key}>
                  <button
                    type="button"
                    aria-label={"Увеличить · " + name}
                    onClick={() => open(key, name)}
                    disabled={!rendered}
                  >
                    <canvas width={640} height={360} data-art={key} />
                  </button>
                  <div className={a.legend}>
                    {name}
                    {link(key, name, "jpeg")}
                  </div>
                </div>
              ))}
            </div>
            <div className={a.files}>
              <div>
                <canvas data-art="logo" width={128} height={128} />
                <div>
                  Логотип сайта<small>PNG · прозрачный фон</small>
                </div>
                {link("logo", "Логотип", "png")}
              </div>
              <div>
                <canvas data-art="icon" width={128} height={128} />
                <div>
                  Значок вкладки<small>ICO · 16, 32, 48, 256 px</small>
                </div>
                {link("icon", "Значок", "ico")}
              </div>
              <Button
                variant="outline"
                size="sm"
                leftIcon={<Eye size={16} />}
                disabled={!rendered}
                onClick={() => open(selected.active || "start", "В Telegram")}
              >
                В Telegram
              </Button>
            </div>
          </section>
          <section className={s.card}>
            <div className={s.spread}>
              <h3>Экраны бота</h3>
              {ready && (
                <div className={s.row}>
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => patch({}, { selected: { ...defaults } })}
                  >
                    Выбрать все
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => patch({}, { selected: {} })}
                  >
                    Снять выбор
                  </Button>
                </div>
              )}
            </div>
            {ready ? (
              <>
                <small>
                  {count
                    ? "При изменении оформления обновятся выбранные баннеры (" +
                      count +
                      ")."
                    : "Текущие баннеры останутся без изменений."}{" "}
                  Тексты и кнопки сохранятся.
                </small>
                <div className={a.assign}>
                  {Object.keys(defaults).map((k) => (
                    <label key={k}>
                      {screenNames[k]}
                      <Select
                        value={selected[k] || ""}
                        options={[
                          { value: "", label: "Оставить как есть" },
                          ...scenes.map(([value, label]) => ({ value, label })),
                        ]}
                        onChange={(v) =>
                          patch({}, { selected: { ...selected, [k]: v } })
                        }
                      />
                    </label>
                  ))}
                </div>
              </>
            ) : (
              <small>
                Для загрузки баннеров сохраните домен франшизы и подтвердите
                привязку. Тему и цвет можно выбрать сейчас.
              </small>
            )}
          </section>
        </div>
      </div>
      <dialog ref={dialog} className={a.preview} onClose={() => display("")}>
        <div className={s.spread}>
          <h3>{caption}</h3>
          <button
            type="button"
            onClick={() => dialog.current?.close()}
            aria-label="Закрыть"
          >
            <X size={20} />
          </button>
        </div>
        {preview &&
          (tg ? (
            <div className={a.telegram}>
              <strong>{config.Name}</strong>
              <img alt="" src={preview} />
              <p>{config.Screens.active?.Text || "Подписка активна"}</p>
              {config.Screens.active?.Buttons.map((b, i) => (
                <div key={i}>{b.Label}</div>
              ))}
            </div>
          ) : (
            <img src={preview} alt={caption} />
          ))}
      </dialog>
    </div>
  );
}
