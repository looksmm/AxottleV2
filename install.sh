#!/usr/bin/env bash
# The previous bootstrap enrolls the host in the looksmm/axottle release channel.
# Keep this URL safe for anyone following a historical installation guide.
(
  echo 'AxottleV2 is a development build. No signed installer is available yet.'
  echo 'Build from source: https://github.com/looksmm/AxottleV2#build-from-source'
  case "$1" in
    -h|--help) exit 0 ;;
    *) exit 1 ;;
  esac
)
