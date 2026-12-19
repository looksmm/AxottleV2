#!/usr/bin/python3 -I
"""Axottle · Ubuntu/Debian. Настройки точных маршрутов WebSocket из плана Flow."""
import fcntl
import http.client
import json
import os
from pathlib import Path
import re
import signal
import socket
import ssl
import stat
import subprocess
import sys
import tempfile
import time

HOST, PORT, PATHS = None, None, []


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def run(*cmd, include_stderr=False):
    result = subprocess.run(cmd, capture_output=True, timeout=15, env={
        "PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C"})
    require(result.returncode == 0, "Ошибка команды " + " ".join(cmd))
    return (result.stdout + (result.stderr if include_stderr else b"")).decode()


def statements(lines, start, end):
    """Recognize only single-line directives and balanced blocks. Never guess."""
    opening = depth = 0
    for i in range(start, end):
        text = lines[i].split("#", 1)[0].strip()
        if not text:
            continue
        if text == "}":
            require(depth > 0, "Лишняя закрывающая скобка в файле сайта.")
            depth -= 1
            if depth == 0:
                yield opening, i
        elif text.endswith("{") and text.count("{") == 1 and "}" not in text:
            if depth == 0:
                opening = i
            depth += 1
        else:
            require(re.fullmatch(r"[^{};]+;", text) or
                    re.fullmatch(r"[^{};]+\{\s*[^{};]+;\s*\}", text),
                    f"Нестандартная директива в строке {i + 1}. Файл не изменён.")
            if depth == 0:
                yield i, i
    require(depth == 0, "Незавершённый блок в файле сайта.")


def statement(line):
    return line.split("#", 1)[0].strip()


def websocket_body(body, indent, newline):
    """Restrict the change to a dedicated WebSocket proxy with known guards."""
    directives = [statement(s) for s in body]
    require(sum(bool(re.match(r"proxy_pass\s", s)) for s in directives) == 1 and
            any(re.fullmatch(r'proxy_set_header\s+Upgrade\s+"?\$http_upgrade"?;', s, re.I)
                for s in directives) and
            any(re.fullmatch(r"""proxy_set_header\s+Connection\s+["']?(upgrade|\$connection_upgrade)["']?;""", s, re.I)
                for s in directives), "Ожидался отдельный прокси WebSocket с заголовками Upgrade и Connection.")
    defaults = [
        "access_log off;",
        "error_log memory:16k emerg;",
        "if ($request_method != GET) { return 404; }",
        'if ($http_upgrade !~* "^websocket$") { return 404; }',
    ]
    known = defaults + [defaults[2].replace("404", "405"), defaults[3].replace("404", "426")]
    kept = []
    for line, directive in zip(body, directives):
        if directive in known:
            require("#" not in line, "Сохраните комментарий к изменяемой директиве в отдельной строке.")
            continue
        require(not directive or re.match(r"^(proxy_(?!intercept_errors)|resolver(?:_timeout)?\s|set\s|tcp_nodelay\s)", directive),
                "В пути WebSocket есть нестандартные условия или настройки журнала. Проверьте их вручную.")
        kept.append(line)
    return [indent + s + newline for s in defaults] + kept


def plan_site(site, host, port, paths):
    require(paths and all(re.fullmatch(r"/[a-zA-Z0-9._~/-]{1,1023}", p) and
                          "//" not in p and not any(s in ("", ".", "..") for s in p[1:].rstrip("/").split("/"))
                          for p in paths), "Нужны точные пути WebSocket из плана.")
    lines = site.splitlines(keepends=True)
    listeners = []
    for first, last in statements(lines, 0, len(lines)):
        require(first != last and re.fullmatch(r"server\s*\{", statement(lines[first])),
                "Ожидался файл с отдельными блоками server.")
        body = list(statements(lines, first + 1, last))
        simple = [statement(lines[i]) for i, j in body if i == j]
        if not any(re.fullmatch(r"server_name\s+" + re.escape(host) + r";", s) for s in simple):
            continue
        for line in simple:
            m = re.fullmatch(r"listen\s+(?:(\d+\.\d+\.\d+\.\d+|\*):)?" + str(port) + r"\s+([^;]+);", line)
            if m and "ssl" in m[2].split():
                # All locations in a server block apply to every alias and
                # listener. An IPv6 twin on the same HTTPS port is fine.
                require(sum(bool(re.match(r"server_name\s", s)) for s in simple) == 1,
                        "Для домена из плана нужен отдельный блок server без других имён.")
                for other in simple:
                    if other != line and re.match(r"listen\s", other):
                        twin = re.fullmatch(r"listen\s+\[[0-9a-fA-F:]+\]:" + str(port) + r"\s+([^;]+);", other)
                        require(twin and "ssl" in twin[1].split(),
                                "Этот блок server обслуживает и другие адреса или порты.")
                    if re.match(r"error_page\s", other):
                        require("404" not in other.split()[1:], "Для ответа 404 уже настроена другая страница.")
                listeners.append((body, m[1] if m[1] not in (None, "*", "0.0.0.0") else "127.0.0.1"))
    require(len(listeners) == 1, "Не найден единственный сервер HTTPS для адреса из плана.")
    body, address = listeners[0]
    changes = {}
    for first, last in body:
        m = re.fullmatch(r"location\s+=\s+(\S+)\s*\{", statement(lines[first]))
        if not m or m[1] not in paths:
            continue
        require(first < last and m[1] not in changes, "Повторяется путь WebSocket.")
        opening = lines[first]
        indent = opening[:len(opening) - len(opening.lstrip())] + "    "
        content = websocket_body(lines[first + 1:last], indent, "\r\n" if opening.endswith("\r\n") else "\n")
        changes[m[1]] = (first + 1, last, content)
    require(set(paths) == set(changes), "Не все пути плана найдены в точных блоках location сайта.")
    for first, last, content in sorted(changes.values(), reverse=True):
        lines[first:last] = content
    return "".join(lines), address


