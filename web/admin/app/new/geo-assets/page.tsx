"use client";

import { PanelEditor } from "@/components/new/editor-host";
import Script from "next/script";
import { useSession, useText } from "@/lib/state";

export default function GeoAssetsPage() {
  const { project, can } = useSession();
  const t = useText();
  if (!can("geo_assets.view")) return <p>{t("Нет доступа к маршрутизации", "Routing access denied")}</p>;
  if (!project) return <p>{t("Выберите проект", "Choose a project")}</p>;
  return (
    <>
      <Script src="/axottle-assets/geo-assets.js" />
      <PanelEditor tag="axottle-geo-assets" project={project.id} key={project.id} />
    </>
  );
}
