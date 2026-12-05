package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cleanmind/internal/history"
	"cleanmind/internal/knowledge"
)

const mib = int64(knowledge.MiB)

// fill makes path a file of the given logical size without writing that much data.
func fill(t *testing.T, path string, size int64) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
}

// machine is a fake PC: four cache folders, each covered by a loaded rule.
type machine struct {
	t     *testing.T
	root  string
	rules []knowledge.Rule
}

func newMachine(t *testing.T) *machine {
	t.Setenv("CLEANMIND_HOME", filepath.Join(t.TempDir(), "home"))
	m := &machine{t: t, root: filepath.Join(t.TempDir(), "pc")}
	for _, name := range []string{"a", "b", "c", "d"} {
		m.rules = append(m.rules, knowledge.Rule{
			ID: "custom:" + name, Label: "cache " + name, Risk: knowledge.Safe, Note: "rebuilt",
			Paths: []knowledge.PathSpec{{Value: m.dir(name)}}, Source: knowledge.SourceUser,
		})
	}
	return m
}

func (m *machine) dir(name string) string { return filepath.Join(m.root, name, "cache") }

func (m *machine) put(name string, megabytes int64) {
	fill(m.t, filepath.Join(m.dir(name), "blob.bin"), megabytes*mib)
}

// at loads the state from disk as a command started at `now` would, without the built-in
// catalog (which would scan the real machine).
func (m *machine) at(now time.Time) *state {
	m.t.Helper()
	store, err := knowledge.LoadStore()
	if err != nil {
		m.t.Fatal(err)
	}
	sessions, err := history.LoadAll()
	if err != nil {
		m.t.Fatal(err)
	}
	base := &knowledge.Base{Rules: m.rules, Prefs: map[string]knowledge.Preference{}, Lessons: store.Lessons, Store: store}
	for _, p := range store.Preferences {
		base.Prefs[p.ID] = p
	}
	return &state{base: base, sessions: sessions, now: now, tick: func() time.Time { return now.Add(time.Minute) }}
}

func ids(offers []suggestion) string {
	var out []string
	for _, o := range offers {
		out = append(out, strings.TrimPrefix(o.ID, "custom:"))
	}
	return strings.Join(out, ",")
}

func find(offers []suggestion, id string) *suggestion {
	for i := range offers {
		if offers[i].ID == id {
			return &offers[i]
		}
	}
	return nil
}

var scanAll = scanFlags{minMB: 50, idleDays: 30, noArtifacts: true}

