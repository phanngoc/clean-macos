package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"cleanmind/internal/engine"
	"cleanmind/internal/history"
	"cleanmind/internal/knowledge"
	"cleanmind/internal/learn"
)

const (
	// A new scan replaces an unfinished one this recent: looking twice is one session.
	sameSession = 6 * time.Hour
	// `clean` only acts on a scan this recent; sizes and paths go stale.
	offerTTL = 24 * time.Hour
	// A quick run is the default while a full scan is this recent.
	fullScanFresh = 14 * 24 * time.Hour
)

// errUsage marks mistakes of the caller (exit code 2).
var errUsage = errors.New("usage")

func usagef(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errUsage}, args...)...)
}

// state is everything loaded from disk for one command.
type state struct {
	base     *knowledge.Base
	sessions []history.Session
	prior    *history.Prior
	// now is when the command started (the scan's timestamp).
	now time.Time
	// tick replaces the wall clock in tests.
	tick func() time.Time
}

// clock is the current time: a clean may happen minutes after the scan it belongs to.
func (st *state) clock() time.Time {
	if st.tick != nil {
		return st.tick()
	}
	return time.Now()
}

func loadState() (*state, error) {
	base, err := knowledge.Load()
	if err != nil {
		return nil, err
	}
	sessions, err := history.LoadAll()
	if err != nil {
		return nil, err
	}
	prior, err := history.LoadPrior()
	if err != nil {
		return nil, err
	}
	return &state{base: base, sessions: sessions, prior: prior, now: time.Now()}, nil
}

// relearn runs the learning phase over the whole history and stores the lessons.
func (st *state) relearn() error {
	lessons := learn.Fold(st.prior, st.sessions, st.base.Prefs, st.clock())
	st.base.Lessons, st.base.Store.Lessons = lessons, lessons
	return knowledge.SaveStore(st.base.Store)
}

func (st *state) latest() *history.Session {
	if len(st.sessions) == 0 {
		return nil
	}
	return &st.sessions[len(st.sessions)-1]
}

type scanFlags struct {
	quick, full bool
	minMB       int
	idleDays    int
	noArtifacts bool
	roots       []string
}

// suggestion is a measured candidate with the advice learned for it.
type suggestion struct {
	engine.Candidate
	Advice learn.Advice
}

// pickMode: quick when asked, or by default once there are lessons to focus on and a full
// scan is recent enough that nothing new is likely to have appeared.
func (st *state) pickMode(f scanFlags) string {
	if f.full {
		return history.ModeFull
	}
	lessons := st.base.Lessons
	if lessons == nil || len(lessons.Focus) == 0 {
		return history.ModeFull
	}
	if f.quick {
		return history.ModeQuick
	}
	for i := len(st.sessions) - 1; i >= 0; i-- {
		if s := st.sessions[i]; s.Mode == history.ModeFull {
			if st.now.Sub(s.Started.Time) <= fullScanFresh {
				return history.ModeQuick
			}
			break
		}
	}
	return history.ModeFull
}

