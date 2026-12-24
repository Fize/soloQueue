//go:build !windows && !linux

package harness

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// listProcesses reads ps. The start time has a resolution of one second.
func listProcesses() (map[int]procInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-axo", "pid=,ppid=,stat=,lstart=")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	table := make(map[int]procInfo, 512)
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || strings.HasPrefix(fields[2], "Z") {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil {
			continue
		}
		table[pid] = procInfo{procID: procID{PID: pid, Start: strings.Join(fields[3:], " ")}, ppid: ppid}
	}
	return table, nil
}
