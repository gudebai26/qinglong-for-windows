package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// PythonEnv is what a Python task sees at start-up. Every field answers a
// question that used to be invisible from the panel: a script notifies through
// `import notify`, so a missing module - or a notify.py whose `import requests`
// fails because only curl_cffi is installed - makes the script fall back to a
// stub that just prints, and the notification never leaves the machine.
type PythonEnv struct {
	Executable string `json:"executable"`
	Notify     string `json:"notify"`
	Requests   string `json:"requests"`
	// Bridge names the module standing in for requests when it is not installed
	// (the preload registers curl_cffi.requests under that name).
	Bridge   string `json:"requests_bridge"`
	CurlCFFI string `json:"curl_cffi"`
	// NotifyError holds the exception `import notify` raised, if any. A script
	// with `except ImportError: 用只打印的假通知器` hides exactly this.
	NotifyError string `json:"notify_error"`
}

// ProbePythonEnv resolves the interpreter and the modules above with the same
// environment a task gets. It runs once at boot; the probe also triggers
// sitecustomize, so any diagnostics the preload printed land in the output.
func (r *Runner) ProbePythonEnv(ctx context.Context) (PythonEnv, error) {
	report := PythonEnv{Executable: r.python}
	if r.python == "" {
		return report, errors.New("no python interpreter in PATH")
	}

	// find_spec does not execute the modules, so a broken notify.py reports as
	// present and the caller can tell "missing file" from "import failed".
	const script = `import importlib.util, json, sys
out = {"executable": sys.executable, "notify": "", "requests": "", "requests_bridge": "",
       "curl_cffi": "", "notify_error": ""}
for name in ("notify", "curl_cffi"):
    try:
        spec = importlib.util.find_spec(name)
    except Exception:
        spec = None
    out[name] = getattr(spec, "origin", None) or ""
try:
    import notify as _notify  # noqa: F401
except Exception as error:
    out["notify_error"] = type(error).__name__ + ": " + str(error)
current = sys.modules.get("requests")
if current is not None:
    # sitecustomize registers curl_cffi.requests when the real one is missing,
    # so report both facts: usable, but bridged.
    out["requests"] = "ready"
    out["requests_bridge"] = "" if current.__name__ == "requests" else current.__name__
else:
    try:
        spec = importlib.util.find_spec("requests")
    except Exception:
        spec = None
    out["requests"] = getattr(spec, "origin", None) or ""
print("QLPYENV=" + json.dumps(out))
`

	env := newEnvList(os.Environ())
	env.Set("QL_DIR", filepath.ToSlash(r.cfg.RootPath))
	env.Set("QL_DATA_DIR", filepath.ToSlash(r.cfg.DataPath))
	env.Set("PYTHONIOENCODING", "utf-8")
	// Same order buildEnv uses for a Python task, so the answer matches what a
	// real run will see.
	env.PrependPathList("PYTHONPATH",
		filepath.ToSlash(r.preloadDir),
		filepath.ToSlash(r.cfg.ConfigPath),
		filepath.ToSlash(r.cfg.ScriptPath),
		filepath.ToSlash(r.cfg.DepPath),
	)

	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, r.python, "-c", script)
	cmd.Dir = r.cfg.ScriptPath
	cmd.Env = env.Slice()
	output, err := cmd.CombinedOutput()
	if err != nil {
		return report, fmt.Errorf("python probe: %w (output: %s)", err,
			strings.TrimSpace(string(output)))
	}
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "QLPYENV=") {
			continue
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "QLPYENV=")), &report); err != nil {
			return report, fmt.Errorf("decode python probe: %w", err)
		}
		return report, nil
	}
	return report, errors.New("python probe printed no result")
}
