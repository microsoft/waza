//go:build linux

package harborengine

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// processParents reads pid->ppid from /proc. Processes that exit while the
// table is read are skipped.
func processParents() (map[int]int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	parents := map[int]int{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if err != nil {
			continue
		}
		// The command name may contain spaces or ')'; fields resume after the last ')'.
		end := strings.LastIndexByte(string(data), ')')
		if end < 0 {
			return nil, fmt.Errorf("unexpected /proc/%d/stat format", pid)
		}
		fields := strings.Fields(string(data[end+1:]))
		if len(fields) < 2 {
			return nil, fmt.Errorf("unexpected /proc/%d/stat format", pid)
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil {
			return nil, fmt.Errorf("unexpected /proc/%d/stat parent: %w", pid, err)
		}
		parents[pid] = ppid
	}
	return parents, nil
}
