import { useState } from "react";
import { Button } from "@/components/new/button";
import { Input } from "@/components/new/input";
import {
  type Cabinet,
  type Config,
  money,
  preset,
  cabinetDefaults,
} from "./model";
import s from "./panel.module.css";

type Props = { config: Config; update: (patch: Partial<Config>) => void };
export function CatalogPreset({ config, update }: Props) {
  const [show, set] = useState(false);
  const next = preset(config);
  return (
    <section className={s.card}>
      <h2>Шаблон тарифов</h2>
      <p>
        Пробный период, пять сроков «Стандарта» и «Семейный». Пакеты и цены
        устройств настраиваются отдельно.
      </p>
      <Button variant="outline" onClick={() => set(!show)}>
        {show ? "Скрыть сравнение" : "Сравнить с шаблоном"}
      </Button>
      {show && (
        <>
          <strong>В черновике</strong>
          {config.Plans.map((p, i) => (
            <small key={i}>
              {p.Name} · {p.Days} дн. · {money(p.Kopecks || 0)}
            </small>
          ))}
          <strong>После замены</strong>
          <small>Пробный · 7 дней · 1 устройство · 5 ГБ</small>
          {next.Plans.map((p, i) => (
            <small key={i}>
              {p.Name} · {p.Days} дн. · {money(p.Kopecks || 0)} · {p.Devices}{" "}
              устр. · {p.ExtraGB} ГБ
            </small>
          ))}
          <p>
            Заменятся все тарифы, включая пробный. Сквады будут взяты из первого
            тарифа. Проверьте доли и доступ к обоим ключам перед публикацией.
          </p>
          <Button
            onClick={() => {
              update(next);
              set(false);
            }}
          >
            Заменить в черновике
          </Button>
        </>
      )}
    </section>
  );
}

const methods = [
  ["cardlink", "Cardlink"],
  ["rollypay", "RollyPay"],
  ["cryptobot", "CryptoBot"],
];
export function CabinetSettings({ config, update }: Props) {
  const value = config.Cabinet || { ...cabinetDefaults(), Enabled: false };
  const edit = (v: Partial<Cabinet>) => update({ Cabinet: { ...value, ...v } });
  const num = (label: string, n: number, set: (n: number) => void, div = 1) => (
    <label>
      {label}
      <Input
        type="number"
        step={1 / div}
        min={0}
        value={n / div}
        onChange={(e) => set(Math.round(Number(e.target.value) * div))}
      />
    </label>
  );
  return (
    <section className={s.card}>
      <h2>Моя подписка</h2>
      <label className={s.flag}>
        <input
          type="checkbox"
          checked={value.Enabled}
          onChange={(e) => edit({ Enabled: e.target.checked })}
        />
        Единый кабинет на сайте
      </label>
      {value.Enabled && (
        <>
          {config.Domain && /^[a-z0-9.-]+$/.test(config.Domain) && (
            <a
              target="_blank"
              rel="noreferrer"
              href={"https://" + config.Domain + "/account.html"}
            >
              {config.Domain}/account.html ↗
            </a>
          )}
          <small>
            После публикации владелец входит по одноразовому коду из личного
            чата с ботом. При повторной публикации нужно войти заново.
          </small>
          <label>
            Название второго ключа
            <Input
              maxLength={40}
              value={value.ExtraName}
              placeholder="Белые списки"
              onChange={(e) => edit({ ExtraName: e.target.value })}
            />
          </label>
          <small>
            Вторая вкладка доступна по тарифу с дополнительным сквадом. Её срок
            продлевается вместе с основным. Объём пакета добавляется один раз за
            оплату.
          </small>
          <h3>Устройства</h3>
          <div className={s.grid}>
            {num(
              "Цена места, ₽",
              value.SeatPrice,
              (SeatPrice) => edit({ SeatPrice }),
              100,
            )}
            {num("Максимум на ключ", value.MaxDevices, (MaxDevices) =>
              edit({ MaxDevices }),
            )}
          </div>
          <small>
            Каждому активному ключу добавляется место. Укажите нулевую цену,
            чтобы отключить продажу мест.
          </small>
          <h3>Пакеты трафика</h3>
          {value.Packs.map((p, i) => {
            const change = (x: Partial<typeof p>) =>
              edit({
                Packs: value.Packs.map((v, j) =>
                  i === j ? { ...v, ...x } : v,
                ),
              });
            return (
              <div key={i} className={s.pack}>
                {num("ГБ", p.GB, (GB) => change({ GB }))}
                {num(
                  "Цена, ₽",
                  p.Kopecks,
                  (Kopecks) => change({ Kopecks }),
                  100,
                )}
                <Button
                  variant="outline"
                  aria-label="Удалить пакет"
                  onClick={() =>
                    edit({ Packs: value.Packs.filter((_, j) => j !== i) })
                  }
                >
                  ×
                </Button>
              </div>
            );
          })}
          <Button
            variant="outline"
            disabled={value.Packs.length >= 24}
            onClick={() =>
              edit({ Packs: [...value.Packs, { GB: 0, Kopecks: 0 }] })
            }
          >
            Добавить пакет
          </Button>
          <label className={s.flag}>
            <input
              type="checkbox"
              checked={value.DiscountExtras}
              onChange={(e) => edit({ DiscountExtras: e.target.checked })}
            />
            Скидки на отдельные покупки мест и ГБ
          </label>
          <h3>Доступные кассы</h3>
          <small>
            Клиент видит только отмеченные и подключённые кассы. Снимите все
            отметки для отключения вида покупки.
          </small>
          {[
            ["subscription", "Тариф и продление"],
            ["devices", "Дополнительные места"],
            ["traffic", "Дополнительный трафик"],
          ].map(([key, title]) => {
            const selected = value.Methods[key] ?? methods.map((m) => m[0]);
            return (
              <div key={key} className={s.stack}>
                <strong>{title}</strong>
                <div className={s.row}>
                  {methods.map(([id, label]) => (
                    <label key={id} className={s.flag}>
                      <input
                        type="checkbox"
                        checked={selected.includes(id)}
                        onChange={(e) =>
                          edit({
                            Methods: {
                              ...value.Methods,
                              [key]: e.target.checked
                                ? [...selected, id]
                                : selected.filter((m) => m !== id),
                            },
                          })
                        }
                      />
                      {label}
                    </label>
                  ))}
                </div>
              </div>
            );
          })}
        </>
      )}
    </section>
  );
}
export function ArtTools({
  config,
  upload,
}: {
  config: Config;
  upload?: (file: File) => Promise<void>;
}) {
  const [result, set] = useState("");
  const args = new URLSearchParams({
    brand: config.Name,
    theme: config.Business.Theme,
    color: config.Business.Accent,
  });
  return (
    <div className={s.stack}>
      <a
        href={"/axottle-assets/franchise-art.html#" + args}
        rel="noreferrer"
        target="_blank"
      >
        Генератор аватара, значка и баннеров ↗
      </a>
      {upload && (
        <label>
          Загрузить JPEG для этого экрана
          <input
            type="file"
            accept="image/jpeg"
            onChange={async (e) => {
              const file = e.target.files?.[0];
              e.target.value = "";
              if (!file) return;
              if (file.size > 2 * 1024 * 1024) {
                set("Выберите JPEG до 2 МБ.");
                return;
              }
              set("Загружаем…");
              try {
                await upload(file);
                set("Баннер в черновике. Сохраните изменения.");
              } catch {
                set("Проверьте размер JPEG, домен и версию франшизы.");
              }
            }}
          />
          <small>{result}</small>
        </label>
      )}
    </div>
  );
}
