import { StatusLabel } from '../section-nav';
import React from 'react';
import { ArrowUpRight, ArrowRight, Server } from 'lucide-react';
import { useResource, useSession } from '@/lib/state';
import {
  tunnelLabel,
  siteLabel,
  traceLabel,
  checks,
  memberState,
  poolMemberState,
  result,
  visiblePools,
} from './config-model.mjs';
import s from './configs.module.css';

export function Indicator({ info: [tone, text] }) {
  return (
    <StatusLabel tone={tone} className={s.indicator}>
      {text}
    </StatusLabel>
  );
}
export function Meter({ values, label }) {
  const count = values.filter(([t]) => t === 'ok').length;
  const text = values.length ? count + ' / ' + values.length : '—';
  const title = label + ' · ' + text;
  return (
    <span className={s.meter} title={title} aria-label={title}>
      <span aria-hidden>
        {values.slice(0, 12).map(([tone, status], i) => (
          <i key={i} data-tone={tone} title={status} />
        ))}
      </span>
      {text}
    </span>
  );
}
export function Scheme({ row, pool = false, full = false, overview = false }) {
  return (
    <a
      className={full ? s.open : s.scheme}
      href={
        '/new/' +
        (pool ? 'node-groups/' : 'connection-units/') +
        encodeURIComponent(row.id) +
        (overview ? '?from=overview' : '')
      }
    >
      {full ? 'Открыть схему' : 'Схема'}
      <ArrowUpRight size={14} aria-hidden />
    </a>
  );
}
function caption(link) {
  if (link.sources.has('active')) return 'Опубликовано';
  if (link.sources.has('draft')) return 'В черновике';
  return 'Требует сверки';
}
export function Links({ items, pool = false, describe = false }) {
  return (
    <span className={s.links}>
      {items?.length
        ? items.map((link) => (
            <a
              key={link.id}
              href={
                (pool ? '/new/node-groups' : '/new/connection-units') + '?show=' + encodeURIComponent(link.id)
              }
            >
              {link.name}
              {describe && <small>{caption(link)}</small>}
            </a>
          ))
        : '—'}
    </span>
  );
}
function NodeName({ member }) {
  const { can } = useSession();
  return can('nodes.view') ? (
    <a href={'/new/nodes/' + encodeURIComponent(member.node_id)}>{member.node_name}</a>
  ) : (
    <span>{member.node_name}</span>
  );
}
function when(value) {
  return value
    ? new Date(value).toLocaleString('ru-RU', {
        day: '2-digit',
        month: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
      })
    : '';
}
function Member({ m }) {
  return (
    <div className={s.member}>
      <span>
        {m.relay_name && <>{m.relay_name} → </>}
        <NodeName member={m} />
      </span>
      <span>
        {m.online ? 'Агент в сети' : 'Агент не в сети'} ·{' '}
        {{ active: 'Служба работает', inactive: 'Служба остановлена' }[m.service] || 'Служба не проверена'}
      </span>
      <span>
        {m.inlets?.length
          ? m.inlets.map((i) => (
              <span
                key={i.port + i.protocol}
                className="block"
                data-tone={{ listening: 'ok', missing: 'crit' }[i.status] || 'muted'}
              >
                {i.protocol.toUpperCase()}/{i.port} ·{' '}
                {{ listening: 'Слушает', missing: 'Не слушает' }[i.status] || 'Нет замера'}{' '}
                {when(i.checked_at)}
              </span>
            ))
          : 'Нет проверяемых портов'}
      </span>
    </div>
  );
}
const reasons = {
  connection_token: 'Проверьте доступ панели к токену подключения Remnawave.',
  hosts_lookup: 'Не удалось получить хосты Remnawave. Проверьте подключение.',
  profile_lookup: 'Не удалось загрузить профиль. Проверьте привязку входа.',
  squad_lookup: 'Проверьте доступ к скваду мониторинга.',
  service_account: 'Проверьте срок действия и сквад служебного пользователя.',
  user_lookup: 'Проверьте служебного пользователя в Remnawave.',
  template_missing: 'У хоста нет шаблона. Проверьте привязку подписки.',
  template_id: 'Некорректный ID шаблона. Проверьте привязку подписки.',
  template_timeout: 'Истекло время ожидания шаблона. Проверьте доступность Remnawave.',
  template_mismatch: 'Вернулся другой шаблон. Сверьте ID в Remnawave.',
  template_format: 'Проверьте тип и содержимое шаблона Xray JSON.',
  template_lookup: 'Не удалось прочитать шаблон. Проверьте доступ в Remnawave.',
  cdn_identity: 'CDN · параметры хоста и входа не совпадают. Проверьте назначение, домен и путь XHTTP.',
  cdn_origin:
    'CDN · туннель не отвечает. Не удалось подтвердить свежий ответ Nginx. Проверьте HTTPS и источник CDN.',
  cdn_large_request:
    'CDN · малый запрос прошёл, запрос с заголовком 16 КиБ не прошёл. Проверьте лимиты CDN и Nginx.',
  cdn_tunnel:
    'CDN и Nginx отвечают, но HTTPS через Xray не прошёл. Проверьте локальный вход 9003, права и доступность выхода.',
  ws_identity: 'WebSocket · проверьте адрес, Host, SNI и путь в подписке',
  ws_tls: 'WebSocket · ошибка подключения или TLS',
  ws_tcp: 'Не удалось установить TCP-соединение с входом',
  ws_tcp_timeout: 'Истекло время подключения к входу по TCP',
  ws_certificate: 'Не удалось проверить сертификат входа',
  ws_handshake: 'Ошибка согласования TLS с входом',
  ws_tls_timeout: 'Истекло время согласования TLS с входом',
  ws_response: 'Вход не вернул корректный ответ на запрос WebSocket',
  ws_response_timeout: 'TLS установлен, но вход не ответил на запрос WebSocket за отведённое время',
  ws_http_404: 'Сервер не нашёл путь WebSocket (HTTP 404)',
  ws_http_429: 'Сервер ограничил частоту запросов (HTTP 429)',
  ws_http_502: 'Шлюз не получил корректный ответ следующего сервера (HTTP 502)',
  ws_http_503: 'Сервис временно недоступен (HTTP 503)',
  ws_http_504: 'Шлюз не дождался ответа следующего сервера (HTTP 504)',
  ws_http_522: 'Истекло время соединения CDN с сервером (HTTP 522)',
  ws_http_524: 'CDN не дождалась ответа сервера (HTTP 524)',
  ws_http_525: 'Ошибка согласования TLS между CDN и сервером (HTTP 525)',
  ws_http_526: 'CDN не смогла проверить сертификат сервера (HTTP 526)',
  ws_forbidden: 'WebSocket · сервер отказал в доступе (HTTP 403)',
  ws_upgrade: 'WebSocket · сервер не подтвердил переключение протокола',
  ws_tunnel: 'WebSocket подключён, запрос через туннель не прошёл',
  dns: 'Не удалось определить адрес входа',
  invalid_address: 'У входа нет допустимого публичного адреса',
  xray_start: 'На панели не запустилась проверка Xray',
  xray_exit: 'Проверка Xray завершилась раньше времени',
  unsupported: 'Проверка этого транспорта недоступна',
  timeout: 'Истекло время ожидания',
  no_access: 'Нет доступа',
  https: 'Ошибка HTTPS',
  entry_changed: 'Вход изменён',
  unexpected_response: 'Неожиданный ответ',
  route_missing: 'Маршрут отсутствует',
};
function History({ id, stamp }) {
  const [open, toggle] = React.useState(false);
  const { data, error, loading, refresh } = useResource(
    open ? 'health/connection-units/' + encodeURIComponent(id) + '/diagnostics' : null,
  );
  const last = React.useRef(stamp);
  React.useEffect(() => {
    if (open && last.current !== stamp) refresh();
    last.current = stamp;
  }, [stamp, open, refresh]);
  const probes = data?.probes?.filter((p) => p.details?.path) || [];
  return (
    <details className={s.timings} onToggle={(e) => toggle(e.currentTarget.open)}>
      <summary>Последние проверки маршрутов</summary>
      {error ? (
        <p role="alert">{error}</p>
      ) : loading ? (
        'Загрузка…'
      ) : probes.length ? (
        <ul>
          {probes.map((p) => (
            <li key={p.id}>
              <span>
                {when(p.checked_at)} · {tunnelLabel(p.details.path)}
                {traceLabel(p.details) && <small className="block">{traceLabel(p.details)}</small>}
                {siteLabel(p.details.site_http) && <small className="block">{siteLabel(p.details.site_http)}</small>}
              </span>
              <span>
                {p.status === 'ok'
                  ? 'Прошёл'
                  : reasons[p.error_code] || (p.status === 'failed' ? 'Сбой' : 'Нет замера')}
              </span>
            </li>
          ))}
        </ul>
      ) : (
        'Нет записей'
      )}
    </details>
  );
}
function Tunnel({ tunnel, id }) {
  const passed = tunnel?.checks?.filter((c) => c.status === 'ok' && c.latency_ms > 0) || [];
  return (
    <>
      {tunnel && (
        <div className={s.tunnel} data-failed={!!tunnel.failed}>
          <h3>
            Туннель <Indicator info={result(tunnel)} />{' '}
            {tunnel.checks?.length > 0 && (
              <small>
                Проверено {tunnel.checked_paths ?? tunnel.successful + tunnel.failed}
                {tunnel.expected_paths
                  ? (tunnel.paths_known ? ' из ' : ' · ранее путей ') + tunnel.expected_paths
                  : ''}{' '}
                · Успешно {tunnel.successful}
                {(tunnel.paths_known === false || tunnel.checks.some((c) => c.status === 'unknown')) &&
                  ' · Неполная проверка'}
              </small>
            )}
            <small>{when(tunnel.observed_at)}</small>
          </h3>
          {tunnel.checks
            ?.filter((c) => c.status !== 'ok')
            .map((c, i) => (
              <p key={i} data-tone={c.status === 'failed' ? 'crit' : 'muted'}>
                <strong>{tunnelLabel(c.name)}</strong> ·{' '}
                {reasons[c.code] || c.code || (c.status === 'failed' ? 'Сбой' : 'Нет замера')}
                {traceLabel(c) && <small className="block">{traceLabel(c)}</small>}
                {siteLabel(c.site_http) && <small className="block">{siteLabel(c.site_http)}</small>}
              </p>
            ))}
          {passed.length > 0 && (
            <details className={s.timings}>
              <summary>Время HTTPS-запроса по маршрутам</summary>
              <ul>
                {passed.map((c, i) => (
                  <li key={i}>
                    <span>{tunnelLabel(c.name)}</span>
                    <span>{c.latency_ms.toLocaleString('ru-RU')} мс</span>
                  </li>
                ))}
              </ul>
            </details>
          )}
        </div>
      )}
      <History id={id} stamp={tunnel?.observed_at} />
    </>
  );
}
function Analytics({ cells }) {
  return (
    <>
      <div className={s.cells}>
        {Object.entries(checks).map(([key, title]) => {
          const cell = cells?.[key];
          return (
            <div key={key} title={when(cell?.observed_at)}>
              <span>{title}</span>
              {key === 'capacity' && Number.isFinite(cell?.max_utilization_percent) && (
                <small>
                  {{ memory: 'ОЗУ', cpu: 'CPU', disk: 'Диск' }[cell.max_utilization_resource]}{' '}
                  {Math.round(cell.max_utilization_percent)}%
                </small>
              )}
              <Indicator info={result(cell)} />
            </div>
          );
        })}
      </div>
      {cells?.latency?.p95_latency_ms > 0 && (
        <small>
          Задержка P95 за последние 24 часа после применения · успешных замеров{' '}
          {cells.latency.latency_sample_count} · последний {when(cells.latency.observed_at)}
        </small>
      )}
    </>
  );
}
export function FlowDetails({ row, health }) {
  const applied = !!row.active_version_id,
    links = visiblePools(row);
  const transit = row.members.filter((m) => m.role !== 'entry');
  const extra = row.links.filter((l) => !links.includes(l));
  return (
    <>
      <h3>
        {applied ? 'Опубликовано' : 'Ещё не опубликовано'}
        {row.node_count > 0 && <small>Нод · {row.node_count}</small>}
        {applied && row.draft && <small>Есть неприменённые изменения</small>}
        {row.state?.observed?.last_checked_at && (
          <small>Проверено {when(row.state.observed.last_checked_at)}</small>
        )}
      </h3>
      {row.ready?.pending && <p data-tone="warn">Нужно сверить результат незавершённого применения.</p>}
      {applied && row.entries.length > 0 && (
        <div className={s.route}>
          <div>
            <Server size={17} />
            Порты входов <Meter label="Подтверждённые порты" values={row.entries.map(memberState)} />
          </div>
          {links.length > 0 && (
            <>
              <ArrowRight size={18} />
              <Links pool items={links} />
            </>
          )}
        </div>
      )}
      {health && applied && <Tunnel id={row.id} tunnel={row.cells?.tunnel} />}
      {extra.length > 0 && <Links pool items={extra} describe />}
      {applied && (
        <>
          {row.entries.length > 0 && (
            <div className={s.block}>
              <h3>Входные ноды</h3>
              {row.entries.map((m) => (
                <Member key={m.node_id} m={m} />
              ))}
            </div>
          )}
          {transit.length > 0 && (
            <details className={s.block}>
              <summary>Остальные участники · {transit.length}</summary>
              {transit.map((m) => (
                <Member key={m.node_id + m.role} m={m} />
              ))}
            </details>
          )}
          {!row.members.length && <p>Нет сведений об активных входах этой версии.</p>}
          {health && <Analytics cells={row.cells} />}
        </>
      )}
    </>
  );
}
export function PoolDetails({ row }) {
  return (
    <>
      <div className={s.block}>
        <h3>
          Допущено к работе · {row.eligible_count} из {row.member_count}
        </h3>
        {row.members.map((m) => (
          <div className={s.member} key={m.node_id}>
            <NodeName member={m} />
            <Indicator info={poolMemberState(m)} />
          </div>
        ))}
      </div>
      <h3>Связанные Flow · {row.flow_usage_count}</h3>
      {row.flow_usage_count > 0 && <Links items={row.links} describe />}
      {row.flow_usage_count > row.links.length && (
        <small>Часть привязок вне текущего списка Flow. До их снятия пул используется.</small>
      )}
      {row.balancer_usage_count > 0 && <small>Балансировщиков · {row.balancer_usage_count}</small>}
    </>
  );
}
