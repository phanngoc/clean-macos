package knowledge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var envRef = regexp.MustCompile(`%([A-Za-z_][A-Za-z0-9_()]*)%`)

// Expand resolves a path spec to a path (possibly still holding * wildcards). It reports false
// when a variable it needs is not set: the rule then does not apply on this machine.
func Expand(p PathSpec) (string, bool) {
	if p.Env != "" {
		if v := os.Getenv(p.Env); v != "" {
			return filepath.Clean(v), true
		}
	}
	ok := true
	out := envRef.ReplaceAllStringFunc(p.Value, func(ref string) string {
		v := os.Getenv(ref[1 : len(ref)-1])
		if v == "" {
			ok = false
		}
		return v
	})
	if !ok || out == "" {
		return "", false
	}
	if out == "~" || strings.HasPrefix(out, "~/") || strings.HasPrefix(out, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false
		}
		out = filepath.Join(home, out[1:])
	}
	return filepath.Clean(out), true
}

// CheckPattern refuses a directory pattern that ends in a wildcard: "everything under X" is
// never a cache. A wildcard may only stand for a segment in the middle (Profiles\*\Cache).
// File patterns (mode "files") name files, so there the last segment may hold a wildcard.
func CheckPattern(pattern, mode string) error {
	if mode != "files" && strings.Contains(filepath.Base(pattern), "*") {
		return fmt.Errorf("%s: a directory pattern cannot end in a wildcard", pattern)
	}
	return nil
}

// Within reports whether child is parent or below it (case-insensitive on Windows).
func Within(child, parent string) bool {
	child, parent = filepath.Clean(child), filepath.Clean(parent)
	if runtime.GOOS == "windows" {
		child, parent = strings.ToLower(child), strings.ToLower(parent)
	}
	if child == parent {
		return true
	}
	if !strings.HasSuffix(parent, string(filepath.Separator)) {
		parent += string(filepath.Separator)
	}
	return strings.HasPrefix(child, parent)
}

// personalDirs are never emptied by a rule, whoever wrote it.
var personalDirs = []string{"Documents", "Desktop", "Downloads", "Pictures", "Music", "Videos"}

// appDataRoots may hold caches, but are not caches themselves.
var appDataRoots = []string{"AppData", `AppData\Local`, `AppData\Roaming`, `AppData\LocalLow`}

// Protected returns an error when a rule must not empty dir. Built-in rules may reach into
// Windows and ProgramData (their paths are reviewed); loaded rules may not.
//
// This guards rules, which delete the *contents* of a directory. Project build output is
// guarded differently (by name and manifest), since projects do live under Documents.
func Protected(dir string, builtin bool) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("%s: not an absolute path", dir)
	}
	dir = filepath.Clean(dir)
	rest := strings.Trim(dir[len(filepath.VolumeName(dir)):], `\/`)
	if rest == "" {
		return fmt.Errorf("%s: a drive root", dir)
	}
	if !strings.ContainsAny(rest, `\/`) {
		return fmt.Errorf("%s: a top-level folder", dir)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if Within(home, dir) {
			return fmt.Errorf("%s: the home directory or above it", dir)
		}
		// ~/.ssh, ~/.aws, ~/.kube... sit right under home; only reviewed rules may name one.
		if !builtin && strings.EqualFold(filepath.Dir(dir), filepath.Clean(home)) {
			return fmt.Errorf("%s: directly under the home directory (point at a cache folder inside it)", dir)
		}
		for _, name := range personalDirs {
			if Within(dir, filepath.Join(home, name)) {
				return fmt.Errorf("%s: inside the personal folder %s", dir, name)
			}
		}
		for _, name := range appDataRoots {
			if strings.EqualFold(dir, filepath.Join(home, name)) {
				return fmt.Errorf("%s: holds application data, not only caches", dir)
			}
		}
		if rel, err := filepath.Rel(home, dir); err == nil && strings.HasPrefix(strings.ToLower(rel), "onedrive") {
			return fmt.Errorf("%s: inside OneDrive", dir)
		}
	}
	for _, v := range []string{"SystemRoot", "ProgramFiles", "ProgramFiles(x86)", "ProgramData"} {
		root := os.Getenv(v)
		if root == "" {
			continue
		}
		if strings.EqualFold(dir, filepath.Clean(root)) {
			return fmt.Errorf("%s: a system folder", dir)
		}
		if !builtin && Within(dir, root) {
			return fmt.Errorf("%s: inside the system folder %s", dir, root)
		}
	}
	if root := os.Getenv("SystemRoot"); root != "" && Within(dir, filepath.Join(root, "System32")) {
		return errors.New(dir + ": inside System32")
	}
	return nil
}
