package ship

import (
	"strings"
	"testing"
	"time"
)

// onlyDeployRig is a rig that only deploys the current dev head.
func onlyDeployRig(t *testing.T) (*rig, string) {
	t.Helper()
	r := newRig(t)
	r.OnlyDeploy = true
	return r, must(t, r.work, "rev-parse", "HEAD")
}

// test:ship-verifies-cosourced-services (D-498): every service built from the
// same repository and ref is verified, and each one is reported with its name,
// version and health; the run is green only when all of them are.
func TestShipVerifiesCosourcedServices(t *testing.T) {
	r, head := onlyDeployRig(t)
	r.dep.services = [][]Current{{
		{Service: "foreman", SHA: head, Healthy: true},
		{Service: "foreman-web", SHA: head, Healthy: true},
	}}
	if code := r.run(t); code != ExitOK {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	if r.dep.deployed != 1 {
		t.Errorf("deploy requested %d times, want one request for all services", r.dep.deployed)
	}
	out := r.out.String()
	for _, want := range []string{"foreman " + head[:7] + " healthy", "foreman-web " + head[:7] + " healthy"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// test:ship-cosourced-lagging-service-fails (D-498): one service that stays on
// the old release is exit 30 naming it, even though the others are live.
func TestShipCosourcedLaggingServiceFails(t *testing.T) {
	r, head := onlyDeployRig(t)
	r.dep.services = [][]Current{{
		{Service: "foreman", SHA: head, Healthy: true},
		{Service: "foreman-web", SHA: "oldoldold", Healthy: true},
	}}
	stop := drive(r.clk, 5*time.Second)
	defer stop()
	if code := r.run(t); code != ExitDeploy {
		t.Fatalf("exit %d, want %d:\n%s", code, ExitDeploy, r.out)
	}
	out := r.out.String()
	if !strings.Contains(out, "foreman-web") || !strings.Contains(out, "oldoldo") {
		t.Errorf("failure does not name the lagging service and its version:\n%s", out)
	}
	if strings.Contains(out, "deployed and healthy") {
		t.Errorf("reported success:\n%s", out)
	}
}

// test:ship-cosourced-unhealthy-service-fails (D-498): a service on the new
// release whose health check fails is exit 30 naming it and the detail.
func TestShipCosourcedUnhealthyServiceFails(t *testing.T) {
	r, head := onlyDeployRig(t)
	r.dep.services = [][]Current{{
		{Service: "foreman", SHA: head, Healthy: true},
		{Service: "foreman-web", SHA: head, Healthy: false, Detail: "health check at http://web/healthz failing"},
	}}
	stop := drive(r.clk, 5*time.Second)
	defer stop()
	if code := r.run(t); code != ExitDeploy {
		t.Fatalf("exit %d, want %d:\n%s", code, ExitDeploy, r.out)
	}
	out := r.out.String()
	if !strings.Contains(out, "foreman-web") || !strings.Contains(out, "health check at http://web/healthz failing") {
		t.Errorf("failure does not name the unhealthy service:\n%s", out)
	}
}

// A service that catches up within verify_timeout is accepted: the poll keeps
// going until every service is live, not only the first.
func TestShipCosourcedWaitsForSlowService(t *testing.T) {
	r, head := onlyDeployRig(t)
	r.dep.services = [][]Current{
		{{Service: "foreman", SHA: head, Healthy: true}, {Service: "foreman-web", SHA: "old", Healthy: true}},
		{{Service: "foreman", SHA: head, Healthy: true}, {Service: "foreman-web", SHA: head, Healthy: true}},
	}
	stop := drive(r.clk, 5*time.Second)
	defer stop()
	if code := r.run(t); code != ExitOK {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
}
