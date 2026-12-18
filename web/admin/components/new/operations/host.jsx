'use client';
import React, { useEffect, useMemo, useState } from 'react';
import { Button } from '../button';
import { Card, CardHeader as Title } from '../card';
import { Input, FormField as Field } from '../input';
import { Select } from '../select';
import { Checkbox } from '../controls';
import { Dialog as Modal } from '../dialog';
import { PageHeader as Header } from '../feedback';
import { useSession } from '@/lib/state';
import { request } from '@/lib/api';
import { HealthForm } from './health.cjs';
import { AbuseForm } from './abuse.cjs';
import { TelegramForm } from './telegram.cjs';
import { ProbeSettings } from './probes.cjs';
import { SecurityCenter } from './security.cjs';
import { Availability } from './availability.cjs';

export function useProjectAPI(project) {
  const [life] = useState(() => ({}));
  useEffect(() => {
    const ctrl = new AbortController();
    life.ctrl = ctrl;
    return () => ctrl.abort();
  }, [project]);
  return useMemo(() => {
    const send = (path, body, method) => {
      if (!project || sessionStorage.getItem('axo.workspace') !== project)
        return Promise.reject(Error('Проект изменился'));
      return request(path.replace(/^\/api\/v1\//, ''), { method, body, project, signal: life.ctrl?.signal });
    };
    return {
      get: (p) => send(p, undefined, 'GET'),
      post: (p, b) => send(p, b, 'POST'),
      patch: (p, b) => send(p, b, 'PATCH'),
      put: (p, b) => send(p, b, 'PUT'),
      delete: (p, b) => send(p, b, 'DELETE'),
    };
  }, [project]);
}
function Toggle({ label, checked, hint, onChange, disabled }) {
  return (
    <div className="flex items-start gap-2">
      <Checkbox aria-label={label} checked={checked} disabled={disabled} onChange={onChange} />
      <div>
        <div>{label}</div>
        <small className="text-[var(--axo-text-muted)]">{hint}</small>
      </div>
    </div>
  );
}
function Interval({ label, hint, value, onChange, options, disabled }) {
  return (
    <Field label={label} hint={hint}>
      <Select
        ariaLabel={label}
        value={String(value)}
        options={options.map((o) => ({ ...o, value: String(o.value) }))}
        onChange={onChange}
        disabled={disabled}
      />
    </Field>
  );
}
export function Tabs({ items, value, onChange }) {
  return (
    <div role="tablist" className="flex flex-wrap gap-2">
      {items.map((i) => (
        <Button
          type="button"
          role="tab"
          aria-selected={value === i.value}
          key={i.value}
          size="sm"
          disabled={i.disabled}
          variant={value === i.value ? 'secondary' : 'ghost'}
          onClick={() => onChange(i.value)}
        >
          {i.label}
        </Button>
      ))}
    </div>
  );
}
const Badge = ({ children }) => (
  <span className="text-xs px-2 py-1 bg-[var(--axo-surface-2)] rounded-full">{children}</span>
);
const ui = { React, Button, Card, Title, Field, Input, Toggle, Interval, Modal, Tabs, Header, Badge };
const definitions = {
  health: ['Health', HealthForm, 'health/settings'],
  abuse: ['Anti Abuse', AbuseForm, 'abuse/policy'],
  probes: ['Probe-провайдеры', ProbeSettings],
  telegram: ['Telegram', TelegramForm],
  security: ['Безопасность', SecurityCenter],
  monitoring: ['Доступность', Availability],
};
export function Operations({ section = '', id = '' }) {
  const { project, can } = useSession();
  const [tab, go] = useState(section || 'health');
  useEffect(() => {
    if (!section) {
      const query = new URLSearchParams(location.search).get('tab');
      if (['health', 'abuse', 'probes', 'telegram'].includes(query)) go(query);
    }
  }, []);
  if (!project) return <p>Выберите проект</p>;
  const allow = {
    security: can('nodes.view') && (can('security.view') || can('security.manage')),
    health: can('health.view') || can('settings.view') || can('health.manage'),
    monitoring: can('health.view') || can('health.manage'),
    probes: can('nodes.view'),
    abuse: can('settings.view') || can('abuse.view') || can('abuse.manage'),
    telegram: can('settings.view') || can('settings.manage'),
  };
  const items = ['health', 'abuse', 'probes', 'telegram']
    .filter((k) => allow[k])
    .map((value) => ({ value, label: definitions[value][0] }));
  const v = section || (allow[tab] ? tab : items[0]?.value);
  if (!allow[v]) return <p>Нет доступа к разделу</p>;
  return (
    <section className="space-y-4 min-w-0">
      {!section && (
        <Tabs
          items={items}
          value={v}
          onChange={(key) => {
            go(key);
            history.replaceState(null, '', '?tab=' + key);
          }}
        />
      )}
      <Operation key={project.id + v + (id || '')} project={project.id} name={v} id={id} />
    </section>
  );
}
function Operation({ project, name, id }) {
  const api = useProjectAPI(project);
  const [initial, show] = useState(null),
    [error, fail] = useState(''),
    [version, retry] = useState(0);
  const [, View, endpoint] = definitions[name];
  useEffect(() => {
    let alive = true;
    fail('');
    if (endpoint)
      api
        .get(endpoint)
        .then((d) => {
          if (alive) show(d);
        })
        .catch((e) => {
          if (alive) fail(e.message);
        });
    else show({});
    return () => {
      alive = false;
    };
  }, [version]);
  if (error)
    return (
      <Card>
        <p role="alert">{error}</p>
        <Button variant="outline" onClick={() => retry((n) => n + 1)}>
          Повторить
        </Button>
      </Card>
    );
  return initial ? <View {...ui} api={api} initial={initial} id={id} /> : <p>Загружаем…</p>;
}
