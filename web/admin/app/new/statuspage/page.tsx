"use client";

import { PanelEditor } from "@/components/new/editor-host";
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
      <PanelEditor tag="axottle-statuspage" project={project.id} key={project.id} />
    </>
  );
}
