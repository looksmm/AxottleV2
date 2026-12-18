import {
  ArrowUpRight,
  Waypoints,
  Ban,
  ChevronDown,
  Globe2,
  Network,
  Database,
  FileJson,
  Info,
} from 'lucide-react';
import { useText } from '@/lib/state';
import { Button } from '../button';
import { FormField, Textarea } from '../input';
import { Select } from '../select';
import {
  directions,
  keys,
  fields,
  list,
  label,
  names,
  dnsKeys,
  missing,
  type Props,
  type Draft,
  type Action,
} from './model';
import s from './routing.module.css';

export function Switch({
  name,
  on,
  change,
  disabled,
  show = false,
}: {
  name: string;
  on: boolean;
  change: (on: boolean) => void;
  disabled: boolean;
  show?: boolean;
}) {
  const t = useText();
  return (
    <label className={s.toggle}>
      {show && <span>{on ? t('Включены', 'On') : t('Выключены', 'Off')}</span>}
      <input
        type="checkbox"
        role="switch"
        aria-label={name}
        disabled={disabled}
        checked={on}
        onChange={(e) => change(e.target.checked)}
      />
    </label>
  );
}
export function Routes({ data, draft: d, edit, disabled }: Props) {
  const t = useText();
  const desc = [
    t('Напрямую', 'Direct connection'),
    t('Через прокси', 'Use proxy'),
    t('Блокировать', 'Block traffic'),
  ];
  const dns = [
    { value: 'yandex', label: t('Яндекс', 'Yandex') },
    { value: 'cloudflare', label: 'Cloudflare' },
    { value: 'google', label: 'Google' },
  ];
  const dnsLabels = ['Direct DNS', 'Proxy DNS', t('Резервный DNS', 'Fallback DNS')];
  const replace = (k: (typeof keys)[number], value: string) => edit({ fields: { ...d.fields, [k]: value } });
  const zones = () =>
    replace(
      'domains',
      [
        ...list(d.fields.domains).filter(
          (v) => !['domain:ru', 'domain:su', 'domain:xn--p1ai', data.russian_zones].includes(v),
        ),
        data.russian_zones,
      ].join('\n'),
    );
  return (
    <>
      <section className={s.panel}>
        <div className={s.row}>
          <div>
            <h2>{t('Глобальные фильтры', 'Global filters')}</h2>
            <p>
              {d.manual
                ? t(
                    'Общие правила для всех конфигураций проекта.',
                    'Shared rules for all project configurations.',
                  )
                : t(
                    'Настройки сохранятся без добавления в конфиги.',
                    'Saved settings will stay out of configs.',
                  )}
            </p>
          </div>
          <Switch
            name={t('Применять маршруты', 'Enable routes')}
            show
            on={d.manual}
            disabled={disabled}
            change={(manual) => edit({ manual })}
          />
        </div>
        {directions.map((key, i) => {
          const Icon = [ArrowUpRight, Waypoints, Ban][i];
          const group = keys.slice(i * 2, i * 2 + 2);
          const items = group.flatMap((k) => list(d.fields[k]));
          return (
            <details key={key} data-kind={key}>
              <summary>
                <span className={s.icon}>
                  <Icon size={18} />
                </span>
                <span className={s.grow}>
                  <b>{names[key]}</b>
                  <span className={s.sub}>{desc[i]}</span>
                  <span className={s.tags}>
                    {items.slice(0, 5).map((v, j) => (
                      <span key={j}>{label(v, data.russian_zones)}</span>
                    ))}
                    {items.length > 5 && <span>+{items.length - 5}</span>}
                    {!items.length && <small>{t('Нет условий', 'No conditions')}</small>}
                  </span>
                </span>
                <ChevronDown size={16} />
              </summary>
              <div className={s.pad}>
                <div className={s.two}>
                  {group.map((k, j) => (
                    <FormField
                      key={k}
                      label={j ? t('IP и подсети', 'IPs and subnets') : t('Домены', 'Domains')}
                    >
                      <Textarea
                        aria-label={names[key] + (j ? ' IP' : t(' домены', ' domains'))}
                        disabled={disabled}
                        rows={5}
                        spellCheck={false}
                        value={d.fields[k]}
                        onChange={(e) => replace(k, e.target.value)}
                      />
                    </FormField>
                  ))}
                </div>
                <p>
                  {t(
                    'По одному условию на строку. Группы выбираются в GeoAssets.',
                    'One condition per line. Select groups in GeoAssets.',
                  )}
                </p>
                {!i && (
                  <Button size="sm" variant="outline" disabled={disabled} onClick={zones}>
                    {t('Добавить зоны .ru, .su и .рф', 'Add .ru, .su and .рф')}
                  </Button>
                )}
              </div>
            </details>
          );
        })}
      </section>
      <section className={s.panel}>
        <div className={s.row}>
          <span className={s.icon}>
            <Network size={18} />
          </span>
          <div className={s.grow}>
            <b>BitTorrent</b>
            <p>{t('Направлять трафик напрямую', 'Route traffic directly')}</p>
          </div>
          <Switch
            name="BitTorrent Direct"
            on={d.torrent}
            disabled={disabled}
            change={(torrent) => edit({ torrent })}
          />
        </div>
        <details>
          <summary>
            <span className={s.icon}>
              <Globe2 size={18} />
            </span>
            <span className={s.grow}>
              <b>{t('DNS и стратегия доменов', 'DNS and domain strategy')}</b>
              <small>
                {[
                  ...dnsKeys.slice(0, 2).map((k) => dns.find((v) => v.value === d.dns[k])?.label),
                  d.profile.domain_strategy,
                ].join(' · ')}
              </small>
            </span>
            <ChevronDown size={16} />
          </summary>
          <div className={s.pad}>
            <div className={s.two}>
              {dnsKeys.map((key, i) => (
                <FormField key={key} label={dnsLabels[i]}>
                  <Select
                    disabled={disabled}
                    ariaLabel={dnsLabels[i]}
                    value={d.dns[key]}
                    options={dns}
                    onChange={(v) => edit({ dns: { ...d.dns, [key]: v } })}
                  />
                </FormField>
              ))}
              <FormField label={t('Стратегия доменов', 'Domain strategy')}>
                <Select
                  ariaLabel={t('Стратегия доменов', 'Domain strategy')}
                  disabled={disabled}
                  value={d.profile.domain_strategy}
                  options={['IPIfNonMatch', 'IPOnDemand', 'AsIs'].map((value) => ({ value, label: value }))}
                  onChange={(domain_strategy) => edit({ profile: { ...d.profile, domain_strategy } })}
                />
              </FormField>
            </div>
            {d.dns.proxy_dns === d.dns.fallback_dns && (
              <p role="alert">
                {t('Выберите разные DNS для прокси и резерва.', 'Select distinct proxy and fallback DNS.')}
              </p>
            )}
          </div>
        </details>
      </section>
      {!disabled && (
        <div className={s.actions}>
          <Button
            size="sm"
            variant="outline"
            onClick={() =>
              edit({
                fields: fields(data.recommended),
                torrent: data.recommended.torrent,
                profile: { ...d.profile, domain_strategy: 'IPIfNonMatch' },
                dns: { direct_dns: 'yandex', proxy_dns: 'cloudflare', fallback_dns: 'google' },
              })
            }
          >
            {t('Рекомендуемые настройки', 'Recommended settings')}
          </Button>
          <Button
            size="sm"
            variant="ghost"
            onClick={() =>
              edit({ fields: fields({ ...data.recommended, domains: [], ips: [] }), torrent: false })
            }
          >
            {t('Очистить фильтры', 'Clear filters')}
          </Button>
        </div>
      )}
    </>
  );
}

