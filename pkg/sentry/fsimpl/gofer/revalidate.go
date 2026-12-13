// Copyright 2021 The gVisor Authors.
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
	"time"

	"gvisor.dev/gvisor/pkg/context"
	"gvisor.dev/gvisor/pkg/sentry/vfs"
	"gvisor.dev/gvisor/pkg/sync"
)

// Revalidation TTL (filesystemOptions.revalidateTTL, mount option
// revalidate_ttl) semantics under InteropModeShared:
//
//   - A path walk trusts a cached dentry without asking the remote filesystem
//     if, less than TTL ago, its name was confirmed to refer to its inode
//     (dentry.validatedAt) and its cached metadata was refreshed
//     (inode.attrTime). This applies to every component walked by
//     revalidatePath (so stat(2) and friends may return metadata up to TTL
//     old), and to the starting dentry, whose metadata is only refreshed if
//     inode.attrTime is TTL old.
//   - Lookups that find no remote file are cached as negative dentries for at
//     most TTL (dentry.negativeEpoch). Reading a directory's entries from the
//     remote filesystem drops all of its negative dentries.
//   - Operations that open or mutate the final path component (open, create,
//     unlink, rename, link) use revalidateOne, which ignores the TTL for
//     positive dentries (open is close-to-open consistent) and drops negative
//     dentries before mutating operations.
//   - When the sentry itself modifies a file (write, truncate, setstat,
//     directory entry changes), inode.attrTime is reset, so the sentry's own
//     changes are visible to the next walk immediately.
//   - Directory listings and file data are never cached, exactly as without a
//     TTL.
//   - DropCaches (/proc/sys/vm/drop_caches) makes everything cached so far
//     stale at once (filesystem.cachesDroppedAt), as if the TTL had expired.
//     It lets a long TTL be combined with explicit invalidation after known
//     external changes.
//
// Thus any external change to a path becomes visible to the sandbox within
// TTL, or after the next DropCaches. A TTL of 0 disables all of the above.

// monotonicBase anchors monotonicNow.
var monotonicBase = time.Now()

// monotonicNow returns a monotonic timestamp in nanoseconds for revalidation
// TTL bookkeeping. It is always positive, so 0 can mean "never".
func monotonicNow() int64 {
	return int64(time.Since(monotonicBase)) + 1
}

// revalidationNow returns monotonicNow() if a revalidation TTL is configured
// for fs, and 0 otherwise.
func (fs *filesystem) revalidationNow() int64 {
	if fs.opts.revalidateTTL == 0 {
		return 0
	}
	return monotonicNow()
}

// attrsFresh returns true if i's cached metadata was refreshed from the remote
// filesystem less than revalidateTTL before now, and after the last
// DropCaches.
func (i *inode) attrsFresh(now int64) bool {
	ttl := i.fs.opts.revalidateTTL
	t := i.attrTime.Load()
	return ttl != 0 && t != 0 && now-t < ttl && t > i.fs.cachesDroppedAt.Load()
}

// validationFresh returns true if both d's name binding and its cached
// metadata were confirmed with the remote filesystem less than revalidateTTL
// before now and after the last DropCaches, so d does not need to be
// revalidated.
func (d *dentry) validationFresh(now int64) bool {
	if !d.inode.attrsFresh(now) {
		return false
	}
	t := d.validatedAt.Load()
	return t != 0 && now-t < d.inode.fs.opts.revalidateTTL && t > d.inode.fs.cachesDroppedAt.Load()
}

// markValidated records that d's name binding and metadata were confirmed with
// the remote filesystem at time now (as returned by revalidationNow(), taken
// before the remote operation).
func (d *dentry) markValidated(now int64) {
	if now != 0 {
		d.validatedAt.Store(now)
		d.inode.attrTime.Store(now)
	}
}

// attrsChanged must be called when the sentry modifies the remote file
// represented by i in a way that changes its metadata, so that the next walk
// refreshes i's cached metadata even if revalidateTTL has not expired.
func (i *inode) attrsChanged() {
	if i.fs.opts.revalidateTTL != 0 {
		i.attrTime.Store(0)
	}
}

// expireNegativeChildrenLocked drops all negative children of d if the oldest
// of them is revalidateTTL old, or was cached before the last DropCaches.
//
// +checklocks:d.childrenMu
func (d *dentry) expireNegativeChildrenLocked() {
	if d.negativeChildren == 0 {
		return
	}
	fs := d.inode.fs
	if ttl := fs.opts.revalidateTTL; ttl != 0 && (monotonicNow()-d.negativeEpoch >= ttl || d.negativeEpoch <= fs.cachesDroppedAt.Load()) {
		d.dropNegativeChildrenLocked()
	}
}

