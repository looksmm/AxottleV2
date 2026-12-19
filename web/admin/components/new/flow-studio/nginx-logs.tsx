'use client';
import { Download } from 'lucide-react';
import { Button } from '../button';
import { Card } from '../card';

export type NginxInstaller = { host: string; port: number; script: string; sha256: string };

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
        <summary className="cursor-pointer font-semibold">Внешний Nginx · запись журнала</summary>
        <p>
          Для сервера с одним сайтом на Ubuntu или Debian. Установщик включает буфер 4 КиБ и запись в
          access.log с интервалом до секунды. Все запросы и ошибки остаются в журналах.
        </p>
        <p>
          Перенесите файл на сервер сайта, сверьте SHA-256 и запустите команду в каталоге с файлом. Установщик
          сохранит копию nginx.conf, проверит HTTPS и запись в журнал до и после перезагрузки конфигурации.
          При сбое он попробует вернуть исходный файл. Применение Flow не запускает установщик.
        </p>
        {files.map((file) => {
          const filename = 'nginx-log-' + file.host + '.py';
          return (
            <div className="space-y-2" key={file.host}>
              <strong className="block break-all">
                {file.host}:{file.port}
              </strong>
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
