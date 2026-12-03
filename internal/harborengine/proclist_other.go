//go:build !windows && !linux

package harborengine

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// processParents lists pid->ppid with ps, which is available on macOS and the BSDs.
func processParents() (map[int]int, error) {
	out, err := exec.Command("ps", "-A", "-o", "pid=", "-o", "ppid=").Output()
	if err != nil {
		return nil, fmt.Errorf("running ps: %w", err)
	}
	parents := map[int]int{}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("unexpected ps output line %q", line)
		}
		parents[pid] = ppid
	}
	return parents, nil
}
