// Copyright 2018 The gVisor Authors.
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

#include "funcdata.h"
#include "textflag.h"

#define SYS_GETPID       39  // +checkconst unix SYS_GETPID
#define SYS_EXIT	 60  // +checkconst unix SYS_EXIT
#define SYS_KILL	 62  // +checkconst unix SYS_KILL
#define SYS_GETPPID	 110 // +checkconst unix SYS_GETPPID
#define SIGKILL		 9   // +checkconst unix SIGKILL
#define SIGSTOP		 19  // +checkconst unix SIGSTOP
#define SYS_PRCTL	 157 // +checkconst unix SYS_PRCTL
#define SYS_EXIT_GROUP   231 // +checkconst unix SYS_EXIT_GROUP
#define PR_SET_PDEATHSIG 1   // +checkconst unix PR_SET_PDEATHSIG

#define SYS_FUTEX	 202 // +checkconst unix SYS_FUTEX
#define FUTEX_WAKE	 1   // +checkconst linux FUTEX_WAKE
#define FUTEX_WAIT	 0   // +checkconst linux FUTEX_WAIT

#define NEW_STUB	 1 // +checkconst . _NEW_STUB
#define RUN_SYSCALL_LOOP 5 // +checkconst . _RUN_SYSCALL_LOOP
#define RUN_SECCOMP_LOOP 6 // +checkconst . _RUN_SECCOMP_LOOP

// syscallSentryMessage offsets.
#define SENTRY_MESSAGE_STATE 0  // +checkoffset . syscallSentryMessage.state
#define SENTRY_MESSAGE_COUNT 4  // +checkoffset . syscallSentryMessage.count
#define SENTRY_MESSAGE_REQS  8  // +checkoffset . syscallSentryMessage.reqs

// syscallRequest offsets.
#define REQ_SYSNO 0  // +checkoffset . syscallRequest.sysno
#define REQ_ARGS  8  // +checkoffset . syscallRequest.args
#define REQ_ARG0  (REQ_ARGS + 0*8)
#define REQ_ARG1  (REQ_ARGS + 1*8)
#define REQ_ARG2  (REQ_ARGS + 2*8)
#define REQ_ARG3  (REQ_ARGS + 3*8)
#define REQ_ARG4  (REQ_ARGS + 4*8)
#define REQ_ARG5  (REQ_ARGS + 5*8)
#define REQ_SIZE  (REQ_ARGS + 6*8)

#define SYSCALL_BATCH_CAP 64 // +checkconst . syscallBatchCap

// syscallStubMessage offsets.
#define STUB_MESSAGE_OFFSET 4096 // +checkconst . syscallStubMessageOffset
#define STUB_MESSAGE_RET    0    // +checkoffset . syscallStubMessage.ret

// initStubProcess bootstraps the child and sends itself SIGSTOP to wait for attach.
//
// R15 contains the expected PPID. R15 is used instead of a more typical DI
// since syscalls will clobber DI and createStub wants to pass a new PPID to
// grandchildren.
//
// This should not be used outside the context of a new ptrace child (as the
// function is otherwise a bunch of nonsense).
TEXT ·initStubProcess(SB),NOSPLIT|NOFRAME,$0
begin:
	// N.B. This loop only executes in the context of a single-threaded
	// fork child.

	MOVQ $SYS_PRCTL, AX
	MOVQ $PR_SET_PDEATHSIG, DI
	MOVQ $SIGKILL, SI
	SYSCALL

	CMPQ AX, $0
	JNE error

	// If the parent already died before we called PR_SET_DEATHSIG then
	// we'll have an unexpected PPID.
	MOVQ $SYS_GETPPID, AX
	SYSCALL

	CMPQ AX, $0
	JL error

	CMPQ AX, R15
	JNE parent_dead

	MOVQ $SYS_GETPID, AX
	SYSCALL

	CMPQ AX, $0
	JL error

	MOVQ $0, BX

	// SIGSTOP to wait for attach.
	//
	// The SYSCALL instruction will be used for future syscall injection by
	// thread.syscall.
	MOVQ AX, DI
	MOVQ $SYS_KILL, AX
	MOVQ $SIGSTOP, SI
	SYSCALL

	// The sentry sets BX to $NEW_STUB when creating stub process.
	CMPQ BX, $NEW_STUB
	JE clone

	// The sentry sets BX to $RUN_SYSCALL_LOOP when requesting a syscall
        // thread.
	CMPQ BX, $RUN_SYSCALL_LOOP
	JE syscall_loop

	CMPQ BX, $RUN_SECCOMP_LOOP
	JE seccomp_loop

	// Notify the Sentry that syscall exited.
done:
	INT $3
	// Be paranoid.
	JMP done
clone:
	// subprocess.createStub clones a new stub process that is untraced,
	// thus executing this code. We setup the PDEATHSIG before SIGSTOPing
	// ourselves for attach by the tracer.
	//
	// R15 has been updated with the expected PPID.
	CMPQ AX, $0
	JE begin

	// The clone syscall returns a non-zero value.
	JMP done
error:
	// Exit with -errno.
	MOVQ AX, DI
	NEGQ DI
	MOVQ $SYS_EXIT, AX
	SYSCALL
	HLT

