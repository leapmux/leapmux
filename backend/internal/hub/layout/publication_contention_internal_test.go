package layout

// WithUserLockContention installs a test observer for the user layout lock.
func WithUserLockContention(observe func()) EngineOption {
	return func(e *Engine) { e.onUserLockContention = observe }
}
