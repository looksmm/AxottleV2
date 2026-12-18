import { useMemo, useState } from 'react';
import {
  Package,
  Pin,
  Globe2,
  Network,
  CircleCheck,
  Trash2,
  ChevronDown,
  RefreshCw,
  Plus,
} from 'lucide-react';
import { useText } from '@/lib/state';
import { Button } from '../button';
import { Select } from '../select';
import { Input, FormField } from '../input';
import { directions, missing, names, type Action, type Props } from './model';
import { Switch } from './routes';
import s from './routing.module.css';

export function Assets({
  draft: d,
  disabled,
  edit,
  check,
  busy,
}: Props & { check: (tag: string) => void; busy: boolean }) {
  const t = useText();
  const r = d.release;
  const [tag, setTag] = useState('');
  const [query, setQuery] = useState('');
  const [choice, setChoice] = useState('');
  const [action, setAction] = useState<Action>('direct');
  const absent = missing(d.groups, r);
  const actions = directions.map((value) => ({ value, label: names[value] }));
  const options = useMemo(() => {
    const used = new Set(d.groups.map((g) => g.selector));
    const selectors = [
      ...(r?.site.codes || []).map((k) => 'geosite:' + k),
      ...(r?.ip.codes || []).map((k) => 'geoip:' + k),
    ];
    const q = query.toLowerCase().trim();
    return selectors
      .filter((x) => !used.has(x) && x.includes(q))
      .slice(0, 100)
      .map((value) => ({ label: value, value }));
  }, [r, d.groups, query]);
  const selected = options.some((o) => o.value === choice)
    ? choice
    : options.find((o) => o.value === query.trim().toLowerCase())?.value ||
      (options.length === 1 ? options[0].value : '');
  return (
    <>
      <section className={s.panel}>
        <div className={s.row}>
          <div>
            <h2>{t('Геобазы', 'Geo databases')}</h2>
            <p>
              {d.geo
                ? t(
                    'Клиентам Xray понадобятся файлы выбранной версии.',
                    'Xray clients will need the selected release.',
                  )
                : t(
                    'Группы сохраняются без добавления в конфиги.',
                    'Groups are stored without adding them to configs.',
                  )}
            </p>
          </div>
          <Switch
            name={t('Применять GeoAssets', 'Enable GeoAssets')}
            show
            disabled={disabled}
            on={d.geo}
            change={(geo) => edit({ geo })}
          />
        </div>
        <details open={!r}>
          <summary>
            <Package size={17} />
            <b className={s.grow}>Runet Freedom</b>
            {r && (
              <span className={s.pin}>
                <Pin size={14} />
                {r.tag}
              </span>
            )}
            <ChevronDown size={16} />
          </summary>
          <div className={s.pad}>
            <div className={s.inline}>
              <FormField label={t('Версия Runet Freedom', 'Runet Freedom release')}>
                <Input
                  inputMode="numeric"
                  placeholder={t('Последняя версия', 'Latest release')}
                  disabled={disabled}
                  value={tag}
                  maxLength={12}
                  onChange={(e) => setTag(e.target.value.replace(/[^0-9]/g, ''))}
                />
              </FormField>
              <Button
                variant="outline"
                loading={busy}
                disabled={disabled || (!!tag && tag.length !== 12)}
                onClick={() => {
                  setChoice('');
                  check(tag);
                }}
                leftIcon={<RefreshCw size={15} />}
              >
                {t('Проверить файлы', 'Check files')}
              </Button>
            </div>
            <p>
              {t(
                'Проверяем контрольные суммы и состав групп. Выбор версии вступит в силу после сохранения.',
                'Checks file hashes and group names. Save to use the verified version.',
              )}
            </p>
            {r && (
              <p>
                {t('Проверено', 'Verified')} {new Date(r.verified).toLocaleString()}
              </p>
            )}
          </div>
        </details>
        {r && (
          <div className={s.files}>
            {[r.site, r.ip].map((file, i) => {
              const Icon = i ? Network : Globe2;
              return (
                <div key={i}>
                  <Icon size={18} />
                  <span className={s.grow}>
                    <b>{file.name}</b>
                    <small>
                      {(file.size / 1048576).toFixed(1)} {t('МБ', 'MB')} · {t('Групп', 'Groups')}{' '}
                      {file.codes.length}
                    </small>
                  </span>
                  <CircleCheck size={16} />
                </div>
              );
            })}
          </div>
        )}
      </section>
      <section className={s.panel}>
        <div className={s.row}>
          <h2>{t('Правила для групп', 'Group rules')}</h2>
          <small>
            {t('Выбрано', 'Selected')} {d.groups.length}
          </small>
        </div>
        {d.groups.map((g, i) => (
          <div className={s.group} key={g.selector}>
            <span>
              {g.selector}
              <small>
                {absent.includes(g) ? (
                  <span role="alert">{t('Нет в этой версии', 'Missing in this release')}</span>
                ) : g.selector.startsWith('geosite:') ? (
                  t('Домены', 'Domains')
                ) : (
                  t('Адреса и подсети', 'IPs and networks')
                )}
              </small>
            </span>
            <Select
              ariaLabel={g.selector}
              size="sm"
              options={actions}
              disabled={disabled}
              value={g.action}
              onChange={(v) =>
                edit({ groups: d.groups.map((a, j) => (j === i ? { ...a, action: v as Action } : a)) })
              }
            />
            {!disabled && (
              <Button
                size="icon"
                variant="ghost"
                aria-label={t('Удалить ', 'Remove ') + g.selector}
                onClick={() => edit({ groups: d.groups.filter((_, j) => j !== i) })}
              >
                <Trash2 size={16} />
              </Button>
            )}
          </div>
        ))}
        {!r ? (
          <div className={s.part}>
            <p>
              {t(
                'Проверьте файлы, чтобы выбрать группы доменов и IP.',
                'Check files to select domain and IP groups.',
              )}
            </p>
          </div>
        ) : (
          !disabled && (
            <div className={s.part}>
              <FormField label={t('Найти группу в проверенных базах', 'Find a verified group')}>
                <Input
                  value={query}
                  onChange={(e) => {
                    setQuery(e.target.value);
                    setChoice('');
                  }}
                  placeholder="geosite:category-ru"
                />
              </FormField>
              <div className={s.add}>
                <Select
                  ariaLabel={t('Группа', 'Group')}
                  options={options}
                  disabled={disabled || !options.length}
                  placeholder={
                    options.length
                      ? t('Выберите группу', 'Choose a group')
                      : t('Групп не найдено', 'No groups found')
                  }
                  value={selected}
                  onChange={setChoice}
                />
                <Select
                  ariaLabel={t('Действие', 'Action')}
                  options={actions}
                  value={action}
                  onChange={(v) => setAction(v as Action)}
                />
                <Button
                  variant="outline"
                  leftIcon={<Plus size={16} />}
                  disabled={!selected}
                  onClick={() => {
                    edit({ groups: [...d.groups, { action, selector: selected }] });
                    setQuery('');
                    setChoice('');
                  }}
                >
                  {t('Добавить', 'Add')}
                </Button>
              </div>
              {options.length === 100 && (
                <p>
                  {t(
                    'Показаны первые 100 групп. Уточните запрос.',
                    'Showing the first 100 matches. Refine the query.',
                  )}
                </p>
              )}
            </div>
          )
        )}
      </section>
    </>
  );
}
