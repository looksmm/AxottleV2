import React, { useEffect, useMemo, useState } from 'react';
import { Button } from '../button';
import { Select } from '../select';
import { Input, FormField as Field } from '../input';
import { Dialog } from '../dialog';
import { Card } from '../card';
import { cascadeFamilies } from './graph.mjs';
import { createFlowPanels, flowTransport, sameTransport } from './settings';

const client = () => import(/* webpackIgnore: true */ '/axottle-assets/flow-tools.js');
const option = (value) => ({ value, label: value });
function Single({ unit, project, busy, api, run, updated, locked, transport }) {
  const [squads, set] = useState([]),
    [error, fail] = useState('');
  const [squad, choose] = useState(unit.internal_squad_id || ''),
    [mode, change] = useState(unit.mode);
  const [override, balance] = useState(null);
  const [invalid, setInvalid] = useState(null);
  const strategy = override ?? unit.balancer_settings?.strategy?.type ?? 'leastPing';
  useEffect(() => {
    if (!locked)
      api('/remnawave/internal-squads')
        .then((x) => set(x.squads))
        .catch((e) => fail(e.message));
  }, [api]);
  return (
    <Card className="space-y-3">
      <strong>Выдача и балансировка</strong>
      <div className="grid gap-3 sm:grid-cols-3">
        <Field label="Входные ноды">
          <Select
            disabled={locked}
            options={[
              { value: 'standalone', label: 'Один вход' },
              { value: 'balanced', label: 'Несколько входов' },
            ]}
            value={mode}
            onChange={change}
          />
        </Field>
        <Field label="Сквад">
          <Select
            disabled={locked || !!error}
            value={squad}
            options={[
              { value: '', label: 'Без сквада' },
              ...squads.map((s) => ({ value: s.uuid || s.id, label: s.name })),
            ]}
            onChange={choose}
          />
        </Field>
        <Field label="Балансировка">
          <Select
            disabled={locked}
            value={strategy}
            options={['leastPing', 'leastLoad', 'random', 'roundRobin'].map(option)}
            onChange={balance}
          />
        </Field>
      </div>
      {error && <p role="alert">{error}</p>}
      {invalid && invalid.draft === transport.draft && <p role="alert">{invalid.message}</p>}
      {!locked && (
        <Button
          disabled={busy || transport.configSaving}
          onClick={() =>
            run(async () => {
              const body = {
                mode,
                expected_updated_at: unit.updated_at,
                internal_squad_id: squad,
                balancer_settings: {
                  ...unit.balancer_settings,
                  strategy: { ...unit.balancer_settings?.strategy, type: strategy },
                },
              };
              if (transport.draft) {
                try {
                  body.xhttp = flowTransport(transport.draft);
                } catch (e) {
                  setInvalid({ draft: transport.draft, message: e.message });
                  return;
                }
              }
              const result = await api('/connection-units/' + unit.id, body, 'PATCH');
              if (body.xhttp && !sameTransport(body.xhttp, result?.xhttp))
                throw Error('Панель не подтвердила параметры XHTTP. Проверьте их перед закрытием.');
              await updated();
            })
          }
        >
          Сохранить параметры Flow
        </Button>
      )}
    </Card>
  );
}
function CDNCascades({ bridges, locked, run, save }) {
  const [changes, setChanges] = useState({});
  if (!bridges?.length) return <p>Свяжите вход с транзитным пулом и сохраните черновик.</p>;
  if (bridges.some((b) => !b.cdn)) return <p role="alert">Проверьте привязку CDN-входа и обновите схему.</p>;
  return (
    <>
      <p className="text-sm">
        Выберите адрес для каждого перехода. Изменения попадут только в черновик этого Flow. Настройки общих
        пулов сохранятся.
      </p>
      {bridges.map((b) => {
        const c = b.cdn;
        const value = changes[b.key] || c.override || 'entry';
        const effective = value === 'entry' ? c.default : value;
        const v6 = effective === 'ipv6' || (effective === 'pool' && c.pool_ipv6);
        const issue = v6 ? c.ipv6_issue : effective === 'ipv4' ? c.ipv4_issue : '';
        const dest = v6
          ? b.selected_ipv6
          : effective === 'ipv4'
            ? c.ipv4
            : c.pool_address || 'По домену выхода';
        const title = (b.sources.map((s) => s.name).join(', ') || 'Вход') + ' → ' + b.node_name;
        return (
          <Card key={b.key} className="space-y-2">
            <strong>{title}</strong>
            {b.group_name && <span> · {b.group_name}</span>}
            <Select
              ariaLabel={title}
              options={[
                {
                  value: 'entry',
                  label: 'Как у входа · ' + cascadeFamilies.find((f) => f.value === c.default)?.label,
                },
                ...cascadeFamilies,
              ]}
              value={value}
              disabled={locked}
              onChange={(v) => setChanges((old) => ({ ...old, [b.key]: v }))}
            />
            {issue ? <p role="alert">{issue}</p> : <p className="text-sm break-words">{dest}</p>}
          </Card>
        );
      })}
      {!locked && (
        <Button disabled={!Object.keys(changes).length} onClick={() => run(() => save(changes))}>
          Сохранить в черновик
        </Button>
      )}
    </>
  );
}

