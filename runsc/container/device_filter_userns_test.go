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

package container

import (
	"fmt"
	"testing"

	"golang.org/x/sys/unix"
	"gvisor.dev/gvisor/runsc/cgroup"
	"gvisor.dev/gvisor/runsc/config"
)

// fakeDeviceCgroup is a cgroup whose AllowDevices fails with err.
type fakeDeviceCgroup struct {
	cgroup.Cgroup
	err error
}

func (f *fakeDeviceCgroup) AllowDevices([]cgroup.DeviceRule) error {
	return f.err
}

func TestAllowDeviceRulesInUserNamespace(t *testing.T) {
	filterErr := func(errno unix.Errno) error { return &cgroup.DeviceFilterLoadError{Err: errno} }
	for _, tc := range []struct {
		name    string
		err     error
		userNS  bool
		wantErr bool
	}{
		{name: "allowed", err: nil, userNS: true},
		{name: "filter EPERM in a user namespace is skipped", err: filterErr(unix.EPERM), userNS: true},
		{name: "filter EPERM in the initial user namespace fails", err: filterErr(unix.EPERM), wantErr: true},
		{name: "other filter errors fail in a user namespace", err: filterErr(unix.EINVAL), userNS: true, wantErr: true},
		{name: "other EPERM fails in a user namespace", err: fmt.Errorf("writing devices.allow: %w", unix.EPERM), userNS: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := runningInUserNS
			runningInUserNS = func() bool { return tc.userNS }
			defer func() { runningInUserNS = saved }()

			err := allowDeviceRules(&config.Config{}, &fakeDeviceCgroup{err: tc.err}, nil)
			if gotErr := err != nil; gotErr != tc.wantErr {
				t.Errorf("allowDeviceRules() = %v, want error: %t", err, tc.wantErr)
			}
		})
	}
}
