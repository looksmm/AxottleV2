'use client';
import { Layers } from 'lucide-react';
import * as React from 'react';
import { Button } from '@/components/new/button';
import { Dialog as Modal } from '@/components/new/dialog';
import { FormField as Field, Input } from '@/components/new/input';
import { useSession } from '@/lib/state';
import { usePresentation } from '@/lib/presentation';
import { Inspector } from './inspector';
import { createConnections } from './connections';
import { createWorkspace } from './tools';
import { createBackupHistory } from '../backups/history';

const History = createBackupHistory({ React, Button });
const fields = { React, Button, Modal, Input, Field };
const controls = {
  embedded: true,
  ...fields,
  History,
  Connections: createConnections({ ...fields, Inspector }),
};
const Login = createWorkspace({ ...controls, mode: 'login' });
const Auth = createWorkspace({ ...controls, mode: 'auth' });
const Backups = createWorkspace({ ...controls, mode: 'backups' });

export function TelegramLogin() {
  return usePresentation().workspace_tools === 'enabled' ? <Login /> : null;
}
export function SignInMethods() {
  return usePresentation().workspace_tools === 'enabled' ? <Auth /> : null;
}
export function ArchivePanel() {
  return usePresentation().workspace_tools === 'enabled' ? <Backups /> : null;
}

function ProjectScreen({ mode, open, onClose }) {
  const { project } = useSession();
  const id = project?.id || '';
  const Screen = React.useMemo(() => {
    const signal = new AbortController().signal;
    return createWorkspace({ ...controls, mode, current: () => ({ id, signal }) });
  }, [mode, id]);
  return <Screen key={id} open={open} onClose={onClose} />;
}
export function ProjectKeys() {
  return usePresentation().workspace_tools === 'enabled' ? <ProjectScreen mode="mcp" /> : null;
}
export function FleetPanel() {
  const [open, set] = React.useState(false);
  const { can } = useSession();
  if (usePresentation().workspace_tools !== 'enabled' || !can('nodes.operate')) return null;
  return (
    <>
      <Button variant="outline" leftIcon={<Layers size={16} />} onClick={() => set(true)}>
        Массовая установка
      </Button>
      <ProjectScreen mode="nodes" open={open} onClose={() => set(false)} />
    </>
  );
}

export function ProjectChecklist() {
  const { project } = useSession();
  return usePresentation().workspace_tools === 'enabled' && project ? <ProjectScreen mode="home" /> : null;
}

export function ProjectConnections() {
  const { can } = useSession();
  if (usePresentation().workspace_tools !== 'enabled' || !can('remnawave.view'))
    return <p>Раздел недоступен.</p>;
  return <ProjectScreen mode="connections" />;
}
