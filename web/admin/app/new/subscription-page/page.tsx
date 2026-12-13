"use client";

import { createElement } from "react";
import Script from "next/script";
import { useSession, useText } from "@/lib/state";

export default function SubscriptionPage() {
  const { project, can } = useSession();
  const t = useText();
  if (!can("subscription_page.view")) return <p>{t("Нет доступа к странице подписок", "Subscription page access denied")}</p>;
  if (!project) return <p>{t("Выберите проект", "Choose a project")}</p>;
  return (
    <>
      <Script src="/axottle-assets/subscription-page.js" />
      {createElement("axottle-subpage", { key: project.id })}
    </>
  );
}
