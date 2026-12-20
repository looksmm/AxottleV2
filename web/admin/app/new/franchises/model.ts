export type Plan = {
  Name: string;
  Days: number;
  GB: number;
  ExtraGB: number;
  Description?: string;
  Kopecks?: number;
  PartnerRate?: number;
  Devices: number;
  Stars: number;
  Squads: string[];
  Extra: string[];
};
export type ButtonItem = {
  Label: string;
  Icon: string;
  Action: string;
  Pair: boolean;
};
export type Screen = {
  Text: string;
  Image: string;
  ImageVersion: string;
  Buttons: ButtonItem[];
};
export type Business = {
  Partner: string;
  Personal?: { Chat: string; Percent: number; Until: string }[];
  Rate: number;
  Hold: number;
  Floor: number;
  Budget: number;
  MaxDiscount: number;
  PromoPercent: number;
  PromoUses: number;
  Promo: string;
  Theme: string;
  PageTitle?: string;
  Accent: string;
};
export type Config = {
  Name: string;
  Node: string;
  Domain: string;
  External: string;
  Connection: string;
  Support: string;
  Logo: string;
  Trial: Plan | null;
  Plans: Plan[];
  Icons: Record<string, string>;
  Screens: Record<string, Screen>;
  Business: Business;
};
export type Item = {
  ID: string;
  Draft: Config;
  Revision: number;
  Published: number;
  Username: string;
  Bound: boolean;
  Running: boolean;
  HasToken: boolean;
  Deleting: boolean;
  Last: string | null;
  Fault: string;
};
export type List = {
  items: Item[];
  nodes: { ID: string; Name: string; Ready: boolean; Bots: boolean }[];
  connections: { id: string; name: string }[];
  zones: Record<string, string[]>;
  icons: Record<string, { Name: string; ID: string; Glyph: string }>;
  canBill: boolean;
};
export type Catalog = {
  Internal: { uuid: string; name: string }[];
  External: { uuid: string; name: string }[];
};
export type Balance = {
  Beneficiary: string;
  Currency: string;
  Earned: number;
  Waiting: number;
  Reserved: number;
  Paid: number;
  Available: number;
};
export type Merchant = { Provider: string; Shop: string; Enabled: boolean };
export type Summary = {
  ID: string;
  Clients: number;
  NewClients: number;
  FirstOrders: number;
  Active: number;
  RUB: number;
  XTR: number;
  Balances: Balance[] | null;
  Merchants: Merchant[] | null;
  Payouts:
    | {
        ID: string;
        Beneficiary: string;
        Currency: string;
        Reference: string;
        State: string;
        Amount: number;
        Created: string;
      }[]
    | null;
};
export type Report = {
  Days: {
    Day: string;
    New: number;
    Orders: number;
    Stars: number;
    Trials: number;
    RUB: number;
  }[];
  Orders: {
    ID: string;
    Chat: number;
    Amount: number;
    Returned: number;
    Currency: string;
    Plan: string;
    Status: string;
    Detail: string;
    At: string;
    Provider: string;
  }[];
  History: { Revision: number; At: string; Action: string }[];
};
export type Preview = {
  Name: string;
  Digest: string;
  Clients: number;
  Orders: number;
  Access: number;
  Active: number;
  Squads: number;
  Pages: number;
  Photos: number;
  Resources: string[];
  Hosts: string[];
  DNS: string[];
};
export const money = (n: number, currency = "RUB") =>
  currency === "XTR"
    ? n.toLocaleString("ru-RU") + " ★"
    : new Intl.NumberFormat("ru-RU", {
        style: "currency",
        currency: "RUB",
        minimumFractionDigits: 0,
        maximumFractionDigits: 2,
      }).format(n / 100);
export const date = (s: string) =>
  new Date(s).toLocaleString("ru-RU", {
    dateStyle: "short",
    timeStyle: "short",
  });
export const plan = (trial = false): Plan => ({
  Name: trial ? "Пробный период" : "Стандарт",
  Days: trial ? 3 : 30,
  Devices: 3,
  Stars: 0,
  Kopecks: 0,
  GB: 0,
  ExtraGB: 0,
  Squads: [],
  Extra: [],
});
export const screenNames: Record<string, string> = {
  new: "Новый клиент",
  active: "Подписчик",
  expired: "Срок истёк",
  servers: "Серверы",
  about: "О сервисе",
  help: "Помощь",
};
export const actions: Record<string, string> = {
  trial: "Пробный период",
  account: "Моя подписка",
  buy: "Купить подписку",
  invite: "Пригласить друзей",
  servers: "Серверы",
  about: "О сервисе",
  support: "Поддержка",
  home: "Главное меню",
  help: "Помощь",
};
const make = (Text: string, names: string[]): Screen => ({
  Text,
  Image: "",
  ImageVersion: "",
  Buttons: names.map((Action) => ({
    Action,
    Icon: "",
    Label: actions[Action],
    Pair: false,
  })),
});
export function fresh(): Config {
  const menu = ["buy", "servers", "invite", "about", "support"];
  return {
    Name: "",
    Node: "",
    Domain: "",
    Connection: "",
    External: "",
    Support: "",
    Logo: "",
    Trial: null,
    Plans: [plan()],
    Icons: {},
    Screens: {
      new: make("Добро пожаловать в {service}, {name}!", ["trial", ...menu]),
      active: make("Ваша подписка действует до {date}.", ["account", ...menu]),
      expired: make("Срок подписки закончился {date}.", menu),
      servers: make("Доступные серверы указаны в вашей подписке.", ["home"]),
      about: make("{service}", ["help", "home"]),
      help: make("Свяжитесь с поддержкой.", ["support", "home"]),
    },
    Business: {
      Partner: "",
      Rate: 0,
      Hold: 7,
      Floor: 0,
      Budget: 0,
      MaxDiscount: 0,
      PromoPercent: 0,
      PromoUses: 0,
      Promo: "",
      Theme: "horizon",
      Accent: "",
    },
  };
}
export function normalize(raw: Config): Config {
  const d = structuredClone(raw);
  d.Icons ??= {};
  d.Screens ??= {};
  d.Plans ??= [];
  d.Business ??= { ...fresh().Business, Theme: "" };
  for (const p of [...d.Plans, d.Trial])
    if (p) {
      p.Squads ??= [];
      p.Extra ??= [];
      p.Kopecks ??= 0;
    }
  for (const sc of Object.values(d.Screens)) sc.Buttons ??= [];
  return d;
}
export type Payload = Record<string, unknown>;
export async function api<T>(
  pid: string,
  path: string,
  body?: Payload,
  signal?: AbortSignal,
): Promise<T> {
  const r = await fetch("/api/v1/franchises" + (path ? "/" + path : ""), {
    method: body ? "POST" : "GET",
    headers: { "X-Axottle-Project": pid, "Content-Type": "application/json" },
    cache: "no-store",
    signal,
    body: body ? JSON.stringify({ ...body, Project: pid }) : undefined,
  });
  const v = await r.json().catch(() => null);
  if (!r.ok || v?.project !== pid)
    throw Error(
      v?.error ||
        "Не удалось получить ответ панели. Проверьте проект и обновите данные.",
    );
  return v;
}
