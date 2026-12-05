package learn

import (
	"strings"
	"testing"
	"time"

	"cleanmind/internal/history"
	"cleanmind/internal/knowledge"
)

const (
	mib = knowledge.MiB
	gib = knowledge.GiB
)

var t0 = time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)

type obs struct {
	id    string
	bytes uint64
	risk  knowledge.Risk
}

// scanned is a session where everything observed was offered.
func scanned(at time.Time, items ...obs) history.Session {
	s := history.Session{ID: history.NewID(at), Started: knowledge.At(at), Mode: history.ModeFull, Status: history.StatusOffered}
	for _, it := range items {
		risk := it.risk
		if risk == "" {
			risk = knowledge.Safe
		}
		s.Observed = append(s.Observed, history.Observed{ID: it.id, Label: it.id, Kind: knowledge.KindRule, Risk: risk, Bytes: it.bytes, Offered: true})
	}
	return s
}

// cleaned deletes the given ids completely a minute into the session.
func cleaned(s history.Session, ids ...string) history.Session {
	at := s.Started.Add(time.Minute)
	var results []history.Deleted
	for _, id := range ids {
		o := s.Find(id)
		results = append(results, history.Deleted{ID: id, Label: id, Bytes: o.Bytes, Freed: o.Bytes, OK: true, At: knowledge.At(at)})
	}
	s.RecordClean(results, at)
	return s
}

func fold(now time.Time, sessions ...history.Session) *knowledge.Lessons {
	return Fold(nil, sessions, nil, now)
}

func TestFirstRunPreselectsOnlyLargeSafeBuiltins(t *testing.T) {
	var none *knowledge.Lessons
	cases := []struct {
		risk     knowledge.Risk
		bytes    uint64
		userRule bool
		want     bool
	}{
		{knowledge.Safe, 2 * gib, false, true},
		{knowledge.Safe, 300 * mib, false, false},
		{knowledge.Review, 5 * gib, false, false},
		{knowledge.Danger, 50 * gib, false, false},
		{knowledge.Safe, 2 * gib, true, false}, // a loaded rule earns trust through habits only
	}
	for _, c := range cases {
		if got := Advise(none, "a", c.risk, c.bytes, "", c.userRule).Preselect; got != c.want {
			t.Errorf("%+v: preselect = %v", c, got)
		}
	}
}

func TestLearnsHabitOfCleaning(t *testing.T) {
	a := cleaned(scanned(t0, obs{"npm", 200 * mib, knowledge.Review}), "npm")
	b := cleaned(scanned(t0.Add(24*time.Hour), obs{"npm", 200 * mib, knowledge.Review}), "npm")
	l := fold(t0.Add(48*time.Hour), a, b)
	advice := Advise(l, "npm", knowledge.Review, 200*mib, "", true)
	if !advice.Preselect || advice.Reason != "you cleaned this 2 of 2 times" {
		t.Errorf("%+v", advice)
	}
	if p := l.Find("npm"); p.Habit != knowledge.HabitClean || p.Freed != 400*mib || l.TotalFreed != 400*mib || l.Cleans != 2 {
		t.Errorf("place %+v lessons %+v", p, l)
	}
}

func TestSingleCleanOfSafePlaceIsRemembered(t *testing.T) {
	l := fold(t0.Add(time.Hour), cleaned(scanned(t0, obs{id: "x", bytes: 200 * mib}), "x"))
	if !Advise(l, "x", knowledge.Safe, 200*mib, "", false).Preselect {
		t.Error("safe place cleaned once should be ticked")
	}
	if Advise(l, "x", knowledge.Review, 200*mib, "", false).Preselect {
		t.Error("review place needs more than one clean")
	}
}

func TestLearnsHabitOfKeepingEvenLargePlaces(t *testing.T) {
	var sessions []history.Session
	for i := 0; i < 3; i++ {
		at := t0.Add(time.Duration(i) * 24 * time.Hour)
		sessions = append(sessions, cleaned(scanned(at, obs{id: "big", bytes: 5 * gib}, obs{id: "other", bytes: 100 * mib}), "other"))
	}
	l := fold(t0.Add(72*time.Hour), sessions...)
	advice := Advise(l, "big", knowledge.Safe, 5*gib, "", false)
	if advice.Preselect || advice.Reason != "you kept this 3 of 3 times" {
		t.Errorf("%+v", advice)
	}
	for _, f := range l.Focus {
		if f.ID == "big" {
			t.Error("a place the user keeps must not be in the focus list")
		}
	}
	var found bool
	for _, in := range l.Insights {
		found = found || (in.Key == "always-kept" && strings.Contains(in.Text, "[big]"))
	}
	if !found {
		t.Errorf("expected an always-kept insight naming the id: %+v", l.Insights)
	}
}

func TestScanWithoutCleanIsNotADecision(t *testing.T) {
	l := fold(t0.Add(48*time.Hour), scanned(t0, obs{id: "a", bytes: gib}), scanned(t0.Add(24*time.Hour), obs{id: "a", bytes: gib}))
	if p := l.Find("a"); p.Offered != 0 || p.Kept != 0 || p.Sessions != 2 {
		t.Errorf("looking without cleaning must not count as keeping: %+v", p)
	}
}

