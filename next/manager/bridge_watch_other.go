//go:build !linux

package manager

import "errors"

func syscallInotifyInit1() (int, error)         { return 0, errors.New("no inotify") }
func addInotifyWatch(fd int, path string) error { return errors.New("no inotify") }
func syscallRead(fd int, p []byte) (int, error) { return 0, errors.New("no inotify") }
func syscallClose(fd int) error                 { return nil }
