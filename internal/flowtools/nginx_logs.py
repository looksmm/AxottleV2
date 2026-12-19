#!/usr/bin/python3 -I
"""Axottle · Ubuntu/Debian, один сайт. Меняет только буфер штатного access.log."""
import fcntl
import http.client
import json
import os
from pathlib import Path
import re
import secrets
import signal
import socket
import ssl
import stat
import subprocess
import sys
import tempfile
import time

HOST, PORT = None, None
CONF = Path("/etc/nginx/nginx.conf")
LOG = Path("/var/log/nginx/access.log")
BUFFERED = "access_log /var/log/nginx/access.log combined buffer=4k flush=1s;"
DEFAULT = re.compile(r"(?m)^([ \t]*)access_log[ \t]+/var/log/nginx/access\.log(?:[ \t]+combined)?;[ \t]*$")


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def run(*cmd):
    result = subprocess.run(cmd, capture_output=True, timeout=15, env={
        "PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C"})
    require(result.returncode == 0, "Ошибка команды " + " ".join(cmd))
    return result.stdout.decode()


def inspect_config(conf, dump, host, port):
    # The log belongs to the whole HTTP server. Refuse shared or custom setups.
    files = re.findall(r"(?m)^# configuration file (.*):$", dump)
    site = "/etc/nginx/sites-enabled/" + host
    require(set(files) == {str(CONF), "/etc/nginx/mime.types", site},
            "Ожидался один сайт в sites-enabled с именем домена и штатный nginx.conf.")
    text = re.sub(r"(?m)#.*$", "", dump)
    names = re.findall(r"\bserver_name\s+([^;]*);", text)
    require(host in names and set(names) <= {"_", host}
            and len(names) == len(re.findall(r"\bserver\s*\{", text))
            and not re.search(r"\b(stream|mail)\s*\{", text),
            "Общий Nginx или нестандартное имя сайта. Изменения отменены.")
    require(len(re.findall(r"\baccess_log\b", text)) == 1
            and not re.search(r"\berror_log\s+(?:off|/dev/null)\b", text),
            "Для нестандартных журналов требуется ручная настройка.")
    updated, count = DEFAULT.subn(lambda m: m[1] + BUFFERED, conf)
    require(count == 1 or (count == 0 and BUFFERED in map(str.strip, conf.splitlines())),
            "Формат access.log отличается от стандартного.")
    listeners = re.findall(r"(?m)^\s*listen\s+(?:(\d+\.\d+\.\d+\.\d+|\*):)?"
                           + str(port) + r"\s+([^;]+);", text)
    targets = {ip if ip not in ("", "*", "0.0.0.0") else "127.0.0.1"
               for ip, flags in listeners if "ssl" in flags.split()}
    require(len(targets) == 1, "Не удалось однозначно определить локальный адрес HTTPS.")
    return updated, targets.pop()


def check_site(address):
    # Pin the TCP destination to a local interface, verify TLS for the planned
    # hostname and never follow redirects. Read only the first 4 KiB.
    marker = "Axottle-log-check-" + secrets.token_hex(12)
    with socket.create_connection((address, PORT), timeout=5) as conn:
        with ssl.create_default_context().wrap_socket(conn, server_hostname=HOST) as tls:
            tls.sendall((f"GET / HTTP/1.1\r\nHost: {HOST}\r\nUser-Agent: {marker}\r\n"
                         "Connection: close\r\n\r\n").encode("ascii"))
            with http.client.HTTPResponse(tls) as response:
                response.begin()
                require(response.status == 200 and response.headers.get_content_type() == "text/html"
                        and response.read(4096).strip(), "Нет HTML на главной странице по HTTPS.")
    for _ in range(20):
        with LOG.open("rb") as f:
            f.seek(max(0, os.fstat(f.fileno()).st_size - 1048576))
            if marker.encode() in f.read():
                return
        time.sleep(0.2)
    raise RuntimeError("В access.log нет контрольной записи.")