export function Result({ draft: d, zones }: { draft: Draft; zones: string }) {
  const t = useText();
  const mode = Number(d.manual) + 2 * Number(d.geo);
  const manual =
    d.manual &&
    (['block', 'proxy', 'direct'].find((key) =>
      list(d.fields[key === 'block' ? 'block_domains' : key === 'proxy' ? 'proxy_domains' : 'domains']).some(
        (v) => [zones, '.ru', 'ru', 'domain:ru'].includes(v),
      ),
    ) as Action | false | undefined);
  const ip = d.geo && d.groups.find((g) => g.selector === 'geoip:ru')?.action;
  const rows: [string, Action | false | undefined][] = [
    [t('Правило для .ru', '.ru rule'), manual],
    [t('IP из geoip:ru', 'IP in geoip:ru'), ip],
    ['BitTorrent', d.manual && d.torrent && 'direct'],
    [t('Остальной трафик', 'Other traffic'), false],
  ];
  const absent = missing(d.groups, d.release);
  return (
    <aside className={s.panel} aria-live="polite">
      <div className={s.row}>
        <h2>{t('Что получит клиент', 'Client preview')}</h2>
        <FileJson size={18} />
      </div>
      <div className={s.part}>
        <b>
          <i data-on={!!mode} />{' '}
          {
            [
              t('Только правила Flow', 'Flow only'),
              t('Только маршруты', 'Routes only'),
              t('Только GeoAssets', 'GeoAssets only'),
              t('Маршруты и GeoAssets', 'Routes and GeoAssets'),
            ][mode]
          }
        </b>
        <p>
          {
            [
              t('Общие правила выключены.', 'Global rules are off.'),
              t('Действуют ручные правила и настройки DNS.', 'Manual rules and DNS apply.'),
              t(
                'Выбраны только группы. Настройки DNS берутся из Flow.',
                'Only groups apply. DNS comes from Flow.',
              ),
              t(
                'Сначала проверяются ручные условия, затем группы из геобаз.',
                'Manual rules take priority over groups.',
              ),
            ][mode]
          }
        </p>
      </div>
      <div className={s.part}>
        <small>{t('Примеры для Xray', 'Xray examples')}</small>
        {rows.map(([text, v]) => (
          <div key={text} className={s.sample}>
            <span>{text}</span>
            <b data-kind={v || undefined}>{v ? names[v] : t('По Flow', 'Flow')}</b>
          </div>
        ))}
      </div>
      <div className={s.hint}>
        <Database size={16} />
        {d.geo
          ? t('Нужны геобазы на устройстве', 'Geofiles required on device')
          : t('Геофайлы не требуются', 'No geofiles required')}
      </div>
      {d.geo && (!d.release || !d.groups.length || absent.length > 0) && (
        <div className={s.part} role="alert">
          <Info size={15} />{' '}
          {t('Проверьте версию баз и выбранные группы.', 'Check files and selected groups.')}
        </div>
      )}
    </aside>
  );
}
