"use client";
import { productName } from "@/lib/brand";
import { useEffect, useRef, useState } from "react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import {
  Activity,
  Layers,
  Palette,
  ShieldCheck,
  Archive,
  KeyRound,
  Network,
  Cable,
  Globe2,
  QrCode,
  Store,
  FileClock,
  FolderOpen,
  Workflow,
  Home,
  LogOut,
  Menu,
  Moon,
  Settings2,
  Server,
  Sun,
  UserRound,
  UsersRound,
  X,
} from "lucide-react";
import { useAxoTheme } from "@/app/new/theme";
import { Button } from "@/components/new/button";
import { Select } from "@/components/new/select";
import { ErrorState, InlineLoader } from "@/components/new/state";
import { useI18n } from "@/lib/i18n";
import { useScrollLock } from "@/lib/new/use-scroll-lock";
import { request } from "@/lib/api";
import {
  clearResourceCache,
  openWorkspaceList,
  useSession,
  useText,
} from "@/lib/state";
import { clearAuthed } from "@/lib/session";
import { usePresentation } from "@/lib/presentation";
import { uiAsset } from "@/lib/ui-assets";
export function Shell({ children }: { children: React.ReactNode }) {
  const session = useSession(),
    text = useText(),
    path = usePathname().replace(/\/$/, "");
  const { mode, toggleMode, palette, setPalette } = useAxoTheme(),
    { lang, setLang } = useI18n();
  const [mobile, setMobile] = useState(false),
    [leaving, setLeaving] = useState(false),
    [exitError, setExitError] = useState("");
  function leaveEditor(resume: () => void) {
    return window.dispatchEvent(
      new CustomEvent("axottle:leave-editor", {
        cancelable: true,
        detail: resume,
      }),
    );
  }
  function chooseProject(id: string) {
    if (id === session.project?.id || !leaveEditor(() => chooseProject(id)))
      return;
    // Never open the previous project's resource in a different project.
    const detail = path.match(
      /^\/new\/(nodes|connection-units|node-groups)\/([^/]+)$/,
    );
    if (detail && detail[2] !== "verification") {
      openWorkspaceList("/new/" + detail[1], id);
      return;
    }
    const url = new URL(location.href);
    if (path === "/new/haproxy" && url.searchParams.has("resource")) {
      url.searchParams.delete("resource");
      history.replaceState(history.state, "", url);
    }
    session.choose(id);
  }
  const opener = useRef<HTMLButtonElement>(null);
  const closeMenu = useRef<HTMLButtonElement>(null);
  useScrollLock(mobile);
  useEffect(() => {
    if (!mobile) return;
    const screen = window.matchMedia("(min-width: 1088px)");
    const resize = () => {
      if (screen.matches) setMobile(false);
    };
    const previous = opener.current;
    closeMenu.current?.focus({ preventScroll: true });
    screen.addEventListener("change", resize);
    return () => {
      screen.removeEventListener("change", resize);
      if (!screen.matches) previous?.focus({ preventScroll: true });
    };
  }, [mobile]);
  useEffect(() => {
    setMobile(false);
  }, [path]);
  useEffect(() => {
    const close = (e: KeyboardEvent) => {
      if (e.key === "Escape") setMobile(false);
    };
    window.addEventListener("keydown", close);
    return () => window.removeEventListener("keydown", close);
  }, []);
  const presentation = usePresentation();
  const groups = [
    {
      label: text("Проект", "Project"),
      links: [
        { href: "/new", label: text("Обзор", "Overview"), icon: Home },
        {
          href: "/new/projects",
          label: text("Проекты", "Projects"),
          icon: FolderOpen,
        },
        ...(session.can("geo_assets.view")
          ? [
              {
                href: "/new/geo-assets",
                label: text("Маршрутизация", "Routing"),
                icon: Globe2,
              },
            ]
          : []),
        ...(session.can("subscription_page.view")
          ? [
              {
                href: "/new/subscription-page",
                label: text("Страница подписок", "Subscription page"),
                icon: QrCode,
              },
            ]
          : []),
        ...([
          "settings.manage",
          "nodes.operate",
          "subscribers.manage",
          "remnawave.manage",
        ].every((p) => session.can(p))
          ? [
              {
                href: "/new/franchises",
                label: text("Франшизы", "Franchises"),
                icon: Store,
              },
            ]
          : []),
        ...(session.can("statuspage.view")
          ? [{ href: "/new/statuspage", label: "Statuspage", icon: Activity }]
          : []),
      ],
    },
    {
      label: text("Инфраструктура", "Infrastructure"),
      links: [
        ...((presentation.node_agents === "enabled" ||
          presentation.workspace_tools === "enabled") &&
        session.can("nodes.view")
          ? [{ href: "/new/nodes", label: text("Ноды", "Nodes"), icon: Server }]
          : []),
        ...(presentation.flow_archives === "enabled" &&
        session.can("connection_units.view")
          ? [
              {
                href: "/new/flows",
                label: text("Архив Flow", "Flow archive"),
                icon: Workflow,
              },
            ]
          : []),
        ...(presentation.workspace_tools === "enabled" &&
        session.can("remnawave.view")
          ? [{ href: "/new/connections", label: "Remnawave", icon: Cable }]
          : []),
        ...(presentation.workspace_tools === "enabled" &&
        session.can("connection_units.view")
          ? [
              {
                href: "/new/connection-units",
                label: text("Конфиги", "Configs"),
                icon: Network,
              },
            ]
          : []),
        ...(presentation.workspace_tools === "enabled" &&
        session.can("nodes.view") &&
        session.can("connection_units.view")
          ? [{ href: "/new/mcp", label: "MCP", icon: KeyRound }]
          : []),
        ...(presentation.workspace_tools === "enabled" &&
        session.can("backups.view")
          ? [
              {
                href: "/new/backups",
                label: text("Бэкапы", "Backups"),
                icon: Archive,
              },
            ]
          : []),
        ...(session.can("accounts.manage")
          ? [
              {
                href: "/new/accounts",
                label: text("Пользователи", "Users"),
                icon: UsersRound,
              },
            ]
          : []),
      ],
    },
    {
      label: text("Управление", "Administration"),
      links: [
        ...(presentation.workspace_tools === "enabled" &&
        (session.can("health.view") || session.can("health.manage"))
          ? [
              {
                href: "/new/health",
                label: text("Доступность", "Availability"),
                icon: Activity,
              },
            ]
          : []),
        ...(presentation.workspace_tools === "enabled" &&
        session.can("nodes.view") &&
        (session.can("security.view") || session.can("security.manage"))
          ? [
              {
                href: "/new/security",
                label: text("Безопасность", "Security"),
                icon: ShieldCheck,
              },
            ]
          : []),
        ...(session.can("settings.view")
          ? [
              {
                href: "/new/settings",
                label: text("Настройки", "Settings"),
                icon: Settings2,
              },
            ]
          : []),
        ...(session.can("audit.view")
          ? [
              {
                href: "/new/audit-log",
                label: text("Журнал действий", "Audit journal"),
                icon: FileClock,
              },
            ]
          : []),
      ],
    },
  ];
  const selected = (href: string) =>
    href === path ||
    (href === "/new/nodes" &&
      /^\/new\/(nodes|agent-updates)(\/|$)/.test(path)) ||
    (href === "/new/connection-units" &&
      /^\/new\/(connection-units|node-groups|haproxy)(\/|$)/.test(path));
  async function logout() {
    if (leaving || !leaveEditor(() => void logout())) return;
    setLeaving(true);
    setExitError("");
    try {
      await request("auth/logout", { method: "POST" });
      clearResourceCache();
      clearAuthed();
      window.location.replace("/login/");
    } catch (err) {
      setExitError(err instanceof Error ? err.message : String(err));
      setLeaving(false);
    }
  }
  if (!session.ready)
    return (
      <div data-axo-new className="min-h-dvh p-10">
        <InlineLoader />
      </div>
    );
  if (session.error)
    return (
      <div data-axo-new className="min-h-dvh p-10">
        <ErrorState
          message={session.error}
          onRetry={() => window.location.reload()}
        />
      </div>
    );
  if (!session.me) return null;
  return (
    <div data-axo-new className="core-shell">
      {mobile && (
        <button
          type="button"
          aria-label={text("Закрыть меню", "Close menu")}
          className="core-scrim"
          tabIndex={-1}
          onClick={() => setMobile(false)}
        />
      )}
      <aside
        className="core-nav"
        data-open={mobile}
        id="core-navigation"
        aria-label={text("Навигация", "Navigation")}
      >
        <div className="core-brand">
          <img src={uiAsset("/logo.png")} alt="" width={40} height={40} />
          <span className="axo-brand-wordmark text-[var(--axo-text)]">
            {productName}
          </span>
          <button
            className="core-drawer-button ml-auto axo-focus-ring"
            ref={closeMenu}
            aria-label={text("Закрыть меню", "Close menu")}
            onClick={() => setMobile(false)}
          >
            <X size={20} />
          </button>
        </div>
        <nav>
          {groups.map(
            (group) =>
              group.links.length > 0 && (
                <div
                  className="core-nav-group"
                  role="group"
                  aria-label={group.label}
                  key={group.label}
                >
                  <span aria-hidden>{group.label}</span>
                  {group.links.map((item) => (
                    <Link
                      href={item.href}
                      key={item.href}
                      onClick={() => setMobile(false)}
                      aria-current={selected(item.href) ? "page" : undefined}
                    >
                      <item.icon size={17} aria-hidden />
                      {item.label}
                    </Link>
                  ))}
                </div>
              ),
          )}
        </nav>
        <div className="core-account">
          <Link
            href="/new/profile"
            onClick={() => setMobile(false)}
            aria-current={path === "/new/profile" ? "page" : undefined}
          >
            <UserRound size={17} aria-hidden />
            <span className="min-w-0">
              {text("Мой аккаунт", "My account")}
              <small className="block truncate">
                {session.me.display_name || session.me.username}
              </small>
            </span>
          </Link>
          <Button
            variant="ghost"
            size="icon"
            onClick={logout}
            loading={leaving}
            aria-label={text("Выйти", "Sign out")}
            title={text("Выйти", "Sign out")}
          >
            <LogOut size={17} />
          </Button>
          {exitError && (
            <p role="alert" className="text-xs text-[var(--axo-status-crit)]">
              {exitError}
            </p>
          )}
        </div>
      </aside>
      <div className="min-w-0" inert={mobile || undefined}>
        <header className="core-topbar">
          <Button
            variant="ghost"
            size="icon"
            className="core-drawer-button"
            ref={opener}
            aria-label={text("Открыть меню", "Open menu")}
            aria-expanded={mobile}
            aria-controls="core-navigation"
            onClick={() => setMobile(true)}
          >
            <Menu size={21} />
          </Button>
          <div className="core-project">
            <Select
              value={session.project?.id || ""}
              onChange={chooseProject}
              options={session.projects.map((p) => ({
                value: p.id,
                label: p.name,
                icon: <Layers aria-hidden size={16} />,
              }))}
              ariaLabel={text("Текущий проект", "Current project")}
              placeholder={text("Нет проектов", "No projects")}
              disabled={!session.projects.length}
            />
          </div>
          <div className="core-preferences">
            <Button
              variant="ghost"
              size="icon"
              aria-label={
                lang === "ru" ? "Switch to English" : "Переключить на русский"
              }
              onClick={() => setLang(lang === "ru" ? "en" : "ru")}
            >
              {lang.toUpperCase()}
            </Button>
            <Button
              variant="ghost"
              size="icon"
              aria-label={text("Мятная палитра", "Mint palette")}
              title={text("Мятная палитра", "Mint palette")}
              aria-pressed={palette === "mint"}
              onClick={() => setPalette(palette === "mint" ? "coral" : "mint")}
            >
              <Palette size={18} />
            </Button>
            <Button
              variant="ghost"
              size="icon"
              title={text("Переключить тему", "Toggle theme")}
              aria-label={text("Переключить тему", "Toggle theme")}
              onClick={toggleMode}
            >
              {mode === "dark" ? <Sun size={18} /> : <Moon size={18} />}
            </Button>
          </div>
        </header>
        <main className="core-content">{children}</main>
      </div>
    </div>
  );
}
