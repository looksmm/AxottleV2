"use client";
import { useEffect, useRef, useState } from "react";
import {
  ArrowLeft,
  Palette,
  ChartColumn,
  CreditCard,
  Globe,
  History,
  Plus,
  RefreshCw,
  Send,
  Server,
  TicketPercent,
  Wallet,
} from "lucide-react";
import { PanelEditor } from "@/components/new/editor-host";
import { Button } from "@/components/new/button";
import { SectionNav, StatusLabel } from "@/components/new/section-nav";
import { Input } from "@/components/new/input";
import { Select } from "@/components/new/select";
import { useSession, useText } from "@/lib/state";
import {
  api,
  type Catalog,
  type Config,
  type Item,
  type List,
  type Preview,
  type Report,
  type Summary,
  type Payload,
  date,
  fresh,
  money,
  normalize,
  plan,
  screenNames,
  actions,
} from "./model";
import { Finance, Registers, Rules, Stat, Tariff } from "./business";
import s from "./panel.module.css";
import { Artwork, artDraft, materializeArt } from "./artwork";
import { CabinetSettings, CatalogPreset, ArtTools } from "./cabinet";

export default function Page() {
  const { project, can, me } = useSession(),
    t = useText();
  if (
    !project ||
    ![
      "settings.manage",
      "nodes.operate",
      "subscribers.manage",
      "remnawave.manage",
    ].every((p) => can(p))
  )
    return (
      <p>
        {t(
          "Выберите проект с правами управления франшизами",
          "Select a project with franchise permissions",
        )}
      </p>
    );
  return <Workspace key={project.id + me?.id} pid={project.id} />;
}
const tabs = [
  "Обзор",
  "Тарифы",
  "Кассы",
  "Выплаты",
  "Домен и сайт",
  "Telegram",
  "Ноды",
  "История",
  "Оформление",
];
const glyphs = [
  ChartColumn,
  TicketPercent,
  CreditCard,
  Wallet,
  Globe,
  Send,
  Server,
  History,
  Palette,
];
const empty: Catalog = { Internal: [], External: [] };
const errMsg = (e: unknown) =>
  e instanceof Error ? e.message : "Ошибка запроса";
function State({ item: x }: { item: Item }) {
  const online = x.Last && Date.now() - Date.parse(x.Last) < 75000;
  return (
    <StatusLabel tone={x.Fault ? "warn" : x.Running && online ? "ok" : "muted"}>
      {x.Deleting
        ? "Удаление"
        : x.Fault
          ? "Ошибка"
          : x.Running
            ? online
              ? "На связи"
              : "Ждём агента"
            : x.Published
              ? "Приостановлен"
              : "Черновик"}
    </StatusLabel>
  );
}

