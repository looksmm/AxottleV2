'use client';

import type { ReactNode } from 'react';
import { SectionNav, SectionCount } from '../section-nav';
import Link from 'next/link';
import { Box, ChartColumn, Layers, Network } from 'lucide-react';
import { useSession } from '@/lib/state';
import s from './configs.module.css';

const tabs = [
  ['flows', 'Flow', '/new/connection-units', Layers],
  ['pools', 'Пулы', '/new/node-groups', Network],
  ['overview', 'Обзор', '/new/connection-units/verification', ChartColumn],
  ['resources', 'Ресурсы', '/new/haproxy', Box],
] as const;
type Tab = (typeof tabs)[number][0];

export function ConfigHeader({
  active,
  children,
  counts = {},
}: {
  active: Tab;
  children?: ReactNode;
  counts?: Partial<Record<Tab, number>>;
}) {
  const { can } = useSession();
  return (
    <header className={s.header}>
      <div>
        <h1>Конфиги</h1>
        {children}
      </div>
      <SectionNav aria-label="Конфиги">
        {tabs.map(
          ([id, label, href, Icon]) =>
            (id === 'resources' ? can('connection_units.edit') : can('connection_units.view')) && (
              <Link key={id} href={href} prefetch={false} aria-current={id === active ? 'page' : undefined}>
                <Icon aria-hidden size={16} />
                {label}
                {counts[id] != null && <SectionCount>{counts[id]}</SectionCount>}
              </Link>
            ),
        )}
      </SectionNav>
    </header>
  );
}
