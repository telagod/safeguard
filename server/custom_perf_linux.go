//go:build linux

package server

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func readHostCPUTimes() (cpuTimes, bool) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return cpuTimes{}, false
	}
	return parseProcStatCPU(string(b))
}

func readHostLoadAvg() (float64, float64, float64, bool) {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, 0, 0, false
	}
	return parseProcLoadAvg(string(b))
}

func readCgroupMemoryLimit() (limit, used uint64, ok bool) {
	// cgroup v2
	if maxB, err1 := os.ReadFile("/sys/fs/cgroup/memory.max"); err1 == nil {
		if curB, err2 := os.ReadFile("/sys/fs/cgroup/memory.current"); err2 == nil {
			if l, u, ok := parseCgroupMemPair(string(maxB), string(curB)); ok {
				return l, u, true
			}
		}
	}
	// cgroup v1
	if maxB, err1 := os.ReadFile("/sys/fs/cgroup/memory/memory.limit_in_bytes"); err1 == nil {
		if curB, err2 := os.ReadFile("/sys/fs/cgroup/memory/memory.usage_in_bytes"); err2 == nil {
			if l, u, ok := parseCgroupMemPair(string(maxB), string(curB)); ok {
				return l, u, true
			}
		}
	}
	return 0, 0, false
}

func readHostMemInfo() (procMemSnapshot, bool) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return procMemSnapshot{}, false
	}
	snap, ok := parseProcMemInfo(string(b))
	if !ok {
		return procMemSnapshot{}, false
	}
	if cgLim, cgUsed, cgOK := readCgroupMemoryLimit(); cgOK && cgLim < snap.totalBytes {
		snap.cgroupLimit = cgLim
		snap.cgroupUsed = cgUsed
	}
	return snap, true
}

func readProcessRSSBytes() uint64 {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "VmRSS:") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "VmRSS:"))
		if len(fields) == 0 {
			return 0
		}
		kb, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return 0
		}
		return kb * 1024
	}
	return 0
}

func readDiskUsage(path string) (total, free, used uint64, pct float64) {
	if strings.TrimSpace(path) == "" {
		path = "/"
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		if path != "/" {
			if err2 := syscall.Statfs("/", &st); err2 != nil {
				return 0, 0, 0, 0
			}
		} else {
			return 0, 0, 0, 0
		}
	}
	if st.Bsize <= 0 || st.Blocks == 0 {
		return 0, 0, 0, 0
	}
	bsize := uint64(st.Bsize)
	total = st.Blocks * bsize
	free = st.Bavail * bsize
	if st.Blocks > st.Bfree {
		used = (st.Blocks - st.Bfree) * bsize
	}
	if st.Blocks > st.Bavail {
		pct = roundMetricPct((float64(st.Blocks-st.Bavail) / float64(st.Blocks)) * 100.0)
	}
	return total, free, used, pct
}

func hostCPUCores() int {
	if n := runtime.NumCPU(); n > 0 {
		return n
	}
	return 1
}
