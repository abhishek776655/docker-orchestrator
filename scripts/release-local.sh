#!/usr/bin/env bash
# Build a full release locally, without publishing: the web console tarball
# plus the haco/agent/controlplane archives for macOS and Linux (arm64, amd64).
# The same steps .github/workflows/release.yml runs on a tag.
#
#   scripts/release-local.sh            # snapshot build into ./dist
#
# Needs: go, goreleaser, node + npm.
set -euo pipefail
cd "$(dirname "$0")/.."

for tool in go goreleaser npm; do
  command -v "$tool" >/dev/null || { echo "missing: $tool" >&2; exit 1; }
done

echo "==> web console"
(cd web && npm ci --no-audit --no-fund && npm run build)
mkdir -p dist-web
tar -czf dist-web/haco-web.tar.gz -C web/dist .

echo "==> binaries (snapshot, nothing is published)"
goreleaser release --snapshot --clean --skip=publish

# Snapshots skip the release step, so copy the web tarball and add it to the
# checksums by hand to match what a real release uploads.
cp dist-web/haco-web.tar.gz dist/
(cd dist && shasum -a 256 haco-web.tar.gz >> checksums.txt)

echo
echo "==> done"
ls -lh dist/*.tar.gz dist/checksums.txt
