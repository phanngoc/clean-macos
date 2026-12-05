package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"cleanmind/internal/knowledge"
)

func write(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

func age(t *testing.T, path string, by time.Duration) {
	t.Helper()
	old := time.Now().Add(-by)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func userRule(id string, minAgeHours int, paths ...knowledge.PathSpec) knowledge.Rule {
	return knowledge.Rule{ID: id, Label: id, Risk: knowledge.Safe, MinAgeHours: minAgeHours, Paths: paths, Source: knowledge.SourceUser}
}

var kinds = []knowledge.ArtifactKind{
	{Name: "node_modules", Markers: "package.json", Risk: knowledge.Safe},
	{Name: ".venv", Markers: "pyproject.toml, requirements.txt", Risk: knowledge.Review},
}

func TestRuleDeletesContentsButKeepsTheDirectory(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(root, "app", "cache")
	write(t, filepath.Join(cache, "a.bin"), 1000)
	write(t, filepath.Join(cache, "sub", "deep", "b.bin"), 500)
	write(t, filepath.Join(root, "app", "settings.json"), 77)

	found := Scan(Options{Rules: []knowledge.Rule{userRule("custom:app", 0, knowledge.PathSpec{Value: cache})}})
	if len(found) != 1 || found[0].Bytes != 1500 || !found[0].UserRule {
		t.Fatalf("%+v", found)
	}
	if dry := Clean(found[0], true); dry.Freed != 1500 || !exists(filepath.Join(cache, "a.bin")) {
		t.Fatalf("dry run must report and not delete: %+v", dry)
	}
	result := Clean(found[0], false)
	if !result.OK || result.Freed != 1500 || result.Before != 1500 {
		t.Fatalf("%+v", result)
	}
	if !exists(cache) || exists(filepath.Join(cache, "sub")) || !exists(filepath.Join(root, "app", "settings.json")) {
		t.Error("contents must go, the directory and its siblings must stay")
	}
}

func TestMinAgeProtectsRecentEntries(t *testing.T) {
	temp := filepath.Join(t.TempDir(), "temp", "files")
	write(t, filepath.Join(temp, "old.tmp"), 300)
	write(t, filepath.Join(temp, "olddir", "x"), 200)
	write(t, filepath.Join(temp, "fresh.tmp"), 4000)
	// An old-looking folder a running program still writes into, deep inside.
	write(t, filepath.Join(temp, "inuse", "session", "old.log"), 7000)
	write(t, filepath.Join(temp, "inuse", "session", "live.log"), 9000)
	age(t, filepath.Join(temp, "inuse", "session", "old.log"), 48*time.Hour)
	age(t, filepath.Join(temp, "inuse", "session"), 48*time.Hour)
	age(t, filepath.Join(temp, "inuse"), 48*time.Hour)
	age(t, filepath.Join(temp, "old.tmp"), 48*time.Hour)
	age(t, filepath.Join(temp, "olddir", "x"), 48*time.Hour)
	age(t, filepath.Join(temp, "olddir"), 48*time.Hour)

	c := RuleCandidate(userRule("custom:temp", 24, knowledge.PathSpec{Value: temp}))
	if got := measure(c.targets, time.Now()); got != 500 {
		t.Fatalf("only old entries count: %d", got)
	}
	if r := Clean(c, false); r.Freed != 500 || !r.OK {
		t.Fatalf("%+v", r)
	}
	if !exists(filepath.Join(temp, "inuse", "session", "old.log")) {
		t.Error("a folder with a recently written file inside must be left alone as a whole")
	}
	if !exists(filepath.Join(temp, "fresh.tmp")) || exists(filepath.Join(temp, "old.tmp")) || exists(filepath.Join(temp, "olddir")) {
		t.Error("fresh entries must survive, old ones must go")
	}
}

func TestGlobAndFilesMode(t *testing.T) {
	root := filepath.Join(t.TempDir(), "browser", "data")
	write(t, filepath.Join(root, "Default", "Cache", "f1"), 100)
	write(t, filepath.Join(root, "Profile 1", "Cache", "f2"), 200)
	write(t, filepath.Join(root, "Default", "Bookmarks"), 50)
	write(t, filepath.Join(root, "thumbcache_32.db"), 10)
	write(t, filepath.Join(root, "thumbcache_96.db"), 20)
	write(t, filepath.Join(root, "other.db"), 999)

	c := RuleCandidate(userRule("custom:browser", 0,
		knowledge.PathSpec{Value: filepath.Join(root, "*", "Cache")},
		knowledge.PathSpec{Value: filepath.Join(root, "thumbcache_*.db"), Mode: "files"},
		knowledge.PathSpec{Value: filepath.Join(root, "missing")},
	))
	if r := Clean(c, false); r.Freed != 330 || !r.OK {
		t.Fatalf("%+v", r)
	}
	for _, keep := range []string{"Default/Bookmarks", "other.db", "Default/Cache", "Profile 1/Cache"} {
		if !exists(filepath.Join(root, filepath.FromSlash(keep))) {
			t.Errorf("%s must stay", keep)
		}
	}
	if exists(filepath.Join(root, "thumbcache_32.db")) || exists(filepath.Join(root, "Default", "Cache", "f1")) {
		t.Error("matched files and cache contents must go")
	}
	if !strings.Contains(c.Location, "(+2 more)") {
		t.Errorf("location: %s", c.Location)
	}
}

func TestProtectedPathsAreNeverTargets(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	c := RuleCandidate(userRule("custom:evil", 0,
		knowledge.PathSpec{Value: filepath.Join(home, "Documents")},
		knowledge.PathSpec{Value: home},
		knowledge.PathSpec{Value: filepath.Join(home, "*")},
		knowledge.PathSpec{Value: filepath.Join(home, ".ssh")},
		knowledge.PathSpec{Value: filepath.Join(home, ".ssh", "*"), Mode: "files"},
		knowledge.PathSpec{Value: filepath.Join(home, "*", "*")},
	))
	if len(c.targets) != 0 {
		t.Fatalf("protected folders became targets: %+v", c.targets)
	}
}

func TestLinksAreNotFollowed(t *testing.T) {
	root := t.TempDir()
	precious := filepath.Join(root, "precious", "data")
	write(t, filepath.Join(precious, "thesis.docx"), 4242)
	cache := filepath.Join(root, "app", "cache")
	write(t, filepath.Join(cache, "junk"), 10)
	if !link(precious, filepath.Join(cache, "link")) {
		t.Skip("cannot create links here")
	}
	c := RuleCandidate(userRule("custom:app", 0, knowledge.PathSpec{Value: cache}))
	if got := measure(c.targets, time.Now()); got != 10 {
		t.Errorf("a link's target must not be counted: %d", got)
	}
	Clean(c, false)
	if !exists(filepath.Join(precious, "thesis.docx")) {
		t.Fatal("deleting a cache followed a link out of it")
	}
	if exists(filepath.Join(cache, "link")) {
		t.Error("the link itself should be removed")
	}
	// A link in place of the cache directory itself is not a target at all.
	linked := filepath.Join(root, "app", "linked-cache")
	if link(precious, linked) {
		if c := RuleCandidate(userRule("custom:l", 0, knowledge.PathSpec{Value: linked})); len(c.targets) != 0 {
			t.Error("a linked directory must not become a target")
		}
	}
}

// link makes a symlink, or on Windows without that privilege a junction.
func link(target, path string) bool {
	if os.Symlink(target, path) == nil {
		return true
	}
	return runtime.GOOS == "windows" && exec.Command("cmd", "/c", "mklink", "/J", path, target).Run() == nil
}

// project lays out an idle or active project with node_modules.
func project(t *testing.T, dir string, idle bool) {
	t.Helper()
	write(t, filepath.Join(dir, "package.json"), 20)
	write(t, filepath.Join(dir, "src", "index.js"), 30)
	write(t, filepath.Join(dir, "node_modules", "lib", "index.js"), 5000)
	if idle {
		for _, f := range []string{"package.json", filepath.Join("src", "index.js")} {
			age(t, filepath.Join(dir, f), 90*24*time.Hour)
		}
	}
}

func TestBuildOutputOnlyOfIdleProjects(t *testing.T) {
	root := t.TempDir()
	project(t, filepath.Join(root, "idle"), true)
	project(t, filepath.Join(root, "active"), false)
	project(t, filepath.Join(root, ".tools", "hidden"), true)                     // installed tool, not a project
	write(t, filepath.Join(root, "notes", "node_modules", "x"), 100)              // no package.json next to it
	write(t, filepath.Join(root, "idle", "node_modules", "p", "package.json"), 1) // nested manifests are not projects
	// A monorepo is one project: recent work anywhere keeps all of its build output.
	mono := filepath.Join(root, "mono")
	project(t, filepath.Join(mono, "packages", "a"), true)
	write(t, filepath.Join(mono, ".git", "HEAD"), 10)
	write(t, filepath.Join(mono, "packages", "b", "main.go"), 10)

	found := Scan(Options{Artifacts: kinds, Roots: []string{root, filepath.Join(root, "idle")}, IdleDays: 30})
	if len(found) != 1 {
		t.Fatalf("want only the idle project, got %+v", found)
	}
	c := found[0]
	want := filepath.Join(root, "idle", "node_modules")
	if c.ID != "artifact:"+want || c.Label != "node_modules (idle)" || c.Project != filepath.Join(root, "idle") || c.Bytes != 5001 {
		t.Errorf("%+v", c)
	}

	if r := Clean(c, false); !r.OK || r.Freed != 5001 {
		t.Fatalf("%+v", r)
	}
	if exists(want) || !exists(filepath.Join(root, "idle", "src", "index.js")) {
		t.Error("build output must go as a whole, sources must stay")
	}
}

func TestArtifactGuards(t *testing.T) {
	root := t.TempDir()
	project(t, filepath.Join(root, "app"), true)
	modules := filepath.Join(root, "app", "node_modules")

	if _, ok := ArtifactCandidate(filepath.Join(root, "app", "src"), "", kinds); ok {
		t.Error("only known build-output names qualify")
	}
	if _, ok := ArtifactCandidate(filepath.Join(root, "nowhere", "node_modules"), "", kinds); ok {
		t.Error("a missing directory does not qualify")
	}
	c, ok := ArtifactCandidate(modules, filepath.Join(root, "elsewhere"), kinds)
	if !ok || c.Project != filepath.Join(root, "app") {
		t.Fatalf("a project that does not contain the path falls back to the parent: %+v", c)
	}
	// The manifest disappears between scan and clean: refuse.
	if err := os.Remove(filepath.Join(root, "app", "package.json")); err != nil {
		t.Fatal(err)
	}
	if r := Clean(c, false); r.OK || r.Freed != 0 || !exists(modules) {
		t.Errorf("must not delete once the manifest is gone: %+v", r)
	}
}

func TestQuickScanRechecksKnownBuildOutput(t *testing.T) {
	root := t.TempDir()
	project(t, filepath.Join(root, "idle"), true)
	project(t, filepath.Join(root, "active"), false)
	known := func(name string) knowledge.Place {
		dir := filepath.Join(root, name)
		return knowledge.Place{ID: "artifact:" + filepath.Join(dir, "node_modules"), Kind: knowledge.KindArtifact,
			Location: filepath.Join(dir, "node_modules"), Project: dir}
	}
	found := Scan(Options{Artifacts: kinds, IdleDays: 30, Known: []knowledge.Place{known("idle"), known("active"), known("deleted")}})
	if len(found) != 1 || found[0].Project != filepath.Join(root, "idle") {
		t.Fatalf("%+v", found)
	}
}

func TestOnlyAndSkip(t *testing.T) {
	root := filepath.Join(t.TempDir(), "x")
	var rules []knowledge.Rule
	for _, name := range []string{"a", "b", "c"} {
		write(t, filepath.Join(root, name, "cache", "f"), 10)
		rules = append(rules, userRule("custom:"+name, 0, knowledge.PathSpec{Value: filepath.Join(root, name, "cache")}))
	}
	found := Scan(Options{Rules: rules, Only: map[string]bool{"custom:a": true, "custom:b": true}, Skip: map[string]bool{"custom:b": true}})
	if len(found) != 1 || found[0].ID != "custom:a" {
		t.Fatalf("%+v", found)
	}
}

func TestParseSID(t *testing.T) {
	if got := parseSID("\"corp\\someone\",\"S-1-5-21-1-2-3-1001\"\r\n"); got != "S-1-5-21-1-2-3-1001" {
		t.Errorf("got %q", got)
	}
	for _, bad := range []string{"", "ERROR: nope", `"a","..\..\Windows"`} {
		if got := parseSID(bad); got != "" {
			t.Errorf("%q parsed as %q", bad, got)
		}
	}
}

func TestDedupeRoots(t *testing.T) {
	root := t.TempDir()
	got := dedupeRoots([]string{filepath.Join(root, "a", "b"), filepath.Join(root, "a"), filepath.Join(root, "ab")})
	if len(got) != 2 || got[0] != filepath.Join(root, "a") || got[1] != filepath.Join(root, "ab") {
		t.Errorf("%v", got)
	}
}
