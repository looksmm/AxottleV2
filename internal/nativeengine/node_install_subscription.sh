# Appended to sshReadiness. Both invocations check the same host over the
# pinned session. Only a reserved recipe may ask for package installation.
IFS= read -r phase
IFS= read -r target
[[ $phase == check || $phase == prepare ]] || exit 80
[[ -r /etc/os-release ]] || exit 81
. /etc/os-release
[[ ${ID:-} == ubuntu && ${VERSION_ID:-} == 24.04 ]] || exit 81
for path in /opt/remnanode /opt/axottle-subscription /opt/axottle-looksmm/native/current \
    /etc/axottle-agent/agent.env /etc/axottle-subscription.json /etc/axottle-delivery.json \
    /etc/axottle/partner-edge.json /etc/axottle/franchise-edge.json /etc/axottlev2 \
    /usr/local/lib/axottle-delivery /usr/local/lib/axottle-subscription.py \
    /etc/systemd/system/axottle-agent.service /etc/systemd/system/axottle-subscription-bootstrap.service; do
    [[ ! -e $path && ! -L $path ]] || exit 80
done

check_network() {
    local addresses table slot address remote state rest
    addresses=$(hostname -I) || exit 82
    [[ " $addresses " == *" $target "* ]] || exit 82
    # Minimal images need not have ss or Python yet. Inspect local
    # LISTEN sockets only, on both address families, including wildcards.
    for table in /proc/net/tcp /proc/net/tcp6; do
        [[ $table != */tcp6 || -e $table ]] || continue
        [[ -r $table ]] || exit 83
        while read -r slot address remote state rest; do
            if [[ $state == 0A && ($address == *:0050 || $address == *:01BB) ]]; then exit 83; fi
        done < "$table"
    done
}
check_network

export HOME=/root
unset DOCKER_HOST DOCKER_CONTEXT DOCKER_CONFIG DOCKER_TLS_VERIFY DOCKER_CERT_PATH
socket=unix:///var/run/docker.sock
check_engine() {
    local endpoint items
    endpoint=$(/usr/bin/docker context inspect --format '{{.Endpoints.docker.Host}}') || exit 84
    [[ $endpoint == "$socket" ]] || exit 84
    systemctl is-active --quiet docker.service || exit 84
    systemctl is-enabled --quiet docker.service || exit 84
    items=$(/usr/bin/docker --host "$socket" ps -aq) || exit 84
    [[ -z $items ]] || exit 84
    items=$(/usr/bin/docker --host "$socket" volume ls -q) || exit 84
    [[ -z $items ]] || exit 84
}
check_python() {
    /usr/bin/python3 -I -B -c 'import sys; sys.exit(not ((3, 11) <= sys.version_info < (4,)))' || exit 85
}
check_compose() {
    local version up pull
    version=$(/usr/bin/docker compose version --short) || exit 85
    [[ $version =~ ^v?([0-9]+)\.([0-9]+)\. ]] || exit 85
    (( BASH_REMATCH[1] > 2 || (BASH_REMATCH[1] == 2 && BASH_REMATCH[2] >= 17) )) || exit 85
    up=$(/usr/bin/docker compose up --help) || exit 85
    pull=$(/usr/bin/docker compose pull --help) || exit 85
    [[ $up == *--wait-timeout* && $up == *--pull* && $pull == *--policy* ]] || exit 85
}

packages=()
if [[ -x /usr/bin/python3 ]]; then check_python; else packages+=(python3); fi
if [[ -x /usr/bin/docker ]]; then
    check_engine
    if /usr/bin/docker compose version >/dev/null 2>&1; then
        check_compose
    else
        packages+=(docker-compose-v2)
    fi
else
    # Never start an old daemon with unknown persisted workloads.
    [[ ! -e /var/lib/docker && ! -e /var/run/docker.sock && ! -e /etc/docker/daemon.json ]] || exit 84
    [[ $(systemctl show -p LoadState --value docker.service || :) == not-found ]] || exit 84
    packages+=(docker.io docker-compose-v2)
fi

if [[ $phase == prepare ]]; then
    if (( ${#packages[@]} )); then
        export DEBIAN_FRONTEND=noninteractive NEEDRESTART_MODE=l
        apt=(apt-get -o DPkg::Lock::Timeout=60 -o Acquire::Retries=2 -o Acquire::http::Timeout=20)
        "${apt[@]}" update >/dev/null || exit 86
        "${apt[@]}" install -y --no-install-recommends --no-remove --no-upgrade "${packages[@]}" >/dev/null || exit 86
        if [[ " ${packages[*]} " == *" docker.io "* ]]; then
            systemctl enable --now docker.service >/dev/null || exit 87
        fi
    fi
    check_network
    check_python
    check_engine
    check_compose
    printf 'AXO_SUB_READY\n'
fi