function Workspace({ pid }: { pid: string }) {
  const [list, setList] = useState<List>(),
    [items, setItems] = useState<Record<string, Summary>>({}),
    [selected, select] = useState(""),
    [config, set] = useState<Config>(() => fresh()),
    [tab, show] = useState(0),
    [busy, lock] = useState(false),
    [error, fail] = useState(""),
    [notice, tell] = useState(""),
    [report, stats] = useState<Report>(),
    [catalog, options] = useState<Catalog>(empty),
    [dirty, mark] = useState(false),
    [query, search] = useState(""),
    [screen, pick] = useState("new"),
    [preview, remove] = useState<Preview>(),
    [name, confirmName] = useState(""),
    [disconnect, ack] = useState(false),
    [botToken, secret] = useState(""),
    [role, roleView] = useState(false),
    [metric, setMetric] = useState("New");
  const bannerScope = useRef(0);
  const [art, setArt] = useState(() => artDraft(config));
  const [pendingAction, setAction] = useState("");
  const [generating, generate] = useState(false);
  const active = useRef(false),
    epoch = useRef(0);
  const item = list?.items.find((i) => i.ID === selected),
    b = config.Business,
    summary = items[selected],
    id = item?.ID,
    editable = !!list?.canBill && !item?.Deleting;
  useEffect(() => {
    // Publishing clears Last until the next successful poll. Refresh only
    // the heartbeat for this exact revision, preserving local form edits.
    if (!item?.Running || item.Last) return;
    const c = new AbortController();
    let tries = 0;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const result = await api<List>(pid, "", undefined, c.signal);
        const x = result.items.find((x) => x.ID === item.ID);
        if (c.signal.aborted || !x || x.Revision !== item.Revision) return;
        if (x.Last) {
          setList((prev) =>
            prev
              ? {
                  ...prev,
                  items: prev.items.map((old) =>
                    old.ID === x.ID && old.Revision === x.Revision
                      ? { ...old, Last: x.Last, Fault: x.Fault }
                      : old,
                  ),
                }
              : prev,
          );
          return;
        }
      } catch {}
      if (!c.signal.aborted && ++tries < 12) timer = setTimeout(poll, 5000);
    };
    timer = setTimeout(poll, 3000);
    return () => {
      clearTimeout(timer);
      c.abort();
    };
  }, [pid, item?.ID, item?.Revision, item?.Last, item?.Running]);
  const update = (patch: Partial<Config>) => {
    mark(true);
    set((old) => ({ ...old, ...patch }));
    tell("");
  };
  function open(x?: Item, k = 0) {
    if (dirty && !confirm("Выйти без сохранения изменений?")) return;
    bannerScope.current++;
    select(x?.ID ?? "new");
    const c = x ? normalize(x.Draft) : fresh(list?.defaults);
    set(c);
    setArt(artDraft(c));
    mark(false);
    secret("");
    stats(undefined);
    remove(undefined);
    confirmName("");
    ack(false);
    pick("new");
    show(k);
    fail("");
    tell("");
  }
  async function refresh(next?: string) {
    const stamp = ++epoch.current;
    const data = await api<List>(pid, "");
    if (stamp !== epoch.current) return;
    setList(data);
    if (next) {
      const current = data.items.find((i) => i.ID === next);
      if (current) {
        select(next);
        set(normalize(current.Draft));
        setArt(artDraft(current.Draft));
      } else select("");
      mark(false);
      secret("");
      remove(undefined);
    }
    if (!data.canBill) return;
    const summaries: Record<string, Summary> = {};
    let missed = 0;
    const pending = data.items.slice();
    await Promise.all(
      Array.from({ length: Math.min(pending.length, 3) }, async () => {
        while (pending.length && stamp === epoch.current) {
          const target = pending.shift()!;
          try {
            summaries[target.ID] = (
              await api<{ summary: Summary }>(
                pid,
                "business?id=" + encodeURIComponent(target.ID),
              )
            ).summary;
          } catch {
            missed++;
          }
        }
      }),
    );
    if (stamp === epoch.current) {
      setItems(summaries);
      if (missed) fail("Не все финансовые данные загружены. Обновите сводку.");
    }
  }
  useEffect(() => {
    void refresh().catch((e) => fail(errMsg(e)));
    return () => {
      epoch.current++;
    };
  }, [pid]);
  useEffect(() => {
    if (!id) return;
    const ctrl = new AbortController();
    void api<{ report: Report }>(
      pid,
      "report?id=" + encodeURIComponent(id),
      undefined,
      ctrl.signal,
    )
      .then((v) => stats(v.report))
      .catch((e) => {
        if (!ctrl.signal.aborted) fail(errMsg(e));
      });
    return () => ctrl.abort();
  }, [pid, id, list]);
  useEffect(() => {
    options(empty);
    if (!selected || !config.Connection) return;
    const ctrl = new AbortController();
    void api<{ catalog: Catalog }>(
      pid,
      "catalog?connection=" + encodeURIComponent(config.Connection),
      undefined,
      ctrl.signal,
    )
      .then((x) => options(x.catalog))
      .catch((e) => {
        if (!ctrl.signal.aborted) fail(errMsg(e));
      });
    return () => ctrl.abort();
  }, [selected, pid, config.Connection, item?.Revision]);
  async function run(action: string, data: Payload = {}) {
    if (active.current) return;
    if (dirty && action !== "save" && action !== "publish") {
      fail("Сначала сохраните черновик.");
      return;
    }
    if (
      action === "publish" &&
      !confirm(
        dirty
          ? "Сохранить изменения и опубликовать бота? Клиенты увидят обновлённое оформление и настройки."
          : "Опубликовать сохранённый черновик? Изменения затронут новые заказы.",
      )
    )
      return;
    if (action === "pause" && !confirm("Остановить бота и новые продажи?"))
      return;
    if (
      action === "restore" &&
      !confirm("Заменить черновик выбранной версией?")
    )
      return;
    active.current = true;
    setAction(action);
    lock(true);
    let persisted = false;
    fail("");
    tell("");
    try {
      if (action === "refresh") {
        await refresh(id);
        return;
      }
      if (action === "save" || action === "publish") {
        let current = item;
        const accept = (v: Item) => {
          setList((prev) =>
            prev
              ? {
                  ...prev,
                  items: prev.items.some((x) => x.ID === v.ID)
                    ? prev.items.map((x) => (x.ID === v.ID ? v : x))
                    : [v, ...prev.items],
                }
              : prev,
          );
          select(v.ID);
          set(normalize(v.Draft));
          setArt({ ...artDraft(v.Draft), custom: art.custom });
          mark(false);
          secret("");
          remove(undefined);
        };
        if (dirty || !current) {
          const Draft = await materializeArt(config, art, uploadBanner);
          const { item: saved } = await api<{ item: Item }>(pid, "save", {
            ID: id || "",
            Revision: current?.Revision || 0,
            Token: botToken,
            Draft,
          });
          if (
            !saved?.ID ||
            (id && saved.ID !== id) ||
            saved.Revision !== (current?.Revision || 0) + 1 ||
            !saved.Draft
          )
            throw Error(
              "Панель не подтвердила редакцию. Обновите список перед повтором.",
            );
          current = saved;
          accept(saved);
          persisted = true;
        }
        if (action === "publish" && current) {
          const { item: live } = await api<{ item: Item }>(pid, action, {
            ID: current.ID,
            Revision: current.Revision,
          });
          if (
            !live ||
            live.ID !== current.ID ||
            !live.Running ||
            live.Published !== live.Revision ||
            live.Revision !== current.Revision + 1
          )
            throw Error(
              "Публикация не подтверждена. Проверьте состояние бота.",
            );
          accept(live);
          tell("Бот опубликован. Версия " + live.Published + ".");
        } else
          tell(
            "Черновик сохранён. Чтобы клиенты увидели изменения, опубликуйте бота.",
          );
        return;
      }
      const res = await api<{ item?: Item; preview?: Preview }>(pid, action, {
        ID: id || "",
        Revision: item?.Revision ?? 0,
        ...data,
      });
      if (action === "merchant-check") {
        tell("Касса подтвердила доступ к API. Платёж не создавался.");
        return;
      }
      if (action === "delete-preview") {
        remove(res.preview);
        return;
      }
      mark(false);
      secret("");
      const next = action === "delete" ? "" : res.item?.ID || id;
      if (!next) select("");
      await refresh(next);
      tell(
        (
          {
            merchant: "Настройки кассы сохранены.",
            reserve:
              "Сумма зарезервирована. Подтвердите выплату после перевода.",
            settle: "Выплата учтена.",
            delete: "Запущено удаление. Обновите список для проверки.",
          } as Record<string, string>
        )[action] || "Изменения сохранены.",
      );
    } catch (e) {
      fail(
        (persisted ? "Черновик сохранён. Публикация не подтверждена. " : "") +
          errMsg(e),
      );
    } finally {
      setAction("");
      active.current = false;
      lock(false);
    }
  }
  const msg = error ? (
    <div className={s.warn} role="alert">
      {error}
    </div>
  ) : notice ? (
    <div className={s.note} role="status">
      {notice}
    </div>
  ) : null;
  const reload = (
    <Button
      variant="outline"
      loading={busy}
      leftIcon={<RefreshCw size={16} />}
      onClick={() => run("refresh")}
    >
      Обновить
    </Button>
  );
  if (!list)
    return (
      <div className={s.stack}>
        {msg || "Загружаем франшизы…"}
        {error && reload}
      </div>
    );
  if (!selected) {
    const rows = list.items.filter((x) =>
      [x.Username, x.Draft.Name, x.Draft.Business?.Partner, x.Draft.Domain]
        .join(" ")
        .toLowerCase()
        .includes(query.trim().toLowerCase()),
    );
    const values = Object.values(items),
      complete = values.length === list.items.length;
    const due = (c: string) =>
      values
        .flatMap((x) => x.Balances ?? [])
        .reduce(
          (a, v) => a + (v.Currency === c ? Math.max(0, v.Available) : 0),
          0,
        );
    return (
      <div className={s.root} data-franchises>
        <link rel="stylesheet" href="/assets/franchise/typography.css" />
        <div className={s.spread}>
          <h1>Франшизы</h1>
          <div className={s.row}>
            {reload}
            {list.canBill && (
              <Button
                leftIcon={<Plus size={17} />}
                onClick={() => open(undefined, 0)}
              >
                Новая франшиза
              </Button>
            )}
          </div>
        </div>
        {msg}
        {list.canBill ? (
          <div className={s.stats}>
            <Stat
              name="Новых клиентов за 30 дней"
              value={
                complete ? values.reduce((n, x) => n + x.NewClients, 0) : "—"
              }
            />
            <Stat
              name="Продажи сайта"
              value={
                complete ? money(values.reduce((n, x) => n + x.RUB, 0)) : "—"
              }
              detail="За всё время"
            />
            <Stat
              name="К выплате · сайт"
              value={complete ? money(due("RUB")) : "—"}
            />
            <Stat
              name="Активных подписок"
              value={complete ? values.reduce((n, x) => n + x.Active, 0) : "—"}
            />
          </div>
        ) : (
          <p>
            Просмотр проекта. Для изменений войдите под главным администратором
            панели.
          </p>
        )}
        <Input
          placeholder="Название, домен, бот или Telegram ID владельца"
          value={query}
          onChange={(e) => search(e.target.value)}
        />
        <div className={s.table}>
          <table>
            <thead>
              <tr>
                {[
                  "Франшиза",
                  "Владелец",
                  "Клиенты",
                  "К выплате",
                  "Бот",
                  "",
                ].map((h) => (
                  <th key={h}>{h}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((x) => {
                const v = items[x.ID];
                return (
                  <tr key={x.ID}>
                    <td>
                      <button className={s.name} onClick={() => open(x)}>
                        {x.Draft.Name}
                      </button>
                      <small>{x.Draft.Domain || "Домен не задан"}</small>
                    </td>
                    <td>
                      {x.Draft.Business?.Partner || "Не задан"}
                      <small>
                        {(x.Draft.Business?.Rate || 0) / 100}% · черновик
                      </small>
                    </td>
                    <td>
                      {v?.Clients ?? "—"}
                      {v && <small>+{v.NewClients} за месяц</small>}
                    </td>
                    <td>
                      {v
                        ? (v.Balances?.map((y) => (
                            <div
                              key={y.Beneficiary + y.Currency}
                              className={s.highlight}
                            >
                              {money(y.Available, y.Currency)} · {y.Beneficiary}
                            </div>
                          )) ?? "Нет начислений")
                        : "—"}
                    </td>
                    <td>
                      <State item={x} />
                      <small>{x.Username && "@" + x.Username}</small>
                    </td>
                    <td>
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => open(x)}
                      >
                        Открыть
                      </Button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
        {!rows.length && (
          <p>
            {query
              ? "Ничего не найдено"
              : "Создайте первую франшизу и сохраните черновик для настройки касс."}
          </p>
        )}
      </div>
    );
  }
  const view = config.Screens[screen] || {
    Text: "",
    Image: "",
    ImageVersion: "",
    Buttons: [],
  };
  const setScreen = (patch: Partial<typeof view>) =>
    update({ Screens: { ...config.Screens, [screen]: { ...view, ...patch } } });
  const days = report?.Days?.slice(-30) || [],
    values = days.map((d) => (metric === "RUB" ? d.RUB : d.New) || 0),
    max = Math.max(1, ...values);
  const canUpload = !!(
    id &&
    (item?.Published || item?.Bound) &&
    editable &&
    config.Domain &&
    item.Draft.Domain === config.Domain
  );
  async function uploadBanner(file: Blob) {
    if (!id || !item || !canUpload)
      throw Error("Сначала подтвердите домен для загрузки баннеров.");
    if (file.size > 2 * 1024 * 1024) throw Error("Баннер больше 2 МБ.");
    const res = await fetch(
      "/api/v1/franchises/banner?id=" +
        encodeURIComponent(id) +
        "&revision=" +
        item.Revision,
      {
        method: "POST",
        headers: {
          "X-Axottle-Project": pid,
          "Content-Type":
            file.type === "image/x-icon" ? file.type : "image/jpeg",
        },
        body: file,
        signal: AbortSignal.timeout(32000),
      },
    );
    const result = await res.json();
    if (
      !res.ok ||
      result.project !== pid ||
      !result.url ||
      new URL(result.url).hostname !== config.Domain
    )
      throw Error(result.error || "Проверьте домен и версию франшизы.");
    return result.url as string;
  }
  async function manualBanner(file: File) {
    if (active.current) return;
    const scope = ++bannerScope.current;
    active.current = true;
    lock(true);
    try {
      const Image = await uploadBanner(file);
      if (scope !== bannerScope.current) throw Error("Сменился черновик");
      setScreen({
        Image,
        ImageVersion: String(Date.now()),
        ArtScene: undefined,
      });
      setArt((old) => ({
        ...old,
        selected: { ...old.selected, [screen]: "" },
      }));
    } finally {
      active.current = false;
      lock(false);
    }
  }
  const published = !!item?.Running && item.Published === item.Revision;
  const waiting = busy || generating;
  return (
    <PanelEditor project={pid} tag="div" hasChanges={dirty || waiting}>
      <div className={s.root} data-franchises>
        <link rel="stylesheet" href="/assets/franchise/typography.css" />
        <div className={s.spread}>
          <Button
            variant="ghost"
            leftIcon={<ArrowLeft size={17} />}
            disabled={waiting}
            onClick={() => {
              if (!dirty || confirm("Выйти без сохранения?")) {
                mark(false);
                select("");
                secret("");
                fail("");
                tell("");
              }
            }}
          >
            Все франшизы
          </Button>
          <div className={s.row}>
            {item && !dirty && tab !== 8 && reload}
            {editable && (
              <>
                <Button
                  variant="outline"
                  loading={pendingAction === "save"}
                  disabled={
                    waiting || (!dirty && !!item) || !config.Name.trim()
                  }
                  onClick={() => run("save")}
                >
                  Сохранить черновик
                </Button>
                {item && (
                  <Button
                    loading={pendingAction === "publish"}
                    disabled={
                      waiting || (!dirty && published) || !config.Name.trim()
                    }
                    onClick={() => run("publish")}
                  >
                    Опубликовать бота
                  </Button>
                )}
              </>
            )}
          </div>
        </div>
        <div className={s.spread}>
          <div>
            <h1>{config.Name || "Новая франшиза"}</h1>
            <small>
              {item?.Username ? "@" + item.Username + " · " : ""}
              {pendingAction === "save"
                ? "Сохраняем черновик…"
                : pendingAction === "publish"
                  ? "Публикуем бота…"
                  : dirty
                    ? "Изменения не сохранены"
                    : published
                      ? "Все изменения опубликованы · версия " + item?.Published
                      : item
                        ? "Черновик сохранён · " +
                          (item.Running
                            ? "у клиентов версия " + item.Published
                            : "бот не запущен")
                        : "Новый черновик"}
            </small>
          </div>
          {item && <State item={item} />}
        </div>
        {item?.Fault && <div className={s.warn}>{item.Fault}</div>}
        <SectionNav>
          {[0, 1, 2, 3, 4, 5, 8, 6, 7].map((i) => {
            const t = tabs[i];
            const Icon = glyphs[i];
            return (
              <button
                key={i}
                aria-pressed={tab === i}
                disabled={waiting || (!list.canBill && [2, 3].includes(i))}
                onClick={() => show(i)}
              >
                <Icon size={16} />
                {t}
              </button>
            );
          })}
        </SectionNav>
        {msg}
        {!list.canBill && (
          <div className={s.note}>
            Режим просмотра. Изменять настройки и управлять расчётами может
            главный администратор.
          </div>
        )}
        <fieldset
          disabled={!list.canBill || (!!item?.Deleting && tab !== 7)}
          inert={waiting}
          className={s.stack}
          style={{ padding: 0, margin: 0, border: 0, minInlineSize: 0 }}
        >
          {tab === 0 && (
            <>
              {summary && (
                <div className={s.stats}>
                  <Stat
                    name="Клиентов"
                    value={summary.Clients}
                    detail={"Активных · " + summary.Active}
                  />
                  <Stat
                    name="Новых за 30 дней"
                    value={summary.NewClients}
                    detail={"Первых оплат · " + summary.FirstOrders}
                  />
                  <Stat name="Продажи сайта" value={money(summary.RUB)} />
                  <Stat
                    name="Касс включено"
                    value={
                      summary.Merchants?.filter((m) => m.Enabled).length || 0
                    }
                  />
                </div>
              )}
              <div className={s.grid}>
                <div className={s.card}>
                  <h2>Параметры сервиса</h2>
                  <label>
                    Название
                    <Input
                      name="franchiseName"
                      value={config.Name}
                      maxLength={48}
                      onChange={(e) => update({ Name: e.target.value })}
                    />
                  </label>
                  <label>
                    Поддержка · HTTPS
                    <Input
                      type="url"
                      value={config.Support}
                      placeholder="https://t.me/…"
                      onChange={(e) =>
                        update({ Support: e.target.value.trim() })
                      }
                    />
                  </label>
                  <label>
                    Подключение Remnawave
                    <Select
                      disabled={!!item?.Published}
                      value={config.Connection}
                      options={(list.connections || []).map((x) => ({
                        value: x.id,
                        label: x.name,
                      }))}
                      onChange={(Connection) => {
                        if (
                          !config.Connection ||
                          confirm(
                            "При смене подключения выбор сквадов нужно будет проверить заново.",
                          )
                        )
                          update({ Connection, External: "" });
                      }}
                    />
                  </label>
                  <label>
                    Внешний сквад
                    <Select
                      disabled={!!item?.Published}
                      value={config.External}
                      options={[
                        { value: "", label: "Создать автоматически" },
                        ...(catalog.External || []).map((x) => ({
                          value: x.uuid,
                          label: x.name,
                        })),
                      ]}
                      onChange={(External) => update({ External })}
                    />
                  </label>
                  {!config.External && (
                    <Button
                      variant="outline"
                      disabled={!editable || !id || dirty || !config.Connection}
                      onClick={() => run("provision")}
                    >
                      Создать сквад и страницу
                    </Button>
                  )}
                  <p>
                    Сохраните подключение, создайте сквад и страницу. Затем
                    выберите ноду, тарифы, домен и бота.
                  </p>
                </div>
                <div className={s.stack}>
                  <div className={s.card}>
                    <div className={s.spread}>
                      <h2>За 30 дней</h2>
                      <Select
                        value={metric}
                        onChange={setMetric}
                        options={[
                          { value: "New", label: "Новые клиенты" },
                          { value: "RUB", label: "Продажи на сайте, ₽" },
                        ]}
                      />
                    </div>
                    {days.length ? (
                      <>
                        <div className={s.chart}>
                          {days.map((d, i) => (
                            <span
                              key={d.Day}
                              title={
                                d.Day +
                                " · " +
                                d.New +
                                " клиентов · " +
                                money(d.RUB || 0, "RUB")
                              }
                              style={{
                                height:
                                  Math.max(1, (values[i] / max) * 100) + "%",
                                opacity: values[i] ? 1 : 0.2,
                              }}
                            />
                          ))}
                        </div>
                        <div className={s.spread}>
                          <small>{days[0].Day}</small>
                          <small>{days.at(-1)?.Day}</small>
                        </div>
                      </>
                    ) : (
                      <p>
                        {id && !report
                          ? "Загрузка статистики…"
                          : "Данные появятся после регистрации клиентов."}
                      </p>
                    )}
                  </div>
                  <div className={s.card}>
                    <h2>Готовность к запуску</h2>
                    {[
                      [
                        !!list.nodes?.some(
                          (n) => n.ID === config.Node && n.Ready,
                        ),
                        config.Node ? "Агент выбранной ноды" : "Выбрать ноду",
                        6,
                      ],
                      [
                        !!item?.HasToken,
                        item?.HasToken
                          ? "Токен бота сохранён"
                          : "Подключить бота",
                        5,
                      ],
                      [
                        !!config.External,
                        config.External ? "Внешний сквад" : "Назначить сквад",
                        0,
                      ],
                      [
                        !!item?.Bound &&
                          item.Draft.Domain === config.Domain &&
                          item.Draft.External === config.External,
                        config.Domain
                          ? "Привязка домена"
                          : config.Plans.length
                            ? "Укажите домен для оплаты"
                            : "Свой домен по желанию",
                        4,
                      ],
                      [
                        (!!config.Plans.length || !!config.Trial) &&
                          config.Plans.every((p) => !!p.Kopecks),
                        "Тарифы",
                        1,
                      ],
                      ...(list.canBill && config.Plans.some((p) => !!p.Kopecks)
                        ? [
                            [
                              !!summary?.Merchants?.some((m) => m.Enabled),
                              "Приём оплаты на сайте",
                              2,
                            ],
                          ]
                        : []),
                    ].map(([ok, text, k]) => (
                      <button
                        type="button"
                        className={s.spread}
                        key={String(text)}
                        onClick={() => show(Number(k))}
                      >
                        <StatusLabel tone={ok ? "ok" : "muted"}>
                          {text}
                        </StatusLabel>
                        <span className={s.highlight}>Открыть →</span>
                      </button>
                    ))}
                  </div>
                </div>
              </div>
            </>
          )}
          {tab === 1 && (
            <div className={s.split}>
              <div className={s.stack}>
                <CatalogPreset
                  defaults={list.defaults}
                  config={config}
                  update={update}
                />
                {config.Plans.map((p, i) => (
                  <Tariff
                    key={i}
                    p={p}
                    cat={catalog}
                    onChange={(v) =>
                      update({
                        Plans: config.Plans.map((x, j) =>
                          i === j ? { ...x, ...v } : x,
                        ),
                      })
                    }
                    onRemove={() =>
                      update({ Plans: config.Plans.filter((_, j) => i !== j) })
                    }
                  />
                ))}
                <Button
                  variant="outline"
                  leftIcon={<Plus size={17} />}
                  disabled={config.Plans.length >= 25}
                  onClick={() => update({ Plans: [...config.Plans, plan()] })}
                >
                  Тариф
                </Button>
                {config.Trial ? (
                  <Tariff
                    p={config.Trial}
                    trial
                    cat={catalog}
                    onChange={(v) =>
                      update({ Trial: { ...config.Trial!, ...v } })
                    }
                    onRemove={() => update({ Trial: null })}
                  />
                ) : (
                  <Button
                    variant="outline"
                    onClick={() => update({ Trial: plan(true) })}
                  >
                    Добавить пробный период
                  </Button>
                )}
              </div>
              <div className={s.stack}>
                <CabinetSettings
                  defaults={list.defaults}
                  catalog={catalog}
                  config={config}
                  update={update}
                />
                <Rules
                  b={b}
                  plans={config.Plans}
                  set={(v) => update({ Business: { ...b, ...v } })}
                />
              </div>
            </div>
          )}
          {[2, 3].includes(tab) &&
            (!summary ? (
              <p>
                {!id
                  ? "Сначала сохраните франшизу."
                  : "Ожидание финансовой сводки. При ошибке обновите данные."}
              </p>
            ) : dirty ? (
              <p>Сохраните черновик перед работой с кассами и выплатами.</p>
            ) : tab === 2 ? (
              <Registers
                key={item?.Revision}
                summary={summary}
                run={run}
                domain={config.Domain}
              />
            ) : report ? (
              <Finance summary={summary} report={report} run={run} />
            ) : (
              <p>Загрузка заказов…</p>
            ))}
          {tab === 4 && (
            <div className={s.split}>
              <div className={s.stack}>
                <div className={s.card}>
                  <h2>Домен выдачи</h2>
                  <label>
                    Свой домен
                    <Input
                      value={config.Domain}
                      placeholder="sub.example.org"
                      onChange={(e) =>
                        update({ Domain: e.target.value.toLowerCase().trim() })
                      }
                    />
                  </label>
                  {(list.edge?.IP || config.PartnerDomain) && (
                    <label>
                      <input
                        type="checkbox"
                        checked={!!config.PartnerDomain}
                        onChange={(e) =>
                          update({ PartnerDomain: e.target.checked })
                        }
                      />{" "}
                      Домен партнёра
                    </label>
                  )}
                  {config.PartnerDomain ? (
                    !list.edge?.IP ? (
                      <p>Подключите сервер выдачи для доменов партнёров.</p>
                    ) : dirty || !id || !list.edge.TXT?.[id] ? (
                      <p>
                        Введите домен и сохраните черновик, чтобы получить две
                        записи для DNS.
                      </p>
                    ) : (
                      <>
                        <p>
                          Передайте владельцу домена обе записи. Укажите полные
                          имена без проксирования. Удалите лишние A и AAAA.
                          Сохраните TXT для повторных проверок.
                        </p>
                        <label>
                          A · {config.Domain}
                          <Input
                            readOnly
                            value={list.edge.IP}
                            onFocus={(e) => e.target.select()}
                          />
                        </label>
                        <label>
                          TXT · _axottle.{config.Domain}
                          <Input
                            readOnly
                            value={list.edge.TXT[id]}
                            onFocus={(e) => e.target.select()}
                          />
                        </label>
                        <p>
                          После обновления DNS запустите проверку HTTPS.
                          Сертификат выпустится автоматически. Опубликуйте
                          настройки, чтобы открыть кабинет.
                        </p>
                      </>
                    )
                  ) : (
                    <p>
                      Управляемые зоны ·{" "}
                      {list.zones?.[config.Connection]?.join(", ") || "нет"}.
                      Для поддомена запись создаётся при привязке.
                    </p>
                  )}
                  <Button
                    variant="outline"
                    disabled={
                      !editable ||
                      !id ||
                      dirty ||
                      !config.Domain ||
                      !config.External
                    }
                    onClick={() => run("bind")}
                  >
                    Привязать и проверить HTTPS
                  </Button>
                </div>
                <div className={s.card}>
                  <h2>Оформление</h2>
                  <Button
                    variant="outline"
                    leftIcon={<Palette size={16} />}
                    onClick={() => show(8)}
                  >
                    Генератор оформления
                  </Button>
                  <label>
                    Страница
                    <Select
                      value={b.Theme}
                      options={[
                        { value: "", label: "Стандартная Remnawave" },
                        { value: "horizon", label: "Горизонт" },
                        { value: "north", label: "Горизонт · Север" },
                        { value: "orbit", label: "Горизонт · Орбита" },
                        { value: "forma", label: "Горизонт · Янтарь" },
                      ]}
                      onChange={(Theme) =>
                        update({ Business: { ...b, Theme } })
                      }
                    />
                  </label>
                  {b.Theme && (
                    <label>
                      Заголовок страницы
                      <Input
                        value={b.PageTitle || ""}
                        maxLength={60}
                        placeholder="Моя подписка"
                        onChange={(e) =>
                          update({
                            Business: { ...b, PageTitle: e.target.value },
                          })
                        }
                      />
                    </label>
                  )}
                  <label>
                    Адрес логотипа · HTTPS
                    <Input
                      value={config.Logo}
                      onChange={(e) => {
                        update({
                          Logo: e.target.value.trim(),
                          BotAvatar: undefined,
                        });
                        setArt((old) => ({ ...old, avatar: false }));
                      }}
                    />
                  </label>
                  <label>
                    Цвет оформления
                    <Input
                      value={b.Accent}
                      maxLength={7}
                      placeholder="#116456"
                      onChange={(e) =>
                        update({ Business: { ...b, Accent: e.target.value } })
                      }
                    />
                  </label>
                  <p>
                    Название берётся из настроек сервиса. В «Горизонте» видны
                    только ваша подписка, инструкции и поддержка.
                  </p>
                </div>
              </div>
              <div className={s.card}>
                <h2>Предпросмотр</h2>
                {b.Theme ? (
                  <iframe
                    key={JSON.stringify([
                      config.Name,
                      config.Logo,
                      b.Theme,
                      b.Accent,
                      b.PageTitle,
                    ])}
                    title="Предпросмотр страницы подписки"
                    sandbox="allow-scripts"
                    className={s.horizon}
                    src={
                      "/axottle-assets/franchise-preview.html#" +
                      new URLSearchParams({
                        brand: config.Name,
                        logo: config.Logo,
                        theme: b.Theme,
                        accent: b.Accent,
                        title: b.PageTitle || "",
                      }).toString()
                    }
                  />
                ) : (
                  <p>
                    Используется страница, назначенная внешнему скваду в
                    Remnawave.
                  </p>
                )}
              </div>
            </div>
          )}

          {tab === 8 && (
            <Artwork
              key={id || "new"}
              config={config}
              ready={canUpload}
              draft={art}
              onWork={generate}
              change={(patch, next) => {
                setArt(next);
                update(patch);
              }}
            />
          )}
          {tab === 5 && (
            <div className={s.split}>
              <div className={s.stack}>
                <div className={s.card}>
                  <h2>Подключение Telegram</h2>
                  <details>
                    <summary>О сервисе и документы</summary>
                    <p>
                      Проверьте документы HideNet, условия и часы работы перед
                      публикацией. Их можно заменить у этой франшизы.
                    </p>
                    <label>
                      Конфиденциальность
                      <Input
                        type="url"
                        value={config.Privacy || ""}
                        onChange={(e) =>
                          update({ Privacy: e.target.value.trim() })
                        }
                      />
                    </label>
                    <label>
                      Соглашение
                      <Input
                        type="url"
                        value={config.Agreement || ""}
                        onChange={(e) =>
                          update({ Agreement: e.target.value.trim() })
                        }
                      />
                    </label>
                    <Button
                      variant="outline"
                      onClick={() => {
                        if (
                          confirm(
                            "Заменить тексты и кнопки «О сервисе», помощи и ссылки документов в черновике?",
                          )
                        ) {
                          update({
                            Privacy: list.defaults.Privacy,
                            Agreement: list.defaults.Agreement,
                            Screens: {
                              ...config.Screens,
                              about: {
                                ...config.Screens.about,
                                Text: list.defaults.About.Text,
                                Buttons: list.defaults.About.Buttons,
                              },
                              help: {
                                ...config.Screens.help,
                                Text: list.defaults.Help.Text,
                                Buttons: list.defaults.Help.Buttons,
                              },
                            },
                          });
                          pick("about");
                        }
                      }}
                    >
                      Вернуть исходные тексты и ссылки
                    </Button>
                  </details>
                  <label>
                    Токен BotFather
                    <Input
                      type="password"
                      autoComplete="new-password"
                      value={botToken}
                      disabled={!editable || item?.Running}
                      placeholder={
                        item?.HasToken ? "Сохранён" : "Введите токен"
                      }
                      onChange={(e) => {
                        secret(e.target.value);
                        mark(true);
                      }}
                    />
                  </label>
                  <small>
                    Для смены токена приостановите бота. Сменить его ID в
                    существующей франшизе нельзя.
                  </small>
                </div>
                <div className={s.card}>
                  <h2>Меню и сообщения</h2>
                  <Button
                    variant="outline"
                    leftIcon={<Palette size={16} />}
                    onClick={() => show(8)}
                  >
                    Генератор оформления
                  </Button>
                  <ArtTools upload={canUpload ? manualBanner : undefined} />
                  <Select
                    value={screen}
                    onChange={(v) => {
                      bannerScope.current++;
                      pick(v);
                    }}
                    options={[
                      ...new Set([
                        ...Object.keys(screenNames),
                        ...Object.keys(config.Screens),
                      ]),
                    ].map((k) => ({ value: k, label: screenNames[k] || k }))}
                  />
                  <label>
                    Текст ·{" "}
                    {"{name}, {date}, {service}, {max_devices}, {extra}"}
                    <textarea
                      value={view.Text}
                      maxLength={640}
                      onChange={(e) => setScreen({ Text: e.target.value })}
                    />
                  </label>
                  <label>
                    Баннер · HTTPS
                    <Input
                      value={view.Image}
                      onChange={(e) => {
                        setScreen({
                          Image: e.target.value.trim(),
                          ArtScene: undefined,
                        });
                        setArt((old) => ({
                          ...old,
                          selected: { ...old.selected, [screen]: "" },
                        }));
                      }}
                    />
                  </label>
                  <Button
                    variant="outline"
                    disabled={!view.Image}
                    onClick={() =>
                      setScreen({ ImageVersion: "refresh_" + Date.now() })
                    }
                  >
                    Обновить кэш фото при публикации
                  </Button>
                  {view.Buttons.map((v, i) => {
                    const change = (val: Partial<typeof v>) =>
                      setScreen({
                        Buttons: view.Buttons.map((a, j) =>
                          j === i ? { ...a, ...val } : a,
                        ),
                      });
                    const swap = (j: number) => {
                      const buttons = view.Buttons.slice();
                      [buttons[i], buttons[j]] = [buttons[j], buttons[i]];
                      setScreen({ Buttons: buttons });
                    };
                    return (
                      <div key={i} className={s.card}>
                        <div className={s.grid}>
                          <label>
                            Кнопка
                            <Input
                              maxLength={44}
                              value={v.Label}
                              onChange={(e) =>
                                change({ Label: e.target.value })
                              }
                            />
                          </label>
                          <label>
                            Действие
                            <Select
                              value={v.Action}
                              options={[
                                ...new Set([
                                  ...Object.keys(actions),
                                  ...Object.keys(config.Screens),
                                ]),
                              ].map((k) => ({
                                value: k,
                                label: actions[k] || k,
                              }))}
                              onChange={(Action) => {
                                change({ Action });
                                if (
                                  !config.Screens[Action] &&
                                  screenNames[Action]
                                )
                                  update({
                                    Screens: {
                                      ...config.Screens,
                                      [screen]: {
                                        ...view,
                                        Buttons: view.Buttons.map((a, j) =>
                                          j === i ? { ...a, Action } : a,
                                        ),
                                      },
                                      [Action]: fresh(list.defaults).Screens[
                                        Action
                                      ],
                                    },
                                  });
                              }}
                            />
                          </label>
                        </div>
                        <label>
                          Значок · эмодзи, ID или «-» для скрытия
                          <Input
                            value={v.Icon || ""}
                            placeholder={
                              config.Icons[v.Action] ||
                              list.icons[v.Action]?.Glyph ||
                              "По умолчанию"
                            }
                            onChange={(e) => change({ Icon: e.target.value })}
                          />
                        </label>
                        <label className={s.check}>
                          <input
                            type="checkbox"
                            checked={v.Pair}
                            onChange={(e) => change({ Pair: e.target.checked })}
                          />
                          Рядом с предыдущей
                        </label>
                        <div className={s.row}>
                          <Button
                            variant="outline"
                            size="sm"
                            disabled={!i}
                            onClick={() => swap(i - 1)}
                          >
                            Выше
                          </Button>
                          <Button
                            variant="outline"
                            size="sm"
                            disabled={i === view.Buttons.length - 1}
                            onClick={() => swap(i + 1)}
                          >
                            Ниже
                          </Button>
                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() =>
                              setScreen({
                                Buttons: view.Buttons.filter((_, j) => i !== j),
                              })
                            }
                          >
                            Убрать
                          </Button>
                        </div>
                      </div>
                    );
                  })}
                  <Button
                    variant="outline"
                    disabled={view.Buttons.length >= 18}
                    onClick={() =>
                      setScreen({
                        Buttons: [
                          ...view.Buttons,
                          {
                            Label: "Главное меню",
                            Action: "home",
                            Icon: "",
                            Pair: false,
                          },
                        ],
                      })
                    }
                  >
                    Добавить кнопку
                  </Button>
                  {["messages", "buttons"].map((group) => {
                    const textIcons = group === "messages";
                    return (
                      <details key={group}>
                        <summary>
                          {textIcons
                            ? "Эмодзи в сообщениях"
                            : "Значки на кнопках"}
                        </summary>
                        <p>
                          Укажите ID кастомного эмодзи или обычный значок.
                          Пустое поле возвращает исходный значок, минус
                          отключает его.
                        </p>
                        {textIcons && (
                          <p>
                            В «О сервисе» и «Помощи» строки со ⭐️ в начале
                            используют значки из шаблона по порядку. В Telegram
                            оформление зависит от прав бота.
                          </p>
                        )}
                        <div className={s.grid}>
                          {Object.entries(list.icons)
                            .filter(
                              ([k]) =>
                                k !== "servers" &&
                                k.startsWith("msg_") === textIcons,
                            )
                            .sort(([, a], [, b]) =>
                              a.Name.localeCompare(b.Name, "ru"),
                            )
                            .map(([k, v]) => (
                              <label key={k}>
                                {v.Name}
                                <Input
                                  value={config.Icons[k] || ""}
                                  placeholder={v.Glyph + " " + v.ID}
                                  onChange={(e) =>
                                    update({
                                      Icons: {
                                        ...config.Icons,
                                        [k]: e.target.value,
                                      },
                                    })
                                  }
                                />
                              </label>
                            ))}
                        </div>
                      </details>
                    );
                  })}
                </div>
              </div>
              <div className={s.card}>
                <SectionNav>
                  <button aria-pressed={!role} onClick={() => roleView(false)}>
                    Клиент
                  </button>
                  <button aria-pressed={role} onClick={() => roleView(true)}>
                    Партнёр
                  </button>
                </SectionNav>
                <div className={s.preview + " " + s.chat}>
                  <article>
                    <b>{config.Name}</b>
                    {role
                      ? "Кабинет партнёра\nКлиенты · Новые за 30 дней\nДоля · " +
                        b.Rate / 100 +
                        "%\nНачислено · Ожидает · В резерве\nВыплачено · Баланс"
                      : view.Text.replaceAll("{name}", "Алексей")
                          .replaceAll("{service}", config.Name)
                          .replaceAll("{date}", "18.01.2027")
                          .replaceAll(
                            "{max_devices}",
                            String(config.Cabinet?.MaxDevices || 15),
                          )
                          .replaceAll(
                            "{extra}",
                            config.Cabinet?.ExtraName || "Белые списки",
                          )}
                    {!role && view.Image.startsWith("https://") && (
                      <img
                        src={view.Image}
                        alt="Баннер"
                        referrerPolicy="no-referrer"
                      />
                    )}
                  </article>
                  {role ? (
                    <>
                      <div className={s.row}>
                        <span>Обновить</span>
                      </div>
                      <div className={s.row}>
                        <span>Назад</span>
                      </div>
                    </>
                  ) : (
                    view.Buttons.filter(
                      (b) => !config.Cabinet?.Enabled || b.Action !== "buy",
                    )
                      .reduce<(typeof view.Buttons)[]>((groups, x) => {
                        if (x.Pair && groups.at(-1)?.length === 1)
                          groups.at(-1)!.push(x);
                        else groups.push([x]);
                        return groups;
                      }, [])
                      .map((g, j) => (
                        <div key={j} className={s.row}>
                          {g.map((v, i) => {
                            const icon =
                              v.Icon ||
                              config.Icons[v.Action] ||
                              list.icons[v.Action]?.Glyph ||
                              "";
                            return (
                              <span key={i}>
                                {icon === "-"
                                  ? ""
                                  : /^\d+$/.test(icon)
                                    ? "◈"
                                    : icon}{" "}
                                {v.Label}
                              </span>
                            );
                          })}
                        </div>
                      ))
                  )}
                </div>
                <p>
                  Партнёр видит статистику и только свои суммы. Назначьте
                  Telegram ID в тарифах. Цены, ключи и выплаты управляются из
                  панели.
                </p>
              </div>
            </div>
          )}
          {tab === 6 && (
            <section className={s.card}>
              <div className={s.spread}>
                <h2>Размещение бота</h2>
                <a href="/new/nodes" className={s.highlight}>
                  Управление нодами →
                </a>
              </div>
              <p>
                Для нового сервера в мастере установки выберите «Только боты».
                Одна нода может обслуживать несколько ботов. У каждого свои
                настройки, кассы и очередь. Действующие привязки к обычным нодам
                поддерживаются.
              </p>
              {list.nodes?.map((v) => (
                <div key={v.ID} className={s.spread}>
                  <div>
                    <h3>
                      {v.Name} · {v.Bots ? "Только боты" : "Общая нода"}
                    </h3>
                    <StatusLabel tone={v.Ready ? "ok" : "muted"}>
                      {v.Ready ? "Агент на связи" : "Агент недоступен"}
                    </StatusLabel>
                    {list.items
                      .filter((x) => (x.LiveNode || x.Draft.Node) === v.ID)
                      .map((x) => (
                        <div key={x.ID}>
                          <strong>{x.Draft.Name}</strong> · <State item={x} />
                          <small>
                            {" "}
                            {x.Fault || (x.Last ? date(x.Last) : "")}
                          </small>
                        </div>
                      ))}
                  </div>
                  <Button
                    variant={config.Node === v.ID ? "primary" : "outline"}
                    disabled={!v.Ready || config.Node === v.ID}
                    onClick={() => update({ Node: v.ID })}
                  >
                    {config.Node === v.ID ? "Выбрана" : "Выбрать"}
                  </Button>
                </div>
              ))}
              {!list.nodes?.length && <p>В проекте ещё нет управляемых нод.</p>}
            </section>
          )}
          {tab === 7 && (
            <div className={s.stack}>
              <div className={s.card}>
                <h2>Версии</h2>
                {report?.History?.map((h) => (
                  <div key={h.Revision} className={s.spread}>
                    <span>
                      № {h.Revision} · {h.Action} · {date(h.At)}
                    </span>
                    <Button
                      disabled={!editable || dirty}
                      variant="outline"
                      onClick={() => run("restore", { Restore: h.Revision })}
                    >
                      В черновик
                    </Button>
                  </div>
                ))}
              </div>
              {id && list.canBill && (
                <div className={s.card}>
                  <h2>Управление сервисом</h2>
                  <div className={s.row}>
                    {item?.Running && (
                      <Button
                        variant="outline"
                        disabled={dirty}
                        onClick={() => run("pause")}
                      >
                        Приостановить
                      </Button>
                    )}
                    <Button
                      variant="danger"
                      disabled={dirty}
                      onClick={() => run("delete-preview")}
                    >
                      Проверить удаление
                    </Button>
                  </div>
                  {preview && (
                    <>
                      <p>
                        Клиентов · {preview.Clients}. Заказов · {preview.Orders}
                        . Подписок · {preview.Access}, активных ·{" "}
                        {preview.Active}. Файлов в кэше · {preview.Photos}.
                        Сквадов · {preview.Squads}, страниц · {preview.Pages}.
                      </p>
                      <p>
                        {[
                          ...(preview.Resources || []),
                          ...(preview.Hosts || []),
                          ...(preview.DNS || []),
                        ].join(" · ")}
                      </p>
                      <p>
                        Будут удалены настройки, ключи, история и указанные
                        ресурсы. Операция необратима.
                      </p>
                      <label>
                        Введите «{preview.Name}»
                        <Input
                          value={name}
                          onChange={(e) => confirmName(e.target.value)}
                        />
                      </label>
                      <label className={s.check}>
                        <input
                          type="checkbox"
                          checked={disconnect}
                          onChange={(e) => ack(e.target.checked)}
                        />
                        Подтверждаю отключение подписок
                      </label>
                      <Button
                        variant="danger"
                        disabled={name !== preview.Name || !disconnect}
                        onClick={() =>
                          run("delete", {
                            Digest: preview.Digest,
                            Name: name,
                            Disconnect: disconnect,
                          })
                        }
                      >
                        Удалить франшизу
                      </Button>
                    </>
                  )}
                </div>
              )}
            </div>
          )}
        </fieldset>
      </div>
    </PanelEditor>
  );
}
