# This runs in its own SSH session, before the archive or invitation is sent.
set -eu
[ "$(id -u)" = 0 ] || exit 40
test -d /run/systemd/system || exit 41

# Only these package names may reach a package manager. In particular, never
# install a package named after an unknown command from the server's output.
inventory() {
    missing=()
    packages=()
    for cmd in tar curl python3 openssl sha256sum flock systemctl; do
        command -v "$cmd" >/dev/null && continue
        missing+=("$cmd")
        case "$cmd" in
            sha256sum) packages+=(coreutils) ;;
            flock) packages+=(util-linux) ;;
            systemctl) packages+=(systemd) ;;
            *) packages+=("$cmd") ;;
        esac
    done
    if [[ -f /etc/debian_version && ! -s /etc/ssl/certs/ca-certificates.crt ]]; then
        missing+=(ca-certificates)
        packages+=(ca-certificates)
    fi
}
fail() {
    inventory
    printf '\nAXO_MISSING %s\n' "${missing[*]}"
    exit "$1"
}

inventory
(( ${#missing[@]} )) || exit 0
if command -v apt-get >/dev/null; then
    export DEBIAN_FRONTEND=noninteractive NEEDRESTART_MODE=l
    apt=(apt-get -o DPkg::Lock::Timeout=60 -o Acquire::Retries=2 -o Acquire::http::Timeout=20)
    # First boot may still be refreshing the package lists. Never remove locks.
    "${apt[@]}" update >/dev/null || {
        sleep 5
        "${apt[@]}" update >/dev/null || fail 60
    }
    "${apt[@]}" install -y --no-install-recommends --no-remove --no-upgrade "${packages[@]}" >/dev/null || fail 61
elif command -v dnf >/dev/null; then
    dnf -y --setopt=install_weak_deps=False install "${packages[@]}" >/dev/null || fail 61
else
    fail 62
fi
hash -r
inventory
(( ${#missing[@]} == 0 )) || fail 63