// scan measures, records the session, learns from it and returns what to offer, largest first.
func (st *state) scan(f scanFlags, progress func(string)) (*history.Session, []suggestion, error) {
	mode := st.pickMode(f)
	lessons := st.base.Lessons
	opts := engine.Options{
		Rules: st.base.Rules, Artifacts: st.base.Artifacts, IdleDays: f.idleDays,
		Skip: map[string]bool{}, Progress: progress,
	}
	for id, pref := range st.base.Prefs {
		if pref.Action == knowledge.PreferNever {
			opts.Skip[id] = true
		}
	}

	if mode == history.ModeQuick {
		// Only what the lessons point at: the focus list and whatever the user habitually cleans.
		want := map[string]bool{}
		for _, item := range lessons.Focus {
			want[item.ID] = true
		}
		for _, p := range lessons.Places {
			if p.Habit == knowledge.HabitClean {
				want[p.ID] = true
			}
		}
		for id, pref := range st.base.Prefs {
			if pref.Action == knowledge.PreferAlways {
				want[id] = true
			}
		}
		opts.Only = want
		for _, p := range lessons.Places {
			if want[p.ID] && !f.noArtifacts {
				opts.Known = append(opts.Known, p)
			}
		}
	} else if !f.noArtifacts {
		opts.Roots = append(engine.DefaultRoots(), f.roots...)
		if lessons != nil {
			opts.Known = lessons.Places
		}
	}

	candidates := engine.Scan(opts)

	// Looking again shortly after an unfinished look is the same session, unless that would
	// throw away a full scan for a quick one.
	// So of the recent looks that led to no clean, a full scan replaces all, a quick one only
	// the quick ones.
	first := len(st.sessions)
	for first > 0 && st.sessions[first-1].Status == history.StatusOffered &&
		st.now.Sub(st.sessions[first-1].Started.Time) < sameSession {
		first--
	}
	kept := st.sessions[:first:first]
	for _, s := range st.sessions[first:] {
		if mode == history.ModeFull || s.Mode == history.ModeQuick {
			if err := history.Remove(s.ID); err != nil {
				return nil, nil, err
			}
			continue
		}
		kept = append(kept, s)
	}
	st.sessions = kept

	home, _ := os.UserHomeDir()
	drive, free, _ := engine.DiskFree(home)
	session := history.Session{
		ID: history.NewID(st.now), Started: knowledge.At(st.now), Mode: mode, Status: history.StatusOffered,
		Drive: drive, DiskFreeBefore: free,
	}
	minBytes := uint64(f.minMB) * knowledge.MiB
	for _, c := range candidates {
		if c.Kind == knowledge.KindArtifact && c.Bytes == 0 {
			continue
		}
		session.Observed = append(session.Observed, history.Observed{
			ID: c.ID, Label: c.Label, Kind: c.Kind, Risk: c.Risk, Bytes: c.Bytes, Location: c.Location,
			Project: c.Project, ArtifactKind: c.ArtifactKind, Offered: c.Bytes > 0 && c.Bytes >= minBytes,
		})
	}
	st.sessions = append(st.sessions, session)
	current := st.latest()

	// Learn first (this scan may complete a regrowth measurement), then advise from the lessons.
	lessons = learn.Fold(st.prior, st.sessions, st.base.Prefs, st.now)
	var offers []suggestion
	for _, c := range candidates {
		o := current.Find(c.ID)
		if o == nil || !o.Offered {
			continue
		}
		advice := learn.Advise(lessons, c.ID, c.Risk, c.Bytes, st.base.Prefs[c.ID].Action, c.UserRule)
		o.Preselect, o.Hot = advice.Preselect, advice.Hot
		offers = append(offers, suggestion{c, advice})
	}
	if err := history.Save(current); err != nil {
		return nil, nil, err
	}
	st.base.Lessons, st.base.Store.Lessons = lessons, lessons
	if err := knowledge.SaveStore(st.base.Store); err != nil {
		return nil, nil, err
	}
	return current, offers, nil
}

// clean deletes the given ids of the latest session, notes the outcome in that session and
// learns from the decision. With dryRun nothing is deleted and nothing is recorded.
func (st *state) clean(ids []string, dryRun bool, note string) (*history.Session, []history.Deleted, error) {
	session := st.latest()
	if session == nil || st.clock().Sub(session.Started.Time) > offerTTL {
		return nil, nil, usagef("no scan from the last 24 hours; run `cleanmind suggest` first")
	}
	seen := map[string]bool{}
	var unique []string
	for _, id := range ids {
		if session.Find(id) == nil {
			return nil, nil, usagef("%q was not in the last scan (session %s); run `cleanmind suggest` and pass ids from it", id, session.ID)
		}
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}

	var results []history.Deleted
	for _, id := range unique {
		o := session.Find(id)
		entry := history.Deleted{ID: id, Label: o.Label, Location: o.Location, Bytes: o.Bytes}
		candidate, ok := st.candidate(o)
		if !ok {
			entry.Message = "no longer there, or no longer something this tool may delete"
			entry.At = knowledge.At(st.clock())
			results = append(results, entry)
			continue
		}
		r := engine.Clean(candidate, dryRun)
		entry.Bytes, entry.Freed, entry.OK, entry.Message = r.Before, r.Freed, r.OK, r.Message
		entry.At = knowledge.At(st.clock())
		results = append(results, entry)
	}
	if dryRun {
		return session, results, nil
	}

	session.RecordClean(results, st.clock())
	if home, err := os.UserHomeDir(); err == nil {
		_, session.DiskFreeAfter, _ = engine.DiskFree(home)
	}
	if note = strings.TrimSpace(note); note != "" {
		session.Note = strings.TrimSpace(session.Note + "\n" + note)
	}
	if err := history.Save(session); err != nil {
		return nil, nil, err
	}
	return session, results, st.relearn()
}

// candidate rebuilds what an observed id points at from current knowledge, never from the
// paths stored in the session alone.
func (st *state) candidate(o *history.Observed) (engine.Candidate, bool) {
	if o.Kind == knowledge.KindArtifact {
		return engine.ArtifactCandidate(o.Location, o.Project, st.base.Artifacts)
	}
	rule := st.base.Rule(o.ID)
	if rule == nil {
		return engine.Candidate{}, false
	}
	return engine.RuleCandidate(*rule), true
}