// DropCaches implements vfs.CacheDropper.DropCaches. With a revalidation TTL,
// it makes every cached dentry, cached metadata and negative lookup stale, so
// that path walks confirm them with the remote filesystem again before relying
// on them. Otherwise it has no effect: InteropModeShared without a TTL
// revalidates on every walk anyway, and the other interop modes assume that
// nothing else modifies the remote filesystem.
//
// A lookup that races with DropCaches may still cache its result as fresh;
// such a result expires within the TTL like any other.
func (fs *filesystem) DropCaches() {
	if fs.opts.revalidateTTL != 0 {
		fs.cachesDroppedAt.Store(monotonicNow())
	}
}

// dropNegativeChildrenLocked drops all negative children of d.
//
// +checklocks:d.childrenMu
func (d *dentry) dropNegativeChildrenLocked() {
	for name, child := range d.children {
		if child == nil {
			delete(d.children, name)
		}
	}
	d.negativeChildren = 0
}

// dropNegativeChildLocked drops the negative child of d with the given name,
// if any.
//
// +checklocks:d.childrenMu
func (d *dentry) dropNegativeChildLocked(name string) {
	if child, ok := d.children[name]; ok && child == nil {
		delete(d.children, name)
		d.negativeChildren--
	}
}

type errPartialRevalidation struct{}

// Error implements error.Error.
func (errPartialRevalidation) Error() string {
	return "partial revalidation"
}

type errRevalidationStepDone struct{}

// Error implements error.Error.
func (errRevalidationStepDone) Error() string {
	return "stop revalidation"
}

// revalidatePath checks cached dentries for external modification. File
// attributes are refreshed and cache is invalidated in case the dentry has been
// deleted, or a new file/directory created in its place.
//
// Revalidation stops at symlinks and mount points. The caller is responsible
// for revalidating again after symlinks are resolved and after changing to
// different mounts.
//
// Preconditions:
//   - fs.renameMu must be locked.
//
// +checklocksread:fs.renameMu
func (fs *filesystem) revalidatePath(ctx context.Context, rpOrig resolvingPath, start *dentry, ds **[]*dentry) error {
	// Revalidation is done even if start is synthetic in case the path is
	// something like: ../non_synthetic_file.
	if fs.opts.interop != InteropModeShared {
		return nil
	}

	// Copy resolving path to walk the path for revalidation.
	rp := rpOrig.copy()
	err := fs.revalidate(ctx, rp, start, ds)
	rp.Release(ctx)
	return err
}

// revalidateOne does the same as revalidatePath, but checks a single dentry.
// It ignores the revalidation TTL for a positive dentry. A negative dentry
// (only cached if the revalidation TTL is set) is dropped unless
// trustNegative is true, in which case it remains subject to the TTL.
//
// Preconditions:
//   - fs.renameMu must be locked.
//   - parent must have up to date metadata.
//
// +checklocksread:fs.renameMu
func (fs *filesystem) revalidateOne(ctx context.Context, vfsObj *vfs.VirtualFilesystem, parent *dentry, name string, trustNegative bool, ds **[]*dentry) error {
	// Skip revalidation for interop mode different than InteropModeShared or
	// if the parent is synthetic (child must be synthetic too, but it cannot be
	// replaced without first replacing the parent).
	if parent.inode.cachedMetadataAuthoritative() {
		return nil
	}

	parent.childrenMu.Lock()
	child, ok := parent.children[name]
	parent.childrenMu.Unlock()
	if !ok {
		return nil
	}
	if child == nil {
		if !trustNegative {
			parent.opMu.RLock()
			parent.childrenMu.Lock()
			parent.dropNegativeChildLocked(name)
			parent.childrenMu.Unlock()
			parent.opMu.RUnlock()
		}
		return nil
	}

	state := makeRevalidateState(parent, false /* refreshStart */)
	defer state.release()
	state.now = fs.revalidationNow()
	state.add(child)
	return state.doRevalidation(ctx, vfsObj, ds) // +checklocksforce: fs.renameMu is locked; parent belongs to fs.
}