def workers(master):
    base = Path("/proc") / master
    return set((base / "task" / master / "children").read_text().split())


def reload_site(master, address):
    run("nginx", "-t")
    before = workers(master)
    run("systemctl", "reload", "nginx.service")
    for _ in range(40):
        time.sleep(0.2)
        if workers(master) - before:
            require(master == run("systemctl", "show", "-p", "MainPID", "--value", "nginx.service").strip(),
                    "Сменился главный процесс Nginx.")
            check_site(address)
            return
    raise RuntimeError("Nginx не запустил новые рабочие процессы.")


def replace(old, new, transaction):
    # Same directory for atomic rename. Do not overwrite concurrent edits.
    meta = CONF.lstat()
    with tempfile.NamedTemporaryFile(dir=CONF.parent, delete=False) as f:
        tmp = Path(f.name)
        try:
            os.fchown(f.fileno(), meta.st_uid, meta.st_gid)
            os.fchmod(f.fileno(), stat.S_IMODE(meta.st_mode))
            f.write(new.encode())
            f.flush()
            os.fsync(f.fileno())
            require(CONF.read_bytes() == old.encode(), "Конфигурация параллельно изменена.")
            transaction.append(os.fstat(f.fileno()))
            os.replace(tmp, CONF)
        finally:
            tmp.unlink(missing_ok=True)


def apply(old, new, master, address):
    if old == new:
        print("Буферизация уже включена. HTTPS и журнал проверены.")
        return
    backup = Path(tempfile.mkdtemp(prefix="axottle-nginx-", dir="/var/backups")) / "nginx.conf"
    with backup.open("xb") as f:
        f.write(old.encode())
        f.flush()
        os.fsync(f.fileno())
    print("Копия сохранена в", backup, flush=True)
    transaction = []
    try:
        replace(old, new, transaction)
        reload_site(master, address)
    except BaseException:
        if transaction and os.path.samestat(transaction[-1], CONF.lstat()) and CONF.read_bytes() == new.encode():
            try:
                replace(new, old, transaction)
                reload_site(master, address)
                print("Исходный файл восстановлен, HTTPS и журнал проверены.", file=sys.stderr)
            except BaseException as exc:
                raise RuntimeError(f"Проверьте откат вручную. Резервная копия {backup}") from exc
        raise
    print("Буфер 4 КиБ, сброс через 1 с. HTTPS и запись в access.log проверены.")


def interrupted(signum, frame):
    raise RuntimeError("Установка прервана.")


def main():
    require(HOST and PORT and os.geteuid() == 0 and sys.flags.isolated and len(sys.argv) == 1,
            "Запустите скачанный файл командой sudo /usr/bin/python3 -I имя_файла.py")
    os.umask(0o077)
    for sig in (signal.SIGHUP, signal.SIGTERM):
        signal.signal(sig, interrupted)
    with open("/run/axottle-nginx-logs.lock", "a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        meta = CONF.lstat()
        require(stat.S_ISREG(meta.st_mode) and meta.st_nlink == 1 and meta.st_uid == 0
                and not (meta.st_mode & 0o022) and stat.S_ISREG(LOG.lstat().st_mode),
                "Проверьте владельца, права и тип файлов конфигурации и журнала.")
        master = run("systemctl", "show", "-p", "MainPID", "--value", "nginx.service").strip()
        require(master.isdecimal() and master != "0" and master == Path("/run/nginx.pid").read_text().strip(),
                "Ожидался запущенный nginx.service.")
        old = CONF.read_bytes().decode()
        new, address = inspect_config(old, run("nginx", "-T"), HOST, PORT)
        ips = json.loads(run("ip", "-j", "-4", "address", "show"))
        require(any(address == a["local"] for n in ips for a in n["addr_info"]),
                "Адрес прослушивания не принадлежит серверу.")
        check_site(address)
        apply(old, new, master, address)


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:
        sys.exit(str(exc))
