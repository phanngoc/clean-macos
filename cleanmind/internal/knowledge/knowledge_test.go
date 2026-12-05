package knowledge

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBuiltinCatalogIsValid(t *testing.T) {
	catalog, err := Parse(windows11)
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Rules) < 20 || len(catalog.Artifacts) < 5 {
		t.Fatalf("catalog looks truncated: %d rules, %d artifacts", len(catalog.Rules), len(catalog.Artifacts))
	}
	seen := map[string]bool{}
	for _, r := range catalog.Rules {
		if seen[r.ID] {
			t.Errorf("duplicate rule id %s", r.ID)
		}
		seen[r.ID] = true
		if r.Label == "" || !r.Risk.Valid() || r.Note == "" {
			t.Errorf("rule %s: label, risk and note are required", r.ID)
		}
		if len(r.Paths) == 0 && r.Action == "" {
			t.Errorf("rule %s has nothing to clean", r.ID)
		}
	}
}

func TestBuiltinPathsAreNotProtected(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("catalog is for Windows")
	}
	catalog, _ := Parse(windows11)
	for _, r := range catalog.Rules {
		for _, p := range r.Paths {
			path, ok := Expand(p)
			if !ok {
				continue
			}
			if p.Mode == "files" {
				path = filepath.Dir(path)
			}
			if err := Protected(path, true); err != nil {
				t.Errorf("rule %s: %v", r.ID, err)
			}
		}
	}
}

