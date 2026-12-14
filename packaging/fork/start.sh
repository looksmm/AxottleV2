#!/bin/sh
# Use Core's native engine and the existing local UI export.
set -eu
export AXOTTLE_ENGINE_PATH=""
unset AXOTTLE_ENGINE_SOCKET
export AXOTTLE_STATIC_UI_DIR=/var/lib/axottle-fork/ui-static
test -r "$AXOTTLE_STATIC_UI_DIR/index.html"
exec /var/lib/axottle-fork/current serve
