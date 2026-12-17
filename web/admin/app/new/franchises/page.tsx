'use client';

import { PanelEditor } from "@/components/new/editor-host";
import Script from 'next/script';
import { useSession, useText } from '@/lib/state';

export default function Franchises() {
  const { project, can } = useSession();
  const t = useText();
  if (
    !project ||
    !['settings.manage', 'nodes.operate', 'subscribers.manage', 'remnawave.manage'].every((p) => can(p))
  )
    return <p>{t('Выберите проект с правами управления франшизами', 'Choose a project you can manage')}</p>;
  return (
    <>
      <Script src="/axottle-assets/franchises.js" />
      <PanelEditor tag="axottle-franchises" project={project.id} key={project.id} />
    </>
  );
}