parent_dead:
	MOVQ $SYS_EXIT, AX
	MOVQ $1, DI
	SYSCALL
	HLT

	// syscall_loop handles requests from the Sentry to execute syscalls.
	// Look at syscall_thread for more details.
	//
	// syscall_loop is running without using the stack because it can be
	// compromised by sysmsg (guest) threads that run in the same address
	// space.
syscall_loop:
	// while (sentryMessage->state != R13) {
	// 	futex(sentryMessage->state, FUTEX_WAIT, 0, NULL, NULL, 0);
	// }
	MOVQ R12, DI
	MOVQ $FUTEX_WAIT, SI
	MOVQ $0, R10
	MOVQ $0, R8
	MOVQ $0, R9
wait_for_syscall:
	MOVL SENTRY_MESSAGE_STATE(DI), DX
	CMPL DX, R13
	JE execute_syscall

	MOVQ $SYS_FUTEX, AX
	SYSCALL
	JMP wait_for_syscall

execute_syscall:
	// Execute sentryMessage->reqs[0:count] in order and store the result of
	// each request in stubMessage->ret. count is read from the read-only
	// sentry page and clamped to SYSCALL_BATCH_CAP. BX counts the remaining
	// requests, R14 points to the current request and R15 to its result slot;
	// system calls preserve all three.
	MOVL SENTRY_MESSAGE_COUNT(R12), BX
	CMPQ BX, $SYSCALL_BATCH_CAP
	JLS execute_count_ok
	MOVQ $SYSCALL_BATCH_CAP, BX
execute_count_ok:
	TESTQ BX, BX
	JEQ execute_done
	LEAQ SENTRY_MESSAGE_REQS(R12), R14
	LEAQ (STUB_MESSAGE_OFFSET + STUB_MESSAGE_RET)(R12), R15
execute_next:
	// stubMessage->ret[i] = syscall(reqs[i].sysno, reqs[i].args...)
	MOVQ REQ_SYSNO(R14), AX
	MOVQ REQ_ARG0(R14), DI
	MOVQ REQ_ARG1(R14), SI
	MOVQ REQ_ARG2(R14), DX
	MOVQ REQ_ARG3(R14), R10
	MOVQ REQ_ARG4(R14), R8
	MOVQ REQ_ARG5(R14), R9
	SYSCALL
	MOVQ AX, 0(R15)
	ADDQ $REQ_SIZE, R14
	ADDQ $8, R15
	DECQ BX
	JNE execute_next
execute_done:

	// for {
	//   if futex(sentryMessage->state, FUTEX_WAKE, 1) == 1 {
	//     break;
	//   }
	// }
	MOVQ R12, DI
	MOVQ $FUTEX_WAKE, SI
	MOVQ $1, DX
	MOVQ $0, R10
	MOVQ $0, R8
	MOVQ $0, R9
wake_up_sentry:
	MOVQ $SYS_FUTEX, AX
	SYSCALL
	// futex returns the number of waiters that were woken up.  If futex
	// returns 0 here, it means that the Sentry has not called futex_wait
	// yet and we need to try again. The value of sentryMessage->state
	// isn't changed, so futex_wake is the only way to wake up the Sentry.
	CMPQ AX, $1
	JNE wake_up_sentry

	INCL R13
	JMP syscall_loop
seccomp_loop:
	// SYS_EXIT_GROUP triggers seccomp notifications.
	MOVQ $SYS_EXIT_GROUP, AX
	SYSCALL

	// Execute sentryMessage->reqs[0:count] in order and store the result of
	// each request in stubMessage->ret. count is read from the read-only
	// sentry page and clamped to SYSCALL_BATCH_CAP. BX counts the remaining
	// requests, R14 points to the current request and R15 to its result slot;
	// system calls preserve all three.
	MOVL SENTRY_MESSAGE_COUNT(R12), BX
	CMPQ BX, $SYSCALL_BATCH_CAP
	JLS seccomp_count_ok
	MOVQ $SYSCALL_BATCH_CAP, BX
seccomp_count_ok:
	TESTQ BX, BX
	JEQ seccomp_done
	LEAQ SENTRY_MESSAGE_REQS(R12), R14
	LEAQ (STUB_MESSAGE_OFFSET + STUB_MESSAGE_RET)(R12), R15
seccomp_next:
	// stubMessage->ret[i] = syscall(reqs[i].sysno, reqs[i].args...)
	MOVQ REQ_SYSNO(R14), AX
	MOVQ REQ_ARG0(R14), DI
	MOVQ REQ_ARG1(R14), SI
	MOVQ REQ_ARG2(R14), DX
	MOVQ REQ_ARG3(R14), R10
	MOVQ REQ_ARG4(R14), R8
	MOVQ REQ_ARG5(R14), R9
	SYSCALL
	MOVQ AX, 0(R15)
	ADDQ $REQ_SIZE, R14
	ADDQ $8, R15
	DECQ BX
	JNE seccomp_next
seccomp_done:
	JMP seccomp_loop

// func addrOfInitStubProcess() uintptr
TEXT ·addrOfInitStubProcess(SB), $0-8
	MOVQ $·initStubProcess(SB), AX
	MOVQ AX, ret+0(FP)
	RET

// stubCall calls the stub function at the given address with the given PPID.
//
// This is a distinct function because stub, above, may be mapped at any
// arbitrary location, and stub has a specific binary API (see above).
TEXT ·stubCall(SB),NOSPLIT|NOFRAME,$0-16
	MOVQ addr+0(FP), AX
	MOVQ pid+8(FP), R15
	JMP AX
