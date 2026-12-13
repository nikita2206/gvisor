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

package systrap

import (
	"gvisor.dev/gvisor/pkg/hostarch"
)

const syscallStubMessageOffset = hostarch.PageSize

// syscallBatchCap is the number of request slots in syscallSentryMessage. The
// number of requests a stub syscall thread executes per round trip is
// stubSyscallBatchMax, which is architecture-specific and at most
// syscallBatchCap.
const syscallBatchCap = 64

// syscallRequest is a system call to be executed by a stub syscall thread.
type syscallRequest struct {
	sysno uint64
	args  [6]uint64
}

// syscallSentryMessage is a shared message that can be changed only from the
// Sentry and a stub process can only read it.
type syscallSentryMessage struct {
	state uint32
	// count is the number of requests in reqs to execute, in order.
	count uint32
	reqs  [syscallBatchCap]syscallRequest
}

// syscallStubMessage is a shared message that can be changed from a stub
// process. It is used to notify the Sentry that requested system calls have
// been executed; ret[i] is the return value of syscallSentryMessage.reqs[i].
//
// Attention: It can be compromised by user threads.
type syscallStubMessage struct {
	ret [syscallBatchCap]uint64
}
