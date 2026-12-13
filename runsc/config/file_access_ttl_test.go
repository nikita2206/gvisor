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

package config

import (
	"flag"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFileAccessMountsTTL(t *testing.T) {
	testFlags := flag.NewFlagSet("test", flag.ContinueOnError)
	RegisterFlags(testFlags)
	c, err := NewFromFlags(testFlags)
	if err != nil {
		t.Fatal(err)
	}
	if c.FileAccessMountsTTL != 0 {
		t.Errorf("default FileAccessMountsTTL = %v, want 0", c.FileAccessMountsTTL)
	}
	if slices.ContainsFunc(c.ToFlags(), func(f string) bool { return strings.HasPrefix(f, "--file-access-mounts-ttl") }) {
		t.Errorf("default config emits --file-access-mounts-ttl: %v", c.ToFlags())
	}

	if err := testFlags.Set("file-access-mounts-ttl", "250ms"); err != nil {
		t.Fatal(err)
	}
	c, err = NewFromFlags(testFlags)
	if err != nil {
		t.Fatal(err)
	}
	if c.FileAccessMountsTTL != 250*time.Millisecond {
		t.Errorf("FileAccessMountsTTL = %v, want 250ms", c.FileAccessMountsTTL)
	}
	// The flag must survive the runsc -> sandbox/gofer flag round trip.
	if !slices.Contains(c.ToFlags(), "--file-access-mounts-ttl=250ms") {
		t.Errorf("ToFlags() = %v, missing --file-access-mounts-ttl=250ms", c.ToFlags())
	}

	if err := testFlags.Set("file-access-mounts-ttl", "-1s"); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFromFlags(testFlags); err == nil || !strings.Contains(err.Error(), "file-access-mounts-ttl must be >= 0") {
		t.Errorf("NewFromFlags() with negative TTL: got error %v", err)
	}
}
