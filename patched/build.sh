#!/bin/bash
# Builds the patched gVisor bundle for the host architecture, with the same layout
# as upstream's release gvisor.tar.bz2:
#
#   runsc
#   containerd-shim-runsc-v1
#   gvisor-bin/{gvisor_sentry,checkpointgofer,runsc-metric-server,
#               runsc-netgofer,gvisor-sentry-prewarmer,runsc-fd-parking,
#               gvisor-proc-umounter}
#
# Usage: patched/build.sh <out-dir>
# Produces <out-dir>/gvisor-<arch>.tar.bz2 and <out-dir>/gvisor-<arch>.tar.bz2.sha512.
#
# Every binary gets the build label release-$(cat patched/VERSION): runsc checks
# that its sidecar binaries carry the same label, and `runsc --version` reports
# it. Needs Go (version from go.mod) and gcc with Linux headers.
set -euo pipefail

out=$(realpath -m "${1:?usage: patched/build.sh <out-dir>}")
cd "$(dirname "$0")/.."
version=$(tr -d '[:space:]' < patched/VERSION)
label="release-${version}"
arch=$(uname -m)
case "$arch" in
  x86_64 | aarch64) ;;
  *) echo "unsupported architecture: $arch" >&2; exit 1 ;;
esac

stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/gvisor-bin" "$out"

export CGO_ENABLED=0
# The go branch carries amd64's precompiled seccomp programs only; regenerate
# them for this architecture (a no-op on amd64). This rewrites
# pkg/sentry/platform/*/*_precompiled.go in the work tree.
go run ./patched/precompile
ldflags="-X gvisor.dev/gvisor/runsc/version.version=${label}"
gobuild() {
  go build -trimpath -ldflags "$ldflags" -o "$1" "$2"
}
gobuild "$stage/runsc" ./runsc
gobuild "$stage/containerd-shim-runsc-v1" ./shim
gobuild "$stage/gvisor-bin/gvisor_sentry" ./runsc/cmd/sentry
gobuild "$stage/gvisor-bin/checkpointgofer" ./runsc/checkpointgofer
gobuild "$stage/gvisor-bin/runsc-metric-server" ./runsc/cmd/metricserver
gobuild "$stage/gvisor-bin/runsc-netgofer" ./runsc/cmd/netgofer

# The small sidecars are freestanding C programs with their own _start: no
# libc, no stack protector (there is no TLS to read the canary from).
ccbuild() {
  gcc -O2 -static -nostdlib -ffreestanding -fno-builtin -fno-stack-protector \
    -fno-asynchronous-unwind-tables -fno-pie -no-pie -Wl,--build-id=none -s \
    -o "$1" "$2"
}
ccbuild "$stage/gvisor-bin/gvisor-sentry-prewarmer" runsc/prewarmer/prewarmer.c
ccbuild "$stage/gvisor-bin/runsc-fd-parking" runsc/fdparking/fdparking.c
ccbuild "$stage/gvisor-bin/gvisor-proc-umounter" runsc/procumounter/procumounter.c

got=$("$stage/runsc" --version | head -1)
if [[ "$got" != "runsc version ${label}" ]]; then
  echo "unexpected runsc --version: $got" >&2
  exit 1
fi

tarball="gvisor-${arch}.tar.bz2"
tar -C "$stage" --owner=0 --group=0 --sort=name -cjf "$out/$tarball" \
  runsc containerd-shim-runsc-v1 gvisor-bin
(cd "$out" && sha512sum "$tarball" > "$tarball.sha512")
echo "built $out/$tarball ($label)"
