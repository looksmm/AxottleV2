#!/usr/bin/env bash
# The development archives can be installed from a trusted local directory.
# Invocations without a local archive must never enter the legacy channel.
(
  set -euo pipefail
  case "${1:-}" in
    --local|--check)
      [ "$#" -eq 1 ] || exit 2
      cd -- "$(dirname -- "${BASH_SOURCE[0]}")"
      if [ ! -f SHA256SUMS ] || [ ! -f BUILD.txt ] || [ ! -f axottle ]; then
        echo 'Run this command inside an extracted AxottleV2 Linux development archive.' >&2
        exit 1
      fi
      exec /usr/bin/python3 -I packaging/security/install_local.py "$1"
      ;;
    -h|--help)
      echo 'AxottleV2 dev · bash install.sh --check | --local'
      echo 'Use a trusted Linux test archive. See docs/server-security.ru.md.'
      ;;
    *)
      echo 'AxottleV2 is a development build. No signed installer is available yet.' >&2
      echo 'Build from source: https://github.com/looksmm/AxottleV2#build-from-source' >&2
      exit 1
      ;;
  esac
)