func TestSessionsAreNotedAndLearnedFrom(t *testing.T) {
	m := newMachine(t)
	m.put("a", 200)
	m.put("b", 100)
	m.put("c", 80)
	m.put("d", 10)
	day1 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	// --- Session 1: first run is a full scan; nothing is ticked (loaded rules, no history).
	st := m.at(day1)
	session, offers, err := st.scan(scanAll, nil)
	if err != nil {
		t.Fatal(err)
	}
	if session.Mode != history.ModeFull || ids(offers) != "a,b,c" {
		t.Fatalf("mode %s offers %s (d is below --min-mb)", session.Mode, ids(offers))
	}
	if len(session.Observed) != 4 || session.Find("custom:d").Offered {
		t.Errorf("small places are measured but not offered: %+v", session.Observed)
	}
	for _, o := range offers {
		if o.Advice.Preselect {
			t.Errorf("%s ticked without any history", o.ID)
		}
	}

	if _, _, err := st.clean([]string{"custom:nope"}, false, ""); !errors.Is(err, errUsage) {
		t.Errorf("an id that was not in the scan must be a usage error, got %v", err)
	}
	if _, results, err := st.clean([]string{"custom:a"}, true, ""); err != nil || results[0].Freed != uint64(200*mib) {
		t.Fatalf("dry run: %v %+v", err, results)
	}
	if _, err := os.Stat(filepath.Join(m.dir("a"), "blob.bin")); err != nil {
		t.Fatal("dry run deleted something")
	}

	session, results, err := st.clean([]string{"custom:a", "custom:a"}, false, "ổ C đầy trước buổi demo")
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || !results[0].OK || results[0].Freed != uint64(200*mib) {
		t.Fatalf("%+v", results)
	}

	// The session file on disk is the note of what happened.
	saved, err := history.LoadAll()
	if err != nil || len(saved) != 1 {
		t.Fatalf("sessions on disk: %d %v", len(saved), err)
	}
	s := saved[0]
	if s.Status != history.StatusCleaned || s.FreedBytes != uint64(200*mib) || s.Note != "ổ C đầy trước buổi demo" {
		t.Errorf("session: %+v", s)
	}
	if len(s.Deleted) != 1 || s.Deleted[0].ID != "custom:a" || s.Deleted[0].Location != m.dir("a") || s.Deleted[0].At.IsZero() {
		t.Errorf("deleted: %+v", s.Deleted)
	}
	if len(s.Kept) != 2 || s.Kept[0].ID != "custom:b" || s.Kept[1].ID != "custom:c" {
		t.Errorf("kept is what was offered and not chosen: %+v", s.Kept)
	}
	raw, _ := os.ReadFile(filepath.Join(os.Getenv("CLEANMIND_HOME"), "history", "session-"+s.ID+".xml"))
	if !strings.HasPrefix(string(raw), "<?xml") || !strings.Contains(string(raw), `<deleted>`) {
		t.Errorf("history must be XML:\n%s", raw)
	}

	// --- Session 2, two days later: the lessons make it a quick, focused run.
	m.put("a", 150)
	st = m.at(day1.Add(48 * time.Hour))
	if st.base.Lessons.Find("custom:a").Habit != knowledge.HabitClean {
		t.Fatalf("lessons were not stored: %+v", st.base.Lessons.Find("custom:a"))
	}
	session, offers, err = st.scan(scanAll, nil)
	if err != nil {
		t.Fatal(err)
	}
	if session.Mode != history.ModeQuick || session.Find("custom:d") != nil {
		t.Fatalf("expected a quick scan that skips what never mattered: %s %+v", session.Mode, session.Observed)
	}
	a := find(offers, "custom:a")
	if a == nil || !a.Advice.Preselect || a.Advice.Reason != "you cleaned this last time" {
		t.Fatalf("the habit should tick a: %+v", a)
	}
	if b := find(offers, "custom:b"); b == nil || b.Advice.Preselect {
		t.Errorf("b was kept, so it is offered but not ticked: %+v", b)
	}
	place := st.base.Lessons.Find("custom:a")
	if place.RegrowPerDay < 70*float64(mib) || place.RegrowPerDay > 80*float64(mib) {
		t.Errorf("a refilled 150 MB in two days, learned %s/day", knowledge.Size(uint64(place.RegrowPerDay)))
	}

	// Looking again an hour later is still the same session.
	st = m.at(day1.Add(49 * time.Hour))
	if _, _, err := st.scan(scanAll, nil); err != nil {
		t.Fatal(err)
	}
	if saved, _ = history.LoadAll(); len(saved) != 2 {
		t.Fatalf("a rescan must replace the unfinished session, have %d", len(saved))
	}
	if _, _, err := st.clean([]string{"custom:a"}, false, ""); err != nil {
		t.Fatal(err)
	}
	lessons := st.base.Lessons
	if lessons.Sessions != 2 || lessons.Cleans != 2 || lessons.TotalFreed != uint64(350*mib) {
		t.Errorf("lessons: %+v", lessons)
	}
	if p := lessons.Find("custom:b"); p.Kept != 2 || p.Habit != knowledge.HabitKeep {
		t.Errorf("b was kept twice: %+v", p)
	}

	// --- The stored knowledge is XML and holds the lessons.
	storePath, _ := knowledge.StorePath()
	xml, _ := os.ReadFile(storePath)
	for _, want := range []string{"<knowledge", "<lessons", `<place id="custom:a"`, `habit="clean"`, "<insight"} {
		if !strings.Contains(string(xml), want) {
			t.Errorf("knowledge.xml lacks %s", want)
		}
	}

	// --- Stale scans cannot be cleaned from; explicit --full overrides the quick default.
	st = m.at(day1.Add(5 * 24 * time.Hour))
	if _, _, err := st.clean([]string{"custom:b"}, false, ""); !errors.Is(err, errUsage) {
		t.Errorf("a 3-day-old scan must not be cleaned from, got %v", err)
	}
	full := scanAll
	full.full = true
	if session, _, _ = st.scan(full, nil); session.Mode != history.ModeFull || session.Find("custom:d") == nil {
		t.Errorf("--full must measure everything: %s", session.Mode)
	}

	// --- prefer never: not scanned, not suggested.
	knowledge.SetPreference(st.base.Store, knowledge.Preference{ID: "custom:c", Action: knowledge.PreferNever})
	if err := knowledge.SaveStore(st.base.Store); err != nil {
		t.Fatal(err)
	}
	st = m.at(day1.Add(6 * 24 * time.Hour))
	session, offers, _ = st.scan(full, nil)
	if session.Find("custom:c") != nil || find(offers, "custom:c") != nil {
		t.Error("a never-preference must keep the place out of the scan")
	}
}

