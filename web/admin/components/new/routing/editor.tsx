'use client';
import { useEffect, useRef, useState } from 'react';
import { Database, Route, Eye, RefreshCw } from 'lucide-react';
import { request } from '@/lib/api';
import { useText } from '@/lib/state';
import { Button } from '../button';
import { SectionNav } from '../section-nav';
import { Dialog } from '../dialog';
import { draftFrom, payload, keys, list, missing, type Draft, type Release, type Snapshot } from './model';
import { Routes, Result } from './routes';
import { Assets } from './assets';
import { Subscriptions, type Operation } from './subscriptions';
import s from './routing.module.css';

type Review = { snapshot: Snapshot; publish: boolean };
export function RoutingEditor({ project }: { project: string }) {
  const t = useText();
  const [data, setData] = useState<Snapshot>();
  const [draft, setDraft] = useState<Draft>();
  const [busy, setBusy] = useState(false);
  const [dirty, setDirty] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [tab, setTab] = useState<'manual' | 'geo'>('manual');
  const [review, setReview] = useState<Review>();
  const [op, setOp] = useState<Operation>();
  const task = useRef<AbortController | null>(null);
  function close() {
    setReview(undefined);
    setOp(undefined);
  }
  function accept(v: Snapshot) {
    if (v.project_id !== project || !v.settings)
      throw Error(t('Обновите панель и повторите запрос.', 'Update the panel and retry.'));
    setData(v);
    setDraft(draftFrom(v));
    setDirty(false);
  }
  async function run(work: (signal: AbortSignal) => Promise<void>) {
    if (task.current) return;
    const c = new AbortController();
    task.current = c;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await work(c.signal);
    } catch (err) {
      if (!c.signal.aborted) {
        close();
        setError((err as Error).message);
        window.scrollTo(0, 0);
      }
    } finally {
      if (task.current === c) {
        task.current = null;
        setBusy(false);
      }
    }
  }
  const api = <T,>(signal: AbortSignal, path = '', body?: unknown, method = body ? 'POST' : 'GET') =>
    request<T>('geo-assets/direct' + path, { project, body, method, signal });
  const load = () => run(async (signal) => accept(await api<Snapshot>(signal)));
  useEffect(() => {
    load();
    return () => {
      task.current?.abort();
      task.current = null;
    };
  }, [project]);
  useEffect(() => {
    if (!dirty) return;
    const guard = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      e.returnValue = '';
    };
    window.addEventListener('beforeunload', guard);
    return () => window.removeEventListener('beforeunload', guard);
  }, [dirty]);
  if (!draft || !data)
    return error ? (
      <div role="alert">
        {error}{' '}
        <Button variant="outline" onClick={load}>
          {t('Повторить', 'Retry')}
        </Button>
      </div>
    ) : (
      <p>{t('Загружаем настройки…', 'Loading settings…')}</p>
    );
  const d = draft,
    saved = data;
  const editable = !!(saved.manage && saved.assign && saved.routing?.allowed);
  function edit(value: Partial<Draft>) {
    if (!editable) return;
    setDraft((prev) => ({ ...prev!, ...value }));
    setDirty(true);
    setNotice('');
    setError('');
  }
  const props = { data: saved, draft: d, edit, disabled: busy || !editable };
  const check = (tag: string) =>
    run(async (signal) => {
      const release = await api<Release>(signal, '/check', { tag });
      if (signal.aborted) return;
      const absent = missing(d.groups, release);
      if (absent.length)
        throw Error(
          t('Версия не изменена. В новой базе отсутствуют ', 'Version unchanged. Missing groups ') +
            absent.map((g) => g.selector).join(', '),
        );
      edit({ release });
      setNotice(
        t(
          'Оба файла проверены. Выберите группы и проверьте изменения.',
          'Both files verified. Select groups and review the changes.',
        ),
      );
    });
  const preview = (publish = false) =>
    run(async (signal) => {
      const snapshot = await api<Snapshot>(signal, '/preview', payload(saved, d, publish));
      if (snapshot.project_id !== project) throw Error(t('Проект изменился.', 'Project changed.'));
      setReview({ snapshot, publish });
    });
  const apply = () =>
    run(async (signal) => {
      if (!review) return;
      const v = await api<Snapshot>(signal, '', payload(saved, d, review.publish), 'PUT');
      accept(v);
      close();
      if (v.routing?.failed)
        setError(v.routing.message || t('Не удалось подтвердить синхронизацию.', 'Could not verify sync.'));
      else if (review.publish) {
        try {
          const result = await api<{ skipped?: string[] }>(signal, '/clients', {
            action: 'publish',
            version: v.version,
          });
          setNotice(
            [t('Правила выдачи подключены.', 'Delivery connected.'), ...(result.skipped || [])].join(' '),
          );
        } catch (e) {
          setError(
            t('Настройки сохранены. Проверьте выдачу. ', 'Settings saved. Check delivery. ') +
              (e as Error).message,
          );
        }
        accept(await api<Snapshot>(signal));
      } else setNotice(v.routing?.message || t('Изменения сохранены.', 'Saved.'));
      window.scrollTo(0, 0);
    });
  const prompts = {
    rollback: t(
      'Убрать добавленные правила выдачи и их копии шаблонов?',
      'Remove delivery rules and their template copies?',
    ),
    sync: t('Обновить подписки из сохранённых настроек?', 'Sync saved settings?'),
    pause: t('Остановить синхронизацию и ежедневную проверку баз?', 'Pause sync and daily updates?'),
    resume: t('Обновлять подписки при следующем сохранении?', 'Sync subscriptions on the next save?'),
    legacy: t('Восстановить прежнее правило Happ?', 'Restore the previous Happ rule?'),
    pin: t('Использовать закреплённую версию проекта?', 'Use the project release?'),
    daily: t(
      'Ежедневно проверять новую версию и обновлять выдачу при наличии всех групп?',
      'Check daily and update only if all groups exist?',
    ),
    publish: '',
  };
  function act(action: Operation) {
    if (action === 'publish') preview(true);
    else setOp(action);
  }
  const execute = () =>
    run(async (signal) => {
      if (!op || dirty) return;
      if (op === 'legacy') {
        const info = { version: saved.version, connection: saved.routing?.connection };
        const prev = await api<{ routing?: { link?: string }; revision: string }>(signal, '/routing', {
          ...info,
          action: 'inspect',
        });
        if (prev.routing?.link)
          await api(signal, '/routing', {
            ...info,
            action: 'rollback',
            link: prev.routing.link,
            revision: prev.revision,
          });
      } else await api(signal, '/clients', { action: op, version: saved.version, link: saved.clients?.link });
      close();
      accept(await api<Snapshot>(signal));
      setNotice(t('Выдача обновлена.', 'Delivery updated.'));
    });
  const info = review?.snapshot;
  const invalid = (d.geo && (!d.release || !d.groups.length)) || d.dns.proxy_dns === d.dns.fallback_dns;
  const status =
    saved.templates && !saved.templates.current
      ? t(
          'Изменения сохранены, но сверка шаблонов не завершена. Повторите сохранение.',
          'Templates need reconciliation. Save again.',
        )
      : '';
  return (
    <div className={s.root}>
      <header>
        <h1>{t('Маршрутизация', 'Routing')}</h1>
        {editable && (
          <div className={s.actions}>
            {dirty && (
              <Button
                variant="ghost"
                disabled={busy}
                onClick={() => {
                  accept(saved);
                  setNotice('');
                  setError('');
                }}
              >
                {t('Отменить правки', 'Discard changes')}
              </Button>
            )}
            <Button leftIcon={<Eye size={16} />} disabled={busy || invalid} onClick={() => preview()}>
              {t('Предпросмотр', 'Preview')}
            </Button>
          </div>
        )}
      </header>
      <SectionNav aria-label={t('Разделы маршрутизации', 'Routing sections')}>
        {(['manual', 'geo'] as const).map((k) => (
          <button key={k} aria-pressed={tab === k} onClick={() => setTab(k)}>
            {k === 'manual' ? (
              <>
                <Route size={16} />
                {t('Маршруты', 'Routes')}
              </>
            ) : (
              <>
                <Database size={16} />
                GeoAssets
              </>
            )}
            <i data-on={d[k]} />
          </button>
        ))}
      </SectionNav>
      {(error || status || saved.routing?.failed) && (
        <div className={s.message} role="alert">
          {error || status || saved.routing?.message}{' '}
          <Button
            disabled={busy}
            size="sm"
            variant="ghost"
            onClick={() => {
              if (dirty) {
                accept(saved);
                setError('');
              } else load();
            }}
          >
            {dirty ? t('Отменить изменения', 'Discard') : t('Обновить', 'Reload')}
          </Button>
        </div>
      )}
      {(busy || notice || !editable || dirty) && (
        <div role="status" className={s.message}>
          {busy ? (
            <>
              <RefreshCw size={16} />
              {t('Проверяем настройки…', 'Checking settings…')}
            </>
          ) : (
            notice ||
            (!editable
              ? t(
                  'Только просмотр. Для изменений нужны права управления Flow, GeoAssets, Remnawave и публикации подписок.',
                  'Read only. Editing requires Flow, GeoAssets, Remnawave and publishing permissions.',
                )
              : t(
                  'Есть несохранённые изменения. Проверьте их перед сохранением.',
                  'Review changes before saving.',
                ))
          )}
        </div>
      )}
      <div className={s.layout}>
        <div className={s.stack}>
          <div className={s.stack} hidden={tab !== 'manual'}>
            <Routes {...props} />
          </div>
          <div className={s.stack} hidden={tab !== 'geo'}>
            <Assets {...props} check={check} busy={busy} />
          </div>
          <Subscriptions {...props} dirty={dirty} act={act} />
        </div>
        <Result draft={d} zones={data.russian_zones} />
      </div>
      <Dialog
        open={!!review || !!op}
        onClose={() => {
          if (!busy) close();
        }}
        title={op ? t('Управление выдачей', 'Delivery') : t('Проверка изменений', 'Review changes')}
        footer={
          <>
            <Button variant="outline" disabled={busy} onClick={close}>
              {t('Отмена', 'Cancel')}
            </Button>
            <Button
              loading={busy}
              variant={op === 'rollback' ? 'danger' : 'primary'}
              onClick={op ? execute : apply}
            >
              {op
                ? t('Подтвердить', 'Confirm')
                : review?.publish
                  ? t('Сохранить и подключить', 'Save and publish')
                  : t('Сохранить', 'Save')}
            </Button>
          </>
        }
      >
        {op ? (
          <p>{prompts[op]}</p>
        ) : (
          info && (
            <div className={s.stack}>
              <p>
                {t(
                  'Обновятся только управляемые шаблоны Xray этого проекта. Новые Flow наследуют выбранные настройки.',
                  'Only managed Xray templates will be updated. New Flows inherit these settings.',
                )}
              </p>
              <div className={s.review}>
                <div>
                  {t('Изменится шаблонов', 'Changed templates')}
                  <b>
                    {info.templates?.changed} / {info.templates?.total}
                  </b>
                </div>
                <div>
                  {t('Ручные условия', 'Manual rules')}
                  <b>
                    {d.manual ? keys.reduce((a, k) => a + list(d.fields[k]).length, 0) : t('Выкл.', 'Off')}
                  </b>
                </div>
                <div>
                  GeoAssets
                  <b>
                    {d.geo
                      ? d.release?.tag + ' · ' + d.groups.length + t(' групп', ' groups')
                      : t('Выкл.', 'Off')}
                  </b>
                </div>
                <div>
                  BitTorrent<b>{info.policy.torrent ? 'Direct' : t('По Flow', 'Flow')}</b>
                </div>
                <div>
                  DNS<b>{d.manual ? Object.values(d.dns).join(' · ') : t('По Flow', 'Flow')}</b>
                </div>
              </div>
              {d.geo && (
                <p>
                  {t(
                    'Без подходящих геофайлов клиент Xray может не запуститься. Проверьте получение баз в приложениях.',
                    'Xray may fail without compatible geofiles. Verify delivery to client apps.',
                  )}
                </p>
              )}
              {review?.publish ? (
                <p>
                  {t(
                    'Правила подписок Remnawave обновятся для выбранных приложений.',
                    'Remnawave subscription rules will change for selected clients.',
                  )}
                </p>
              ) : (
                saved.clients && (
                  <p>
                    {saved.clients.options.auto
                      ? t(
                          'Включена автоматическая синхронизация выдачи.',
                          'Delivery will sync automatically.',
                        )
                      : t(
                          'Синхронизация приостановлена. Отдельно обновите выдачу после сохранения.',
                          'Delivery paused. Sync separately after saving.',
                        )}
                  </p>
                )
              )}
              <details>
                <summary>{t('Итоговые настройки Xray', 'Effective Xray settings')}</summary>
                <pre className={s.json}>{JSON.stringify(info.policy, null, 2)}</pre>
              </details>
            </div>
          )
        )}
      </Dialog>
    </div>
  );
}