func TestProtectedRefusesPersonalAndSystemFolders(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows paths")
	}
	home, _ := os.UserHomeDir()
	system := os.Getenv("SystemRoot")
	refused := []string{
		`C:\`, `C:\Users`, home, filepath.Dir(home),
		filepath.Join(home, "Documents"), filepath.Join(home, "Documents", "projects", "x"),
		filepath.Join(home, "Desktop", "stuff"), filepath.Join(home, "Downloads"),
		filepath.Join(home, "AppData"), filepath.Join(home, "AppData", "Local"), filepath.Join(home, "AppData", "Roaming"),
		filepath.Join(home, "OneDrive", "cache"), filepath.Join(home, "OneDrive - Work", "cache"),
		system, filepath.Join(system, "System32", "config"), `relative\path`,
	}
	for _, dir := range refused {
		if Protected(dir, true) == nil {
			t.Errorf("%s should be protected even for built-in rules", dir)
		}
	}
	// Built-in rules may reach into Windows; loaded rules may not.
	windowsTemp := filepath.Join(system, "Temp")
	if err := Protected(windowsTemp, true); err != nil {
		t.Errorf("built-in: %v", err)
	}
	if Protected(windowsTemp, false) == nil {
		t.Errorf("%s should be refused for a loaded rule", windowsTemp)
	}
	// Dot-folders right under home hold credentials; only built-in rules may name one (~/.cache).
	if Protected(filepath.Join(home, ".ssh"), false) == nil {
		t.Error("a loaded rule must not target a folder directly under home")
	}
	if err := Protected(filepath.Join(home, ".cache"), true); err != nil {
		t.Errorf("built-in: %v", err)
	}
	if err := Protected(filepath.Join(home, ".gradle", "caches"), false); err != nil {
		t.Errorf("a cache folder inside a dot-folder must be allowed: %v", err)
	}
	if CheckPattern(filepath.Join(home, "*"), "") == nil || CheckPattern(filepath.Join(home, "x", "*", "Cache"), "") != nil ||
		CheckPattern(filepath.Join(home, "x", "thumb_*.db"), "files") != nil {
		t.Error("a wildcard may stand for a middle segment or a file name, never for a whole directory listing")
	}
	if err := Protected(filepath.Join(home, "AppData", "Local", "npm-cache", "_cacache"), false); err != nil {
		t.Errorf("a cache under AppData must be allowed: %v", err)
	}
}

func TestExpand(t *testing.T) {
	t.Setenv("CM_TEST_DIR", filepath.Join("X:", "data"))
	t.Setenv("CM_TEST_OVERRIDE", "")
	got, ok := Expand(PathSpec{Value: `%CM_TEST_DIR%\cache`})
	if !ok || got != filepath.Join("X:", "data", "cache") {
		t.Errorf("got %q %v", got, ok)
	}
	if _, ok := Expand(PathSpec{Value: `%CM_TEST_UNSET_VARIABLE%\cache`}); ok {
		t.Error("an unset variable must make the path not apply")
	}
	// env= wins when set, else the text is used.
	got, _ = Expand(PathSpec{Env: "CM_TEST_OVERRIDE", Value: `%CM_TEST_DIR%\default`})
	if got != filepath.Join("X:", "data", "default") {
		t.Errorf("fallback: got %q", got)
	}
	t.Setenv("CM_TEST_OVERRIDE", filepath.Join("Y:", "custom"))
	got, _ = Expand(PathSpec{Env: "CM_TEST_OVERRIDE", Value: `%CM_TEST_DIR%\default`})
	if got != filepath.Join("Y:", "custom") {
		t.Errorf("override: got %q", got)
	}
}

func TestMergeValidatesLoadedKnowledge(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows paths")
	}
	home, _ := os.UserHomeDir()
	t.Setenv("CM_OK", t.TempDir())
	incoming, err := Parse([]byte(`<knowledge version="1">
  <rules>
    <rule id="custom:ok" label="My cache" risk="safe"><note>fine</note><path>%CM_OK%\cache</path></rule>
    <rule id="custom:docs" label="Docs" risk="safe"><path>` + filepath.Join(home, "Documents") + `</path></rule>
    <rule id="custom:win" label="Win" risk="safe"><path>%SystemRoot%\Temp</path></rule>
    <rule id="custom:action" label="Bin" risk="safe" action="recycle-bin"><path>%CM_OK%\x</path></rule>
    <rule id="custom:risk" label="Risk" risk="harmless"><path>%CM_OK%\x</path></rule>
    <rule id="custom:empty" label="Empty" risk="safe"></rule>
    <rule id="artifact:C:\x" label="Reserved" risk="safe"><path>%CM_OK%\x</path></rule>
    <rule id="custom:star" label="Star" risk="safe"><path>%CM_OK%\*</path></rule>
    <rule id="custom:ssh" label="Keys" risk="safe"><path>%USERPROFILE%\.ssh</path></rule>
    <rule id="custom:sshfiles" label="Key files" risk="safe"><path mode="files">%USERPROFILE%\.ssh\*</path></rule>
  </rules>
  <artifacts>
    <artifact name="dist" markers="package.json" risk="review"><note>rebuilt</note></artifact>
    <artifact name="..\up" markers="x" risk="safe"/>
    <artifact name="nomarker" markers="" risk="safe"/>
  </artifacts>
  <preferences><prefer id="cache:Npm" action="never">I work offline</prefer><prefer id="x" action="maybe"/></preferences>
  <lessons sessions="9"/>
</knowledge>`))
	if err != nil {
		t.Fatal(err)
	}
	store := &File{}
	report := Merge(store, incoming)
	if strings.Join(report.Rules, ",") != "custom:ok" {
		t.Errorf("accepted rules: %v", report.Rules)
	}
	if strings.Join(report.Artifacts, ",") != "dist" {
		t.Errorf("accepted artifacts: %v", report.Artifacts)
	}
	if strings.Join(report.Preferences, ",") != "cache:Npm=never" {
		t.Errorf("accepted preferences: %v", report.Preferences)
	}
	if len(report.Rejected) != 12 {
		t.Errorf("want 12 rejections, got %d: %v", len(report.Rejected), report.Rejected)
	}
	if len(report.Ignored) != 1 || store.Lessons != nil {
		t.Errorf("lessons must be ignored, not imported: %v", report.Ignored)
	}
	if store.Preferences[0].Note != "I work offline" {
		t.Errorf("preference note lost: %+v", store.Preferences[0])
	}
}

func TestStoreRoundTripAndCorruptFile(t *testing.T) {
	t.Setenv("CLEANMIND_HOME", t.TempDir())
	empty, err := LoadStore()
	if err != nil || len(empty.Rules) != 0 {
		t.Fatalf("missing store must load empty: %v", err)
	}
	when := time.Date(2026, 12, 5, 9, 30, 0, 0, time.UTC)
	store := &File{
		Rules:       []Rule{{ID: "custom:a", Label: "A & <B>", Risk: Review, MinAgeHours: 12, Note: "n", Paths: []PathSpec{{Value: `C:\x\y`, Mode: "files"}}}},
		Preferences: []Preference{{ID: "custom:a", Action: PreferAlways, At: At(when)}},
		Lessons: &Lessons{LearnedAt: At(when), Sessions: 3, Focus: []FocusItem{{Rank: 1, ID: "custom:a", Label: "A", ExpectBytes: 5, Reason: "why"}},
			Places: []Place{{ID: "custom:a", Label: "A", Kind: KindRule, Risk: Review, Cleaned: 2, RegrowPerDay: 1.5, LastCleaned: At(when), Hot: true}}},
	}
	if err := SaveStore(store); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	rule, place := loaded.Rules[0], loaded.Lessons.Places[0]
	if rule.Label != "A & <B>" || rule.MinAgeHours != 12 || rule.Paths[0].Mode != "files" || rule.Paths[0].Value != `C:\x\y` {
		t.Errorf("rule changed: %+v", rule)
	}
	if !place.LastCleaned.Equal(when) || !place.Hot || place.RegrowPerDay != 1.5 || !place.LastSeen.IsZero() {
		t.Errorf("place changed: %+v", place)
	}
	if loaded.Lessons.Focus[0].Reason != "why" || !loaded.Preferences[0].At.Equal(when) {
		t.Errorf("focus or preference changed")
	}

	path, _ := StorePath()
	if _, err := os.Stat(path + ".tmp"); err == nil {
		t.Error("temp file left behind")
	}
	if err := os.WriteFile(path, []byte("<knowledge><rules>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadStore(); err == nil {
		t.Error("a corrupt store must be an error, not silently reset")
	}
}

func TestLoadGivesUserRulesUserTrust(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("catalog is for Windows")
	}
	t.Setenv("CLEANMIND_HOME", t.TempDir())
	// A stored rule that reuses a built-in id replaces it and loses built-in trust.
	if err := SaveStore(&File{Rules: []Rule{{ID: "cache:Npm", Label: "mine", Risk: Safe, Paths: []PathSpec{{Value: `C:\a\b`}}}}}); err != nil {
		t.Fatal(err)
	}
	base, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if r := base.Rule("cache:Npm"); r.Label != "mine" || r.Source != SourceUser {
		t.Errorf("override: %+v", r)
	}
	if r := base.Rule("cache:Yarn"); r == nil || r.Source != SourceBuiltin {
		t.Errorf("built-in: %+v", r)
	}
}
