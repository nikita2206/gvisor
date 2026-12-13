# Patched gVisor

The `patched` branch of this fork is upstream gVisor plus a few patches that
make file access through shared gofer mounts cheaper. It builds the same bundle
as upstream's `gvisor.tar.bz2` release, so it can replace upstream's release
anywhere that bundle is used.

## Base

The branch is based on upstream's `go` branch (the Go-buildable tree that
upstream generates from `master`, one merge commit per `master` commit).
Upstream's patch releases (`release-YYYYMMDD.N`, N > 0) are cherry-picks on
Bazel-only release branches, so the base is a `go` commit that already
contains every fix of the newest patch release:

| `patched/VERSION`         | Base commit on `go` | Upstream                                                   |
|---------------------------|---------------------|------------------------------------------------------------|
| `20261207.0-89-patched.1` | `1210382b`          | `release-20261207.0` + 89 commits; has all of `20261207.4` |

`patched/VERSION` is `<upstream release>-<commits after it>-patched.<n>`.
Every binary reports `release-<VERSION>` (`runsc --version`). To check that a
candidate base has a patch release's fixes, look up each commit subject of
`git log release-X.0..release-X.N` in `git log <base>`.

## Patches

In branch order:

1. **gofer: stat uncached leaves via fstatat on the parent in directfs shared
   mode.** `stat`/`access` of a path whose last component is not cached costs
   one `fstatat` instead of opening, stat-ing and caching a host FD. Only taken
   when no revalidation TTL is set (patch 4).
2. **gofer: add `--file-access-mounts-ttl` revalidation TTL for shared mounts.**
   With `--file-access-mounts=shared` (the default), every path walk normally
   re-stats every cached path component on the host. With a TTL, path walks
   trust cached dentries, metadata and negative lookups confirmed less than
   TTL ago. `open` still revalidates the final component (close-to-open), so
   file contents are never stale. Directory listings and file data are never
   cached. The sandbox's own changes are visible at once. Semantics: comment at
   the top of `pkg/sentry/fsimpl/gofer/revalidate.go`.
3. **Tests** for the TTL (`pkg/sentry/fsimpl/gofer/revalidate_ttl_test.go`,
   `runsc/config/file_access_ttl_test.go`).
4. **gofer: skip the leaf-stat fast path when a revalidation TTL is set**: with
   a TTL, caching the dentry saves the next stat entirely.
5. **gofer, proc: `/proc/sys/vm/drop_caches` invalidates revalidation TTL
   state.** Writing 2 or 3 (root only, as in Linux) makes everything cached so
   far stale at once, as if the TTL had expired. This allows a long TTL plus
   explicit invalidation after known external changes.
6. **runsc: run without the device cgroup when its BPF filter cannot be
   loaded in a user namespace.** Since release-20261116.0 runsc confines the
   sandbox to a device cgroup; on cgroup v2 that loads a
   `BPF_PROG_TYPE_CGROUP_DEVICE` program, which needs CAP_BPF or
   CAP_SYS_ADMIN in the initial user namespace. Under rootless Docker or
   Podman runsc is root only in a user namespace, so every container create
   failed with `configuring device cgroup: loading device filter: operation
   not permitted`. On EPERM in a non-initial user namespace (checked like
   runc's `userns.RunningInUserNS`) runsc now logs `Skipping device cgroup
   confinement: ...` and continues without device confinement, as releases
   before 20261116.0 did. Other errors, EPERM in the initial user namespace,
   cgroup install errors (memory, CPU, pids) and cgroup v1 still fail the
   create. Test: `runsc/container/device_filter_userns_test.go`. Worth
   sending upstream.

Then this directory and `.github/workflows/patched-release.yml`.

## Usage

For sandboxes whose bind mounts other host processes change:

    runsc --file-access-mounts-ttl=60s --dcache=20000 ...

After a host process changes a mounted tree in a way the sandbox must see at
once, flush from inside the sandbox, as root:

    echo 2 > /proc/sys/vm/drop_caches

Changes nobody flushes for become visible to `stat` and path lookups within
the TTL; opening a file and listing a directory always see the host's current
state.

Measured with a replay of 12 coding-agent commands (`git status`, `rg`,
`find`, `sed -i` + `git diff`, ...) on bind-mounted copies of large Java
repositories, 3 s between commands, 4 CPUs, two passes in opposite order.
Sum of per-command medians over 8 warm samples per pass:

| Variant                                                     | Sum, pass a / b   | git status, a / b |
|-------------------------------------------------------------|-------------------|-------------------|
| upstream release-20261207.4, `--dcache=20000`               | 2856 / 2017 ms    | 276 / 174 ms      |
| this bundle, `--dcache=20000`                               | 1952 / 2078 ms    | 170 / 172 ms      |
| this bundle, `--file-access-mounts-ttl=60s --dcache=20000`  | 1493 / 1530 ms    | 102 / 107 ms      |

The first run of a series is slow (pass a of upstream), so compare pass b:
the TTL saves 24% of the total and 38% of `git status`; without flags this
bundle matches upstream. An earlier series against release-20261207.0
(at `1aaf363d`) put a 1 h TTL with a flush every 12 commands, and
`--file-access-mounts=exclusive`, within noise of the 60 s TTL. A flush costs
~50 ms when run through `sudo`. Exclusive mode never sees most host-side
changes (new or replaced directories, renames, deletions).

Release assets are `gvisor-<x86_64|aarch64>.tar.bz2` with a `.sha512` each:

    https://github.com/nikita2206/gvisor/releases/download/v<VERSION>/gvisor-<arch>.tar.bz2

## Building

    patched/build.sh <out-dir>

builds `<out-dir>/gvisor-<arch>.tar.bz2` (+ `.sha512`) for the host
architecture: all Go binaries with `go build`, and the three small C sidecars
with `gcc -nostdlib`. Needs Go (`go.mod`) and gcc with Linux headers.

It first runs `go run ./patched/precompile`, which regenerates the platforms'
precompiled seccomp programs (`pkg/sentry/platform/*/*_precompiled.go`) for
the host architecture. Upstream generates those with Bazel per architecture;
the go branch only carries the amd64 output, with which systrap panics on
arm64. On amd64 the regenerated files are identical to the committed ones.

## Releasing

1. Bump `patched/VERSION` (the `patched.<n>` suffix for patch changes; the
   base part when rebasing), commit.
2. `git tag v$(cat patched/VERSION) && git push origin patched v$(cat patched/VERSION)`.

The `patched-release` workflow runs the patch unit tests, builds on x86_64 and
aarch64, smoke-tests the bundle with `runsc do`, and publishes both tarballs
and their `.sha512` files as a GitHub release. Pushes to `patched` only build
and test.

## Moving to a newer upstream

    git fetch https://github.com/google/gvisor go tag release-<X.0> tag release-<X.N>
    # Pick a go commit (the fetched go head, or an earlier "Merge release-..."
    # commit) that contains every fix of release-<X.N>; see "Base" above.
    git rebase --onto <new base> <old base> patched

Conflicts are most likely in `pkg/sentry/fsimpl/gofer/{directfs_inode,
lisafs_inode,filesystem}.go`, where upstream changes dentry creation often.
Then update the base table above and `patched/VERSION`, run
`go test ./pkg/sentry/fsimpl/gofer/ ./runsc/config/ ./runsc/container/`, and
release.

## Dropped experiments

Other patches were measured and dropped (too little gain for the risk); they
are kept on the `exp/*` branches, based on `release-20261019.0` + 93 commits.