func TestFailedDeleteIsNeitherCleanNorKeep(t *testing.T) {
	s := scanned(t0, obs{id: "locked", bytes: gib})
	s.RecordClean([]history.Deleted{{ID: "locked", Bytes: gib, Freed: 0, OK: false}}, t0.Add(time.Minute))
	p := fold(t0.Add(time.Hour), s).Find("locked")
	if p.Cleaned != 0 || p.Kept != 0 || p.Offered != 1 || !p.LastCleaned.IsZero() {
		t.Errorf("%+v", p)
	}
}

func TestDangerIsNeverPreselected(t *testing.T) {
	var sessions []history.Session
	for i := 0; i < 5; i++ {
		at := t0.Add(time.Duration(i) * 24 * time.Hour)
		sessions = append(sessions, cleaned(scanned(at, obs{"vol", gib, knowledge.Danger}), "vol"))
	}
	l := fold(t0.Add(6*24*time.Hour), sessions...)
	if Advise(l, "vol", knowledge.Danger, gib, "", false).Preselect {
		t.Error("habit must not tick a danger place")
	}
	if Advise(l, "vol", knowledge.Danger, gib, knowledge.PreferAlways, false).Preselect {
		t.Error("prefer always must not tick a danger place")
	}
	if len(l.Focus) != 0 {
		t.Errorf("danger places are not focus targets: %+v", l.Focus)
	}
}

func TestPreferencesOverrideHabits(t *testing.T) {
	a := cleaned(scanned(t0, obs{id: "x", bytes: gib}), "x")
	b := cleaned(scanned(t0.Add(24*time.Hour), obs{id: "x", bytes: gib}), "x")
	prefs := map[string]knowledge.Preference{"x": {ID: "x", Action: knowledge.PreferNever}}
	l := Fold(nil, []history.Session{a, b}, prefs, t0.Add(48*time.Hour))
	if len(l.Focus) != 0 {
		t.Errorf("never-preference must drop the place from focus: %+v", l.Focus)
	}
	if Advise(l, "x", knowledge.Safe, gib, knowledge.PreferNever, false).Preselect {
		t.Error("never wins over the cleaning habit")
	}
	if !Advise(nil, "y", knowledge.Review, mib, knowledge.PreferAlways, true).Preselect {
		t.Error("always ticks even a small loaded review rule")
	}
}

func TestHotSpotNeedsSeparateSessions(t *testing.T) {
	one := scanned(t0, obs{id: "d", bytes: 3 * gib})
	again := scanned(t0.Add(10*time.Minute), obs{id: "d", bytes: 3 * gib})
	if fold(t0.Add(time.Hour), one, again).Find("d").Hot {
		t.Error("re-running minutes later is the same session, not a pattern")
	}
	later := scanned(t0.Add(24*time.Hour), obs{id: "d", bytes: gib / 2})
	l := fold(t0.Add(25*time.Hour), one, again, later)
	p := l.Find("d")
	if p.Sessions != 2 || !p.Hot {
		t.Fatalf("%+v", p)
	}
	advice := Advise(l, "d", knowledge.Safe, gib/2, "", false)
	if !advice.Hot || !advice.Preselect || !strings.HasPrefix(advice.Reason, "often large") {
		t.Errorf("%+v", advice)
	}
}

func TestRegrowthRateAfterClean(t *testing.T) {
	first := cleaned(scanned(t0, obs{id: "t", bytes: 100 * mib}), "t")
	// Two days after the clean it is back to 800 MB: 400 MB/day.
	back := scanned(first.Cleaned.Add(48*time.Hour), obs{id: "t", bytes: 800 * mib})
	l := fold(back.Started.Time, first, back)
	p := l.Find("t")
	want := 400 * float64(mib)
	if p.RegrowPerDay < want-1 || p.RegrowPerDay > want+1 || !p.Hot {
		t.Fatalf("rate %v hot %v", p.RegrowPerDay, p.Hot)
	}
	// A later scan without a new clean does not change the rate.
	more := scanned(back.Started.Add(24*time.Hour), obs{id: "t", bytes: 5 * gib})
	if got := fold(more.Started.Time, first, back, more).Find("t").RegrowPerDay; got != p.RegrowPerDay {
		t.Errorf("rate changed without a clean: %v", got)
	}
}

func TestRegrowthIgnoresRescanRightAfterCleanAndWhatWasLeftBehind(t *testing.T) {
	s := scanned(t0, obs{id: "t", bytes: gib})
	// Only 600 MB could be deleted; 424 MB stayed (locked files).
	s.RecordClean([]history.Deleted{{ID: "t", Bytes: gib, Freed: 600 * mib, OK: true}}, t0.Add(time.Minute))
	soon := scanned(t0.Add(5*time.Minute), obs{id: "t", bytes: 424 * mib})
	if p := fold(t0.Add(time.Hour), s, soon).Find("t"); p.RegrowPerDay != 0 {
		t.Errorf("a rescan minutes after the clean says nothing about regrowth: %v", p.RegrowPerDay)
	}
	// A day later it holds 524 MB: 100 MB grew, the 424 MB left behind did not.
	next := scanned(s.Cleaned.Add(24*time.Hour), obs{id: "t", bytes: 524 * mib})
	p := fold(next.Started.Time, s, soon, next).Find("t")
	want := 100 * float64(mib)
	if p.RegrowPerDay < want-1 || p.RegrowPerDay > want+1 {
		t.Errorf("rate %v, want %v", p.RegrowPerDay, want)
	}
}

