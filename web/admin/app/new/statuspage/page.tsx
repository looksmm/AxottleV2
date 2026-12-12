"use client";

import { createElement } from "react";
import Script from "next/script";
import { useSession, useText } from "@/lib/state";

export default function StatusPage() {
  const { project, can } = useSession();
  const t = useText();
  if (!can("statuspage.view")) return <p>{t("Нет доступа к Statuspage", "Statuspage access denied")}</p>;
  if (!project) return <p>{t("Выберите проект", "Choose a project")}</p>;
  return (
    <>
      <Script src="/axottle-assets/statuspage.js" />
      {createElement("axottle-statuspage", { key: project.id })}
    </>
  );
}
