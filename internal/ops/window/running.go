package window

// Running reports whether the window is running now, by the same test the
// window command uses before it opens one (D-373). The daemon uses it to know
// whether a note in a mailbox will be read: a window reads its mailbox when it
// starts (D-427). An error means it could not be told.
func Running(e Env, id string) (bool, error) {
	m, err := loadMachine(e)
	if err != nil {
		return false, err
	}
	return live(e, m, id)
}
