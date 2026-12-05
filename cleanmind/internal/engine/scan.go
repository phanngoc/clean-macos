// Package engine measures and deletes: rule paths from the knowledge base and build output of
// idle projects. It never follows links and re-checks every path right before deleting.
package engine

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cleanmind/internal/knowledge"
)

// Candidate is one thing that can be cleaned.
type Candidate struct {
	ID           string
	Kind         string // knowledge.KindRule | knowledge.KindArtifact
	Label        string
	Location     string
	Bytes        uint64
	Risk         knowledge.Risk
	Note         string
	Admin        bool
	UserRule     bool
	Project      string
	ArtifactKind string

	targets []target
}

type targetMode int

const (
	contents targetMode = iota // delete what is inside the directory, keep the directory
	file                       // delete this file
	whole                      // delete the directory itself (build output)
)

type target struct {
	path   string
	mode   targetMode
	minAge time.Duration
	// For whole: the manifest names, one of which must still sit next to the directory.
	markers []string
}

type Options struct {
	Rules     []knowledge.Rule
	Artifacts []knowledge.ArtifactKind
	// Only restricts rules to these ids (quick run). Nil means all.
	Only map[string]bool
	// Skip holds ids the user never wants scanned.
	Skip map[string]bool
	// Roots are walked for build output of idle projects.
	Roots    []string
	IdleDays int
	// Known are build-output places remembered from earlier sessions, re-checked directly.
	Known    []knowledge.Place
	Progress func(string)
}

// DefaultRoots are the folders under home where projects usually live.
func DefaultRoots() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	var roots []string
	for _, name := range []string{
		"Documents", "Desktop", "projects", "code", "src", "dev", "workspace", "work", "repos",
		`source\repos`, "git", "github", "Developer",
	} {
		dir := filepath.Join(home, name)
		if isRealDir(dir) {
			roots = append(roots, dir)
		}
	}
	return roots
}

// Scan measures everything the options ask for, largest first.
func Scan(opts Options) []Candidate {
	progress := opts.Progress
	if progress == nil {
		progress = func(string) {}
	}
	now := time.Now()

	var pending []Candidate
	for _, rule := range opts.Rules {
		if opts.Skip[rule.ID] || (opts.Only != nil && !opts.Only[rule.ID]) {
			continue
		}
		pending = append(pending, RuleCandidate(rule))
	}

	idle := time.Duration(opts.IdleDays) * 24 * time.Hour
	seen := map[string]bool{}
	addArtifact := func(c Candidate) {
		key := strings.ToLower(c.Location)
		if !seen[key] && !opts.Skip[c.ID] {
			seen[key] = true
			pending = append(pending, c)
		}
	}
	for _, p := range opts.Known {
		if p.Kind != knowledge.KindArtifact {
			continue
		}
		if c, ok := ArtifactCandidate(p.Location, p.Project, opts.Artifacts); ok && !recentlyModified(c.Project, now.Add(-idle), opts.Artifacts) {
			addArtifact(c)
		}
	}
	if len(opts.Roots) > 0 {
		progress("looking for build output of idle projects")
		for _, c := range findArtifacts(dedupeRoots(opts.Roots), opts.Artifacts, now.Add(-idle)) {
			addArtifact(c)
		}
	}

	progress("measuring " + plural(len(pending), "place"))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i := range pending {
		wg.Add(1)
		slots <- struct{}{}
		go func(c *Candidate) {
			defer wg.Done()
			defer func() { <-slots }()
			c.Bytes = measure(c.targets, now)
		}(&pending[i])
	}
	wg.Wait()

	sort.SliceStable(pending, func(i, j int) bool { return pending[i].Bytes > pending[j].Bytes })
	return pending
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

// --- Rules --------------------------------------------------------------------------------------

// RuleCandidate resolves a rule to the paths it covers on this machine (not yet measured).
func RuleCandidate(rule knowledge.Rule) Candidate {
	c := Candidate{
		ID: rule.ID, Kind: knowledge.KindRule, Label: rule.Label, Risk: rule.Risk, Note: rule.Note,
		Admin: rule.Admin, UserRule: rule.Source != knowledge.SourceBuiltin,
	}
	builtin := rule.Source == knowledge.SourceBuiltin
	minAge := time.Duration(rule.MinAgeHours) * time.Hour

	var patterns []string
	if rule.Action == knowledge.ActionRecycleBin && builtin {
		for _, dir := range recycleBinDirs() {
			patterns = append(patterns, dir)
			c.targets = append(c.targets, target{path: dir, mode: contents})
		}
	}
	for _, spec := range rule.Paths {
		pattern, ok := knowledge.Expand(spec)
		if !ok || knowledge.CheckPattern(pattern, spec.Mode) != nil {
			continue
		}
		patterns = append(patterns, pattern)
		matches := []string{pattern}
		if strings.Contains(pattern, "*") {
			matches, _ = filepath.Glob(pattern)
		}
		for _, match := range matches {
			if spec.Mode == "files" {
				if info, err := os.Lstat(match); err == nil && info.Mode().IsRegular() &&
					knowledge.Protected(filepath.Dir(match), builtin) == nil {
					c.targets = append(c.targets, target{path: match, mode: file})
				}
				continue
			}
			if isRealDir(match) && knowledge.Protected(match, builtin) == nil {
				c.targets = append(c.targets, target{path: match, mode: contents, minAge: minAge})
			}
		}
	}
	if len(patterns) > 0 {
		c.Location = patterns[0]
		if len(patterns) > 1 {
			c.Location += " (+" + strconv.Itoa(len(patterns)-1) + " more)"
		}
	}
	return c
}

// recycleBinDirs are the current user's bin on every drive that has one.
func recycleBinDirs() []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	sid := currentUserSID()
	if sid == "" {
		return nil
	}
	var dirs []string
	for letter := 'C'; letter <= 'Z'; letter++ {
		dir := string(letter) + `:\$Recycle.Bin\` + sid
		if isRealDir(dir) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

func currentUserSID() string {
	out, err := exec.Command("whoami", "/user", "/fo", "csv", "/nh").Output()
	if err != nil {
		return ""
	}
	return parseSID(string(out))
}

// parseSID reads `"domain\user","S-1-5-21-..."`.
func parseSID(csv string) string {
	fields := strings.Split(strings.TrimSpace(csv), ",")
	sid := strings.Trim(fields[len(fields)-1], `" `)
	if !strings.HasPrefix(sid, "S-1-") || strings.ContainsAny(sid, `\/ `) {
		return ""
	}
	return sid
}

// --- Measuring ----------------------------------------------------------------------------------

// isRealDir is true for a directory that is not a symlink or junction.
func isRealDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) == 0
}

