// Copyright 2020 The gVisor Authors.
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

package vfs

import (
	"gvisor.dev/gvisor/pkg/abi/linux"
	"gvisor.dev/gvisor/pkg/context"
	"gvisor.dev/gvisor/pkg/errors/linuxerr"
	fslock "gvisor.dev/gvisor/pkg/sentry/fsimpl/lock"
	"gvisor.dev/gvisor/pkg/sync"
)

// FileLocks supports POSIX and BSD style locks, which correspond to fcntl(2)
// and flock(2) respectively in Linux. It can be embedded into various file
// implementations that support locking.
//
// Note that in Linux these two types of locks are _not_ cooperative, because
// race and deadlock conditions make merging them prohibitive. We do the same
// and keep them oblivious to each other.
//
// The lock sets are allocated on first use: most files are never locked, and
// embedding them by value made every inode/dentry that embeds FileLocks
// (gofer, overlay, tmpfs, ...) ~730 bytes larger.
//
// +stateify savable
type FileLocks struct {
	// mu protects the lazy allocation of bsd and posix. It is a leaf lock:
	// it is never held while calling into the lock sets.
	mu sync.Mutex `state:"nosave"`

	// bsd is a set of BSD-style advisory file wide locks, see flock(2). nil
	// until the first BSD lock operation that needs it.
	//
	// +checklocks:mu
	bsd *fslock.Locks

	// posix is a set of POSIX-style regional advisory locks, see fcntl(2).
	// nil until the first POSIX lock operation that needs it.
	//
	// +checklocks:mu
	posix *fslock.Locks
}

// bsdLocks returns fl.bsd, allocating it first if create is true. It returns
// nil only if create is false and no BSD lock set exists, in which case no BSD
// lock has ever been taken on the file.
func (fl *FileLocks) bsdLocks(create bool) *fslock.Locks {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	if fl.bsd == nil && create {
		fl.bsd = &fslock.Locks{}
	}
	return fl.bsd
}

// posixLocks is the POSIX lock set counterpart of bsdLocks.
func (fl *FileLocks) posixLocks(create bool) *fslock.Locks {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	if fl.posix == nil && create {
		fl.posix = &fslock.Locks{}
	}
	return fl.posix
}

// LockBSD tries to acquire a BSD-style lock on the entire file.
func (fl *FileLocks) LockBSD(ctx context.Context, uid fslock.UniqueID, ownerID int32, t fslock.LockType, block bool) error {
	if err := fl.bsdLocks(true).LockRegion(ctx, uid, ownerID, t, fslock.LockRange{0, fslock.LockEOF}, false, block); err == nil || err == linuxerr.ErrWouldBlock {
		return err
	}
	return linuxerr.ERESTARTSYS
}

// UnlockBSD releases a BSD-style lock on the entire file.
//
// This operation is always successful, even if there did not exist a lock on
// the requested region held by uid in the first place.
func (fl *FileLocks) UnlockBSD(uid fslock.UniqueID) {
	// No lock set means no lock was ever taken, so there is nothing to release
	// and no waiter to wake.
	if l := fl.bsdLocks(false); l != nil {
		l.UnlockRegion(uid, fslock.LockRange{0, fslock.LockEOF})
	}
}

// LockPOSIX tries to acquire a POSIX-style lock on a file region.
func (fl *FileLocks) LockPOSIX(ctx context.Context, uid fslock.UniqueID, ownerPID int32, t fslock.LockType, r fslock.LockRange, block bool) error {
	_, ofd := uid.(*FileDescription)
	if err := fl.posixLocks(true).LockRegion(ctx, uid, ownerPID, t, r, ofd, block); err == nil || err == linuxerr.ErrWouldBlock {
		return err
	}
	return linuxerr.ERESTARTSYS
}

// UnlockPOSIX releases a POSIX-style lock on a file region.
//
// This operation is always successful, even if there did not exist a lock on
// the requested region held by uid in the first place.
func (fl *FileLocks) UnlockPOSIX(ctx context.Context, uid fslock.UniqueID, r fslock.LockRange) error {
	// See UnlockBSD.
	if l := fl.posixLocks(false); l != nil {
		l.UnlockRegion(uid, r)
	}
	return nil
}

// TestPOSIX returns information about whether the specified lock can be held, in the style of the F_GETLK fcntl.
func (fl *FileLocks) TestPOSIX(ctx context.Context, uid fslock.UniqueID, t fslock.LockType, r fslock.LockRange) (linux.Flock, error) {
	_, ofd := uid.(*FileDescription)
	return fl.posixLocks(true).TestRegion(ctx, uid, t, r, ofd), nil
}
