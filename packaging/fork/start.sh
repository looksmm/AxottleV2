#!/bin/sh
# The signed binary includes the full UI.
set -eu
export AXOTTLE_ENGINE_PATH=""
unset AXOTTLE_ENGINE_SOCKET
unset AXOTTLE_STATIC_UI_DIR
exec /var/lib/axottle-fork/current serve
