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

package proc

import (
	"bytes"
	gocontext "context"

	"gvisor.dev/gvisor/pkg/context"
	"gvisor.dev/gvisor/pkg/errors/linuxerr"
	"gvisor.dev/gvisor/pkg/sentry/fsimpl/kernfs"
	"gvisor.dev/gvisor/pkg/sentry/kernel"
	"gvisor.dev/gvisor/pkg/sentry/vfs"
	"gvisor.dev/gvisor/pkg/state"
	"gvisor.dev/gvisor/pkg/usermem"
)

// dropCachesData implements vfs.WritableDynamicBytesSource for
// /proc/sys/vm/drop_caches.
//
// As in Linux, writing 1 drops the page cache, 2 drops dentries and inodes,
// and 3 does both; bit 4 only silences a kernel log message. The sentry keeps
// no page cache that can be dropped without changing behavior, so only bit 2
// has an effect: it makes filesystems that cache state of a remote filesystem
// confirm that state before relying on it again (see vfs.CacheDropper).
//
// +stateify savable
type dropCachesData struct {
	kernfs.DynamicBytesFile
}

var _ vfs.WritableDynamicBytesSource = (*dropCachesData)(nil)

// Generate implements vfs.DynamicBytesSource.Generate.
func (*dropCachesData) Generate(ctx context.Context, buf *bytes.Buffer) error {
	_, err := buf.WriteString("0\n")
	return err
}

// Write implements vfs.WritableDynamicBytesSource.Write.
func (*dropCachesData) Write(ctx context.Context, _ *vfs.FileDescription, src usermem.IOSequence, offset int64) (int64, error) {
	if offset != 0 {
		// Ignore partial writes.
		return 0, linuxerr.EINVAL
	}
	var buf [1]int32
	n, err := ParseInt32Vec(ctx, src, buf[:])
	if err != nil || n == 0 {
		return 0, err
	}
	// Linux: proc_dointvec_minmax with extra1 = 1, extra2 = 4.
	if buf[0] < 1 || buf[0] > 4 {
		return 0, linuxerr.EINVAL
	}
	if buf[0]&2 != 0 {
		kernel.KernelFromContext(ctx).VFS().DropCaches(ctx)
	}
	return n, nil
}

// The go branch does not carry the stateify generator, so the following is
// what it would generate for dropCachesData.

func (d *dropCachesData) StateTypeName() string {
	return "pkg/sentry/fsimpl/proc.dropCachesData"
}

func (d *dropCachesData) StateFields() []string {
	return []string{
		"DynamicBytesFile",
	}
}

func (d *dropCachesData) beforeSave() {}

// +checklocksignore
func (d *dropCachesData) StateSave(stateSinkObject state.Sink) {
	d.beforeSave()
	stateSinkObject.Save(0, &d.DynamicBytesFile)
}

func (d *dropCachesData) afterLoad(gocontext.Context) {}

// +checklocksignore
func (d *dropCachesData) StateLoad(ctx gocontext.Context, stateSourceObject state.Source) {
	stateSourceObject.Load(0, &d.DynamicBytesFile)
}

func init() {
	state.RegisterNoHooks((*dropCachesData)(nil))
}
