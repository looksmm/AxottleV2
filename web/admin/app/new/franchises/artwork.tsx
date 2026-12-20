import { useEffect, useRef, useState } from "react";
import { Download, Shuffle } from "lucide-react";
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
type Props = {
  config: Config;
  ready: boolean;
  apply: (
    make: (upload: (file: Blob) => Promise<string>) => Promise<Partial<Config>>,
  ) => Promise<void>;
};
export function Artwork({ config, ready, apply }: Props) {
  const logoFile = useRef<HTMLInputElement>(null);
  const b = config.Business;
  const [theme, choose] = useState(b.Theme || "horizon");
  const [letter, edit] = useState(
    b.BrandMark || firstLetter(config.Name) || "A",
  );
  const [color, tint] = useState(b.Accent || themes[theme].color);
  const [variation, vary] = useState(b.ArtVariation || 0);
  const [custom, logo] = useState<HTMLCanvasElement | null>(null);
  const [pageLogo, useAvatar] = useState(false);
  const [selected, select] = useState<Record<string, string>>(() =>
    Object.fromEntries(
      Object.keys(defaults).map((k) => [
        k,
        config.Screens[k]?.Image ? "" : defaults[k],
      ]),
    ),
  );
  const [message, tell] = useState(""),
    [working, work] = useState(false);
  const root = useRef<HTMLDivElement>(null),
    art = useRef<HTMLCanvasElement | null>(null);
  const [rendered, drawn] = useState(false);
  const [revision, change] = useState(0);
  useEffect(() => {
    drawn(false);
    const frame = requestAnimationFrame(() => {
      const bg = landscape(themes[theme], variation);
      art.current = bg;
      change((n) => n + 1);
    });
    return () => {
      cancelAnimationFrame(frame);
      if (art.current) art.current.width = 1;
      art.current = null;
    };
  }, [theme, variation]);
  useEffect(() => {
    if (!art.current) return;
    root.current
      ?.querySelectorAll<HTMLCanvasElement>("canvas[data-art]")
      .forEach((el) => {
        renderAsset(
          el,
          el.dataset.art!,
          { letter: letter || "A", color },
          art.current!,
          custom,
        );
      });
    drawn(true);
  }, [revision, custom, letter, color, selected]);
  const targets = Object.entries(selected).filter(([, v]) => v);
  const count = targets.length;
  function output(key: string) {
    if (!art.current) throw Error("Подождите, пока появится предпросмотр.");
    const size =
      key === "avatar"
        ? 1080
        : key === "icon"
          ? 512
          : key === "logo"
            ? 1024
            : 0;
    const el = canvas(size || 1920, size || 1080);
    renderAsset(el, key, { color, letter: letter || "A" }, art.current, custom);
    return key === "icon"
      ? icoFile(el)
      : blobOf(el, key === "logo" ? "image/png" : "image/jpeg");
  }
  async function run(fn: () => Promise<void>) {
    if (working) return;
    tell("");
    work(true);
    try {
      await fn();
    } catch (err) {
      tell(
        err instanceof Error && err.message
          ? err.message
          : "Не удалось подготовить файлы.",
      );
    } finally {
      work(false);
    }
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
    data.push([
      "style.json",
      new Blob(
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
      ),
    ]);
    save("bot-design.zip", await zip(data));
  }
  async function applySelected() {
    await apply(async (upload) => {
      const Screens = { ...config.Screens },
        cache = new Map<string, string>();
      const stamp = String(Date.now());
      for (const [k, scene] of targets) {
        if (!cache.has(scene))
          cache.set(scene, await upload(await output(scene)));
        Screens[k] = {
          ...(Screens[k] || { Text: "", Buttons: [] }),
          Image: cache.get(scene)!,
          ImageVersion: stamp,
        };
      }
      return {
        Screens,
        Business: {
          ...b,
          Theme: theme,
          Accent: color,
          BrandMark: letter,
          ArtVariation: variation,
        },
        ...(pageLogo ? { Logo: await upload(await output("avatar")) } : {}),
      };
    });
    tell(
      "Оформление перенесено в черновик. Сохраните изменения и опубликуйте их после проверки.",
    );
  }
  return (
    <div ref={root} className={s.stack}>
      <div className={s.spread}>
        <h2>Генератор оформления франшизы</h2>
        <div className={s.row}>
          <Button
            variant="outline"
            leftIcon={<Download size={16} />}
            disabled={!rendered || working}
            onClick={() => run(download)}
          >
            Скачать комплект
          </Button>
          <Button
            loading={working}
            disabled={!rendered || !ready || !letter}
            onClick={() => run(applySelected)}
          >
            В черновик{count ? " · " + count + " экр." : ""}
          </Button>
        </div>
      </div>
      {message && (
        <div className={s.note} role="status">
          {message}
        </div>
      )}
      {!ready && (
        <div className={s.note}>
          Предпросмотр и скачивание доступны сразу. Для загрузки баннеров
          сохраните и опубликуйте франшизу с доменом.
        </div>
      )}
      <fieldset
        className={s.artFields}
        disabled={working}
        onChange={() => tell("")}
      >
        <section className={s.card}>
          <h3>Стиль</h3>
          <div className={s.row}>
            {Object.entries(themes).map(([k, t]) => (
              <Button
                key={k}
                size="sm"
                variant={theme === k ? "primary" : "outline"}
                aria-pressed={theme === k}
                onClick={() => {
                  choose(k);
                  tint(t.color);
                }}
              >
                {t.name}
              </Button>
            ))}
          </div>
          <div className={s.grid}>
            <label>
              Буква
              <Input
                value={letter}
                disabled={!!custom}
                onChange={(e) => edit(firstLetter(e.target.value))}
                onFocus={(e) => e.target.select()}
              />
            </label>
            <label>
              Цвет
              <input
                type="color"
                value={color}
                className={s.artTint}
                onChange={(e) => tint(e.target.value)}
              />
            </label>
          </div>
          <div className={s.row}>
            <Button
              size="sm"
              variant="outline"
              onClick={() => logoFile.current?.click()}
            >
              {custom ? "Сменить логотип" : "Загрузить логотип"}
            </Button>
            <small>PNG до 8 МБ</small>
            <input
              hidden
              ref={logoFile}
              aria-label="Логотип PNG"
              type="file"
              accept="image/png"
              onChange={async (e) => {
                const f = e.target.files?.[0];
                e.target.value = "";
                if (!f) return;
                try {
                  if (f.size > 8000000) throw Error();
                  logo(await readLogo(await asData(f)));
                  useAvatar(true);
                } catch {
                  tell(
                    "Выберите PNG до 8 МБ и до 5000 пикселей по каждой стороне.",
                  );
                }
              }}
            />
          </div>
          <div className={s.row}>
            {custom && (
              <Button size="sm" variant="outline" onClick={() => logo(null)}>
                Вернуть букву
              </Button>
            )}
            <Button
              variant="subtle"
              size="sm"
              leftIcon={<Shuffle size={16} />}
              onClick={() => vary((variation + 1) % 10000)}
            >
              Другой пейзаж
            </Button>
          </div>
          <small>
            В черновике изменятся тема и цвет страницы. Для картинок выберите
            экраны ниже.
          </small>
        </section>
        <section className={s.card}>
          <h3>{config.Name || "Предпросмотр"}</h3>
          <div className={s.artIdentity}>
            <canvas
              data-art="avatar"
              width="500"
              height="500"
              aria-label="Аватар бота"
            />
            <div className={s.stack}>
              <div className={s.row}>
                <canvas
                  data-art="icon"
                  width="84"
                  height="84"
                  aria-label="Значок"
                />{" "}
                <b>{config.Name || "Мой сервис"}</b>
              </div>
              <Button
                variant="outline"
                size="sm"
                onClick={() =>
                  run(async () => save("avatar.jpeg", await output("avatar")))
                }
              >
                Аватар JPEG
              </Button>
              <Button
                variant="outline"
                size="sm"
                onClick={() =>
                  run(async () => save("favicon.ico", await output("icon")))
                }
              >
                Значок ICO
              </Button>
            </div>
          </div>
          <label className={s.check}>
            <input
              type="checkbox"
              checked={pageLogo}
              onChange={(e) => useAvatar(e.target.checked)}
            />
            Использовать аватар как логотип кабинета
          </label>
          <small>
            Аватар Telegram можно установить через BotFather. Архив содержит
            аватар, логотип, значок, девять баннеров и файл стиля.
          </small>
          <a
            href={
              "/axottle-assets/franchise-art.html#" +
              new URLSearchParams({
                brand: config.Name,
                theme,
                color,
                letter,
                variation: String(variation),
              })
            }
            target="_blank"
            rel="noreferrer"
          >
            Открыть редактор файлов ↗
          </a>
        </section>
      </fieldset>
      <div className={s.spread}>
        <h3>Экраны бота</h3>
        <div className={s.row}>
          <Button
            variant="outline"
            size="sm"
            disabled={working}
            onClick={() => {
              select({ ...defaults });
              tell("");
            }}
          >
            Выбрать все
          </Button>
          <Button
            variant="ghost"
            size="sm"
            disabled={working}
            onClick={() => {
              select({});
              tell("");
            }}
          >
            Снять выбор
          </Button>
        </div>
      </div>
      <small>
        Выбранные баннеры заменят текущие. Тексты и кнопки сохранятся.
      </small>
      <div className={s.artGallery}>
        {Object.entries(defaults).map(([k, fallback]) => (
          <section className={s.card} key={k}>
            <label className={s.check}>
              <input
                type="checkbox"
                checked={!!selected[k]}
                disabled={working}
                onChange={(e) => {
                  select({
                    ...selected,
                    [k]: e.target.checked ? fallback : "",
                  });
                  tell("");
                }}
              />
              {screenNames[k]}
            </label>
            <canvas
              width="512"
              height="288"
              data-art={selected[k] || fallback}
              aria-label={screenNames[k]}
            />
            <Select
              disabled={working}
              value={selected[k] || ""}
              options={[
                { value: "", label: "Оставить как есть" },
                ...scenes.map(([value, label]) => ({ value, label })),
              ]}
              onChange={(v) => {
                select({ ...selected, [k]: v });
                tell("");
              }}
            />
          </section>
        ))}
      </div>
    </div>
  );
}
