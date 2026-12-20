//go:build unix

package agent

import "syscall"

// A FIFO or terminal swapped in after Stat must not block a file tool or
// become its controlling terminal. checkOpened verifies the descriptor.
const fileToolOpenFlags = syscall.O_NONBLOCK | syscall.O_NOCTTY
