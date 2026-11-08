package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A Python task must be able to `import notify` no matter where it runs. The
// Node wrapper cd's into dir_scripts first, so relying on the working directory
// breaks as soon as a task sets work_dir; putting the directories on PYTHONPATH
// also makes packages installed by the dependence page (data/deps) importable.
func TestBuildEnvPutsScriptAndDepPathsOnPythonPath(t *testing.T) {
	r, cfg := newExecRoot(t, nil)

	entries := r.buildEnv(&Plan{Script: "demo.py"}, nil)
	var pythonPath string
	for _, item := range entries {
		if strings.HasPrefix(item, "PYTHONPATH=") {
			pythonPath = strings.TrimPrefix(item, "PYTHONPATH=")
		}
	}
	if pythonPath == "" {
		t.Fatal("PYTHONPATH is not set for a Python task")
	}
	for _, want := range []string{
		filepath.ToSlash(cfg.ScriptPath),
		filepath.ToSlash(cfg.DepPath),
	} {
		found := false
		for _, entry := range strings.Split(pythonPath, string(os.PathListSeparator)) {
			if strings.EqualFold(filepath.ToSlash(entry), want) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("PYTHONPATH %q does not contain %q", pythonPath, want)
		}
	}
}

// The boot probe is how "脚本通知没发出来" gets an answer without asking the
// operator to run anything: it reports the interpreter plus whether notify and
// requests resolve. It must not fail just because requests is absent - the
// preload bridges it.
func TestProbePythonEnvReportsNotifyModule(t *testing.T) {
	r, cfg := newExecRoot(t, nil)
	if r.python == "" {
		t.Skip("python is not installed")
	}
	writeFile(t, filepath.Join(cfg.ScriptPath, "notify.py"),
		"def send(title, content):\n    return True\n")

	report, err := r.ProbePythonEnv(context.Background())
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if strings.TrimSpace(report.Executable) == "" {
		t.Error("probe did not report the interpreter")
	}
	if strings.TrimSpace(report.Notify) == "" {
		t.Errorf("probe did not find notify.py in %s", cfg.ScriptPath)
	}
	if report.NotifyError != "" {
		t.Errorf("import notify failed: %s", report.NotifyError)
	}
}
