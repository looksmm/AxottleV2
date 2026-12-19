import React, { useState } from 'react';
import { Button } from '../button';
import { Input, FormField as Field } from '../input';
import { Select } from '../select';
import { changeXHTTPField, checkedEntryExtra, xhttpFields, xmuxLimitHint } from './settings';
import { Dialog } from '../dialog';
import { entryCaption, label, cdnEntry, cascadeFamilies } from './graph.mjs';
const pairs = (rows) => rows.map((row) => ({ value: row.id, label: row.name || row.id }));
function Choice({ title, items, value, onChange, disabled }) {
  const options = items.map((i) => (typeof i === 'string' ? { label: i, value: i } : i));
  if (value && !options.some((o) => o.value === value))
    options.push({ label: value + ' · нет в списке', value });
  return (
    <Field label={title}>
      <Select
        ariaLabel={title}
        searchable={options.length > 7}
        disabled={disabled}
        value={value || ''}
        options={options}
        onChange={onChange}
      />
    </Field>
  );
}
function EntryExtra({ settings, onChange, locked }) {
  const extra = settings.extra;
  const local = extra != null;
  const previous = React.useRef(null);
  const switchSource = (value) => {
    if ((value === 'local') === local) return;
    if (local) previous.current = extra;
    onChange(value === 'flow' ? null : previous.current || {});
  };
  const update = (k, v) => {
    const next = { ...extra };
    if (k === 'xPaddingBytes') next[k] = v;
    else next.xmux = changeXHTTPField(extra?.xmux, k, v);
    onChange(next);
  };
  return (
    <div className="space-y-2 sm:col-span-2">
      <Choice
        title="XHTTP · extra"
        value={local ? 'local' : 'flow'}
        disabled={locked}
        onChange={switchSource}
        items={[
          { value: 'flow', label: 'Из настроек Flow' },
          { value: 'local', label: 'Задать для этого входа' },
        ]}
      />
      {local && (
        <>
          <p className="text-sm text-[var(--axo-text-muted)]">
            После «Готово» нажмите «Сохранить» на схеме. Клиенты получат параметры после применения Flow.
          </p>
          <div className="grid gap-3 sm:grid-cols-2">
            {xhttpFields.map(([k, label, ph], i) => (
              <React.Fragment key={k}>
                {i === 1 && (
                  <div className="space-y-1 sm:col-span-2">
                    <strong>XMUX</strong>
                    <p className="text-sm text-[var(--axo-text-muted)]">
                      {xmuxLimitHint} Допустимо число или диапазон через дефис.
                    </p>
                  </div>
                )}
                <Field label={label} hint={k}>
                  <Input
                    aria-label={k}
                    disabled={locked}
                    maxLength={14}
                    placeholder={ph}
                    value={(i === 0 ? extra?.[k] : extra?.xmux?.[k]) ?? ''}
                    onChange={(e) => update(k, e.target.value)}
                  />
                </Field>
              </React.Fragment>
            ))}
          </div>
        </>
      )}
    </div>
  );
}
export function Properties({ item, inventory, save, close, locked, pool, linked }) {
  const type = item.data?.blockType;
  const [payload, update] = useState(item.data?.payload || item.data?.condition || {});
  const [priority, rank] = useState(item.data?.priority ?? 100);
  const [raw, setRaw] = useState(null);
  const [problem, fail] = useState('');
  const [convert, setConvert] = useState(false);
  const [zone, setZone] = useState('');
  const transports = React.useRef(new Map());
  const ws = type === 'entry_node' && payload.transport === 'ws';
  const set = (fields) => {
    fail('');
    update((old) => ({ ...old, ...fields }));
  };
  const text = (key, title, kind = 'text') => (
    <Field label={title}>
      <Input
        type={kind}
        value={payload[key] ?? ''}
        onChange={(e) => set({ [key]: kind === 'number' ? Number(e.target.value) : e.target.value })}
      />
    </Field>
  );
  const choose = (key, title, items) => (
    <Choice title={title} items={items} value={payload[key]} onChange={(v) => set({ [key]: v })} />
  );
  const ids = payload.assigned_node_ids || [];
  const directTLS = type === 'entry_node' && payload.transport === 'xhttp' && payload.security === 'tls';
  const tlsDomain = ids.length === 1 && inventory.nodes.find((n) => n.id === ids[0])?.domain;
  const cdn = type === 'entry_node' && payload.cdn_provider === 'yandex';
  const binding = cdn && inventory.nodes.find((n) => n.id === ids[0])?.domain_config?.yandex_cdn;
  const kind = type === 'transit_node' && !pool && payload.node_group_id ? 'pool' : 'nodes';
  const listeners = (inventory.listeners || []).filter(
    (r) => r.backend === payload.backend || !payload.backend,
  );
  const ha = inventory.ha.find((x) => x.id === payload.haproxy_resource_id);
  function apply() {
    try {
      let next = raw === null ? payload : JSON.parse(raw);
      if (!next || Array.isArray(next) || typeof next !== 'object') throw Error('Ожидается объект JSON.');
      if (
        type === 'entry_node' &&
        next.transport === 'xhttp' &&
        next.cdn_provider !== 'yandex' &&
        next.transport_settings &&
        'extra' in next.transport_settings
      ) {
        next = {
          ...next,
          transport_settings: {
            ...next.transport_settings,
            extra: checkedEntryExtra(next.transport_settings.extra),
          },
        };
      }
      if (type === 'external_ingress' && !next.cloudflare) next = { ...next, cloudflare_origin: undefined };
      if (type === 'transit_node' && next.pool_transport === 'ws_tls') {
        if (next.ws_listener === 'cloudflare' && !next.ws_zone?.trim())
          throw Error('Укажите зону Cloudflare без протокола и пути.');
        if (
          !next.node_group_id ||
          !Number.isInteger(next.ws_port) ||
          next.ws_port < 1024 ||
          next.ws_port > 65535
        )
          throw Error('Выберите пул и локальный порт от 1024 до 65535.');
        if (
          !/^\/[a-zA-Z0-9_-]+(?:\/[a-zA-Z0-9_-]+)*$/.test(next.ws_prefix || '') ||
          next.ws_prefix.length > 200
        )
          throw Error(
            'Укажите префикс пути, например /pool. Допустимы латинские буквы, цифры, дефис и подчёркивание.',
          );
      }
      if (
        type === 'entry_node' &&
        !cdn &&
        next.protocol !== 'hysteria2' &&
        raw === null &&
        (next.transport === 'ws' || directTLS)
      ) {
        const path = next.transport_settings?.path || '/';
        if (
          path.length > 1024 ||
          /[^\x21-\x7e]/.test(path) ||
          !path.startsWith('/') ||
          path.includes('//') ||
          /[?#%\\\s]/.test(path) ||
          path.split('/').some((v) => v === '.' || v === '..')
        )
          throw Error(
            'Проверьте путь ' +
              (directTLS ? 'XHTTP' : 'WebSocket') +
              '. Укажите путь от / без пробелов и параметров.',
          );
        if (directTLS) {
          if (ids.length > 1) throw Error('Для XHTTP + TLS выберите одну ноду на блок.');
          next = {
            ...next,
            flow: '',
            protocol_template: undefined,
            reality: undefined,
            tls: next.tls?.minVersion === '1.3' ? { minVersion: '1.3' } : undefined,
            node_domain: undefined,
            transport_settings: {
              ...next.transport_settings,
              host: undefined,
              path,
              mode: next.transport_settings?.mode || 'auto',
            },
          };
        } else {
          const host = next.transport_settings?.host?.trim() || '';
          const sni = next.tls?.serverName?.trim() || '';
          if (host && sni && sni.toLowerCase() !== host.toLowerCase())
            throw Error('Host и SNI должны совпадать с доменом входа.');
          next = {
            ...next,
            security: 'tls',
            tls: { serverName: sni },
            flow: '',
            reality: undefined,
            protocol_template: undefined,
            transport_settings: { host, path },
          };
        }
      }
      if (type === 'entry_node' && next.transport === 'ws' && !next.label) {
        const name = entryCaption({ blockType: type, label: next.name, payload: next }, inventory.nodes);
        if (name && next.name && next.name !== name) next = { ...next, name };
      }
      if (type) {
        save(
          {
            ...item,
            data: {
              ...item.data,
              payload: next,
              status: 'ok',
              label: next.label || next.name || label(type),
            },
          },
          convert && raw === null && next.cloudflare && linked?.entry ? { zone } : undefined,
        );
      } else {
        if (!Number.isSafeInteger(priority) || priority < 1) throw Error('Проверьте приоритет.');
        save({ ...item, data: { ...item.data, priority, condition: { ...next, priority } } });
      }
    } catch (e) {
      fail(e.message);
    }
  }
  return (
    <Dialog
      open
      size="lg"
      title={type ? label(type) : 'Условия перехода'}
      onClose={close}
      footer={
        <>
          <Button variant="ghost" onClick={close}>
            Закрыть
          </Button>
          {!locked && <Button onClick={apply}>Готово</Button>}
        </>
      }
    >
      <fieldset className="space-y-3 min-w-0" disabled={locked}>
        {problem && <p role="alert">{problem}</p>}
        {raw === null ? (
          <>
            {type && text(type === 'tcp_relay' ? 'name' : 'label', 'Подпись блока')}
            {['entry_node', 'transit_node'].includes(type) && (
              <>
                {type === 'transit_node' && !pool && (
                  <Choice
                    title="Назначение"
                    value={kind}
                    items={[
                      { value: 'nodes', label: 'Ноды' },
                      { value: 'pool', label: 'Внутренняя точка' },
                    ]}
                    onChange={(v) =>
                      set({
                        node_group_id: v === 'pool' ? inventory.pools[0]?.id || '' : undefined,
                        assignment_mode: v === 'pool' ? 'node_group' : 'nodes',
                        pool_transport: undefined,
                        ws_zone: undefined,
                        ws_listener: undefined,
                        ws_port: undefined,
                        ws_prefix: undefined,
                        assigned_node_ids: [],
                      })
                    }
                  />
                )}
                {kind === 'pool' ? (
                  <>
                    {choose('node_group_id', 'Внутренняя точка', pairs(inventory.pools))}
                    <Choice
                      title="Транспорт в этом Flow"
                      value={payload.pool_transport || 'inherit'}
                      items={[
                        { value: 'inherit', label: 'Из настроек пула' },
                        { value: 'ws_tls', label: 'WebSocket + TLS' },
                      ]}
                      onChange={(v) =>
                        set(
                          v === 'ws_tls'
                            ? { pool_transport: v, ws_port: 9444, ws_prefix: '/pool' }
                            : {
                                pool_transport: undefined,
                                ws_port: undefined,
                                ws_prefix: undefined,
                                ws_listener: undefined,
                                ws_zone: undefined,
                              },
                        )
                      }
                    />
                    {payload.pool_transport === 'ws_tls' && (
                      <>
                        <p className="text-sm text-[var(--axo-text-muted)]">
                          Соедините внешний вход с пулом, затем пул с интернетом. Для второго пула задайте
                          домены на связи от входа. У каждого сервера будет свой путь в плане.
                        </p>
                        {text('ws_prefix', 'Префикс пути')}
                        <Choice
                          title="Приём на выходной ноде"
                          value={payload.ws_listener || 'local'}
                          items={[
                            { value: 'local', label: 'Локально за Nginx' },
                            { value: 'cloudflare', label: 'От Cloudflare · TCP/2087' },
                          ]}
                          onChange={(v) =>
                            set({
                              ws_listener: v,
                              ws_zone: v === 'cloudflare' ? '' : undefined,
                              ws_port: v === 'cloudflare' ? 2087 : 9444,
                            })
                          }
                        />
                        {payload.ws_listener === 'cloudflare' ? (
                          <>
                            {text('ws_zone', 'Зона Cloudflare')}
                            <p className="text-sm text-[var(--axo-text-muted)]">
                              Включите проверку Cloudflare на внешнем входе. Создайте проксируемые CNAME из
                              плана и проверьте Full (strict). Для TCP/2087 нужны правила UFW только для
                              адресов Cloudflare. Панель проверит правила при применении.
                            </p>
                          </>
                        ) : (
                          <>
                            {text('ws_port', 'Локальный порт Xray', 'number')}
                            <p className="text-sm text-[var(--axo-text-muted)]">
                              Xray откроет порт только на 127.0.0.1. Настройте пересылку в Nginx для каждого
                              пути до выдачи подписки.
                            </p>
                          </>
                        )}
                      </>
                    )}
                  </>
                ) : (
                  <>
                    <div className="text-sm">Серверы</div>
                    <div className="max-h-40 overflow-auto grid sm:grid-cols-2 gap-2">
                      {inventory.nodes.map((n) => (
                        <label key={n.id} className="flex items-center gap-2">
                          <input
                            type="checkbox"
                            checked={ids.includes(n.id)}
                            disabled={
                              !ids.includes(n.id) &&
                              (cdn ||
                                (!!n.domain_config?.yandex_cdn && (type !== 'entry_node' || ids.length > 0)))
                            }
                            onChange={(e) => {
                              if (type === 'entry_node' && (cdn || n.domain_config?.yandex_cdn)) {
                                set(cdnEntry(e.target.checked ? n.id : null));
                                return;
                              }
                              const list = e.target.checked ? [...ids, n.id] : ids.filter((k) => k !== n.id);
                              const next = { assigned_node_ids: list };
                              if (
                                !ws &&
                                payload.security !== 'tls' &&
                                e.target.checked &&
                                list.length === 1 &&
                                n.domain &&
                                !payload.reality?.dest
                              )
                                Object.assign(next, {
                                  node_domain: n.domain,
                                  reality: {
                                    ...payload.reality,
                                    dest: n.domain + ':8443',
                                    serverNames: [n.domain],
                                    fingerprint: 'chrome',
                                  },
                                });
                              set(next);
                            }}
                          />
                          {n.name}
                          {n.domain_config?.yandex_cdn && ' · Yandex CDN'}
                        </label>
                      ))}
                      {!inventory.nodes.length && <p>Нет доступных серверов</p>}
                    </div>
                    {cdn ? (
                      <div className="space-y-2 break-words">
                        <strong>Yandex Cloud CDN · VLESS XHTTP</strong>
                        <p className="text-sm">
                          {binding
                            ? binding.address + ' → ' + binding.origin + ' → 127.0.0.1:9003'
                            : 'Привязка недоступна. Выберите установленную ноду CDN.'}
                        </p>
                        <p className="text-sm">
                          HTTPS · HTTP/2 · packet-up. Подключите обычный пул к этому входу. Xray выберет
                          маршрут по правилам Flow.
                        </p>
                        <Choice
                          title="От входа до выходов"
                          items={cascadeFamilies}
                          value={payload.cdn_family || 'pool'}
                          onChange={(v) => set({ cdn_family: v })}
                          disabled={locked}
                        />
                        <p className="text-sm">
                          Для каждого выхода можно выбрать другой вариант в «Каскадах IPv4/IPv6» после
                          сохранения черновика.{' '}
                          {Object.keys(payload.cdn_routes || {}).length > 0 &&
                            'Индивидуальные настройки сохранят приоритет.'}
                        </p>
                      </div>
                    ) : (
                      <div className="grid gap-3 sm:grid-cols-2">
                        <Choice
                          title="Протокол"
                          value={payload.protocol || 'vless'}
                          items={['vless', 'hysteria2']}
                          onChange={(v) =>
                            set({
                              protocol: v,
                              transport: v === 'vless' ? 'xhttp' : 'udp',
                              security: v === 'vless' ? 'reality' : 'tls',
                              flow: '',
                              protocol_template: v === 'vless' ? 'vless_xhttp_reality' : 'hysteria2',
                            })
                          }
                        />
                        <Field label="Порт">
                          <Input
                            type="number"
                            min={1}
                            max={65535}
                            value={payload.advanced?.port ?? 443}
                            onChange={(e) =>
                              set({
                                advanced: {
                                  ...payload.advanced,
                                  port: Number(e.target.value),
                                },
                              })
                            }
                          />
                        </Field>
                        {payload.protocol !== 'hysteria2' && (
                          <>
                            <Choice
                              title="Транспорт"
                              items={['tcp', 'xhttp', 'grpc', { value: 'ws', label: 'WebSocket' }]}
                              value={payload.transport}
                              onChange={(v) => {
                                if (v === payload.transport) return;
                                const {
                                  transport_settings,
                                  security,
                                  flow,
                                  tls,
                                  reality,
                                  protocol_template,
                                } = payload;
                                transports.current.set(payload.transport, {
                                  transport_settings,
                                  security,
                                  flow,
                                  tls,
                                  reality,
                                  protocol_template,
                                });
                                const previous = transports.current.get(v);
                                if (previous) return set({ transport: v, ...previous });
                                const next = {
                                  transport: v,
                                  flow: '',
                                  protocol_template: undefined,
                                  transport_settings: {},
                                };
                                if (type === 'entry_node' && v === 'ws') {
                                  Object.assign(next, {
                                    security: 'tls',
                                    reality: undefined,
                                    tls: undefined,
                                    transport_settings: { path: '/' },
                                  });
                                } else if (ws) {
                                  Object.assign(next, {
                                    tls: undefined,
                                    security: 'reality',
                                  });
                                }
                                set(next);
                              }}
                            />
                            {ws ? (
                              <>
                                <Choice
                                  title="Защита"
                                  items={['tls']}
                                  value="tls"
                                  disabled
                                  onChange={() => {}}
                                />
                                <Field label="Путь WebSocket">
                                  <Input
                                    aria-label="Путь WebSocket"
                                    placeholder="/"
                                    value={payload.transport_settings?.path ?? ''}
                                    onChange={(e) =>
                                      set({
                                        transport_settings: {
                                          ...payload.transport_settings,
                                          path: e.target.value,
                                        },
                                      })
                                    }
                                  />
                                </Field>
                                <Field label="Host">
                                  <Input
                                    aria-label="Host"
                                    placeholder="Домен входа"
                                    value={payload.transport_settings?.host ?? ''}
                                    onChange={(e) =>
                                      set({
                                        transport_settings: {
                                          ...payload.transport_settings,
                                          host: e.target.value,
                                        },
                                      })
                                    }
                                  />
                                </Field>
                                <Field label="SNI">
                                  <Input
                                    aria-label="SNI"
                                    placeholder="Домен входа"
                                    value={payload.tls?.serverName ?? ''}
                                    onChange={(e) =>
                                      set({
                                        tls: {
                                          ...payload.tls,
                                          serverName: e.target.value,
                                        },
                                      })
                                    }
                                  />
                                </Field>
                                <p className="text-sm text-[var(--axo-text-muted)] sm:col-span-2">
                                  Оставьте Host и SNI пустыми для автоматического выбора публичного домена. На
                                  принимающей ноде нужен действующий сертификат её домена. Xray помечает
                                  WebSocket как устаревающий транспорт.
                                </p>
                              </>
                            ) : (
                              choose('security', 'Защита', ['reality', 'tls'])
                            )}
                            {directTLS && !cdn && (
                              <>
                                <Choice
                                  title="Версии TLS"
                                  items={[
                                    { value: '1.2', label: 'TLS 1.2–1.3 · по умолчанию' },
                                    { value: '1.3', label: 'Только TLS 1.3' },
                                  ]}
                                  value={payload.tls?.minVersion || '1.2'}
                                  onChange={(minVersion) => set({ tls: { minVersion } })}
                                />
                                <p className="text-sm text-[var(--axo-text-muted)] sm:col-span-2">
                                  {tlsDomain
                                    ? 'Host и SNI берутся из домена ' +
                                      tlsDomain +
                                      '. Проверьте срок действия сертификата.'
                                    : 'Выберите одну ноду с доменом и действующим сертификатом TLS.'}{' '}
                                  При выборе TLS 1.3 старые клиенты без его поддержки не подключатся. Для
                                  прямого выхода соедините этот блок с «Интернетом».
                                </p>
                              </>
                            )}
                            {payload.transport === 'xhttp' && (
                              <>
                                <Choice
                                  title="Режим XHTTP"
                                  items={['auto', 'packet-up', 'stream-up', 'stream-one']}
                                  value={payload.transport_settings?.mode || 'auto'}
                                  onChange={(v) =>
                                    set({
                                      transport_settings: {
                                        ...payload.transport_settings,
                                        mode: v,
                                      },
                                    })
                                  }
                                />
                                <Field label="Путь">
                                  <Input
                                    value={payload.transport_settings?.path || ''}
                                    onChange={(e) =>
                                      set({
                                        transport_settings: {
                                          ...payload.transport_settings,
                                          path: e.target.value,
                                        },
                                      })
                                    }
                                  />
                                </Field>
                                {type === 'entry_node' && !cdn && (
                                  <EntryExtra
                                    settings={payload.transport_settings || {}}
                                    locked={locked}
                                    onChange={(extra) =>
                                      set({ transport_settings: { ...payload.transport_settings, extra } })
                                    }
                                  />
                                )}
                              </>
                            )}
                            {!ws && payload.security === 'reality' && (
                              <>
                                <Field label="Цель REALITY">
                                  <Input
                                    value={payload.reality?.dest || ''}
                                    onChange={(e) =>
                                      set({
                                        reality: {
                                          ...payload.reality,
                                          dest: e.target.value,
                                        },
                                      })
                                    }
                                  />
                                </Field>
                                <Field label="SNI">
                                  <Input
                                    value={payload.reality?.serverNames?.join(',') || ''}
                                    onChange={(e) =>
                                      set({
                                        reality: {
                                          ...payload.reality,
                                          serverNames: e.target.value.split(',').map((s) => s.trim()),
                                        },
                                      })
                                    }
                                  />
                                </Field>
                                <Choice
                                  title="Fingerprint"
                                  items={['chrome', 'firefox', 'safari', 'ios', 'edge', 'android']}
                                  value={payload.reality?.fingerprint}
                                  onChange={(v) =>
                                    set({
                                      reality: {
                                        ...payload.reality,
                                        fingerprint: v,
                                      },
                                    })
                                  }
                                />
                              </>
                            )}
                          </>
                        )}
                      </div>
                    )}
                  </>
                )}
              </>
            )}
            {type === 'tcp_relay' && (
              <>
                <Choice
                  title="Сервер и входной порт"
                  value={payload.relay_id ? payload.relay_id + '/' + payload.target_id : ''}
                  items={listeners.map((r) => ({
                    value: r.id + '/' + r.target_id,
                    label: r.name + ' · ' + r.port + ' → ' + r.bridge,
                  }))}
                  onChange={(v) => {
                    const [relay_id, target_id] = v.split('/');
                    set({ relay_id, target_id });
                  }}
                />
                {!listeners.length && (
                  <p>Нет проверенных пар для этой службы. Настройте ретранслятор в карточке ноды.</p>
                )}
                <p>Проведите связь от точки выдачи через этот блок к входной ноде выбранного моста.</p>
              </>
            )}
            {type === 'l4_relay' && (
              <>
                <Choice
                  title="Сервер или пул HAProxy"
                  items={inventory.ha.map((r) => ({
                    value: r.id,
                    label: r.name + (r.kind === 'pool' ? ' · пул' : ' · сервер'),
                  }))}
                  value={payload.haproxy_resource_id}
                  onChange={(v) => set({ haproxy_resource_id: v, haproxy_listener_id: '' })}
                />
                {ha?.spec?.instance &&
                  choose(
                    'haproxy_listener_id',
                    'Порт',
                    (ha.spec.instance.listeners || []).map((i) => ({
                      value: i.id,
                      label: (i.address || i.bind_address || '') + ':' + (i.port || i.listen_port),
                    })),
                  )}
              </>
            )}
            {type === 'external_ingress' && (
              <>
                {text('address', 'Адрес')}
                {text('port', 'Порт', 'number')}
                <Choice
                  title="Проверка внешнего входа"
                  items={[
                    { value: 'external', label: 'Внешний вход' },
                    {
                      value: 'cloudflare',
                      label: 'Cloudflare · WebSocket + TLS',
                    },
                  ]}
                  value={payload.cloudflare ? 'cloudflare' : 'external'}
                  onChange={(v) => {
                    setConvert(false);
                    set({
                      cloudflare: v === 'cloudflare',
                      cloudflare_origin: v === 'cloudflare' ? payload.cloudflare_origin : undefined,
                    });
                  }}
                />
                <p className="text-sm text-[var(--axo-text-muted)]">
                  В подписку попадёт этот адрес. Службой и сертификатом внешнего входа вы управляете
                  самостоятельно. Агент здесь не требуется.
                </p>
                {payload.cloudflare && (
                  <>
                    {linked?.entry && (
                      <Choice
                        title="Где выбирать выход"
                        items={[
                          { value: 'server', label: 'На входной ноде' },
                          { value: 'client', label: 'На клиенте · Xray JSON' },
                        ]}
                        value={convert ? 'client' : 'server'}
                        onChange={(v) => setConvert(v === 'client')}
                      />
                    )}
                    {convert ? (
                      <>
                        <Field label="Зона Cloudflare">
                          <Input value={zone} onChange={(e) => setZone(e.target.value)} />
                        </Field>
                        <p className="text-sm">
                          Из черновика исчезнет блок входной ноды. Связи с пулами и фильтры сохранятся.
                          Участники получат отдельные пути WebSocket на TCP/2087. Проверьте план до
                          публикации.
                        </p>
                      </>
                    ) : linked && !linked.entry ? (
                      <p className="text-sm">
                        Выход выбирает клиент. Домен для каждого пути рассчитывается из настроек пула.
                      </p>
                    ) : (
                      <>
                        {text('cloudflare_origin', 'Домен за внешним входом')}
                        <p className="text-sm text-[var(--axo-text-muted)]">
                          Если Nginx отправляет запросы дальше, укажите имя, к которому он обращается. Пустое
                          поле означает проверку адреса из подписки.
                        </p>
                      </>
                    )}
                    <p className="text-sm">
                      Core сверит DNS и режим TLS подключённой зоны перед применением. Настройки Cloudflare не
                      изменятся.
                    </p>
                  </>
                )}
              </>
            )}
            {type === 'external_transit_node' && text('vless_uri', 'Ссылка VLESS', 'password')}
            {type === 'external_proxy' &&
              choose(
                'proxy_park_item_id',
                'Внешний прокси',
                inventory.proxy.map((p) => ({
                  value: p.id,
                  label: p.name + (p.enabled === false ? ' · отключён' : ''),
                  disabled: p.enabled === false,
                })),
              )}
            {['l4_relay', 'external_proxy'].includes(type) && inventory.missing?.[type] && (
              <p role="alert">Справочник недоступен. Обновите схему перед изменением привязки.</p>
            )}
            {type === 'warp' && (
              <>
                {choose('backend', 'Служба', ['native_wireguard', 'psiphon'])}
                {text('psiphon_port', 'Порт Psiphon', 'number')}
              </>
            )}
            {type === 'blackhole' && choose('response_type', 'Ответ', ['none', 'http'])}
            {type === 'internet' &&
              choose('domainStrategy', 'Стратегия адресов', [
                'AsIs',
                'UseIP',
                'ForceIP',
                'ForceIPv4',
                'ForceIPv6',
              ])}
            {(!type || type === 'route_rule') && (
              <>
                {!type && (
                  <Field label="Приоритет">
                    <Input
                      type="number"
                      min={1}
                      value={priority}
                      onChange={(e) => rank(Number(e.target.value))}
                    />
                  </Field>
                )}
                {choose(type ? 'condition_type' : 'route_mode', 'Условие', [
                  { value: 'all', label: 'Весь трафик' },
                  { value: 'conditions', label: 'По списку' },
                ])}
                {(payload.route_mode === 'conditions' || payload.condition_type === 'conditions') && (
                  <>
                    {(payload.conditions || []).map((r, i) => {
                      function change(p) {
                        set({
                          conditions: payload.conditions.map((v, j) => (i === j ? { ...v, ...p } : v)),
                        });
                      }
                      return (
                        <div key={i} className="grid gap-2 sm:grid-cols-[140px_1fr_auto]">
                          <Select
                            value={r.type}
                            options={['domain', 'ip', 'geosite', 'geoip', 'protocol', 'port'].map((v) => ({
                              label: v,
                              value: v,
                            }))}
                            onChange={(type) => change({ type })}
                          />
                          <Input
                            aria-label="Значения через запятую"
                            value={(r.values || []).join(',')}
                            onChange={(e) =>
                              change({
                                values: e.target.value.split(',').map((v) => v.trim()),
                              })
                            }
                          />
                          <Button
                            variant="ghost"
                            onClick={() =>
                              set({
                                conditions: payload.conditions.filter((_, j) => j !== i),
                              })
                            }
                          >
                            Убрать
                          </Button>
                        </div>
                      );
                    })}
                    <Button
                      variant="outline"
                      onClick={() =>
                        set({
                          conditions: [...(payload.conditions || []), { type: 'domain', values: [] }],
                        })
                      }
                    >
                      Добавить условие
                    </Button>
                  </>
                )}
              </>
            )}
            <Button variant="ghost" onClick={() => setRaw(JSON.stringify(payload, null, 2))}>
              Дополнительные параметры JSON
            </Button>
          </>
        ) : (
          <Field label="Параметры JSON">
            <textarea
              className="w-full font-mono p-3 text-xs bg-transparent border rounded-xl"
              rows={12}
              value={raw}
              onChange={(e) => {
                fail('');
                setRaw(e.target.value);
              }}
            />
          </Field>
        )}
      </fieldset>
    </Dialog>
  );
}
