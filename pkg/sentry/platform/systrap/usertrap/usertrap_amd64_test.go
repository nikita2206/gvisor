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

//go:build amd64
// +build amd64

package usertrap

import (
	"testing"

	"gvisor.dev/gvisor/pkg/hostarch"
)

func withPatchThreshold(t *testing.T, n uint32) {
	old := patchThreshold.Load()
	SetPatchThreshold(n)
	t.Cleanup(func() { SetPatchThreshold(old) })
}

func TestShouldPatchThreshold(t *testing.T) {
	withPatchThreshold(t, 3)
	s := New(false)
	const a, b = hostarch.Addr(0x1000), hostarch.Addr(0x2000)
	for i, want := range []bool{false, false, true} {
		if got := s.shouldPatchLocked(a); got != want {
			t.Fatalf("trap %d at %#x: shouldPatchLocked = %v, want %v", i+1, a, got, want)
		}
	}
	if _, ok := s.trapCounts[a]; ok {
		t.Errorf("trap count of %#x kept after reaching the threshold", a)
	}
	// Counts are per site.
	if s.shouldPatchLocked(b) {
		t.Errorf("first trap at %#x: shouldPatchLocked = true, want false", b)
	}
	// A site whose patch was not applied (e.g. another thread patched it
	// first) starts counting again.
	if s.shouldPatchLocked(a) {
		t.Errorf("trap after reset at %#x: shouldPatchLocked = true, want false", a)
	}
}

func TestShouldPatchFirstTrap(t *testing.T) {
	for _, n := range []uint32{0, 1} {
		withPatchThreshold(t, n)
		s := New(false)
		if !s.shouldPatchLocked(0x1000) {
			t.Errorf("threshold %d: shouldPatchLocked = false on first trap, want true", n)
		}
		if len(s.trapCounts) != 0 {
			t.Errorf("threshold %d: trap counts recorded: %v", n, s.trapCounts)
		}
	}
}

func TestShouldPatchBoundedCounts(t *testing.T) {
	withPatchThreshold(t, 2)
	s := New(false)
	for i := range maxTrapCounts {
		if s.shouldPatchLocked(hostarch.Addr(i * 8)) {
			t.Fatalf("first trap of site %d: shouldPatchLocked = true, want false", i)
		}
	}
	// New sites are patched immediately once the table is full...
	if !s.shouldPatchLocked(hostarch.Addr(maxTrapCounts * 8)) {
		t.Errorf("first trap of a site with a full table: shouldPatchLocked = false, want true")
	}
	if len(s.trapCounts) != maxTrapCounts {
		t.Errorf("len(trapCounts) = %d, want %d", len(s.trapCounts), maxTrapCounts)
	}
	// ... while tracked sites still reach the threshold.
	if !s.shouldPatchLocked(0) {
		t.Errorf("second trap of a tracked site: shouldPatchLocked = false, want true")
	}
}
