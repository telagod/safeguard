//go:build unix && !linux

package main

import "errors"

func restrictRun(string, string, string, uint32, uint32) error {
	return errors.New("run isolation requires Linux Landlock")
}
