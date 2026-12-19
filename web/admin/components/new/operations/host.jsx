'use client';
import React, { useEffect, useMemo, useState } from 'react';
import { createPortal } from 'react-dom';
import { Activity, Bell, KeyRound, Radio, Settings2, ShieldCheck } from 'lucide-react';
import { SectionNav, StatusLabel } from '../section-nav';
import { Button } from '../button';
import { Card, CardHeader as Title } from '../card';
import { Input, FormField as Field } from '../input';
import { Select } from '../select';
import { Checkbox } from '../controls';
import { Dialog as Modal } from '../dialog';
import { PageHeader as Header } from '../feedback';
import { useSession, useText } from '@/lib/state';
import { request } from '@/lib/api';
import { HealthForm } from './health.cjs';
import { AbuseForm } from './abuse.cjs';
import { TelegramForm } from './telegram.cjs';
import { ProbeSettings } from './probes.cjs';
import { SecurityCenter } from './security.cjs';
import { Availability, canReadAvailability } from './availability.cjs';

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
function SettingRow({ label, hint, children }) {
  return (
    <div className="hp-setting">
      <div>
        <strong>{label}</strong>
        <div className="hp-note">{hint}</div>
      </div>
      {children}
    </div>
  );
}
function Toggle({ label, checked, hint, onChange, disabled, inline }) {
  if (inline)
    return (
      <SettingRow label={label} hint={hint}>
        <button
          type="button"
          className="hp-switch"
          role="switch"
          aria-label={label}
          aria-checked={checked}
          disabled={disabled}
          onClick={() => onChange(!checked)}
        />
      </SettingRow>
    );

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
function Interval({ label, hint, value, onChange, options, disabled, inline }) {
  const control = (
    <Select
      minMenuWidth={inline ? 150 : undefined}
      align={inline ? 'end' : 'start'}
      ariaLabel={label}
      value={String(value)}
      options={options.map((o) => ({ ...o, value: String(o.value) }))}
      onChange={onChange}
      disabled={disabled}
    />
  );
  return inline ? (
    <SettingRow label={label} hint={hint}>
      <div className="hp-interval">{control}</div>
    </SettingRow>
  ) : (
    <Field label={label} hint={hint}>
      {control}
    </Field>
  );
}
export function Tabs({ items, value, onChange, label }) {
  function move(e) {
    if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(e.key)) return;
    const tabs = Array.from(e.currentTarget.querySelectorAll('[role=tab]:enabled'));
    const current = tabs.indexOf(e.target);
    if (current < 0) return;
    e.preventDefault();
    const next =
      e.key === 'Home'
        ? 0
        : e.key === 'End'
          ? tabs.length - 1
          : (current + (e.key === 'ArrowRight' ? 1 : -1) + tabs.length) % tabs.length;
    tabs[next].focus();
    tabs[next].click();
  }
  return (
    <SectionNav role="tablist" aria-label={label} onKeyDown={move}>
      {items.map(({ value: key, icon: Icon, disabled, label }) => (
        <button
          type="button"
          role="tab"
          aria-selected={value === key}
          tabIndex={value === key ? 0 : -1}
          key={key}
          disabled={disabled}
          onClick={() => onChange(key)}
        >
          {Icon && <Icon aria-hidden size={16} />}
          {label}
        </button>
      ))}
    </SectionNav>
  );
}
const Badge = ({ children }) => (
  <span className="text-xs px-2 py-1 bg-[var(--axo-surface-2)] rounded-full">{children}</span>
);
const ui = {
  React,
  Button,
  Card,
  Title,
  Field,
  Input,
  Toggle,
  Interval,
  Modal,
  Tabs,
  Header,
  Badge,
  StatusLabel,
};
const definitions = {
  health: ['Health', HealthForm, 'health/settings'],
  abuse: ['Anti Abuse', AbuseForm, 'abuse/policy'],
  probes: ['Probe-провайдеры', ProbeSettings],
  telegram: ['Telegram', TelegramForm],
  security: ['Безопасность', SecurityCenter],
  monitoring: ['Доступность', Availability],
};
const settingsIcons = {
  general: Settings2,
  health: Activity,
  abuse: ShieldCheck,
  probes: Radio,
  telegram: Bell,
  auth: KeyRound,
};
export function Operations({ section = '', id = '', title, general, auth }) {
  const { project, can } = useSession();
  const t = useText();
  const [actions, setActions] = useState(null);
  const [tab, go] = useState(section || 'general');
  useEffect(() => {
    if (section) return;
    const read = () => {
      const key = new URLSearchParams(location.search).get('tab');
      const alias = key === 'antiabuse' ? 'abuse' : key === 'accounts' ? 'auth' : key;
      go(Object.hasOwn(settingsIcons, alias) ? alias : 'general');
    };
    read();
    window.addEventListener('popstate', read);
    return () => window.removeEventListener('popstate', read);
  }, [section]);
  if (section && !project) return <p>Выберите проект</p>;
  const allow = {
    general: !!general,
    auth: !!auth,
    security: can('nodes.view') && (can('security.view') || can('security.manage')),
    health: can('health.view') || can('settings.view') || can('health.manage'),
    monitoring: canReadAvailability(can),
    probes: canReadAvailability(can),
    abuse: can('settings.view') || can('abuse.view') || can('abuse.manage'),
    telegram: can('settings.view') || can('settings.manage'),
  };
  const labels = { general: t('Общие', 'General'), auth: t('Вход', 'Sign-in') };
  const items = Object.entries(settingsIcons)
    .filter(([k]) => allow[k])
    .map(([value, icon]) => ({ value, icon, label: labels[value] || definitions[value][0] }));
  const v = section || (allow[tab] ? tab : items[0]?.value);
  if (!allow[v]) return <p>Нет доступа к разделу</p>;
  const navigate = (key) => {
    const url = new URL(location.href);
    url.searchParams.set('tab', key);
    history.replaceState(history.state, '', url);
    go(key);
  };
  return (
    <>
      {!section && <Header title={title} actions={v === 'health' ? <div ref={setActions} /> : null} />}
      <section className="min-w-0 space-y-5">
        {!section && <Tabs items={items} label={title} value={v} onChange={navigate} />}
        {v === 'general' ? (
          general
        ) : v === 'auth' ? (
          auth
        ) : !project ? (
          <p>Выберите проект</p>
        ) : (
          <Operation
            key={project.id + v + (id || '')}
            project={project.id}
            name={v}
            id={id}
            actions={actions}
            canViewNodes={can('nodes.view')}
          />
        )}
      </section>
    </>
  );
}
function Operation({ project, name, id, actions, canViewNodes }) {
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
  return initial ? (
    <View
      {...ui}
      api={api}
      initial={initial}
      id={id}
      canViewNodes={canViewNodes}
      renderActions={(children) => (actions ? createPortal(children, actions) : children)}
    />
  ) : (
    <p>Загружаем…</p>
  );
}
