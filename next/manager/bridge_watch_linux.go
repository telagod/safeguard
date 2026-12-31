//go:build linux

package manager

import (
	"syscall"
)

func syscallInotifyInit1() (int, error) {
	return syscall.InotifyInit1(syscall.IN_CLOEXEC)
}

func addInotifyWatch(fd int, path string) error {
	_, err := syscall.InotifyAddWatch(fd, path, syscall.IN_CLOSE_WRITE|syscall.IN_MOVED_TO)
	return err
}

func syscallRead(fd int, p []byte) (int, error) {
	return syscall.Read(fd, p)
}

func syscallClose(fd int) error {
	return syscall.Close(fd)
}
