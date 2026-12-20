# Only for TestSecurityRepairNetworkLab on a disposable, unmounted Lima VM.
set -euo pipefail
test "$(hostname)" = lima-lab
test "$(systemd-detect-virt)" = apple
test "$(stat -c '%u:%a:%F' /run/axottle-recovery-lab)" = '0:600:regular file'
test "$(cat /run/axottle-recovery-lab)" = 'disposable-network-test'
case "$1" in fail2ban|crowdsec) unit="$1.service";; *) exit 20;; esac
check_isolated() {
  test "$(systemctl show -p PrivateNetwork --value -- "$unit")" = yes
  test -z "$(systemctl list-units --no-legend --no-pager --state=active '*bouncer*.service')"
}
check_isolated
case "$2" in
  preflight)
    systemctl is-active --quiet "$unit"
    systemctl is-enabled --quiet "$unit"
    fail2ban-client status | grep -Eq 'Number of jail:[[:space:]]+0$'
    test ! -e "/run/systemd/system/$unit.d"
    ;;
  start-agent)
    umask 077
    dir=$(mktemp -d /run/axottle-net.XXXXXXXX)
    cat > "$dir/ca.pem" <<CERT
$cert
CERT
    export SSL_CERT_FILE="$dir/ca.pem" AXE_URL="$origin"
    /root/axottle-agent enroll-native -panel "$origin" -node n -state "$dir/state.json" \
      -policy "$dir/policy.json" -receipts "$dir/receipts" <<<"$invitation"
    systemd-run --collect --unit="axottle-network-$1" --setenv=AXE_URL --setenv=SSL_CERT_FILE \
      /root/axottle-agent run -state "$dir/state.json" -policy "$dir/policy.json"
    ;;
  fail)
    dir="/run/systemd/system/$unit.d"
    mkdir "$dir"
    restore() {
      rm -f -- "$dir/99-lab.conf"
      rmdir "$dir"
      systemctl daemon-reload
    }
    trap restore EXIT
    systemctl stop "$unit"
    printf '[Service]\nRestart=no\nExecStartPre=\nExecStartPre=/bin/false\n' > "$dir/99-lab.conf"
    systemctl daemon-reload
    check_isolated
    if systemctl start "$unit" 2>/dev/null; then exit 21; fi
    systemctl is-failed --quiet "$unit"
    ;;
  active) systemctl is-active --quiet "$unit";;
  stop) systemctl stop "$unit";;
  inactive) test "$(systemctl show -p ActiveState --value -- "$unit")" = inactive;;
  cleanup)
    systemctl stop "axottle-network-$1.service" 2>/dev/null || true
    test ! -e "/run/systemd/system/$unit.d"
    systemctl start "$unit"
    systemctl is-active --quiet "$unit"
    ;;
  *) exit 22;;
esac
