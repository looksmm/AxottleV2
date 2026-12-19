export class APIError extends Error {
  constructor(
    message: string,
    public status: number,
    public code = "",
    public task_id?: string,
    public validation?: { reasons?: { code?: string; message?: string }[] },
    public step?: string,
    public action?: string,
    public node_id?: string,
  ) {
    super(message);
  }
}
export const WORKSPACE_KEY = "axo.workspace";
const mutationListeners = new Set<() => void>();
export function onAPIMutation(listener: () => void): () => void {
  mutationListeners.add(listener);
  return () => mutationListeners.delete(listener);
}
let generation = 0;
function invalidate() {
  generation++;
  for (const listener of mutationListeners) listener();
}

// A read already in flight when a mutation starts or completes must never
// refill the cache with its stale response. Only reads are retried.
export async function readResource<T>(path: string, options: { project: string; signal: AbortSignal }): Promise<T> {
  for (;;) {
    options.signal.throwIfAborted();
    const started = generation;
    try {
      const value = await request<T>(path, options);
      if (started === generation) return value;
    } catch (e) {
      if (started === generation || options.signal.aborted || (e instanceof APIError && [401, 403].includes(e.status))) throw e;
    }
  }
}

export async function request<T>(
  path: string,
  options: {
    method?: string;
    body?: unknown;
    signal?: AbortSignal;
    project?: string;
    setupToken?: string;
    graphStamp?: string;
  } = {},
): Promise<T> {
  const method = (options.method || "GET").toUpperCase();
  const writing = method !== "GET" && method !== "HEAD";
  if (writing) invalidate();
  try {
    let project = options.project;
    if (project === undefined && typeof window !== "undefined") {
      try {
        project = sessionStorage.getItem(WORKSPACE_KEY) || "";
      } catch {}
    }
    const res = await fetch(`/api/v1/${path.replace(/^\//, "")}`, {
      method,
      credentials: "include",
      signal: options.signal,
      headers: {
        ...(options.body !== undefined
          ? { "Content-Type": "application/json" }
          : {}),
        ...(options.graphStamp ? {"X-Axottle-Graph-Stamp": options.graphStamp} : {}),
        ...(project ? { "X-Axottle-Project": project } : {}),
        ...(options.setupToken ? { "X-Axottle-Setup-Token": options.setupToken } : {}),
      },
      body: options.body === undefined ? undefined : JSON.stringify(options.body),
    });
    if (res.ok && (method === "HEAD" || res.status === 204 || res.status === 205)) return {} as T;
    let data;
    try {
      data = await res.json();
    } catch (error) {
      if (options.signal?.aborted) throw error;
      if (res.ok) {
        throw new APIError(
          writing ? "Панель не подтвердила результат. Проверьте состояние перед повтором." : "Панель вернула некорректный ответ. Обновите страницу.",
          res.status, "api.invalid_response",
        );
      }
    }
    if (!res.ok) {
      if (
        res.status === 401 &&
        typeof window !== "undefined" &&
        window.location.pathname.startsWith("/new")
      )
        window.location.replace("/login/");
      const id=(v:unknown)=>typeof v==="string" && /^[A-Za-z0-9._-]{1,128}$/.test(v) ? v : undefined;
      const reasons = data?.validation?.reasons;
      const safeReasons = Array.isArray(reasons) ? reasons.slice(0, 30).map((r) => ({
        code: id(r?.code), message: typeof r?.message === "string" ? r.message : undefined,
      })) : undefined;
      const messages = safeReasons?.map((r) => r.message) || [];
      const detail = [data?.error, data?.error_message, data?.message, ...messages]
        .filter((v): v is string => typeof v === "string" && !!v.trim());
      throw new APIError(
        Array.from(new Set(detail)).join(" ") || `HTTP ${res.status}`,
        res.status,
        id(data?.code),
        id(data?.task_id),
        safeReasons ? { reasons: safeReasons } : undefined,
        id(data?.step),id(data?.action),id(data?.node_id),
      );
    }
    const stamp = res.headers.get("X-Axottle-Graph-Stamp");
    if (stamp && data && typeof data==="object") Object.defineProperty(data,"graphStamp",{value:stamp});
    return data as T;
  } finally {
    if (writing) invalidate();
  }
}
export interface Account {
  id: string;
  username: string;
  display_name: string;
  role: string;
  status: string;
  permissions: string[];
  is_bootstrap_superuser: boolean;
  has_password: boolean;
  project_ids?: string[];
  created_at?: string;
  auth_methods?: { password: boolean; totp: boolean };
}
export interface Project {
  id: string;
  name: string;
  description: string;
  created_at: string;
  updated_at: string;
}
export interface PermissionGroup {
  key: string;
  permissions: string[];
}
