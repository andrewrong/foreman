package devcmd

// ProcessAlive and DaemonNotes give the external tests access to the
// unexported helpers they exercise.
func ProcessAlive(pid int) bool { return processAlive(pid) }

func DaemonNotes(home string) (string, error) { return daemonNotes(home) }