func TestLooksWithoutACleanDoNotPileUp(t *testing.T) {
	m := newMachine(t)
	m.put("a", 300)
	day := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	full, quick := scanAll, scanAll
	full.full, quick.quick = true, true
	steps := []struct {
		after time.Duration
		flags scanFlags
		want  string
	}{
		{0, full, "full"},
		{10 * time.Minute, quick, "full,quick"}, // a quick look does not throw a full scan away
		{20 * time.Minute, quick, "full,quick"}, // ...but replaces the earlier quick look
		{30 * time.Minute, full, "full"},        // a full scan supersedes them all
		{7 * time.Hour, full, "full,full"},      // hours later it is a new session
		{7*time.Hour + time.Minute, quick, "full,full,quick"},
	}
	for i, step := range steps {
		if _, _, err := m.at(day.Add(step.after)).scan(step.flags, nil); err != nil {
			t.Fatal(err)
		}
		saved, _ := history.LoadAll()
		var modes []string
		for _, s := range saved {
			modes = append(modes, s.Mode)
		}
		if got := strings.Join(modes, ","); got != step.want {
			t.Fatalf("step %d: sessions on disk %s, want %s", i, got, step.want)
		}
	}
	// A session with a clean is never replaced.
	st := m.at(day.Add(8 * time.Hour))
	if _, _, err := st.scan(full, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.clean([]string{"custom:a"}, false, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.at(day.Add(9*time.Hour)).scan(full, nil); err != nil {
		t.Fatal(err)
	}
	saved, _ := history.LoadAll()
	if n := len(saved); n != 3 || saved[1].Status != history.StatusCleaned {
		t.Fatalf("want [old look, cleaned session, new look], have %d sessions", n)
	}
}

func TestLessonsCanBeRebuiltFromHistoryAlone(t *testing.T) {
	m := newMachine(t)
	m.put("a", 300)
	m.put("b", 90)
	day := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	st := m.at(day)
	if _, _, err := st.scan(scanAll, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.clean([]string{"custom:a"}, false, ""); err != nil {
		t.Fatal(err)
	}
	before := *st.base.Lessons.Find("custom:a")

	storePath, _ := knowledge.StorePath()
	if err := os.Remove(storePath); err != nil {
		t.Fatal(err)
	}
	st = m.at(day)
	if st.base.Lessons != nil {
		t.Fatal("store should be gone")
	}
	if err := st.relearn(); err != nil {
		t.Fatal(err)
	}
	if after := *st.base.Lessons.Find("custom:a"); after != before {
		t.Errorf("relearning from history gave different lessons:\n%+v\n%+v", before, after)
	}
}

func TestParseAcceptsFlagsAnywhere(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	limit := fs.Int("limit", 0, "")
	positional, err := parse(fs, []string{"last", "--json", "--limit", "3", "extra"})
	if err != nil || !*asJSON || *limit != 3 || strings.Join(positional, ",") != "last,extra" {
		t.Errorf("%v %v %d %v", err, *asJSON, *limit, positional)
	}
	if _, err := parse(flag.NewFlagSet("x", flag.ContinueOnError), []string{"--nope"}); !errors.Is(err, errUsage) {
		t.Errorf("unknown flag must be a usage error, got %v", err)
	}
}

func TestImportLegacyMemory(t *testing.T) {
	legacy := `{"runs":4,"entries":{
	  "cache:Npm":{"target":{"kind":"cache","cache_type":"Npm"},"label":"npm cache","location":"~/.npm",
	    "samples":[{"at":1795930933,"bytes":2147483648}],"times_offered":2,"times_cleaned":2,"times_kept":0,
	    "total_freed":4294967296,"last_cleaned":1795931000,"regrow_per_day":1048576.5},
	  "artifact:C:\\p\\node_modules":{"target":{"kind":"artifact","path":"C:\\p\\node_modules","artifact_kind":"node_modules","project":"C:\\p"},
	    "label":"node_modules","location":"C:\\p\\node_modules","samples":[]},
	  "artifact:wsl:/home/u/p/node_modules":{"target":{"kind":"artifact","path":"wsl:/home/u/p/node_modules","artifact_kind":"node_modules","project":"/home/u/p"},"label":"x","location":"y"},
	  "folder:C:\\big":{"target":{"kind":"folder","path":"C:\\big"},"label":"big","location":"C:\\big"}}}`
	prior, skipped, err := history.ImportLegacy([]byte(legacy), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(prior.Places) != 2 || len(skipped) != 2 {
		t.Fatalf("places %d skipped %v", len(prior.Places), skipped)
	}
	npm := prior.Places[1]
	if npm.ID != "cache:Npm" || npm.Cleaned != 2 || npm.Freed != 4294967296 || npm.LastCleaned.Unix() != 1795931000 ||
		npm.RegrowPerDay != 1048576.5 || len(npm.Samples) != 1 || npm.Kind != knowledge.KindRule {
		t.Errorf("%+v", npm)
	}
	if art := prior.Places[0]; art.Kind != knowledge.KindArtifact || art.Project != `C:\p` || art.ArtifactKind != "node_modules" {
		t.Errorf("%+v", art)
	}
	if _, _, err := history.ImportLegacy([]byte("<xml/>"), time.Now()); err == nil {
		t.Error("garbage must be rejected")
	}
}
