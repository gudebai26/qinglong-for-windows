package platform

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// FindPython returns a Python interpreter that actually runs, or "" when none
// is usable.
//
// PATH is tried first, because that is what the Node panel used (`python3` then
// `python`). On Windows that is not enough: the official installer does not add
// itself to PATH unless the box was ticked, and `%LOCALAPPDATA%\Microsoft\
// WindowsApps\python.exe` is an App Execution Alias that only opens the Store.
// So the registry entries and the default install directories are consulted
// next, and every candidate is executed once - a stub passes LookPath but
// produces no version.
func FindPython() string {
	for _, name := range []string{"python3", "python"} {
		if path, err := exec.LookPath(name); err == nil && usablePython(path) {
			return path
		}
	}
	for _, path := range pythonInstallCandidates() {
		if usablePython(path) {
			return path
		}
	}
	return ""
}

// usablePython runs the interpreter once. It also skips the zero-byte App
// Execution Alias up front so a machine without Python does not flash the
// Microsoft Store window during start-up.
func usablePython(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, path,
		"-c", "import sys; print('%d.%d' % sys.version_info[:2])").Output()
	if err != nil {
		return false
	}
	// "3.12" - a stub prints nothing, and a wrapper that echoes an error does
	// not contain a digit-dot-digit pair at the start.
	text := strings.TrimSpace(string(output))
	dot := strings.IndexByte(text, '.')
	return dot > 0 && dot < len(text)-1
}