// revalidate revalidates path components in rp until done returns true, or
// until a mount point or symlink is reached. It may send multiple MultiGetAttr
// calls to the gofer to handle ".." in the path.
//
// Preconditions:
//   - fs.renameMu must be locked.
//   - InteropModeShared is in effect.
//
// +checklocksread:fs.renameMu
func (fs *filesystem) revalidate(ctx context.Context, rp resolvingPath, start *dentry, ds **[]*dentry) error {
	now := fs.revalidationNow()
	state := makeRevalidateState(start, !start.inode.attrsFresh(now) /* refreshStart */)
	defer state.release()
	state.now = now

done:
	for cur := start; !rp.done(); {
		var err error
		cur, err = fs.revalidateStep(ctx, rp, cur, state)
		if err != nil {
			switch err.(type) {
			case errPartialRevalidation:
				if err := state.doRevalidation(ctx, rp.VirtualFilesystem(), ds); err != nil { // +checklocksforce: fs.renameMu is locked; state.start belongs to fs.
					return err
				}

				// Reset state to release any remaining locks and restart from where
				// stepping stopped.
				state.reset(cur /* start */, !cur.inode.attrsFresh(now) /* refreshStart */)

			case errRevalidationStepDone:
				break done

			default:
				return err
			}
		}
	}
	return state.doRevalidation(ctx, rp.VirtualFilesystem(), ds) // +checklocksforce: fs.renameMu is locked; state.start belongs to fs.
}

// revalidateStep walks one element of the path and updates revalidationState
// with the dentry if needed. It may also stop the stepping or ask for a
// partial revalidation. Partial revalidation requires the caller to revalidate
// the current revalidationState, release all locks, and resume stepping.
// In case a symlink is hit, revalidation stops and the caller is responsible
// for calling revalidate again after the symlink is resolved. Revalidation may
// also stop for other reasons, like hitting a child not in the cache.
//
// Returns:
//   - (dentry, nil): step worked, continue stepping.`
//   - (dentry, errPartialRevalidation): revalidation should be done with the
//     state gathered so far. Then continue stepping with the remainder of the
//     path, starting at `dentry`.
//   - (nil, errRevalidationStepDone): revalidation doesn't need to step any
//     further. It hit a symlink, a mount point, or an uncached dentry.
//
// Preconditions:
//   - fs.renameMu must be locked.
//   - !rp.Done().
//   - InteropModeShared is in effect.
func (fs *filesystem) revalidateStep(ctx context.Context, rp resolvingPath, d *dentry, state *revalidateState) (*dentry, error) {
	switch name := rp.Component(); name {
	case ".":
		// Do nothing.

	case "..":
		// Partial revalidation is required when ".." is hit because metadata locks
		// can only be acquired from parent to child to avoid deadlocks.
		parent := d.parent.Load()
		if isRoot, err := rp.CheckRoot(ctx, &d.vfsd); err != nil {
			return nil, errRevalidationStepDone{}
		} else if isRoot || parent == nil {
			rp.Advance()
			return d, errPartialRevalidation{}
		}
		// We must assume that d.parent is correct, because if d has been moved
		// elsewhere in the remote filesystem so that its parent has changed,
		// we have no way of determining its new parent's location in the
		// filesystem.
		//
		// Call rp.CheckMount() before updating d.parent's metadata, since if
		// we traverse to another mount then d.parent's metadata is irrelevant.
		if err := rp.CheckMount(ctx, &parent.vfsd); err != nil {
			return nil, errRevalidationStepDone{}
		}
		rp.Advance()
		return parent, errPartialRevalidation{}

	default:
		d.childrenMu.Lock()
		child, ok := d.children[name]
		d.childrenMu.Unlock()
		if !ok || child == nil {
			// child is not cached, or is a negative entry (only cached if the
			// revalidation TTL is set, and expired by getCachedChildLocked), no need
			// to validate any further.
			return nil, errRevalidationStepDone{}
		}

		if len(state.dentries) == 0 && !state.refreshStart && child.validationFresh(state.now) {
			// state.start and child were both validated less than the revalidation
			// TTL ago: start revalidation at child instead.
			state.start = child
		} else {
			state.add(child)
		}

		// Symlink must be resolved before continuing with revalidation.
		if child.inode.isSymlink() {
			return nil, errRevalidationStepDone{}
		}

		d = child
	}

	rp.Advance()
	return d, nil
}