func measure(targets []target, now time.Time) uint64 {
	var total uint64
	for _, t := range targets {
		switch t.mode {
		case file:
			if info, err := os.Lstat(t.path); err == nil && info.Mode().IsRegular() {
				total += uint64(info.Size())
			}
		case whole:
			total += treeSize(t.path)
		case contents:
			for _, child := range eligibleChildren(t, now) {
				total += treeSize(child)
			}
		}
	}
	return total
}

// eligibleChildren are the entries of a contents target that a clean would remove.
func eligibleChildren(t target, now time.Time) []string {
	entries, err := os.ReadDir(t.path)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), "desktop.ini") {
			continue
		}
		if t.minAge > 0 {
			info, err := entry.Info()
			if err != nil || now.Sub(info.ModTime()) < t.minAge {
				continue
			}
			// A folder's own timestamp only changes when its direct entries do; a running
			// program may still be writing deeper inside.
			if entry.IsDir() && touchedSince(filepath.Join(t.path, entry.Name()), now.Add(-t.minAge)) {
				continue
			}
		}
		out = append(out, filepath.Join(t.path, entry.Name()))
	}
	return out
}

// touchedSince reports whether anything below dir was modified after cutoff. What cannot be
// read counts as touched: better to leave it.
func touchedSince(dir string, cutoff time.Time) bool {
	touched := false
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			touched = true
			return fs.SkipAll
		}
		if info, err := d.Info(); err != nil || info.ModTime().After(cutoff) {
			touched = true
			return fs.SkipAll
		}
		return nil
	})
	return touched
}

// treeSize sums regular files below path without following links. Unreadable parts count as 0.
//
// Directories are listed in parallel: a cache is hundreds of thousands of small files, and
// listing them one directory at a time is what makes a scan take minutes.
func treeSize(path string) uint64 {
	info, err := os.Lstat(path)
	if err != nil {
		return 0
	}
	if info.Mode().IsRegular() {
		return uint64(info.Size())
	}
	if !isRealDir(path) {
		return 0
	}
	var total atomic.Uint64
	var wg sync.WaitGroup
	var walk func(dir string)
	walk = func(dir string) {
		defer wg.Done()
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		var sum uint64
		for _, entry := range entries {
			switch {
			case entry.IsDir(): // false for links and junctions
				child := filepath.Join(dir, entry.Name())
				wg.Add(1)
				select {
				case walkSlots <- struct{}{}:
					go func() {
						defer func() { <-walkSlots }()
						walk(child)
					}()
				default:
					walk(child)
				}
			case entry.Type().IsRegular():
				if info, err := entry.Info(); err == nil {
					sum += uint64(info.Size())
				}
			}
		}
		total.Add(sum)
	}
	wg.Add(1)
	walk(path)
	wg.Wait()
	return total.Load()
}

