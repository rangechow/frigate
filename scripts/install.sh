#!/bin/sh
set -eu
unset NODE_OPTIONS NODE_PATH
if ! command -v node >/dev/null 2>&1; then
  echo "未找到 Node.js，请将 Node.js 24.9+ 加入 PATH。" >&2
  exit 1
fi
exec node "$(dirname "$0")/installation/install.mjs" "$@"
