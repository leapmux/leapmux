package developertools

type accountSearchPath struct {
	directories     []string
	discovery       []string
	extensions      []string
	precedenceKnown bool
}

func (h *Host) searchPath(account Account) accountSearchPath {
	runtimeDir := tabDirectory(h.cfg.Getenv)
	launcher := commandSearchPath(h.cfg.Getenv, runtimeDir)
	if !h.nativeEnvironment {
		return accountSearchPath{
			directories:     launcher,
			discovery:       launcher,
			precedenceKnown: true,
			extensions:      commandPathExtensions(h.cfg.Getenv("PATHEXT")),
		}
	}
	return platformAccountSearchPath(account, launcher, runtimeDir)
}

func (s accountSearchPath) containsDir(dir string) bool {
	for _, entry := range s.directories {
		if sameDirectory(entry, dir) {
			return true
		}
	}
	return false
}

// commandShadowsDestination reports whether winner takes precedence over
// proposed on the account's PATH when the destination directory is on PATH.
func (s accountSearchPath) commandShadowsDestination(winner, proposed, spelling string, destOnPath bool) bool {
	if !s.precedenceKnown || !destOnPath || winner == "" || proposed == "" || sameCommandEntry(winner, proposed) {
		return false
	}
	projected := s.winningCommand(spelling, s.directories, func(path string) bool {
		return sameCommandEntry(path, proposed)
	})
	return sameCommandEntry(winner, projected)
}
