import { useState, type ReactNode } from "react";
import {
  BadgePercent,
  CreditCard,
  LockKeyhole,
  Plus,
  Wallet,
} from "lucide-react";
import { Button } from "@/components/new/button";
import { Input } from "@/components/new/input";
import { StatusLabel } from "@/components/new/section-nav";
import {
  type Balance,
  type Business,
  type Merchant,
  type Payload,
  type Report,
  type Summary,
  type Plan,
  type Catalog,
  plan,
  money,
  date,
} from "./model";
import s from "./panel.module.css";

export type Run = (action: string, data?: Payload) => Promise<void>;
export function Field({
  label,
  value,
  onChange,
  scale = 1,
  max = 100000000,
  min = 0,
}: {
  label: string;
  value: number;
  onChange: (n: number) => void;
  scale?: number;
  max?: number;
  min?: number;
}) {
  const [draft, setDraft] = useState<string>();
  return (
    <label>
      {label}
      <Input
        type="number"
        step={1 / scale}
        min={min}
        max={max}
        value={draft ?? String(value / scale)}
        onChange={(e) => {
          setDraft(e.target.value);
          onChange(Math.round(Number(e.target.value) * scale));
        }}
        onBlur={() => setDraft(undefined)}
      />
    </label>
  );
}
export function Stat({
  name,
  value,
  detail,
}: {
  name: string;
  value: ReactNode;
  detail?: ReactNode;
}) {
  return (
    <div className={s.card}>
      <small>{name}</small>
      <b>{value}</b>
      {detail && <small>{detail}</small>}
    </div>
  );
}
const merchants = [
  ["cardlink", "Cardlink", "Токен API и ID магазина."],
  ["rollypay", "RollyPay", "API-ключ кассы. Проверка статуса по API."],
  [
    "cryptobot",
    "CryptoBot",
    "Токен приложения Crypto Pay. Счёт выставляется в рублях.",
  ],
];
function Register({
  name,
  id,
  hint,
  merchant,
  run,
}: {
  name: string;
  id: string;
  hint: string;
  merchant?: Merchant;
  run: Run;
}) {
  const [shop, setShop] = useState(merchant?.Shop ?? "");
  const [enabled, setEnabled] = useState(!!merchant?.Enabled);
  return (
    <form
      className={s.card}
      autoComplete="off"
      onSubmit={async (e) => {
        e.preventDefault();
        const input = e.currentTarget.elements.namedItem(
          "token",
        ) as HTMLInputElement;
        const Token = input.value.trim();
        input.value = "";
        if (!Token && !merchant) return;
        await run("merchant", {
          Provider: id,
          Shop: shop.trim(),
          Token,
          Enabled: enabled,
        });
      }}
    >
      <div className={s.spread}>
        <h2 className={s.row}>
          <CreditCard size={19} />
          {name}
        </h2>
        <StatusLabel tone={merchant?.Enabled ? "good" : "muted"}>
          {merchant?.Enabled
            ? "Включена"
            : merchant
              ? "Отключена"
              : "Нет ключа"}
        </StatusLabel>
      </div>
      <p>{hint}</p>
      {id === "cardlink" && (
        <label>
          ID магазина
          <Input
            value={shop}
            onChange={(e) => setShop(e.target.value)}
            maxLength={128}
            required
          />
        </label>
      )}
      <label>
        {merchant ? "Новый ключ для замены" : "Секретный ключ"}
        <Input
          name="token"
          autoComplete="new-password"
          type="password"
          maxLength={512}
          minLength={8}
          required={!merchant || merchant.Shop !== shop}
          placeholder={
            merchant ? "Сохранён · оставить пустым" : "Введите токен"
          }
        />
      </label>
      <div className={s.spread}>
        <label className={s.check}>
          <input
            type="checkbox"
            checked={enabled}
            onChange={(e) => setEnabled(e.target.checked)}
          />
          Принимать оплату
        </label>
        <Button type="submit" variant="outline">
          Сохранить кассу
        </Button>
      </div>
      {merchant && (
        <Button
          variant="ghost"
          type="button"
          onClick={() => run("merchant-check", { Provider: id })}
        >
          Проверить сохранённый ключ
        </Button>
      )}
    </form>
  );
}
export function Registers({
  summary,
  domain,
  run,
}: {
  summary: Summary;
  domain: string;
  run: Run;
}) {
  return (
    <div className={s.stack}>
      <div className={s.note}>
        <LockKeyhole size={15} style={{ display: "inline" }} /> Ключи доступны
        для записи только главному администратору. Изменения кассы вступают в
        силу сразу. Существующие счета продолжают проверяться после отключения.
      </div>
      <div className={s.grid}>
        {merchants.map(([id, name, hint]) => (
          <Register
            key={id}
            id={id}
            name={name}
            hint={hint}
            merchant={summary.Merchants?.find((m) => m.Provider === id)}
            run={run}
          />
        ))}
        <div className={s.card}>
          <h2>Где оплачивает клиент</h2>
          <p>
            Кнопка покупки открывает страницу оплаты на домене франшизы.
            Подписку также можно продлить в личном кабинете.
          </p>
          <b>
            {domain ? "https://" + domain + "/shop" : "Укажите домен выдачи"}
          </b>
          <p>
            Укажите цену в рублях и опубликуйте тариф. Персональная ссылка
            действует 10 минут. Для нового счёта откройте главное меню бота ещё
            раз.
          </p>
          <p>
            Сначала сохраните ключ с выключенным приёмом оплаты. Проверьте
            доступ к API, затем включите кассу. Для проверки реальной оплаты
            нужен отдельный тестовый заказ.
          </p>
        </div>
      </div>
    </div>
  );
}
function Reserve({ b, run }: { b: Balance; run: Run }) {
  const [ref, setRef] = useState(""),
    [amount, setAmount] = useState(0);
  return (
    <div className={s.card}>
      <div className={s.spread}>
        <h2>
          ID {b.Beneficiary} · {b.Currency}
        </h2>
        <b className={s.highlight}>
          {b.Available < 0 ? "Долг " : "Доступно "}
          {money(Math.abs(b.Available), b.Currency)}
        </b>
      </div>
      <div className={s.stats}>
        {(
          [
            ["Начислено", b.Earned],
            ["Ожидает", b.Waiting],
            ["Зарезервировано", b.Reserved],
            ["Выплачено", b.Paid],
          ] as const
        ).map(([k, n]) => (
          <Stat key={k} name={k} value={money(n, b.Currency)} />
        ))}
      </div>
      {b.Available > 0 && (
        <div className={s.row}>
          <Field
            label={"Резерв · " + b.Currency}
            value={amount}
            scale={b.Currency === "RUB" ? 100 : 1}
            onChange={setAmount}
          />
          <label>
            Номер операции
            <Input
              value={ref}
              onChange={(e) => setRef(e.target.value)}
              maxLength={128}
            />
          </label>
          <Button
            leftIcon={<Wallet size={16} />}
            disabled={!ref.trim() || amount <= 0 || amount > b.Available}
            onClick={() =>
              run("reserve", {
                Beneficiary: b.Beneficiary,
                Currency: b.Currency,
                Amount: amount,
                Reference: ref.trim(),
              })
            }
          >
            Зарезервировать
          </Button>
        </div>
      )}
    </div>
  );
}
const statuses: Record<string, string> = {
  pending: "Ожидает",
  verify: "Сверка",
  refund_check: "Сверка возврата",
  paid: "Выдача",
  delivered: "Выдано",
  refunded: "Возврат",
  creating: "Создаётся",
  review: "Нужна сверка",
  invoiced: "Выставлен",
  closed: "Закрыт · сверка",
  cancelled: "Отменён",
  failed: "Закрыт",
};
export function Finance({
  summary: x,
  report,
  run,
}: {
  summary: Summary;
  report: Report;
  run: Run;
}) {
  const [refund, setRefund] = useState(""),
    [amount, setAmount] = useState(0),
    [ref, setRef] = useState("");
  return (
    <div className={s.stack}>
      <div className={s.note}>
        Сначала создайте резерв. После перевода подтвердите выплату. Переводы и
        возвраты выполняются вручную вне панели.
      </div>
      {x.Balances?.map((b) => (
        <Reserve key={b.Beneficiary + b.Currency} b={b} run={run} />
      )) ?? (
        <p>
          Начислений пока нет. Доля учитывается после выдачи оплаченной
          подписки.
        </p>
      )}
      {!!x.Payouts?.length && (
        <div className={s.card}>
          <h2>Выплаты</h2>
          {x.Payouts.map((p) => (
            <div key={p.ID} className={s.spread}>
              <div>
                <b>
                  № {p.Reference} · {money(p.Amount, p.Currency)}
                </b>
                <p>
                  ID {p.Beneficiary} · {date(p.Created)}
                </p>
              </div>
              {p.State === "reserved" ? (
                <div className={s.row}>
                  <Button
                    variant="outline"
                    onClick={() => {
                      if (confirm("Освободить резерв без выплаты?"))
                        void run("cancel", { Payment: p.ID });
                    }}
                  >
                    Снять резерв
                  </Button>
                  <Button
                    onClick={() => {
                      if (
                        confirm(
                          "Подтвердить выполненный вручную перевод " +
                            money(p.Amount, p.Currency) +
                            " партнёру " +
                            p.Beneficiary +
                            "?",
                        )
                      )
                        void run("settle", { Payment: p.ID });
                    }}
                  >
                    Перевод выполнен
                  </Button>
                </div>
              ) : (
                <span>{p.State === "paid" ? "Выплачено" : "Отменено"}</span>
              )}
            </div>
          ))}
        </div>
      )}
      <div className={s.card}>
        <h2>Заказы</h2>
        {!report.Orders?.length && <p>Заказов ещё нет.</p>}
        {report.Orders?.map((o) => (
          <div className={s.stack} key={o.ID}>
            <hr />
            <div className={s.spread}>
              <div>
                <b>
                  {o.Plan} ·{" "}
                  {o.Currency === "TRIAL"
                    ? "Пробный"
                    : money(o.Amount, o.Currency)}
                </b>{" "}
                · {o.Provider} · {statuses[o.Status] || o.Status}
                <p>
                  {date(o.At)} · ID {o.Chat} · {o.ID}
                </p>
                {o.Returned > 0 && (
                  <p>
                    Возвращено {money(o.Returned, o.Currency)} · Остаток{" "}
                    {money(o.Amount - o.Returned, o.Currency)}
                  </p>
                )}
                <small>{o.Detail}</small>
              </div>
              {o.Currency === "RUB" &&
                o.Status === "delivered" &&
                o.Returned < o.Amount && (
                  <Button
                    variant="outline"
                    onClick={() => {
                      setRefund(refund === o.ID ? "" : o.ID);
                      setAmount(0);
                      setRef("");
                    }}
                  >
                    Учесть возврат
                  </Button>
                )}
              {o.Status === "review" && (
                <Button
                  onClick={() => {
                    const Reference = prompt(
                      "ID счёта из кассы. Если уже привязан, оставьте поле пустым.",
                    );
                    if (Reference !== null)
                      void run("recheck", {
                        Payment: o.ID,
                        Reference: Reference.trim(),
                      });
                  }}
                >
                  Сверить с кассой
                </Button>
              )}
            </div>
            {refund === o.ID && (
              <div className={s.row}>
                <Field
                  label="Сумма возврата, ₽"
                  value={amount}
                  onChange={setAmount}
                  scale={100}
                />
                <label>
                  Номер возврата
                  <Input value={ref} onChange={(e) => setRef(e.target.value)} />
                </label>
                <Button
                  disabled={
                    !ref.trim() || amount <= 0 || amount > o.Amount - o.Returned
                  }
                  onClick={() => {
                    if (
                      confirm(
                        "Возврат уже проведён в кассе? Сумма будет вычтена из расчётов.",
                      )
                    )
                      void run("reverse", {
                        Payment: o.ID,
                        Reference: ref.trim(),
                        Amount: amount,
                      });
                  }}
                >
                  Подтвердить
                </Button>
              </div>
            )}
          </div>
        ))}
      </div>
    </div>
  );
}
export function Tariff({
  p,
  trial = false,
  cat,
  onChange,
  onRemove,
}: {
  p: Plan;
  trial?: boolean;
  cat: Catalog;
  onChange: (change: Partial<Plan>) => void;
  onRemove: () => void;
}) {
  return (
    <section className={s.card}>
      <div className={s.spread}>
        <h2>{trial ? "Пробный период" : p.Name || "Новый тариф"}</h2>
        <Button size="sm" variant="ghost" onClick={onRemove}>
          Убрать
        </Button>
      </div>
      <label>
        Название
        <Input
          value={p.Name}
          maxLength={32}
          onChange={(e) => onChange({ Name: e.target.value })}
        />
      </label>
      {!trial && (
        <label>
          Описание на странице оплаты
          <textarea
            rows={3}
            maxLength={600}
            value={p.Description || ""}
            onChange={(e) => onChange({ Description: e.target.value })}
          />
        </label>
      )}
      <div className={s.grid}>
        {(
          [
            ["Days", "Дней", 3660],
            ["Devices", "Устройств", 100],
            ["GB", "Трафик, ГБ · 0 без лимита", 100000],
            ["ExtraGB", "Второй ключ, ГБ", 100000],
            ["Kopecks", "Цена, ₽", 1000000],
          ] as const
        ).map(
          ([k, label, max]) =>
            (!trial || k !== "Kopecks") && (
              <Field
                key={k}
                value={p[k] || 0}
                label={label}
                max={max}
                scale={k === "Kopecks" ? 100 : 1}
                onChange={(v) => onChange({ [k]: v })}
              />
            ),
        )}
      </div>
      {!trial && (
        <>
          <label className={s.check}>
            <input
              type="checkbox"
              checked={p.PartnerRate != null}
              onChange={(e) =>
                onChange({ PartnerRate: e.target.checked ? 0 : undefined })
              }
            />{" "}
            Отдельная доля партнёра на этом тарифе
          </label>
          {p.PartnerRate != null && (
            <Field
              label="Доля на тарифе, %"
              max={100}
              value={p.PartnerRate}
              scale={100}
              onChange={(PartnerRate) => onChange({ PartnerRate })}
            />
          )}
        </>
      )}
      {(["Squads", "Extra"] as const).map((key) => (
        <details key={key}>
          <summary style={{ cursor: "pointer" }}>
            {key === "Squads" ? "Внутренние сквады" : "Сквады второго ключа"} ·{" "}
            {p[key].length}
          </summary>
          <div className={s.stack} style={{ marginTop: 12 }}>
            {!cat.Internal?.length && <p>Выберите подключение Remnawave.</p>}
            {[
              ...new Set([
                ...(cat.Internal?.map((x) => x.uuid) || []),
                ...p[key],
              ]),
            ].map((id) => (
              <label key={id} className={s.check}>
                <input
                  type="checkbox"
                  disabled={
                    p[key === "Squads" ? "Extra" : "Squads"].includes(id) &&
                    !p[key].includes(id)
                  }
                  checked={p[key].includes(id)}
                  onChange={(e) =>
                    onChange({
                      [key]: e.target.checked
                        ? [...p[key], id]
                        : p[key].filter((x) => x !== id),
                    })
                  }
                />
                {cat.Internal?.find((x) => x.uuid === id)?.name || id}
              </label>
            ))}
          </div>
        </details>
      ))}
    </section>
  );
}
export function Rules({
  b,
  set,
  plans,
}: {
  b: Business;
  set: (v: Partial<Business>) => void;
  plans: Plan[];
}) {
  const first = plans.find((p) => p.Kopecks),
    price = first?.Kopecks || 0;
  const personal = b.Personal ?? [];
  function changePerson(i: number, patch: Partial<(typeof personal)[number]>) {
    set({
      Personal: personal.map((d, k) => (k === i ? { ...d, ...patch } : d)),
    });
  }
  const discount = b.Promo ? Math.floor((price * b.PromoPercent) / 100) : 0,
    net = price - discount,
    share = Math.floor((net * (first?.PartnerRate ?? b.Rate)) / 10000);
  return (
    <div className={s.stack}>
      <div className={s.card}>
        <h2 className={s.row}>
          <BadgePercent size={18} /> Условия партнёра
        </h2>
        <label>
          Telegram ID владельца
          <Input
            value={b.Partner}
            inputMode="numeric"
            onChange={(e) => set({ Partner: e.target.value.trim() })}
          />
        </label>
        <div className={s.grid}>
          <Field
            label="Доля, %"
            max={100}
            value={b.Rate}
            scale={100}
            onChange={(v) => set({ Rate: v })}
          />
          <Field
            label="Ожидание, дней"
            max={365}
            value={b.Hold}
            onChange={(v) => set({ Hold: v })}
          />
        </div>
        <p>
          Кабинет партнёра доступен только для чтения. Доля действует для новых
          заказов после публикации.
        </p>
      </div>
      <div className={s.card}>
        <h2>Скидки на сайте</h2>
        <p>
          Бюджет общий для личных скидок и промокода. Лимит активаций относится
          только к промокоду. Месяц начинается по Москве.
        </p>
        <label>
          Промокод · пусто для отключения
          <Input
            value={b.Promo}
            maxLength={32}
            onChange={(e) => set({ Promo: e.target.value.trim() })}
          />
        </label>
        <div className={s.grid}>
          {(
            [
              ["MaxDiscount", "Потолок, %", 1, 99],
              ["PromoPercent", "Скидка, %", 1, 99],
              ["Floor", "Мин. цена, ₽", 100, 1000000],
              ["PromoUses", "Активаций в месяц", 1, 100000],
              ["Budget", "Бюджет в месяц, ₽", 100, 100000000],
            ] as const
          ).map(([k, label, scale, max]) => (
            <Field
              key={k}
              label={label}
              value={b[k]}
              scale={scale}
              max={max}
              onChange={(v) => set({ [k]: v })}
            />
          ))}
        </div>
        <h3>Личные скидки · {personal.length} / 100</h3>
        <p>
          Скидки не складываются. При равенстве сохраняется личная скидка. Дата
          окончания включительно, по Москве.
        </p>
        {personal.map((d, i) => (
          <div className={s.stack} key={i}>
            <label>
              Telegram ID клиента
              <Input
                inputMode="numeric"
                value={d.Chat}
                maxLength={16}
                onChange={(e) =>
                  changePerson(i, { Chat: e.target.value.trim() })
                }
              />
            </label>
            <div className={s.grid}>
              <Field
                label="Скидка, %"
                value={d.Percent}
                max={b.MaxDiscount}
                onChange={(Percent) => changePerson(i, { Percent })}
              />
              <label>
                Действует до
                <Input
                  type="date"
                  value={d.Until}
                  onChange={(e) => changePerson(i, { Until: e.target.value })}
                />
              </label>
            </div>
            <Button
              variant="ghost"
              size="sm"
              onClick={() =>
                set({ Personal: personal.filter((_, k) => k !== i) })
              }
            >
              Убрать скидку
            </Button>
          </div>
        ))}
        <Button
          variant="outline"
          disabled={personal.length >= 100}
          onClick={() =>
            set({
              Personal: [...personal, { Chat: "", Until: "", Percent: 0 }],
            })
          }
        >
          Добавить личную скидку
        </Button>
        {price > 0 && (
          <>
            <hr />
            <b>
              {first?.Name} · {money(price)}
              {discount ? " с промокодом" : ""}
            </b>
            {net < b.Floor ||
            b.PromoPercent > b.MaxDiscount ||
            discount > b.Budget ||
            b.Rate > 10000 ? (
              <p className={s.warn}>Проверьте цену, лимиты и долю.</p>
            ) : (
              <>
                <div className={s.spread}>
                  Клиент платит<b>{money(net)}</b>
                </div>
                <div className={s.spread}>
                  Партнёру<b className={s.highlight}>{money(share)}</b>
                </div>
                <div className={s.spread}>
                  Вам до расходов<b>{money(net - share)}</b>
                </div>
              </>
            )}
          </>
        )}
      </div>
    </div>
  );
}
