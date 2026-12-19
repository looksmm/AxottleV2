import React, { useState } from 'react';
import { Button } from '@/components/new/button';

export function CDNCheck({ api, base, allowed, address, domain }) {
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState(null);
  const [error, setError] = useState('');
  async function check() {
    if (busy) return;
    setBusy(true);
    setResult(null);
    setError('');
    try {
      const report = await api.post(base + '/cdn-check', {});
      setResult({ ...report, time: new Date().toLocaleTimeString('ru-RU') });
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <section className="space-y-2" aria-label="Yandex Cloud CDN">
      <p>Yandex Cloud CDN · {address}</p>
      <small>
        {domain.cert_not_after && (
          <>Сертификат источника до {new Date(domain.cert_not_after).toLocaleDateString('ru-RU')}. </>
        )}
        За продление отвечает Certbot на ноде.
      </small>
      {domain.cert_last_error && <p data-tone="bad">{domain.cert_last_error}</p>}
      {allowed && (
        <Button type="button" variant="outline" onClick={check} disabled={busy}>
          {busy ? 'Проверяем CDN и выходы…' : 'Проверить CDN и выходы'}
        </Button>
      )}
      <div role="status" className="space-y-1">
        {error && <p data-tone="bad">{error}</p>}
        {result && (
          <>
            <small>Проверено в {result.time}</small>
            <p data-tone={result.origin_error ? 'bad' : 'good'}>
              Nginx · {result.origin_error || 'HTTPS работает'}
            </p>
            <p data-tone={result.pending ? 'warn' : result.edge_error ? 'bad' : 'good'}>
              CDN · {result.edge_error || 'Ответ источника подтверждён'}
            </p>
            {[
              [result.origin_page, 'Сайт у источника'],
              [result.edge_page, 'Сайт через CDN'],
            ].map(
              ([page, label]) =>
                page && (
                  <p
                    key={label}
                    data-tone={
                      page.status === 'ok'
                        ? 'good'
                        : ['pending', 'unknown'].includes(page.status)
                          ? 'warn'
                          : 'bad'
                    }
                  >
                    {label} · {page.message}
                  </p>
                ),
            )}
            {result.origin_page?.status === 'ok' && result.edge_page?.status === 'mismatch' && (
              <small>Проверьте выбранный источник и кэш главной страницы в CDN.</small>
            )}
            {result.exit_error && <p data-tone="warn">{result.exit_error}</p>}
            {result.exits?.map((row) => (
              <p key={row.address} data-tone={row.code === 'ok' ? 'good' : 'bad'}>
                {row.name} · {row.address} · TCP/2053 {row.code === 'ok' ? 'доступен' : 'недоступен'}
              </p>
            ))}
            <small>
              Здесь проверяется доступность портов с ноды. Результат проверки туннеля через Xray смотрите в
              «Конфиги → Обзор».
            </small>
          </>
        )}
      </div>
    </section>
  );
}