func TestExpectGrowsAfterCleanUpToWhatThePlaceEverHeld(t *testing.T) {
	first := cleaned(scanned(t0, obs{id: "t", bytes: 2 * gib}), "t")
	back := scanned(first.Cleaned.Add(24*time.Hour), obs{id: "t", bytes: 500 * mib})
	second := cleaned(back, "t")
	sessions := []history.Session{first, second}

	if got := fold(second.Cleaned.Time, sessions...).Find("t").ExpectNextBytes; got != 0 {
		t.Errorf("right after a full clean nothing is expected, got %d", got)
	}
	got := fold(second.Cleaned.Add(48*time.Hour), sessions...).Find("t").ExpectNextBytes
	if got < 999*mib || got > 1001*mib {
		t.Errorf("two days at 500 MB/day: got %s", knowledge.Size(got))
	}
	if got := fold(second.Cleaned.Add(60*24*time.Hour), sessions...).Find("t").ExpectNextBytes; got != 2*gib {
		t.Errorf("capped at the largest size seen, got %s", knowledge.Size(got))
	}
}

func TestFocusRanksByExpectedPayoff(t *testing.T) {
	s := scanned(t0,
		obs{id: "small", bytes: 10 * mib},
		obs{id: "big-safe", bytes: 4 * gib},
		obs{"big-review", 6 * gib, knowledge.Review},
		obs{id: "habit", bytes: 3 * gib},
	)
	s = cleaned(s, "habit")
	next := scanned(s.Cleaned.Add(24*time.Hour),
		obs{id: "small", bytes: 10 * mib}, obs{id: "big-safe", bytes: 4 * gib},
		obs{"big-review", 6 * gib, knowledge.Review}, obs{id: "habit", bytes: 3 * gib})
	l := fold(next.Started.Time, s, next)

	var ids []string
	for _, f := range l.Focus {
		ids = append(ids, f.ID)
		if f.Rank != len(ids) || f.Reason == "" {
			t.Errorf("bad focus item %+v", f)
		}
	}
	// habit: 3 GB x 2/3 = 2.0; big-review: 6 GB x 1/3 x 0.5 = 1.0; big-safe (kept once): 4 GB x 1/3 = 1.33
	if strings.Join(ids, ",") != "habit,big-safe,big-review" {
		t.Errorf("focus order: %v", ids)
	}
}

func TestPriorSeedsCountersAndSamples(t *testing.T) {
	prior := &history.Prior{Places: []history.PriorPlace{{
		ID: "cache:Npm", Label: "npm cache", Kind: knowledge.KindRule, Offered: 3, Cleaned: 3, Freed: 6 * gib,
		LastCleaned: knowledge.At(t0),
		Samples:     []history.Sample{{At: knowledge.At(t0.Add(-24 * time.Hour)), Bytes: 2 * gib}, {At: knowledge.At(t0.Add(-time.Minute)), Bytes: 2 * gib}},
	}}}
	l := Fold(prior, nil, nil, t0.Add(time.Hour))
	p := l.Find("cache:Npm")
	if p.Cleaned != 3 || p.Habit != knowledge.HabitClean || p.Sessions != 2 || p.AvgBytes != 2*gib {
		t.Fatalf("%+v", p)
	}
	// The first scan by this CLI completes the regrowth measurement the old tool left open.
	s := scanned(t0.Add(48*time.Hour), obs{id: "cache:Npm", bytes: gib})
	p = Fold(prior, []history.Session{s}, nil, s.Started.Time).Find("cache:Npm")
	if p.RegrowPerDay < 500*float64(mib) || p.RegrowPerDay > 520*float64(mib) || p.Risk != knowledge.Safe {
		t.Errorf("%+v", p)
	}
}

func TestStalePlacesAreForgotten(t *testing.T) {
	old := scanned(t0, obs{id: "gone", bytes: gib})
	recent := scanned(t0.Add(200*24*time.Hour), obs{id: "here", bytes: gib})
	l := fold(recent.Started.Time, old, recent)
	if l.Find("gone") != nil || l.Find("here") == nil {
		t.Errorf("places: %+v", l.Places)
	}
}

func TestFoldIsDeterministic(t *testing.T) {
	a := cleaned(scanned(t0, obs{id: "a", bytes: gib}, obs{id: "b", bytes: gib}, obs{id: "c", bytes: gib}), "a")
	now := t0.Add(time.Hour)
	first, second := fold(now, a), fold(now, a)
	for i := range first.Places {
		if first.Places[i] != second.Places[i] {
			t.Fatalf("fold differs between runs at %d", i)
		}
	}
}
