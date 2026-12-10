//go:build linux

package server

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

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

func parseProcStatCPU(raw string) (cpuTimes, bool) {
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[0] != "cpu" {
			continue
		}
		var vals [10]uint64
		n := min(len(fields)-1, len(vals))
		for i := 0; i < n; i++ {
			v, err := strconv.ParseUint(fields[i+1], 10, 64)
			if err != nil {
				return cpuTimes{}, false
			}
			vals[i] = v
		}
		var total uint64
		for i := 0; i < n; i++ {
			total += vals[i]
		}
		idle := vals[3]
		if n > 4 {
			idle += vals[4] // iowait
		}
		return cpuTimes{total: total, idle: idle}, true
	}
	return cpuTimes{}, false
}

func readHostCPUTimes() (cpuTimes, bool) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return cpuTimes{}, false
	}
	return parseProcStatCPU(string(b))
}

func parseProcLoadAvg(raw string) (load1, load5, load15 float64, ok bool) {
	fields := strings.Fields(raw)
	if len(fields) < 3 {
		return 0, 0, 0, false
	}
	l1, err1 := strconv.ParseFloat(fields[0], 64)
	l5, err2 := strconv.ParseFloat(fields[1], 64)
	l15, err3 := strconv.ParseFloat(fields[2], 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}
	return l1, l5, l15, true
}

func readHostLoadAvg() (float64, float64, float64, bool) {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, 0, 0, false
	}
	return parseProcLoadAvg(string(b))
}

func parseProcMemInfo(raw string) (procMemSnapshot, bool) {
	var memTotalKB, memAvailKB, memFreeKB, buffersKB, cachedKB, swapTotalKB, swapFreeKB uint64
	var hasTotal, hasAvail bool
	for _, line := range strings.Split(raw, "\n") {
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:colon])
		fields := strings.Fields(line[colon+1:])
		if len(fields) == 0 {
			continue
		}
		val, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}
		switch key {
		case "MemTotal":
			memTotalKB = val
			hasTotal = true
		case "MemAvailable":
			memAvailKB = val
			hasAvail = true
		case "MemFree":
			memFreeKB = val
		case "Buffers":
			buffersKB = val
		case "Cached":
			cachedKB = val
		case "SwapTotal":
			swapTotalKB = val
		case "SwapFree":
			swapFreeKB = val
		}
	}
	if !hasTotal || memTotalKB == 0 {
		return procMemSnapshot{}, false
	}
	if !hasAvail {
		memAvailKB = min(memTotalKB, memFreeKB+buffersKB+cachedKB)
	}
	return procMemSnapshot{
		totalBytes:     memTotalKB * 1024,
		availableBytes: memAvailKB * 1024,
		swapTotalBytes: swapTotalKB * 1024,
		swapFreeBytes:  swapFreeKB * 1024,
	}, true
}

func parseCgroupMemPair(maxRaw, curRaw string) (limit, used uint64, ok bool) {
	maxStr := strings.TrimSpace(maxRaw)
	curStr := strings.TrimSpace(curRaw)
	if maxStr == "" || maxStr == "max" || curStr == "" {
		return 0, 0, false
	}
	lim, err1 := strconv.ParseUint(maxStr, 10, 64)
	cur, err2 := strconv.ParseUint(curStr, 10, 64)
	if err1 != nil || err2 != nil || lim == 0 || lim >= (1<<60) {
		return 0, 0, false
	}
	return lim, cur, true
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
