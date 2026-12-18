'use client';
import { useSession, useText } from '@/lib/state';
import { RoutingEditor } from '@/components/new/routing/editor';

export default function GeoAssetsPage() {
  const { project, scope, can } = useSession();
  const t = useText();
  if (!can('geo_assets.view')) return <p>{t('Нет доступа к маршрутизации', 'Routing access denied')}</p>;
  if (!project) return <p>{t('Выберите проект', 'Choose a project')}</p>;
  return <RoutingEditor key={scope + project.id} project={project.id} />;
}
