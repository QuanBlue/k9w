package main

import (
	"log/slog"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
)

// minMemoryLimit is the least memory k9w runs with: one password hash alone
// takes 64 MiB. The chart refuses a lower limit (k9w.checkMemory).
const minMemoryLimit = 128 << 20

var readCgroupFile = os.ReadFile

// applyMemoryLimit honours GOMEMLIMIT when set (the runtime reads it) and
// otherwise derives a soft limit of 90% of the cgroup memory limit.
func applyMemoryLimit(log *slog.Logger) {
	limit, ok := cgroupMemoryLimit(readCgroupFile)
	if ok && limit < minMemoryLimit {
		log.Warn("the memory limit is below the least k9w runs with: expect it to be OOM-killed at a sign-in; set 192Mi or more (docs/deploy.md, Memory)",
			"limitBytes", limit, "minimumBytes", int64(minMemoryLimit))
	}
	if v := os.Getenv("GOMEMLIMIT"); v != "" {
		log.Debug("memory limit from GOMEMLIMIT", "value", v)
		return
	}
	if !ok {
		return
	}
	soft := limit / 10 * 9
	debug.SetMemoryLimit(soft)
	log.Debug("memory limit from cgroup", "cgroupBytes", limit, "goMemLimit", soft)
}

// cgroupMemoryLimit reads the cgroup v2, then v1, memory limit.
func cgroupMemoryLimit(read func(string) ([]byte, error)) (int64, bool) {
	for _, p := range []string{
		"/sys/fs/cgroup/memory.max",
		"/sys/fs/cgroup/memory/memory.limit_in_bytes",
	} {
		b, err := read(p)
		if err != nil {
			continue
		}
		s := strings.TrimSpace(string(b))
		if s == "max" {
			return 0, false
		}
		n, err := strconv.ParseInt(s, 10, 64)
		// cgroup v1 reports "unlimited" as a value near MaxInt64.
		if err != nil || n <= 0 || n >= 1<<60 {
			return 0, false
		}
		return n, true
	}
	return 0, false
}
