// Copyright 2026 The gVisor Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package gofer

import (
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/abi/linux"
	"gvisor.dev/gvisor/pkg/context"
	"gvisor.dev/gvisor/pkg/errors/linuxerr"
	"gvisor.dev/gvisor/pkg/lisafs"
	"gvisor.dev/gvisor/pkg/sentry/ktime"
)

// newTTLTestDir returns a directory dentry of a shared-interop filesystem
// with the given revalidation TTL. The filesystem has no remote filesystem or
// memory file behind it; the tests only exercise dentry cache bookkeeping.
func newTTLTestDir(t *testing.T, ttl time.Duration) *dentry {
	t.Helper()
	ctx := context.Background()
	fs := &filesystem{
		inoByKey:    make(map[inoKey]uint64),
		inodeByKey:  make(map[inoKey]*inode),
		clock:       &ktime.SyntheticClock{},
		dentryCache: &dentryCache{maxCachedDentries: 0},
		client:      &lisafs.Client{},
	}
	fs.opts.interop = InteropModeShared
	fs.opts.revalidateTTL = int64(ttl)
	// Avoid allocating device minors from a VirtualFilesystem, which the test
	// filesystem does not have.
	fs.opts.virtualInodeNumbers = true
	d, err := fs.newLisafsDentry(ctx, &lisafs.Inode{
		ControlFD: 1,
		Stat: lisafs.Statx{
			Mask: linux.STATX_TYPE | linux.STATX_MODE,
			Mode: linux.S_IFDIR | 0755,
		},
	})
	if err != nil {
		t.Fatalf("newLisafsDentry: %v", err)
	}
	return d
}

func lookupCached(d *dentry, name string) (child *dentry, cached bool, err error) {
	d.opMu.RLock()
	defer d.opMu.RUnlock()
	d.childrenMu.Lock()
	_, cached = d.children[name]
	d.childrenMu.Unlock()
	child, err = d.getCachedChildLocked(name)
	return
}

func cacheNegative(d *dentry, name string) {
	d.childrenMu.Lock()
	d.cacheNegativeLookupLocked(name)
	d.childrenMu.Unlock()
}

func TestRevalidateTTLZeroCachesNoNegativeDentries(t *testing.T) {
	d := newTTLTestDir(t, 0)
	cacheNegative(d, "missing")
	if _, cached, _ := lookupCached(d, "missing"); cached {
		t.Errorf("negative dentry cached with shared interop and TTL 0")
	}
	if d.negativeChildren != 0 {
		t.Errorf("negativeChildren = %d, want 0", d.negativeChildren)
	}
	// TTL bookkeeping is disabled entirely.
	if got := d.inode.fs.revalidationNow(); got != 0 {
		t.Errorf("revalidationNow() = %d, want 0", got)
	}
	d.markValidated(monotonicNow())
	if d.validatedAt.Load() != 0 && d.validationFresh(monotonicNow()) {
		t.Errorf("dentry considered fresh with TTL 0")
	}
	if d.inode.attrsFresh(monotonicNow()) {
		t.Errorf("attrs considered fresh with TTL 0")
	}
}

func TestRevalidateTTLNegativeDentriesExpire(t *testing.T) {
	const ttl = 50 * time.Millisecond
	d := newTTLTestDir(t, ttl)
	cacheNegative(d, "a")
	cacheNegative(d, "b")
	for _, name := range []string{"a", "b"} {
		if _, cached, err := lookupCached(d, name); !cached || !linuxerr.Equals(linuxerr.ENOENT, err) {
			t.Fatalf("fresh negative %q: cached=%v err=%v, want cached ENOENT", name, cached, err)
		}
	}
	if d.negativeChildren != 2 {
		t.Fatalf("negativeChildren = %d, want 2", d.negativeChildren)
	}

	time.Sleep(ttl + 10*time.Millisecond)
	// Expiry happens on the next cached lookup and drops every negative child.
	d.opMu.RLock()
	d.childrenMu.Lock()
	d.expireNegativeChildrenLocked()
	_, aCached := d.children["a"]
	_, bCached := d.children["b"]
	n := d.negativeChildren
	d.childrenMu.Unlock()
	d.opMu.RUnlock()
	if aCached || bCached || n != 0 {
		t.Errorf("after TTL: a cached=%v b cached=%v negativeChildren=%d, want none", aCached, bCached, n)
	}

	// A new negative entry starts a new epoch.
	cacheNegative(d, "c")
	if _, cached, err := lookupCached(d, "c"); !cached || !linuxerr.Equals(linuxerr.ENOENT, err) {
		t.Errorf("new negative c: cached=%v err=%v, want cached ENOENT", cached, err)
	}
}

