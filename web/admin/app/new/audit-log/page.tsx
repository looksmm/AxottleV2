"use client";
import { useState } from "react";
import { CheckCircle, HelpCircle, XCircle, RefreshCw } from "lucide-react";
import { Button } from "@/components/new/button";
import { Card } from "@/components/new/card";
import { PageHeader } from "@/components/new/feedback";
import { Input } from "@/components/new/input";
import { ErrorState, InlineLoader } from "@/components/new/state";
import { useI18n } from "@/lib/i18n";
import { usePresentation } from "@/lib/presentation";
import { useResource, useSession, useText } from "@/lib/state";
interface Entry {
  id: number;
  actor_type: string;
  actor_id: string;
  action: string;
  resource_type: string;
  resource_id: string;
  status?: string;
  summary?: string;
  resource_name?: string;
  created_at: string;
}
export default function Audit() {
  const presentation = usePresentation();
  const text = useText(),
    { lang } = useI18n(),
    { can } = useSession(),
    [query, setQuery] = useState("");
  const resource = useResource<{ entries: Entry[] }>(
    can("audit.view") ? "audit-log" : null,
  );
  const labels = {
    "project.created": ["Создан проект", "Project created"],
    "project.updated": ["Изменён проект", "Project updated"],
    "auth.account.created": ["Создан пользователь", "User created"],
    "auth.account.updated": ["Изменён пользователь", "User updated"],
    "auth.account.deleted": ["Удалён пользователь", "User deleted"],
    "settings.updated": ["Изменены настройки", "Settings changed"],
    "auth.password.changed": ["Изменён пароль", "Password changed"],
  } as Record<string, string[]>;
  const actionName = (v: string) => labels[v]?.[lang === "ru" ? 0 : 1] || v;
  const all = resource.data?.entries || [];
  const entries = all.filter((e) =>
    [
      e.actor_id,
      e.action,
      ...(labels[e.action] || []),
      e.resource_name,
      e.resource_type,
      e.resource_id,
      e.summary,
      e.status,
    ]
      .join(" ")
      .toLowerCase()
      .includes(query.trim().toLowerCase()),
  );
  function outcome(status?: string) {
    const good = status === "ok" || status === "success";
    const bad =
      status === "failed" || status === "error" || status === "denied";
    const Icon = good ? CheckCircle : bad ? XCircle : HelpCircle;
    return (
      <span
        className="inline-flex items-center gap-1"
        data-tone={good ? "ok" : bad ? "crit" : "muted"}
      >
        <Icon size={15} aria-hidden />
        {good
          ? text("Успешно", "Success")
          : bad
            ? text("Ошибка", "Failed")
            : text("Неизвестно", "Unknown")}
      </span>
    );
  }
  return (
    <>
      <PageHeader
        title={text("Журнал действий", "Audit journal")}
        description={text(
          "Последние 100 действий в доступных проектах",
          "The latest 100 actions in accessible projects",
        )}
        actions={
          <Button
            variant="outline"
            leftIcon={<RefreshCw size={16} />}
            onClick={resource.refresh}
            disabled={resource.loading}
          >
            {text("Обновить", "Refresh")}
          </Button>
        }
      />
      {!can("audit.view") ? (
        <Card>{text("Нет доступа к журналу", "No access to the journal")}</Card>
      ) : (
        <>
          <div className="mb-4 max-w-md">
            <Input
              aria-label={text("Поиск в журнале", "Search journal")}
              placeholder={text(
                "Найти действие или пользователя…",
                "Find an action or user…",
              )}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </div>
          {resource.loading ? (
            <InlineLoader />
          ) : resource.error ? (
            <ErrorState message={resource.error} onRetry={resource.refresh} />
          ) : (
            <Card padding="none" className="overflow-x-auto">
              <table className="core-table">
                <thead>
                  <tr>
                    <th>{text("Результат", "Result")}</th>
                    <th>{text("Время", "Time")}</th>
                    <th>{text("Пользователь", "User")}</th>
                    <th>{text("Действие", "Action")}</th>
                    <th>{text("Объект", "Resource")}</th>
                  </tr>
                </thead>
                <tbody>
                  {entries.map((e) => (
                    <tr key={e.id}>
                      <td>{outcome(e.status)}</td>
                      <td className="whitespace-nowrap">
                        {new Date(e.created_at).toLocaleString(
                          lang === "ru" ? "ru-RU" : "en-US",
                          { timeZone: presentation.timezone },
                        )}
                      </td>
                      <td>{e.actor_id}</td>
                      <td className="max-w-64 break-words">
                        {actionName(e.action)}
                        {e.summary && (
                          <small className="block">{e.summary}</small>
                        )}
                      </td>
                      <td className="max-w-64 break-words">
                        {e.resource_type} {e.resource_id}
                      </td>
                    </tr>
                  ))}
                  {!entries.length && (
                    <tr>
                      <td colSpan={5}>
                        {all.length
                          ? text(
                              "Нет совпадений среди последних событий",
                              "No matches in recent events",
                            )
                          : text("Нет действий", "No actions")}
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            </Card>
          )}
        </>
      )}
    </>
  );
}
