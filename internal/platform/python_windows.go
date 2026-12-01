//go:build windows

package platform

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// pythonInstallCandidates lists python.exe paths registered by the official
// installer and found in its default directories, newest version first.
func pythonInstallCandidates() []string {
	type entry struct {
		version string
		path    string
	}
	seen := map[string]struct{}{}
	entries := make([]entry, 0, 4)

	add := func(version, path string) {
		if path == "" {
			return
		}
		path = filepath.Clean(path)
		if _, ok := seen[strings.ToLower(path)]; ok {
			return
		}
		seen[strings.ToLower(path)] = struct{}{}
		entries = append(entries, entry{version: version, path: path})
	}

	// PEP 514: HKLM for all users, HKCU for a per-user install. The version key
	// is "3.12" and either ExecutablePath or the install directory is present.
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		core, err := registry.OpenKey(root, `SOFTWARE\Python\PythonCore`, registry.READ)
		if err != nil {
			continue
		}
		versions, err := core.ReadSubKeyNames(-1)
		if err != nil {
			core.Close()
			continue
		}
		for _, version := range versions {
			install, err := registry.OpenKey(core, version+`\InstallPath`, registry.READ)
			if err != nil {
				continue
			}
			if exe, _, err := install.GetStringValue("ExecutablePath"); err == nil {
				add(version, exe)
			}
			if dir, _, err := install.GetStringValue(""); err == nil {
				add(version, filepath.Join(dir, "python.exe"))
			}
			install.Close()
		}
		core.Close()
	}

	// The installer's own default locations, for installs whose registry entry
	// was removed by a repair or a portable extraction.
	var patterns []string
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		patterns = append(patterns, filepath.Join(local, "Programs", "Python", "Python3*"))
	}
	for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), `C:\`} {
		if base != "" {
			patterns = append(patterns, filepath.Join(base, "Python3*"))
		}
	}
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			continue
		}
		for _, dir := range matches {
			add(strings.TrimPrefix(filepath.Base(dir), "Python"), filepath.Join(dir, "python.exe"))
		}
	}

	sort.SliceStable(entries, func(i, j int) bool {
		return compareVersion(entries[i].version, entries[j].version) > 0
	})
	paths := make([]string, 0, len(entries))
	for _, item := range entries {
		paths = append(paths, item.path)
	}
	return paths
}

// compareVersion compares "3.12"/"312" style versions numerically so 3.12 wins
// over 3.9, unlike a plain string comparison.
func compareVersion(a, b string) int {
	left, right := versionNumbers(a), versionNumbers(b)
	for i := 0; i < len(left) || i < len(right); i++ {
		var l, r int
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		if l != r {
			if l > r {
				return 1
			}
			return -1
		}
	}
	return 0
}

func versionNumbers(value string) []int {
	fields := strings.FieldsFunc(value, func(r rune) bool { return r < '0' || r > '9' })
	numbers := make([]int, 0, len(fields))
	for _, field := range fields {
		if parsed, err := strconv.Atoi(field); err == nil {
			numbers = append(numbers, parsed)
		}
	}
	return numbers
}
