package stages

import ctxmd "github.com/andrewrong/foreman/internal/stage/context"

// ProdSockets opens and closes the per-session socket the foreman prod CLI of
// a session talks to (D-337); the daemon serves it.
type ProdSockets interface {
	Open(runID, dir string) (string, error)
	Close(runID string)
}

// ProdSockEnv is the variable that tells a session where its prod socket is.
const ProdSockEnv = "FOREMAN_PROD_SOCK"

// ProdUnavailableEnv carries, in English, why foreman prod cannot work in the
// session; the CLI prints it instead of guessing (D-339).
const ProdUnavailableEnv = "FOREMAN_PROD_UNAVAILABLE"

// openProdSock gives the session its prod socket and says in the environment
// when the session cannot use it. Best effort: a session without the socket
// works, only foreman prod does not.
func (s Session) openProdSock(prep *ctxmd.Prepared, runID string) {
	if s.ProdSocks == nil {
		return
	}
	env := make(map[string]string, len(prep.Inv.Env)+2)
	for k, v := range prep.Inv.Env {
		env[k] = v
	}
	path, err := s.ProdSocks.Open(runID, prep.Policy.RunTmp())
	if err != nil {
		env[ProdUnavailableEnv] = "the daemon could not open the session's prod socket: " + err.Error()
	} else {
		env[ProdSockEnv] = path
		if !prep.Policy.LocalBind() {
			// The sandbox only lets a session reach the socket with loopback binding on (D-337 5).
			env[ProdUnavailableEnv] = "project access.local_bind is off, so the sandbox hides the session's prod socket; the owner can turn it on for this project"
		}
	}
	prep.Inv.Env = env
}
