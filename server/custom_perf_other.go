//go:build !linux

package server

import "runtime"

type cpuTimes struct {
	total uint64
	idle  uint64
}

type procMemSnapshot struct {
	totalBytes     uint64
	availableBytes uint64
	swapTotalBytes uint64
	swapFreeBytes  uint64
	cgroupLimit    uint64
	cgroupUsed     uint64
}

func readHostCPUTimes() (cpuTimes, bool)                 { return cpuTimes{}, false }
func readHostLoadAvg() (float64, float64, float64, bool) { return 0, 0, 0, false }
func readHostMemInfo() (procMemSnapshot, bool)           { return procMemSnapshot{}, false }
func readProcessRSSBytes() uint64                        { return 0 }
func readDiskUsage(string) (uint64, uint64, uint64, float64) {
	return 0, 0, 0, 0
}

func hostCPUCores() int {
	if n := runtime.NumCPU(); n > 0 {
		return n
	}
	return 1
}
