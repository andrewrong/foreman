package schema

import (
	"testing"
	"time"
)

// test:ship-config-defaults (D-267): [ship] defaults match what ship.sh had
// hard-coded, and values that would let a ship push the wrong branch or never
// time out are refused.
func TestShipConfigDefaults(t *testing.T) {
	s := DefaultRuntime().Ship
	if s.DevBranch != "dev/v1" || s.CIBranch != "ci/dev" || s.Workflow != "test" || s.Remote != "origin" {
		t.Errorf("branches/workflow/remote = %+v", s)
	}
	if s.CIPoll.D() != 20*time.Second || s.CITimeout.D() != 25*time.Minute || s.VerifyTimeout.D() != 2*time.Hour {
		t.Errorf("durations = %v %v %v", s.CIPoll.D(), s.CITimeout.D(), s.VerifyTimeout.D())
	}
	if s.AdvisorModel != "opus" || s.AdvisorTimeout.D() != 5*time.Minute {
		t.Errorf("advisor = %q %v", s.AdvisorModel, s.AdvisorTimeout.D())
	}
	for name, mut := range map[string]func(*Ship){
		"same branch":    func(s *Ship) { s.CIBranch = s.DevBranch },
		"main as dev":    func(s *Ship) { s.DevBranch = "main" },
		"zero poll":      func(s *Ship) { s.CIPoll = 0 },
		"no ci timeout":  func(s *Ship) { s.CITimeout = 0 },
		"huge verify":    func(s *Ship) { s.VerifyTimeout = Duration(72 * time.Hour) },
		"empty workflow": func(s *Ship) { s.Workflow = "" },
	} {
		bad := DefaultRuntime().Ship
		mut(&bad)
		c := &checker{}
		c.ship(bad)
		if len(c.errs) == 0 {
			t.Errorf("%s was accepted", name)
		}
	}
	c := &checker{}
	c.ship(DefaultRuntime().Ship)
	if len(c.errs) != 0 {
		t.Errorf("defaults rejected: %v", c.errs)
	}
}
