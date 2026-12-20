package localfiles

import (
	"os"
	"runtime"
	"syscall"
)

const safeRegularOpenFlags = 0

func SingleLink(file *os.File, _ os.FileInfo) bool {
	if file == nil {
		return true // On Windows the link count requires an open handle.
	}
	var info syscall.ByHandleFileInformation
	err := syscall.GetFileInformationByHandle(syscall.Handle(file.Fd()), &info)
	runtime.KeepAlive(file)
	return err == nil && info.NumberOfLinks == 1
}
