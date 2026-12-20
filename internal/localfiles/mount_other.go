//go:build !linux

package localfiles

import "os"

func checkChildMount(*os.Root, *os.Root) error { return nil }
func checkFileMount(*os.Root, *os.File) error  { return nil }
func CheckTreeMounts(*os.Root, string) error   { return nil }
func CheckSameMount(*os.File, *os.File) error  { return nil }
