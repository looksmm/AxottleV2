'use client';
import { Download } from 'lucide-react';
import { Button } from '../button';
import { Card } from '../card';

export type NginxInstaller = { host: string; port: number; paths: string[]; script: string; sha256: string };

function download(file: NginxInstaller, filename: string) {
  const link = document.createElement('a');
  const url = URL.createObjectURL(new Blob([file.script], { type: 'application/octet-stream' }));
  link.href = url;
  link.download = filename;
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 30000);
}

export function NginxLogs({ files }: { files?: NginxInstaller[] }) {
  if (!files?.length) return null;
  return (
    <Card>
      <details className="space-y-3 break-words text-sm">
        <summary className="cursor-pointer font-semibold">Внешний Nginx · WebSocket</summary>
        <p>
          На перечисленных путях установщик отключит запись обращений и ошибок в файлы Nginx. Обычные запросы
          без перехода на WebSocket получат HTTP 404. Журналы сайта и история сохранятся.
        </p>
        <p>
          Для Ubuntu и Debian с уже настроенным HTTPS и точными блоками location. Перенесите файл на сервер
          сайта, сверьте SHA-256 и запустите команду. Установщик сохранит копию файла сайта, проверит
          конфигурацию и перечитает её. При сбое он попробует вернуть исходный файл. Применение Flow не
          запускает установщик.
        </p>
        {files.map((file) => {
          const suffix = file.port === 443 ? '' : '-' + file.port;
          const filename = 'nginx-ws-' + file.host + suffix + '.py';
          return (
            <div className="space-y-2" key={file.host + ':' + file.port}>
              <strong className="block break-all">
                {file.host}:{file.port}
              </strong>
              <ul className="space-y-1 break-all font-mono text-xs" aria-label="Пути WebSocket">
                {file.paths.map((path) => (
                  <li key={path}>{path}</li>
                ))}
              </ul>
              <Button
                size="sm"
                variant="outline"
                type="button"
                leftIcon={<Download size={16} />}
                onClick={() => download(file, filename)}
              >
                Скачать установщик
              </Button>
              <div className="break-all text-xs text-[var(--axo-text-muted)]">SHA-256 · {file.sha256}</div>
              <code className="block break-all select-all">sudo /usr/bin/python3 -I {filename}</code>
            </div>
          );
        })}
      </details>
    </Card>
  );
}
