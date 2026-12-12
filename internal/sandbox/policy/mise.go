package policy

import "fmt"

// MiseDirs are the owner's real mise directories (D-381). The sandbox HOME is a
// run directory, so without them `mise exec` finds no installed tool, believes
// the project's tools are missing and tries to download them.
type MiseDirs struct {
	// Data is mise's data directory (installs, plugins): readable, never
	// writable. The config dir (the owner's global config may carry tokens) and
	// the state dir are not granted; mise's cache and state go to the run's HOME.
	Data string
}

// miseEnv is the mise part of the command environment (D-381). Offline and no
// auto-install make a tool that is not installed fail at once with mise's own
// message instead of a network attempt; the session repo's mise.toml is
// trusted, nothing else. Without mise's data directory (no mise on foremand's
// PATH) none of it applies.
func (in Inputs) miseEnv() map[string]string {
	if in.Mise.Data == "" {
		return nil
	}
	return map[string]string{
		"MISE_DATA_DIR": in.Mise.Data,
		"MISE_OFFLINE":  "1", "MISE_AUTO_INSTALL": "0", "MISE_EXEC_AUTO_INSTALL": "0", "MISE_NOT_FOUND_AUTO_INSTALL": "0",
		"MISE_TRUSTED_CONFIG_PATHS": in.SessionRepo,
	}
}

// checkMise refuses a mise data directory inside a secret directory.
func checkMise(in Inputs) error {
	if in.Mise.Data == "" {
		return nil
	}
	secrets := append(append([]string{}, in.DenyRead...), in.ownerSecrets...)
	if underAny(secrets, in.Mise.Data) {
		return fmt.Errorf("policy: mise data dir %s is inside a secret directory", in.Mise.Data)
	}
	return nil
}
