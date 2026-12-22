#!/usr/bin/env bash
# Build a disposable Ubuntu guest from the signed Ubuntu archive. The guest
# receives neither host filesystems nor a Docker socket. Its single TCP forward
# goes to the loopback proxy of the disposable Remnawave instance.
set -euo pipefail
umask 077
trap 'echo "Guest preparation stopped at line $LINENO" >&2' ERR
[[ ${GITHUB_ACTIONS:-} = true && ${RUNNER_ENVIRONMENT:-} = github-hosted ]]
[[ ${GITHUB_REPOSITORY:-} = looksmm/AxottleV2 && ${RUNNER_ARCH:-} = X64 && $EUID -ne 0 ]]
[[ $PWD = "$GITHUB_WORKSPACE" && $(git rev-parse HEAD) = "$GITHUB_SHA" ]]
dir=$1
[[ $dir = /tmp/tmp.* && -d $dir && -O $dir && ! -L $dir ]]
kit=packaging/subscription-pages
work=$(mktemp -d)
trap 'sudo rm -rf -- "$work"' EXIT
root=$work/guest
sources=(-o Dir::Etc::sourcelist=/etc/apt/sources.list.d/ubuntu.sources -o Dir::Etc::sourceparts=-)
sudo apt-get "${sources[@]}" -y -qq --no-install-recommends install mmdebstrap qemu-system-x86 seabios socat
# Use a private, sparse root disk. No loop devices or host mounts are required.
packages=ca-certificates,systemd-sysv,udev,iproute2,iptables,python3,linux-image-virtual,initramfs-tools,kmod,docker.io,docker-compose-v2
mirror=http://azure.archive.ubuntu.com/ubuntu
echo 'Installing Ubuntu guest packages from the signed Noble archive'
sudo mmdebstrap --variant=minbase --include="$packages" --keyring=/usr/share/keyrings/ubuntu-archive-keyring.gpg \
  --aptopt='Acquire::Retries "3";' noble "$root" \
  "deb $mirror noble main universe" "deb $mirror noble-updates main universe" \
  "deb $mirror noble-security main universe"
echo 'Ubuntu 24.04 with Docker Engine, Compose and systemd prepared'
go run -mod=readonly ./cmd/axottle-subscription-page > "$work/horizon.tar.gz"
# Containerd and the classic Docker store can report different image IDs.
# Compare the ordered layer digests and verify the whole exported archive.
for service in page caddy; do
  image=$(awk -v service="$service:" '$1 == service {found=1; next} found && $1=="image:" {print $2; exit}' "$kit/compose.yml")
  [[ $image =~ ^(remnawave/subscription-page|caddy)@sha256:[0-9a-f]{64}$ ]]
  docker pull --quiet "$image"
  docker image inspect --format '{{json .RootFS.Layers}}' "$image" > "$work/$service.layers"
  docker tag "$image" "axottle-lab-$service:local"
done
docker save axottle-lab-page:local axottle-lab-caddy:local -o "$work/images.tar"
(cd "$work" && sha256sum images.tar > images.sha256)
# Everything inside /opt/fixture is disposable. Credentials for the synthetic
# account and panel arrive later, on a separate read-only disk.
sudo install -d -m 700 "$root/opt/fixture"
sudo install -m 600 "$work"/{page.layers,caddy.layers,horizon.tar.gz,images.tar,images.sha256} \
 "$kit"/{Caddyfile,compose.yml,bootstrap.py,role.py,refresh.py,control.py,snapshot.cjs,axottle-page-refresh.service,axottle-page-refresh.timer,axottle-subscription-bootstrap.service} \
 scripts/open-core/rehearsal/delivery-guest.py internal/nativeengine/node_install_subscription.sh "$root/opt/fixture/"
sudo tee "$root/etc/systemd/system/axottle-lab.service" >/dev/null <<'UNIT'
[Unit]
Description=Check a clean subscription server and the next boot
After=docker.service
Wants=docker.service

[Service]
Type=simple
ExecStart=/usr/bin/python3 -I -B /opt/fixture/delivery-guest.py
StandardOutput=null
StandardError=null
UMask=0077

[Install]
WantedBy=multi-user.target
UNIT
sudo systemctl --root="$root" enable docker.service axottle-lab.service
sudo sh -ec 'cp -L "$1"/boot/vmlinuz-* "$2/vmlinuz"; cp -L "$1"/boot/initrd.img-* "$2/initrd"; chown "$3:$4" "$2/vmlinuz" "$2/initrd"' sh "$root" "$dir" "$(id -u)" "$(id -g)"
truncate -s 7G "$dir/guest.img"
sudo mkfs.ext4 -q -F -d "$root" "$dir/guest.img"
echo 'Staged the delivery kit and both pinned images on a clean boot disk'
