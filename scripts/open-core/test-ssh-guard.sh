#!/usr/bin/env bash
# Run only in a dedicated, unmounted Lima lab guest. No real SSH login
# attempts, external addresses or changes to the host's network namespace.
set -euo pipefail
export LC_ALL=C
unit=axottlev2-fail2ban.service
jail=axottlev2-sshd
base=/usr/local/lib/axottlev2/fail2ban
policy=/var/lib/axottlev2-core/panel-security/policy.json
marker=/run/axottle-ssh-lab
test "$(id -u)" = 0
test "$(systemd-detect-virt)" = apple
test "$(hostname)" = lima-lab
test "$(stat -c '%u:%a:%F' "$marker")" = '0:600:regular file'
test "$(cat "$marker")" = axottle-ssh-private-lab
test "$(cat /etc/axottlev2/managed-ssh)" = "$jail opt-in"
test "$(systemctl is-active fail2ban.service || :)" = inactive
test "$(systemctl show "$unit" -p PrivateNetwork --value)" = yes
test "$(systemctl is-active "$unit" || :)" = inactive
test ! -e "$policy" && test ! -L "$policy" || exit 20
umask 077

guard() {
    systemctl start axottlev2-guard.service
    python3 - "$1" <<'PY'
import json, sys, time
with open('/run/axottlev2-guard/status.json') as f:
    state = json.load(f)
if state["state"] != sys.argv[1] or not 0 <= time.time() - state["at"] < 15:
    raise SystemExit(f"Unexpected guard status {state}")
print("guard", state["state"])
PY
}

client() {
    PYTHONPATH=$base/usr/lib/python3/dist-packages python3 -BP "$base/usr/bin/fail2ban-client" \
        -c "$base/etc/fail2ban" -s /run/axottlev2-fail2ban/control.sock "$@"
}

# Refuse to modify any network with a non-loopback interface.
net() {
    test "$(readlink /proc/1/ns/net)" != "$(readlink "/proc/$pid/ns/net")"
    test "$(nsenter -t "$pid" -n -- ip -o link | awk '{print $2}')" = "lo:"
    nsenter -t "$pid" -n -- "$@"
}

save_policy() {
    printf '{"revision":%d,"fail2ban_enabled":%s,"protection_paused":%s,"login_rps":1,"api_rps":60,"web_rps":100,"ssh_threshold":10,"login_threshold":10,"denied_threshold":20,"limited_threshold":1}\n' "$1" "$2" "${3:-false}" > "$policy"
}

cleanup() {
    systemctl stop "$unit"
    rm -f -- "$policy"
}
trap cleanup EXIT
guard optin_off
save_policy 2 true
guard optin_on
pid=$(systemctl show "$unit" -p MainPID --value)
test "$pid" -gt 1
test "$(client get "$jail" maxretry)" = 5
test "$(client get "$jail" findtime)" = 600
test "$(client get "$jail" bantime)" = 900
test "$(client get "$jail" banned)" = "[]"
net ip -br link

# Speed up just the expiration test in this disposable jail. The packaged
# configuration is unchanged. The controller does not restart this unit.
client set "$jail" bantime 10 >/dev/null
for _ in 1 2 3 4; do client set "$jail" attempt 192.0.2.41 >/dev/null; done
sleep 1
test "$(client get "$jail" banned 192.0.2.41)" = 0
echo 'Four synthetic failures, no ban'
client set "$jail" attempt 192.0.2.41 >/dev/null
for _ in {1..15}; do
    if net nft list table inet axottlev2 2>/dev/null | grep -qF 192.0.2.41; then break; fi
    sleep 0.2
done
test "$(client get "$jail" banned 192.0.2.41)" = 1
net nft list table inet axottlev2 | grep -F 'tcp dport 22'
net ip addr add 192.0.2.41/32 dev lo
net ip addr add 192.0.2.42/32 dev lo
net python3 - <<'PY'
import socket, time
from contextlib import ExitStack

with ExitStack() as stack:
    endpoints = {}
    for port in (22, 8022):
        listener = stack.enter_context(socket.socket())
        listener.bind(("127.0.0.1", port))
        listener.listen()
        endpoints[port] = listener

    def available(source, port):
        with socket.socket() as conn:
            conn.settimeout(1)
            conn.bind((source, 0))
            if conn.connect_ex(("127.0.0.1", port)):
                return False
            endpoints[port].accept()[0].close()
            return True

    for source in ("192.0.2.41", "192.0.2.42"):
        for port in endpoints:
            expected = (source, port) != ("192.0.2.41", 22)
            if available(source, port) != expected:
                raise SystemExit(f"Unexpected filter result on {source} port {port}")
    print("Fifth event blocked only the selected source on port 22")
    deadline = time.monotonic() + 16
    while not available("192.0.2.41", 22):
        if time.monotonic() > deadline:
            raise SystemExit("Synthetic ban did not expire")
        time.sleep(0.3)
    print("Access restored automatically")
PY
test "$(client get "$jail" banned 192.0.2.41)" = 0
save_policy 3 false
guard optin_off
test "$(systemctl is-active "$unit" || :)" = inactive
save_policy 4 true
guard optin_on
test "$(client get "$jail" bantime)" = 900
pid=$(systemctl show "$unit" -p MainPID --value)
save_policy 5 true true
guard optin_on
test "$pid" = "$(systemctl show "$unit" -p MainPID --value)"
echo 'Pausing panel limits leaves the separate SSH jail running'
save_policy 6 false
guard optin_off
test "$(systemctl is-active "$unit" || :)" = inactive