export function StudioPanels(props) {
  const { unit, api, tab, project, pool, can, busy, run, updated, locked } = props;
  const [state, set] = useState(null),
    [issue, fail] = useState(''),
    [choice, choose] = useState({});
  const [policy, tune] = useState(unit.policy || {});
  const [progress, mark] = useState({});
  const alive = React.useRef(true);
  const panels = useMemo(() => {
    const c = new AbortController();
    return createFlowPanels({
      React,
      Button,
      Select,
      Input,
      Field,
      Modal: Dialog,
      Tabs: () => null,
      client,
      current: () => ({ id: project, signal: c.signal }),
    });
  }, [project]);
  const endpoint = { Версии: 'versions', IPv6: 'ipv6-cascades', 'Связанные Flow': 'rollout' }[tab];
  const path = '/' + (pool ? 'node-groups/' : 'connection-units/') + unit.id + '/';
  useEffect(() => {
    alive.current = true;
    if (endpoint)
      api(path + endpoint)
        .then(set)
        .catch((e) => fail(e.message));
    return () => {
      alive.current = false;
    };
  }, [path, endpoint, api]);
  if (issue) return <p role="alert">{issue}</p>;
  if (endpoint && !state) return <p>Загружаем…</p>;
  if (tab === 'Настройки')
    return (
      <>
        <Single {...props} />
        <panels.Settings unit={unit} active onSaved={props.onConfigured} transport={props.transport} />
      </>
    );
  if (tab === 'Выдача') return <panels.Delivery unit={unit} active />;
  if (tab === 'Гео')
    return <panels.Pool id={unit.id} owner={project} value="geo" onChange={() => {}} items={[]} />;
  if (tab === 'Балансировка')
    return (
      <div className="space-y-3">
        <Field label="Стратегия">
          <Select
            value={policy.strategy}
            options={['leastPing', 'leastLoad', 'roundRobin', 'random'].map(option)}
            disabled={locked}
            onChange={(strategy) => tune({ ...policy, strategy })}
          />
        </Field>
        {Object.entries({
          minimum_healthy: 'Минимум доступных серверов',
          probe_url: 'Адрес проверки',
          probe_interval_seconds: 'Интервал, с',
          probe_timeout_seconds: 'Тайм-аут, с',
        }).map(([k, v]) => (
          <Field key={k} label={v}>
            <Input
              disabled={locked}
              value={policy[k] ?? ''}
              type={k === 'probe_url' ? 'url' : 'number'}
              min={1}
              onChange={(e) =>
                tune({ ...policy, [k]: k === 'probe_url' ? e.target.value : Number(e.target.value) })
              }
            />
          </Field>
        ))}
        {!locked && (
          <Button
            onClick={() =>
              run(async () => {
                await api('/node-groups/' + unit.id, { revision: unit.revision, policy }, 'PATCH');
                await updated();
              })
            }
          >
            Сохранить
          </Button>
        )}
      </div>
    );
  if (tab === 'Версии') {
    function restore(op, body) {
      if (confirm('Заменить текущий черновик? Активная версия сохранится.'))
        run(async () => {
          await api(path + op, body);
          await updated();
        });
    }
    return (
      <>
        {!locked && unit.active_version_id && (
          <Button variant="outline" onClick={() => restore('discard-draft', {})}>
            Сбросить черновик
          </Button>
        )}
        {state.items.map((r) => (
          <Card key={r.id} className="flex items-center gap-3 flex-wrap">
            <strong>№ {r.version_number}</strong>
            {new Date(r.created_at).toLocaleString()} ·{' '}
            {r.id === unit.active_version_id
              ? 'Опубликована'
              : r.id === unit.draft_version_id
                ? 'Черновик'
                : r.status}
            {!locked && r.id !== unit.draft_version_id && (
              <Button variant="outline" onClick={() => restore('rollback', { version_id: r.id })}>
                Восстановить в черновик
              </Button>
            )}
          </Card>
        ))}
      </>
    );
  }
  if (tab === 'IPv6' && props.saveCDN)
    return <CDNCascades bridges={state.bridges} locked={locked} run={run} save={props.saveCDN} />;
  if (tab === 'IPv6')
    return (
      <>
        {!state.bridges?.length && 'Нет каскадов в текущей схеме.'}
        {state.bridges?.map((b) => (
          <Card key={b.key} className="space-y-2">
            <strong>
              {b.sources?.map((s) => s.name).join(', ')} → {b.node_name}
            </strong>{' '}
            · {b.current_address}
            <p>{b.issue}</p>
            {b.available_ipv6?.length > 0 && (
              <Select
                options={b.available_ipv6.map(option)}
                value={choice[b.key] || b.selected_ipv6 || b.available_ipv6[0]}
                onChange={(v) => choose({ ...choice, [b.key]: v })}
              />
            )}
            {!locked && (
              <Button
                disabled={b.ipv6_enabled ? !b.can_disable : !b.can_enable}
                onClick={() =>
                  run(async () => {
                    await api(
                      path + endpoint,
                      { mode: b.ipv6_enabled ? 'disable' : 'enable', keys: [b.key], choices: choice },
                      'PUT',
                    );
                    await updated();
                  })
                }
              >
                {b.ipv6_enabled ? 'Выключить IPv6' : 'Включить IPv6'}
              </Button>
            )}
          </Card>
        ))}
      </>
    );
  if (tab === 'Связанные Flow') {
    const ready = (state.flows || []).filter(
      (r) => state.can_apply && r.state === 'ready' && r.update?.pool_id === unit.id,
    );
    async function rollout() {
      for (const row of ready) {
        if (!alive.current) break;
        const url = '/connection-units/' + row.id;
        const step = (message) => mark((p) => ({ ...p, [row.id]: message }));
        step('Проверка…');
        const p = await api(url + '/compile', {});
        if (!alive.current) return;
        if (p.bundle_id !== row.id || p.pool_versions?.[unit.id] !== row.update.digest)
          throw Error('Пул изменился. Откройте список заново.');
        if (p.status !== 'compiled' || !p.id || !p.revision || p.issues?.length) {
          step('Пропущен. Проверьте план отдельно.');
          continue;
        }
        step('Применяем…');
        const r = await api(url + '/apply', {
          expected_compile_plan_id: p.id,
          expected_compile_revision: p.revision,
          pool_update: row.update,
        });
        if (r.status !== 'applied' || !r.apply_version_id)
          throw Error('Результат не подтверждён. Проверьте состояние Flow.');
        step('Опубликован');
      }
      if (alive.current) set(await api(path + endpoint));
    }
    const states = {
      current: 'Обновлён',
      ready: 'Готов к применению',
      draft: 'Есть отдельный черновик',
      pending: 'Операция не завершена',
      other_pool: 'Изменён другой пул',
      invalid: 'Ошибка плана',
      unpublished: 'Не опубликован',
      review: 'Нужна проверка',
    };
    return (
      <>
        {state.flows?.length
          ? state.flows.map((r) => (
              <Card key={r.id}>
                <strong>{r.name || r.id}</strong> · {progress[r.id] || states[r.state] || r.state}
              </Card>
            ))
          : 'Нет связанных Flow'}
        {ready.length > 0 && (
          <Button
            disabled={busy || Object.keys(progress).length > 0}
            onClick={() => {
              if (confirm('Обновить готовые Flow (' + ready.length + ')? Возможны переподключения клиентов.'))
                run(rollout);
            }}
          >
            Применить ко всем ({ready.length})
          </Button>
        )}
      </>
    );
  }
}
