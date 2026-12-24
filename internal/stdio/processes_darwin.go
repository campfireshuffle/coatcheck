package stdio

import "golang.org/x/sys/unix"

// processes lists every process the user can see.
func processes() map[int]process {
	list, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	all := make(map[int]process, len(list))
	for _, p := range list {
		start := p.Proc.P_starttime
		all[int(p.Proc.P_pid)] = process{parent: int(p.Eproc.Ppid), group: int(p.Eproc.Pgid), start: start.Nano()}
	}
	return all
}
