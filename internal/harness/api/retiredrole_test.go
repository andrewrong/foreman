package api

import "testing"

// D-270: the rescuer role belonged to the retired legacy flow (D-260, D-262);
// no session is started with it and no skills catalog may name it.
func TestRetiredRescuerRoleIsInvalid(t *testing.T) {
	if Role("rescuer").Valid() {
		t.Error(`role "rescuer" must not be valid`)
	}
	if _, err := ParseCatalog([]byte("schema: foreman.skills/2\nroles:\n  - role: rescuer\n    model: opus\n")); err == nil {
		t.Error("a catalog naming the rescuer role must be refused")
	}
}