// walkSlots bounds the directory listings running at once, across all places being measured.
var walkSlots = make(chan struct{}, 32)

// --- Build output of idle projects --------------------------------------------------------------

func artifactKind(name string, kinds []knowledge.ArtifactKind) *knowledge.ArtifactKind {
	for i := range kinds {
		if kinds[i].Name == name {
			return &kinds[i]
		}
	}
	return nil
}

func hasMarker(dir string, markers []string) bool {
	for _, m := range markers {
		if info, err := os.Lstat(filepath.Join(dir, m)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// ArtifactCandidate builds the candidate for a build-output directory, if it still is one: a
// real directory with a known name and its manifest next to it. project may be empty.
func ArtifactCandidate(path, project string, kinds []knowledge.ArtifactKind) (Candidate, bool) {
	path = filepath.Clean(path)
	kind := artifactKind(filepath.Base(path), kinds)
	parent := filepath.Dir(path)
	if kind == nil || !filepath.IsAbs(path) || !isRealDir(path) || !hasMarker(parent, kind.MarkerList()) {
		return Candidate{}, false
	}
	if project == "" || !knowledge.Within(path, project) {
		project = parent
	}
	return Candidate{
		ID: "artifact:" + path, Kind: knowledge.KindArtifact,
		Label:    kind.Name + " (" + filepath.Base(project) + ")",
		Location: path, Risk: kind.Risk, Note: kind.Note, Project: project, ArtifactKind: kind.Name,
		targets: []target{{path: path, mode: whole, markers: kind.MarkerList()}},
	}, true
}

// findArtifacts walks roots for build output whose project has not changed since cutoff.
// The project is the enclosing git repository inside the root (a monorepo counts as one
// project), else the directory holding the manifest.
func findArtifacts(roots []string, kinds []knowledge.ArtifactKind, cutoff time.Time) []Candidate {
	var found []Candidate
	active := map[string]bool{}
	var walk func(dir, repo string, depth int)
	walk = func(dir, repo string, depth int) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			repo = dir
		}
		for _, entry := range entries {
			name := entry.Name()
			if !entry.IsDir() || name == ".git" { // IsDir is false for links and junctions
				continue
			}
			path := filepath.Join(dir, name)
			if artifactKind(name, kinds) != nil {
				if c, ok := ArtifactCandidate(path, repo, kinds); ok {
					isActive, known := active[c.Project]
					if !known {
						isActive = recentlyModified(c.Project, cutoff, kinds)
						active[c.Project] = isActive
					}
					if !isActive {
						found = append(found, c)
					}
					continue
				}
			}
			// Hidden folders (.vscode, .nvm, .local...) hold installed tools, not projects.
			if strings.HasPrefix(name, ".") || depth >= 8 {
				continue
			}
			walk(path, repo, depth+1)
		}
	}
	for _, root := range roots {
		if isRealDir(root) {
			walk(root, "", 0)
		}
	}
	return found
}

// recentlyModified: the project's git index/HEAD, or any file outside build output and .git,
// changed after cutoff.
func recentlyModified(project string, cutoff time.Time, kinds []knowledge.ArtifactKind) bool {
	for _, name := range []string{"index", "HEAD", filepath.Join("logs", "HEAD")} {
		if info, err := os.Stat(filepath.Join(project, ".git", name)); err == nil && info.ModTime().After(cutoff) {
			return true
		}
	}
	modified := false
	_ = filepath.WalkDir(project, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path != project && (d.Name() == ".git" || artifactKind(d.Name(), kinds) != nil) {
				return fs.SkipDir
			}
			return nil
		}
		if info, err := d.Info(); err == nil && info.ModTime().After(cutoff) {
			modified = true
			return fs.SkipAll
		}
		return nil
	})
	return modified
}

// dedupeRoots drops roots nested in another root (the outer walk covers them).
func dedupeRoots(roots []string) []string {
	cleaned := make([]string, 0, len(roots))
	for _, r := range roots {
		if abs, err := filepath.Abs(r); err == nil {
			cleaned = append(cleaned, abs)
		}
	}
	sort.Slice(cleaned, func(i, j int) bool { return len(cleaned[i]) < len(cleaned[j]) })
	var kept []string
	for _, r := range cleaned {
		nested := false
		for _, k := range kept {
			if knowledge.Within(r, k) {
				nested = true
				break
			}
		}
		if !nested {
			kept = append(kept, r)
		}
	}
	return kept
}
