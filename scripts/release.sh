#!/usr/bin/env bash
# Builds the release archives and their checksums in dist/: scripts/release.sh 1.0.0
# Needs GNU tar (Linux, or Git Bash on Windows).
set -euo pipefail

version=${1:?usage: scripts/release.sh <version>}
cd "$(dirname "$0")/.."
if [ -e dist ]; then
  echo "dist/ already exists: move it away first" >&2
  exit 1
fi
commit=$(git rev-parse --short HEAD)

for platform in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  os=${platform%/*}
  arch=${platform#*/}
  name=gemel_${version}_${os}_${arch}
  binary=gemel
  if [ "$os" = windows ]; then binary=gemel.exe; fi
  mkdir -p "dist/$name"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -X main.version=$version -X main.commit=$commit" -o "dist/$name/$binary" ./cmd/gemel
  cp -r gemel.example.yaml compose.yaml examples docs README.md CHANGELOG.md SECURITY.md LICENSE NOTICE "dist/$name/"
  tar -cf "dist/$name.tar" -C dist --exclude "$name/$binary" "$name"
  # Windows has no executable bit to copy, so it is set here.
  tar -rf "dist/$name.tar" -C dist --mode=755 "$name/$binary"
  gzip "dist/$name.tar"
done

cd dist
sha256sum ./*.tar.gz >checksums.txt