// Precondition: fs.renameMu must be locked.
//
// +checklocksread:d.inode.fs.renameMu
func (d *dentry) invalidate(ctx context.Context, vfsObj *vfs.VirtualFilesystem, ds **[]*dentry) {
	// Remove d from its parent.
	name := d.name
	removed := func() bool {
		parent := d.parent.Load()
		parent.opMu.RLock()
		defer parent.opMu.RUnlock()
		parent.childrenMu.Lock()
		defer parent.childrenMu.Unlock()

		// Since the opMu was just reacquired above, re-check that the
		// parent's child with this name is still the same. Do not touch it if
		// it has been replaced with a different one.
		if child := parent.children[name]; child == d {
			// Invalidate dentry so it gets reloaded next time it's accessed.
			delete(parent.children, name)
			if d.inode.isSynthetic() {
				// Normally we don't mark invalidated dentries as deleted since
				// they may still exist (but at a different path), and also for
				// consistency with Linux. However, synthetic files are
				// guaranteed to become unreachable if their dentries are
				// invalidated, so treat their invalidation as deletion.
				d.deleteSynthetic(parent, ds)
			}
			return true
		}
		return false
	}()

	// Invalidate d and its descendants.
	toInvalidate := []*dentry{d}
	for len(toInvalidate) != 0 {
		d := toInvalidate[len(toInvalidate)-1]
		toInvalidate = toInvalidate[:len(toInvalidate)-1]

		// If the dentry is a mountpoint, InvalidateDentry may drop the
		// last reference on it, resulting in lock recursion. To avoid
		// this, take a dentry reference first, then drop it while
		// deferring the call to dentry.checkCachingLocked().
		d.IncRef()
		rcs := vfsObj.InvalidateDentry(ctx, &d.vfsd)
		for _, rc := range rcs {
			rc.DecRef(ctx)
		}
		d.decRefNoCaching()

		// If an extra reference is held on d as described by the comment for
		// dentry.refs, and d hasn't been racily removed by
		// filesystem.unlinkAt() or another revalidation, drop that reference
		// now. (The same would apply to racy replacement by
		// filesystem.RenameAt(), but we can't race with rename since renameMu
		// has been locked since entering filesystem.revalidatePath().)
		if removed && (d.inode.isSynthetic() || d.hasEndpointRef) {
			d.decRefNoCaching()
		}

		// Re-evaluate its caching status (i.e. if it has 0 references, drop it).
		// The dentry will be reloaded next time it's accessed.
		*ds = appendDentry(*ds, d)

		if d.isDir() {
			toInvalidate = d.disownAllChildrenForInvalidation(ctx, vfsObj, toInvalidate, ds)
		}
	}
}

// +checklocks:parent.childrenMu
func (d *dentry) deleteSynthetic(parent *dentry, ds **[]*dentry) {
	d.setDeleted()
	*ds = appendDentry(*ds, d)
	parent.syntheticChildren--
	parent.clearDirentsLocked()
}

// disownAllChildrenForInvalidation removes all child dentries from d, appends
// them to children, and returns an updated slice. Consistent with
// dentry.invalidate(), removed synthetic dentries are marked deleted.
//
// Precondition: fs.renameMu must be locked.
func (d *dentry) disownAllChildrenForInvalidation(ctx context.Context, vfsObj *vfs.VirtualFilesystem, children []*dentry, ds **[]*dentry) []*dentry {
	d.opMu.RLock()
	defer d.opMu.RUnlock()
	d.childrenMu.Lock()
	defer d.childrenMu.Unlock()
	for name, child := range d.children {
		delete(d.children, name)
		if child == nil {
			// Negative entry.
			continue
		}
		children = append(children, child)
		if child.inode.isSynthetic() {
			child.deleteSynthetic(d, ds)
		}
	}
	d.negativeChildren = 0
	return children
}

// revalidateStatePool caches revalidateState instances to save array
// allocations for dentries and names.
var revalidateStatePool = sync.Pool{
	New: func() any {
		return &revalidateState{}
	},
}

// revalidateState keeps state related to a revalidation request. It keeps track
// of {name, dentry} list being revalidated, as well as metadata locks on the
// dentries. The list must be in ancestry order, in other words `n` must be
// `n-1` child.
type revalidateState struct {
	// start is the dentry where to start the revalidation of dentries.
	start *dentry

	// refreshStart indicates whether the attributes of the start dentry should
	// be refreshed.
	refreshStart bool

	// now is the time at which revalidation started, as returned by
	// filesystem.revalidationNow().
	now int64

	// names is just a slice of names which can be used while making LISAFS RPCs.
	// This exists to avoid the cost of repeated string slice allocation to make
	// RPCs.
	names []string

	// dentries is the list of dentries that need to be revalidated. The first
	// dentry is a child of start and each successive dentry is a child of the
	// previous.
	dentries []*dentry
}

func makeRevalidateState(start *dentry, refreshStart bool) *revalidateState {
	r := revalidateStatePool.Get().(*revalidateState)
	r.start = start
	r.refreshStart = refreshStart
	return r
}

// release must be called after the caller is done with this object. It releases
// all metadata locks and resources.
func (r *revalidateState) release() {
	r.reset(nil /* start */, false /* refreshStart */)
	revalidateStatePool.Put(r)
}

// Preconditions:
//   - d != nil.
//   - d is a descendant of all dentries in r.dentries.
func (r *revalidateState) add(d *dentry) {
	r.dentries = append(r.dentries, d)
}

// reset releases all metadata locks and resets all fields to allow this
// instance to be reused.
// +checklocksignore
func (r *revalidateState) reset(start *dentry, refreshStart bool) {
	r.start = start
	r.refreshStart = refreshStart
	r.names = r.names[:0]
	r.dentries = r.dentries[:0]
}