func TestRevalidateTTLDropNegative(t *testing.T) {
	d := newTTLTestDir(t, time.Hour)
	cacheNegative(d, "a")
	cacheNegative(d, "b")
	d.childrenMu.Lock()
	d.dropNegativeChildLocked("a")
	d.dropNegativeChildLocked("nonexistent")
	n1 := d.negativeChildren
	d.dropNegativeChildrenLocked()
	n2 := d.negativeChildren
	_, bCached := d.children["b"]
	d.childrenMu.Unlock()
	if n1 != 1 || n2 != 0 || bCached {
		t.Errorf("negativeChildren after drop one = %d (want 1), after drop all = %d (want 0), b cached = %v", n1, n2, bCached)
	}
}

func TestRevalidateTTLFreshness(t *testing.T) {
	const ttl = 50 * time.Millisecond
	d := newTTLTestDir(t, ttl)
	now := monotonicNow()
	// newLisafsDentry stamps the dentry with its creation time.
	if !d.validationFresh(now) {
		t.Fatalf("newly created dentry not fresh")
	}
	// The sentry's own modifications invalidate cached attributes at once.
	d.inode.attrsChanged()
	if d.inode.attrsFresh(now) || d.validationFresh(now) {
		t.Errorf("dentry fresh after attrsChanged")
	}
	d.markValidated(monotonicNow())
	if !d.validationFresh(monotonicNow()) {
		t.Errorf("dentry not fresh after markValidated")
	}
	time.Sleep(ttl + 10*time.Millisecond)
	if d.validationFresh(monotonicNow()) || d.inode.attrsFresh(monotonicNow()) {
		t.Errorf("dentry still fresh after TTL")
	}
	// A never-validated dentry is never fresh.
	d.validatedAt.Store(0)
	d.inode.attrTime.Store(monotonicNow())
	if d.validationFresh(monotonicNow()) {
		t.Errorf("never-validated dentry considered fresh")
	}
}

func TestRevalidateTTLDropCaches(t *testing.T) {
	d := newTTLTestDir(t, time.Hour)
	fs := d.inode.fs
	cacheNegative(d, "gone")
	if !d.validationFresh(monotonicNow()) {
		t.Fatalf("newly created dentry not fresh")
	}

	fs.DropCaches()
	now := monotonicNow()
	if d.validationFresh(now) || d.inode.attrsFresh(now) {
		t.Errorf("dentry fresh after DropCaches, although the TTL has not expired")
	}
	// The lookup must go to the remote filesystem instead of returning the
	// cached ENOENT.
	if child, _, err := lookupCached(d, "gone"); child != nil || err != nil {
		t.Errorf("negative dentry cached before DropCaches still trusted: child=%v err=%v", child, err)
	}

	// State confirmed after DropCaches is trusted for the TTL again.
	d.markValidated(monotonicNow())
	if !d.validationFresh(monotonicNow()) {
		t.Errorf("dentry validated after DropCaches not fresh")
	}
	cacheNegative(d, "new")
	if _, cached, err := lookupCached(d, "new"); !cached || !linuxerr.Equals(linuxerr.ENOENT, err) {
		t.Errorf("negative dentry cached after DropCaches: cached=%v err=%v, want cached ENOENT", cached, err)
	}
}
