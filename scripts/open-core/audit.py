"""Generate a file-by-file inventory and the non-merge change log for a release pair."""
import argparse
from collections import Counter
import csv
from pathlib import Path
import re
import subprocess


def git(*args):
    return subprocess.check_output(["git", *args])


def kind(path):
    if re.search(r"(_test\.go|\.test\.cjs|test_\w+\.py)$", path):
        return "Тест"
    if path.startswith("scripts/open-core/"):
        return "Сборка и миграции"
    if path.startswith("packaging/") or path == "install.sh":
        return "Поставка"
    if path.endswith(".md"):
        return "Документация"
    if path.startswith("web/") or path.endswith((".css", ".js", ".html")):
        return "Интерфейс"
    if path.startswith("cmd/axottle-agent"):
        return "Агент"
    if path.endswith(".go"):
        return "Core и службы"
    return "Ресурсы и настройки"


def signals(code):
    patterns = {
        "DOM": r"querySelector|closest\(",
        "HTML": r"innerHTML\s*=",
        "Наблюдатель": r"new MutationObserver",
        "Интервал": r"setInterval\(",
        "Окно браузера": r"\b(?:confirm|prompt|alert)\(",
        "Обработчик fetch": r"window\.fetch\s*=(?!=)",
        "501": r"StatusNotImplemented",
        "Привязка к сборке": r"\b_0x[\da-f]{4,}\b",
        "TODO": r"\b(?:TODO|FIXME)\b",
    }
    return ", ".join(k for k, v in patterns.items() if re.search(v, code))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("base")
    parser.add_argument("tip")
    parser.add_argument("directory", type=Path)
    args = parser.parse_args()
    base, tip = [git("rev-parse", "--verify", rev + "^{commit}").decode().strip()
                 for rev in [args.base, args.tip]]
    args.directory.mkdir(exist_ok=True, parents=True)
    files = git("diff", "--no-renames", "--numstat", "-z", base, tip).decode().split("\0")
    tree = set(git("ls-tree", "--name-only", "-rz", tip).decode().split("\0"))
    stats = Counter()
    flags = Counter()
    with (args.directory / "files.csv").open("w", newline="", encoding="utf-8-sig") as output:
        writer = csv.writer(output)
        writer.writerow(["Файл", "Назначение", "Добавлено", "Удалено", "Маркеры для ревизии", "Версия"])
        # Stream blobs instead of invoking Git once per file.
        with subprocess.Popen(["git", "cat-file", "--batch"], stdin=subprocess.PIPE,
                              stdout=subprocess.PIPE) as pipe:
            for record in filter(None, files):
                add, remove, path = record.split("\t", 2)
                category = kind(path)
                stats[category] += 1
                revision = tip if path in tree else base
                pipe.stdin.write(f"{revision}:{path}\n".encode())
                pipe.stdin.flush()
                _, blob_type, length = pipe.stdout.readline().split()
                assert blob_type == b"blob"
                content = pipe.stdout.read(int(length))
                assert pipe.stdout.read(1) == b"\n"
                notes = "Двоичный файл" if add == "-" else signals(content.decode(errors="replace"))
                if category == "Интерфейс":
                    flags.update(filter(None, notes.split(", ")))
                writer.writerow([path, category, add, remove, notes, revision[:12]])
            pipe.stdin.close()
            assert pipe.wait() == 0
    changes = git("log", "--no-merges", "--format=%H%x09%s", base+".."+tip).decode().splitlines()
    with (args.directory / "commits.csv").open("w", newline="", encoding="utf-8-sig") as output:
        writer = csv.writer(output)
        writer.writerow(["Коммит", "Описание"])
        for line in changes:
            commit, title = line.split("\t", 1)
            writer.writerow([commit, "'" + title if title.startswith(tuple("=+-@")) else title])
    print(sum(stats.values()), dict(stats), len(changes), dict(flags))


if __name__ == "__main__":
    main()
