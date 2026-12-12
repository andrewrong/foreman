package check

import "testing"

// A log that says a tool could not be installed or fetched (mise or npm on a
// network the sandbox does not give) is the machine's failure, not the code's:
// it is environment-class, so it waits and ends in a foreman fault (D-381).
func TestEnvclassToolInstall(t *testing.T) {
	t.Parallel()
	for log, want := range map[string]bool{
		"mise ERROR Failed to install tools: node@22.1.0\nmise ERROR error sending request for url (https://nodejs.org)": true,
		"mise ERROR failed to download https://github.com/x/releases/download/v1/x.tar.gz":                               true,
		"npm error code ENOTFOUND\nnpm error network request to https://registry.npmjs.org/x failed":                     true,
		"npm ERR! code EAI_AGAIN":     true,
		"mise ERROR no tasks defined": false,
		"npm error code E404":         false,
	} {
		if got := EnvSignature(log) != ""; got != want {
			t.Errorf("EnvSignature(%q) set = %v, want %v", log, got, want)
		}
	}
}
