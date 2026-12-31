package app

import "testing"

// The daemon (no override) reaches the main window through the real window
// package; a test's override is used as it is, for every caller (D-428).
func TestMainWindowOverrideReplacesRealWindow(t *testing.T) {
	t.Parallel()
	over := &MainWindow{}
	if got := (Config{MainWindow: over}).mainWindow(); got != over {
		t.Fatal("override not used")
	}
	real := (Config{}).mainWindow()
	if real == nil || real == over || real.Running == nil || real.Note == nil || real.Wake == nil {
		t.Fatalf("daemon window not wired: %+v", real)
	}
}
