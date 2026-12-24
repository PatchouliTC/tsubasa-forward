#!/usr/bin/env bash
# SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
# Run from the repository root with Bash, Go, GNU tar, sha256sum and Python 3.
set -euo pipefail
version=${1:-}
if [[ ! $version =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$ ]]; then
  echo 'Expected a tag such as v0.1.0 or v0.1.0-rc.1' >&2
  exit 2
fi
if [[ -e dist ]] && [[ -n $(ls -A dist) ]]; then
  echo 'dist must be empty; archive previous builds before packaging' >&2
  exit 1
fi
mkdir -p dist
root=$(realpath "${TMPDIR:-/tmp}")
work=$(mktemp -d "$root/tsubasa-forward.XXXXXXXX")
cleanup() {
  if [[ $root != / && $work == "$root"/tsubasa-forward.???????? && $(realpath "$work") == "$work" ]]; then
    rm -rf -- "$work"
  fi
}
trap cleanup EXIT
export CGO_ENABLED=0 GOWORK=off
for target in linux/amd64 linux/arm64 windows/amd64 windows/arm64 darwin/amd64 darwin/arm64; do
  os=${target%/*}
  arch=${target#*/}
  name="tsubasa-forward-$version-$os-$arch"
  dir="$work/$name"
  mkdir -p "$dir/examples"
  exe=tsubasa-forward
  if [[ $os == windows ]]; then exe+=.exe; fi
  echo "Building $name"
  GOOS="$os" GOARCH="$arch" go build -mod=readonly -trimpath \
    -ldflags "-s -w -X main.buildVersion=$version" -o "$dir/$exe" ./cmd/tsubasa-forward
  if [[ $target == linux/amd64 && $(uname -sm) == 'Linux x86_64' ]]; then
    "$dir/$exe" -version | grep -Fx "tsubasa-forward $version"
  fi
  cp README.md README.zh-CN.md DEPLOYMENT.md CHANGELOG.md LICENSE NOTICE THIRD-PARTY-LICENSES.txt "$dir/"
  # Explicit allowlist: never include a developer's private client.toml.
  cp examples/{tcp,udp,multi,full-config,stream-only,groups}.toml "$dir/examples/"
  if [[ $os == linux ]]; then
    cp examples/tsubasa-forward.service "$dir/examples/"
  fi
  if [[ $os == windows ]]; then
    python3 -m zipfile -c "dist/$name.zip" "$dir"
    python3 -m zipfile -t "dist/$name.zip"
  else
    tar -C "$work" -czf "dist/$name.tar.gz" "$name"
    tar -tzf "dist/$name.tar.gz" >/dev/null
  fi
done
(cd dist && sha256sum ./*.tar.gz ./*.zip > SHA256SUMS && sha256sum -c SHA256SUMS)