def site_file(host, dump):
    enabled = Path("/etc/nginx/sites-enabled") / host
    target = enabled.resolve(strict=True)
    require(target in (enabled, Path("/etc/nginx/sites-available") / host)
            and f"# configuration file {enabled}:" in dump,
            "Нужен подключённый файл sites-enabled с именем домена из плана.")
    for folder in {target.parent, enabled.parent}:
        st = folder.lstat()
        require(stat.S_ISDIR(st.st_mode) and st.st_uid == 0 and not st.st_mode & 0o022,
                "Проверьте права на каталог сайта.")
    meta = target.lstat()
    require(stat.S_ISREG(meta.st_mode) and meta.st_nlink == 1 and meta.st_uid == 0
            and not meta.st_mode & 0o022, "Проверьте владельца, права и тип файла сайта.")
    return target


def check_site(address, paths=()):
    ctx = ssl.create_default_context()
    for path in ["/", *paths]:
        with socket.create_connection((address, PORT), timeout=5) as conn:
            with ctx.wrap_socket(conn, server_hostname=HOST) as tls:
                tls.sendall((f"GET {path} HTTP/1.1\r\nHost: {HOST}\r\nUser-Agent: Axottle-site-check\r\n"
                             "Connection: close\r\n\r\n").encode("ascii"))
                with http.client.HTTPResponse(tls) as response:
                    response.begin()
                    if path == "/":
                        require(response.status == 200 and response.headers.get_content_type() == "text/html"
                                and response.read(4096).strip(), "Нет HTML на главной странице по HTTPS.")
                    else:
                        require(response.status == 404, f"Обычный GET к {path} вернул HTTP {response.status}.")


def workers(master):
    base = Path("/proc") / master
    return set((base / "task" / master / "children").read_text().split())


def reload_site(master, address, paths=()):
    run("nginx", "-t")
    before = workers(master)
    run("systemctl", "reload", "nginx.service")
    for _ in range(40):
        time.sleep(0.2)
        if workers(master) - before:
            require(master == run("systemctl", "show", "-p", "MainPID", "--value", "nginx.service").strip(),
                    "Сменился главный процесс Nginx.")
            check_site(address, paths)
            return
    raise RuntimeError("Nginx не запустил новые рабочие процессы.")


def replace(site, old, new, transaction):
    # Same directory for atomic rename. Do not overwrite concurrent edits.
    meta = site.lstat()
    with tempfile.NamedTemporaryFile(dir=site.parent, delete=False) as f:
        tmp = Path(f.name)
        try:
            os.fchown(f.fileno(), meta.st_uid, meta.st_gid)
            os.fchmod(f.fileno(), stat.S_IMODE(meta.st_mode))
            f.write(new.encode())
            f.flush()
            os.fsync(f.fileno())
            require(site.read_bytes() == old.encode(), "Конфигурация параллельно изменена.")
            transaction.append(os.fstat(f.fileno()))
            os.replace(tmp, site)
        finally:
            tmp.unlink(missing_ok=True)


def apply(site, old, new, master, address, paths):
    if old == new:
        check_site(address, paths)
        print("Пути уже настроены. Проверка HTTPS пройдена.")
        return
    backup = Path(tempfile.mkdtemp(prefix="axottle-nginx-", dir="/var/backups")) / site.name
    with backup.open("xb") as f:
        f.write(old.encode())
        f.flush()
        os.fsync(f.fileno())
    print("Копия сохранена в", backup, flush=True)
    transaction = []
    try:
        replace(site, old, new, transaction)
        reload_site(master, address, paths)
    except BaseException:
        if transaction and os.path.samestat(transaction[-1], site.lstat()) and site.read_bytes() == new.encode():
            try:
                replace(site, new, old, transaction)
                reload_site(master, address)
                print("Исходный файл восстановлен. Главная страница проверена.", file=sys.stderr)
            except BaseException as exc:
                raise RuntimeError(f"Проверьте откат вручную. Резервная копия {backup}") from exc
        raise
    print("Проверены HTTPS и ответы 404. Путей WebSocket —", len(paths))


def interrupted(signum, frame):
    raise RuntimeError("Установка прервана.")


def main():
    require(HOST and PORT and PATHS and os.geteuid() == 0 and sys.flags.isolated and len(sys.argv) == 1,
            "Запустите скачанный файл командой sudo /usr/bin/python3 -I имя_файла.py")
    os.umask(0o077)
    for sig in (signal.SIGHUP, signal.SIGTERM):
        signal.signal(sig, interrupted)
    with open("/run/axottle-nginx-logs.lock", "a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        require("--with-debug" in run("nginx", "-V", include_stderr=True).split(),
                "Установленная сборка Nginx не поддерживает журнал в памяти. Файлы не изменены.")
        site = site_file(HOST, run("nginx", "-T"))
        master = run("systemctl", "show", "-p", "MainPID", "--value", "nginx.service").strip()
        require(master.isdecimal() and master != "0" and master == Path("/run/nginx.pid").read_text().strip(),
                "Ожидался запущенный nginx.service.")
        old = site.read_bytes().decode()
        new, address = plan_site(old, HOST, PORT, PATHS)
        ips = json.loads(run("ip", "-j", "-4", "address", "show"))
        require(any(address == a["local"] for n in ips for a in n["addr_info"]),
                "Адрес прослушивания не принадлежит серверу.")
        if old != new:
            check_site(address)
        apply(site, old, new, master, address, PATHS)


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:
        sys.exit(str(exc))
