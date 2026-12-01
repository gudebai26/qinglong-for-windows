//go:build !windows

package platform

// pythonInstallCandidates is empty off Windows: the interpreter is always on
// PATH there (or the panel cannot start at all), and Python installs do not
// have a registry to consult.
func pythonInstallCandidates() []string { return nil }
