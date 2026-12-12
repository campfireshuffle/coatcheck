package stdio

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// processes lists every process the user can see.
func processes() map[int]process {
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	all := make(map[int]process, len(stats))
	for _, path := range stats {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		// pid (comm) state ppid pgrp …; starttime is the 22nd field.
		fields := strings.Fields(string(raw[strings.LastIndex(string(raw), ")")+1:]))
		if len(fields) < 20 {
			continue
		}
		pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(path)))
		parent, _ := strconv.Atoi(fields[1])
		group, _ := strconv.Atoi(fields[2])
		start, _ := strconv.ParseInt(fields[19], 10, 64)
		all[pid] = process{parent: parent, group: group, start: start}
	}
	return all
}
