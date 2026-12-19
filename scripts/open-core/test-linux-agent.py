"""Run each opt-in agent test in its own networkless disposable container.

Pass a trusted, locally available Ubuntu image with UFW, nginx, openssh-server,
openssl, ca-certificates and iproute2. No mounts, port mappings or host daemon
access. The test image uses nginx reload directly instead of booting systemd.
"""
import argparse
from pathlib import Path
import subprocess

CASES = (
    "TestBootstrapLinuxUFW",
    "TestCascadeThroughLinuxUFW",
    "TestInkdownHTTPSLifecycle",
    "TestSiteWithLinuxNginx",
    "TestSiteRebindLinux",
)

# Only sent as an argument to the container's shell.
SETUP = r"""set -eu
test -e /.dockerenv
mkdir -p /run/sshd
echo isolated >/run/axottle-ufw-sandbox
echo isolated >/run/axottle-site-sandbox
case "$1" in
  *UFW) export AXOTTLE_TEST_UFW_SANDBOX=1
     ssh-keygen -A >/dev/null
     /usr/sbin/sshd
     if [ "$1" = TestCascadeThroughLinuxUFW ];then
       ip addr add 198.51.100.2/32 dev lo
       ip -6 addr add 2001:db8:3::2/128 dev lo
       ufw --force enable 2>&1 || ufw status
     fi;;
  *)
   rm -f /etc/nginx/sites-enabled/default
   for name in site.example.org old.example.org new.example.org; do
     base="/etc/letsencrypt/live/$name"
     mkdir -p "$base"
     openssl req -x509 -nodes -days 1 -newkey rsa:2048 -keyout "$base/privkey.pem" -out "$base/fullchain.pem" -subj "/CN=$name" -addext "subjectAltName=DNS:$name" >/dev/null 2>&1
     cp "$base/fullchain.pem" "/usr/local/share/ca-certificates/$name.crt"
   done
   update-ca-certificates >/dev/null 2>&1
   cat >/usr/local/bin/systemctl <<'SH'
#!/bin/sh
case "$*" in
   "reload-or-restart -- nginx.service"|"reload nginx"|"reload nginx.service"|"reload -- nginx.service"|"reload-or-restart nginx") exec nginx -s reload;;
   "is-active nginx"|"is-active nginx.service"|"is-active -- nginx.service") test -r /run/nginx.pid && echo active;;
   *) echo "$*" >/tmp/unhandled; exit 1;;
esac
SH
   chmod +x /usr/local/bin/systemctl
   export AXOTTLE_TEST_NGINX_SANDBOX=1 AXOTTLE_TEST_INKDOWN_SANDBOX=1 AXOTTLE_TEST_REBIND_SANDBOX=1
   if [ "$1" = TestSiteRebindLinux ];then ip addr add 5.6.7.8/32 dev lo; else nginx; fi
esac
exec /agent.test -test.run "^$1$" -test.v -test.timeout 65s
"""


def exercise(image, binary, case):
    args = ["docker", "create", "--pull=never", "--network", "none", "--entrypoint", "/bin/sh"]
    if case.endswith("UFW") or case == "TestSiteRebindLinux":
        args += ["--cap-add", "NET_ADMIN"]
    if case == "TestSiteRebindLinux":
        for name in ("old", "new"):
            args += ["--add-host", name + ".example.org:5.6.7.8"]
    container = subprocess.check_output(args + [image, "-c", SETUP, "agent-check", case], text=True).strip()
    try:
        subprocess.run(["docker", "cp", str(binary), container + ":/agent.test"], check=True)
        run = subprocess.run(["docker", "start", "-a", container], text=True, timeout=100,
                             stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        print(run.stdout, end="")
        run.check_returncode()
        if not any(line.startswith("--- PASS: " + case + " ") for line in run.stdout.splitlines()):
            raise RuntimeError(case + " did not run to completion")
    finally:
        subprocess.run(["docker", "rm", "-f", "-v", container], check=True, stdout=subprocess.DEVNULL)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("image")
    parser.add_argument("binary", type=Path)
    options = parser.parse_args()
    for test in CASES:
        exercise(options.image, options.binary.resolve(strict=True), test)
