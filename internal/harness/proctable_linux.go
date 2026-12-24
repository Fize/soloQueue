package harness

import (
	"os"
	"strconv"
	"strings"
)

// listProcesses reads /proc. The start time is in clock ticks since boot.
func listProcesses() (map[int]procInfo, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	table := make(map[int]procInfo, len(entries))
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		data, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			continue
		}
		// The command name is in parentheses and may contain spaces.
		_, rest, ok := strings.Cut(string(data[strings.LastIndexByte(string(data), ')')+1:]), " ")
		if !ok {
			continue
		}
		fields := strings.Fields(rest) // fields[0] is field 3 (state)
		if len(fields) < 20 || fields[0] == "Z" {
			continue
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		table[pid] = procInfo{procID: procID{PID: pid, Start: fields[19]}, ppid: ppid}
	}
	return table, nil
}
