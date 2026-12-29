#!/bin/sh
set -eu
cd "$(dirname "$0")"
npm --prefix frontend ci
npm --prefix frontend run build
test -s frontend/dist/index.html
CGO_ENABLED=0 go build -buildvcs=false -trimpath -o "${1:-photolib-ftp}" .
