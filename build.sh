#!/bin/sh
# Build static binaries for all prebuilt targets into dist/.
set -e
cd "$(dirname "$0")"
for t in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64; do
  os=${t%-*}
  arch=${t#*-}
  mkdir -p "dist/$t"
  GOOS=$os GOARCH=$arch CGO_ENABLED=0 go build -trimpath -ldflags '-s -w' -o "dist/$t/sshkeep" .
done
