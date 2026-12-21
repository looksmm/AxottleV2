#!/usr/bin/env bash
# Install only from a verified local archive.
# Invocations without a local archive must never enter the legacy channel.
(
  set -euo pipefail
  case "${1:-}" in
    --local|--check)
      [ "$#" -eq 1 ] || exit 2
      cd -- "$(dirname -- "${BASH_SOURCE[0]}")"
      if [ ! -f SHA256SUMS ] || [ ! -f BUILD.txt ] || [ ! -f axottle ]; then
        echo 'Run this command inside an extracted AxottleV2 Linux archive.' >&2
        exit 1
      fi
      exec /usr/bin/python3 -I packaging/security/install_local.py "$1"
      ;;
    -h|--help)
      echo 'AxottleV2 · bash install.sh --check | --local'
      echo 'Verify the archive signature first. Use --local only on a fresh host.'
      ;;
    *)
      echo 'Download and verify the Linux archive from https://github.com/looksmm/AxottleV2/releases' >&2
      exit 1
      ;;
  esac
)
