// Package learn is the learning phase: it folds the whole session history into lessons.
//
// For every place it derives the user's habit (cleans it / keeps it), whether it is a hot spot
// (large session after session, or quick to fill up again) and how much it should hold next
// time. The places with the best expected payoff become the focus list, which is what a quick
// run measures. Folding from scratch each time keeps the lessons reproducible: delete
// knowledge.xml and `cleanmind learn` rebuilds the same thing from history.
package learn

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"cleanmind/internal/history"
	"cleanmind/internal/knowledge"
)

const (
	day = 24 * time.Hour

	// Scans closer together than this are one observation, not a pattern.
	sessionGap = 6 * time.Hour
	// Hot spot: at least this large on average over two or more sessions...
	hotAvgBytes = knowledge.GiB
	// ...or filling up again at least this fast after a clean.
	hotRegrowPerDay = 200 * float64(knowledge.MiB)
	// Safe built-in places this large are pre-selected even without history.
	autoSelectBytes = knowledge.GiB
	// A regrowth measurement needs at least this long since the clean.
	minRegrowWindow = time.Hour

	maxSamples  = 30
	forgetAfter = 180 * day

	focusMinBytes = 50 * knowledge.MiB
	focusMax      = 15
)

type sample struct {
	at    time.Time
	bytes uint64
}

type acc struct {
	place   knowledge.Place
	samples []sample
	// A clean happened and no later measurement has been used for the regrowth rate yet.
	awaitingRegrow bool
	hasRate        bool
}

// Fold derives the lessons from prior knowledge and every session, oldest first.
func Fold(prior *history.Prior, sessions []history.Session, prefs map[string]knowledge.Preference, now time.Time) *knowledge.Lessons {
	accs := map[string]*acc{}
	get := func(id string) *acc {
		a := accs[id]
		if a == nil {
			a = &acc{place: knowledge.Place{ID: id}}
			accs[id] = a
		}
		return a
	}

	var priorFreed uint64
	if prior != nil {
		for _, p := range prior.Places {
			a := get(p.ID)
			a.place.Label, a.place.Kind, a.place.Location = p.Label, p.Kind, p.Location
			a.place.Project, a.place.ArtifactKind = p.Project, p.ArtifactKind
			a.place.Risk = knowledge.Review // unknown until this CLI sees the place itself
			a.place.Offered, a.place.Cleaned, a.place.Kept, a.place.Freed = p.Offered, p.Cleaned, p.Kept, p.Freed
			a.place.LastCleaned = p.LastCleaned
			priorFreed += p.Freed
			a.place.RegrowPerDay, a.hasRate = p.RegrowPerDay, p.RegrowPerDay > 0
			for _, s := range p.Samples {
				a.samples = append(a.samples, sample{s.At.Time, s.Bytes})
			}
			sort.Slice(a.samples, func(i, j int) bool { return a.samples[i].at.Before(a.samples[j].at) })
			if n := len(a.samples); n > 0 {
				a.place.LastSeen = knowledge.At(a.samples[n-1].at)
				a.awaitingRegrow = !a.hasRate && !p.LastCleaned.IsZero() && !a.samples[n-1].at.After(p.LastCleaned.Time)
			}
		}
	}

	lessons := &knowledge.Lessons{LearnedAt: knowledge.At(now), Sessions: len(sessions), TotalFreed: priorFreed}
	var cleanTimes []time.Time
	for _, s := range sessions {
		for _, o := range s.Observed {
			a := get(o.ID)
			a.place.Label, a.place.Kind, a.place.Risk, a.place.Location = o.Label, o.Kind, o.Risk, o.Location
			a.place.Project, a.place.ArtifactKind = o.Project, o.ArtifactKind
			a.observe(s.Started.Time, o.Bytes)
		}
		if s.Status != history.StatusCleaned {
			continue
		}
		lessons.Cleans++
		cleanTimes = append(cleanTimes, s.Cleaned.Time)

		// One decision per place per session, however many times `clean` ran.
		type outcome struct {
			freed, before uint64
			ok            bool
			at            time.Time
		}
		outcomes := map[string]*outcome{}
		var order []string
		for _, d := range s.Deleted {
			o := outcomes[d.ID]
			if o == nil {
				o = &outcome{before: d.Bytes}
				outcomes[d.ID] = o
				order = append(order, d.ID)
			}
			o.freed += d.Freed
			o.ok = o.ok || d.OK
			o.at = d.At.Time
			if o.at.IsZero() {
				o.at = s.Cleaned.Time
			}
		}
		for _, id := range order {
			o := outcomes[id]
			a := get(id)
			a.place.Offered++
			lessons.TotalFreed += o.freed
			if !o.ok && o.freed == 0 {
				continue // tried and failed: neither a clean nor a decision to keep
			}
			a.place.Cleaned++
			a.place.Freed += o.freed
			a.place.LastCleaned = knowledge.At(o.at)
			a.place.LeftAfterClean = 0
			if o.before > o.freed {
				a.place.LeftAfterClean = o.before - o.freed
			}
			a.awaitingRegrow = true
		}
		for _, o := range s.Observed {
			if o.Offered && outcomes[o.ID] == nil {
				a := get(o.ID)
				a.place.Offered++
				a.place.Kept++
			}
		}
	}

	for _, a := range accs {
		p := a.finish(now)
		last := p.LastSeen.Time
		if p.LastCleaned.After(last) {
			last = p.LastCleaned.Time
		}
		if now.Sub(last) > forgetAfter {
			continue
		}
		lessons.Places = append(lessons.Places, p)
	}
	sort.Slice(lessons.Places, func(i, j int) bool {
		a, b := lessons.Places[i], lessons.Places[j]
		if a.AvgBytes != b.AvgBytes {
			return a.AvgBytes > b.AvgBytes
		}
		return a.ID < b.ID
	})

	lessons.Focus = focus(lessons.Places, prefs)
	lessons.Insights = insights(lessons, cleanTimes, prefs, priorFreed)
	return lessons
}

func (a *acc) observe(at time.Time, bytes uint64) {
	p := &a.place
	if a.awaitingRegrow && !p.LastCleaned.IsZero() {
		if elapsed := at.Sub(p.LastCleaned.Time); elapsed >= minRegrowWindow {
			grown := 0.0
			if bytes > p.LeftAfterClean {
				grown = float64(bytes - p.LeftAfterClean)
			}
			rate := grown * float64(day) / float64(elapsed)
			if a.hasRate {
				rate = 0.5*p.RegrowPerDay + 0.5*rate
			}
			p.RegrowPerDay, a.hasRate, a.awaitingRegrow = rate, true, false
		}
	}
	a.samples = append(a.samples, sample{at, bytes})
	p.LastSeen = knowledge.At(at)
}

func (a *acc) finish(now time.Time) knowledge.Place {
	p := a.place
	var sum uint64
	var lastSession time.Time
	recent := a.samples
	if len(recent) > maxSamples {
		recent = recent[len(recent)-maxSamples:]
	}
	for _, s := range a.samples {
		if s.bytes > p.MaxBytes {
			p.MaxBytes = s.bytes
		}
	}
	for _, s := range recent {
		sum += s.bytes
		if lastSession.IsZero() || s.at.Sub(lastSession) >= sessionGap {
			p.Sessions++
			lastSession = s.at
		}
	}
	if n := len(recent); n > 0 {
		p.AvgBytes = sum / uint64(n)
		p.LastBytes = recent[n-1].bytes
	}
	p.Hot = (p.Sessions >= 2 && p.AvgBytes >= hotAvgBytes) || p.RegrowPerDay >= hotRegrowPerDay
	p.Habit = habit(p)
	p.ExpectNextBytes = Expect(p, now)
	return p
}

// Acceptance is the share of offers the user accepted, Laplace-smoothed (0.5 without history).
func Acceptance(p knowledge.Place) float64 {
	return (float64(p.Cleaned) + 1) / (float64(p.Offered) + 2)
}

func habit(p knowledge.Place) string {
	switch {
	case p.Cleaned >= 2 && Acceptance(p) >= 0.6, p.Cleaned == 1 && p.Kept == 0:
		return knowledge.HabitClean
	case p.Offered >= 2 && Acceptance(p) < 0.4:
		return knowledge.HabitKeep
	}
	return ""
}

// Expect estimates how much the place holds at `now`: what was there at the last look (or what
// the last clean left behind), plus regrowth since, never more than it has ever held.
func Expect(p knowledge.Place, now time.Time) uint64 {
	base, since := p.LastBytes, p.LastSeen.Time
	if !p.LastCleaned.IsZero() && !p.LastCleaned.Before(p.LastSeen.Time) {
		base, since = p.LeftAfterClean, p.LastCleaned.Time
	}
	expect := float64(base)
	if p.RegrowPerDay > 0 && now.After(since) {
		expect += p.RegrowPerDay * float64(now.Sub(since)) / float64(day)
	}
	ceiling := p.MaxBytes
	if base > ceiling {
		ceiling = base
	}
	if expect > float64(ceiling) {
		return ceiling
	}
	return uint64(expect)
}

func riskWeight(r knowledge.Risk) float64 {
	switch r {
	case knowledge.Safe:
		return 1
	case knowledge.Review:
		return 0.5
	}
	return 0
}

// focus ranks places by expected payoff: expected size x how likely the user is to clean it
// x how harmless it is. Places the user keeps, never wants, or that are dangerous are left out.
func focus(places []knowledge.Place, prefs map[string]knowledge.Preference) []knowledge.FocusItem {
	type scored struct {
		p     knowledge.Place
		score float64
	}
	var ranked []scored
	for _, p := range places {
		pref := prefs[p.ID].Action
		if pref == knowledge.PreferNever || p.Risk == knowledge.Danger || p.Habit == knowledge.HabitKeep {
			continue
		}
		if p.ExpectNextBytes < focusMinBytes {
			continue
		}
		accept := Acceptance(p)
		if pref == knowledge.PreferAlways {
			accept = 1
		}
		ranked = append(ranked, scored{p, float64(p.ExpectNextBytes) * accept * riskWeight(p.Risk)})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].p.ID < ranked[j].p.ID
	})
	if len(ranked) > focusMax {
		ranked = ranked[:focusMax]
	}
	items := make([]knowledge.FocusItem, 0, len(ranked))
	for i, r := range ranked {
		items = append(items, knowledge.FocusItem{
			Rank: i + 1, ID: r.p.ID, Label: r.p.Label, ExpectBytes: r.p.ExpectNextBytes, Reason: focusReason(r.p),
		})
	}
	return items
}

func focusReason(p knowledge.Place) string {
	var parts []string
	if p.RegrowPerDay >= float64(focusMinBytes)/7 {
		parts = append(parts, fmt.Sprintf("refills ~%s/day", knowledge.Size(uint64(p.RegrowPerDay))))
	}
	if p.Cleaned > 0 {
		parts = append(parts, fmt.Sprintf("cleaned %d of %d times (%s freed)", p.Cleaned, p.Offered, knowledge.Size(p.Freed)))
	} else if p.Sessions >= 2 {
		parts = append(parts, fmt.Sprintf("avg %s over %d sessions", knowledge.Size(p.AvgBytes), p.Sessions))
	} else {
		parts = append(parts, "large at the last scan")
	}
	return strings.Join(parts, "; ")
}

func insights(l *knowledge.Lessons, cleanTimes []time.Time, prefs map[string]knowledge.Preference, priorFreed uint64) []knowledge.Insight {
	var out []knowledge.Insight
	add := func(key, format string, args ...any) {
		out = append(out, knowledge.Insight{Key: key, Text: fmt.Sprintf(format, args...)})
	}
	if l.Sessions > 0 || priorFreed > 0 {
		noun := "sessions"
		if l.Sessions == 1 {
			noun = "session"
		}
		text := fmt.Sprintf("%d %s, %d with a clean, %s freed in total", l.Sessions, noun, l.Cleans, knowledge.Size(l.TotalFreed))
		if priorFreed > 0 {
			text += fmt.Sprintf(" (%s of it by the old CLI, before this history)", knowledge.Size(priorFreed))
		}
		add("totals", "%s.", text)
	}
	if len(cleanTimes) >= 2 {
		var gaps []float64
		for i := 1; i < len(cleanTimes); i++ {
			gaps = append(gaps, cleanTimes[i].Sub(cleanTimes[i-1]).Hours()/24)
		}
		sort.Float64s(gaps)
		add("cadence", "You clean about every %.0f days.", gaps[len(gaps)/2])
	}

	var refill float64
	var refillers []string
	byRegrow := append([]knowledge.Place(nil), l.Places...)
	sort.Slice(byRegrow, func(i, j int) bool { return byRegrow[i].RegrowPerDay > byRegrow[j].RegrowPerDay })
	for _, p := range byRegrow {
		if p.Cleaned > 0 && p.RegrowPerDay >= float64(knowledge.MiB) {
			refill += p.RegrowPerDay
			if len(refillers) < 3 {
				refillers = append(refillers, p.Label)
			}
		}
	}
	if refill > 0 {
		add("refill", "About %s/day comes back in places you clean (%s a week), mostly: %s.",
			knowledge.Size(uint64(refill)), knowledge.Size(uint64(refill*7)), strings.Join(refillers, ", "))
	}

	byFreed := append([]knowledge.Place(nil), l.Places...)
	sort.Slice(byFreed, func(i, j int) bool { return byFreed[i].Freed > byFreed[j].Freed })
	var top []string
	for _, p := range byFreed {
		if p.Freed > 0 && len(top) < 3 {
			top = append(top, fmt.Sprintf("%s (%s)", p.Label, knowledge.Size(p.Freed)))
		}
	}
	if len(top) > 0 {
		add("top-freed", "Most space so far came from: %s.", strings.Join(top, ", "))
	}

	var kept []string
	for _, p := range l.Places {
		if p.Habit == knowledge.HabitKeep && p.AvgBytes >= 500*knowledge.MiB && prefs[p.ID].Action == "" && len(kept) < 3 {
			kept = append(kept, fmt.Sprintf("%s [%s]", p.Label, p.ID))
		}
	}
	if len(kept) > 0 {
		add("always-kept", "Large but you keep them every time: %s. `cleanmind prefer <id> never` stops suggesting one.",
			strings.Join(kept, ", "))
	}

	var expect uint64
	for _, f := range l.Focus {
		expect += f.ExpectBytes
	}
	if expect > 0 {
		add("next", "The %d focus places should hold about %s by now.", len(l.Focus), knowledge.Size(expect))
	}
	return out
}

// Advice says whether to pre-select a suggestion, and why.
type Advice struct {
	Preselect bool
	Hot       bool
	Reason    string
}

// Advise applies, from strongest to weakest signal:
//  1. the user's explicit preference (never / always), except that danger is never pre-selected;
//  2. habits: cleaned at least twice (>= 60% of offers), or cleaned the only time a safe place
//     was offered -> pre-select; kept most of the time -> don't;
//  3. safe, built-in and >= 1 GB -> pre-select;
//  4. safe, built-in hot spot -> pre-select.
//
// Rules the user loaded are pre-selected only through 1 and 2: their paths were not reviewed.
func Advise(l *knowledge.Lessons, id string, risk knowledge.Risk, bytes uint64, pref string, userRule bool) Advice {
	p := l.Find(id)
	hot := p != nil && p.Hot
	advice := func(preselect bool, reason string) Advice { return Advice{preselect, hot, reason} }

	if pref == knowledge.PreferNever {
		return advice(false, "you asked never to clean this")
	}
	if risk == knowledge.Danger {
		return advice(false, "may hold data you cannot get back; review first")
	}
	if pref == knowledge.PreferAlways {
		return advice(true, "you asked to always clean this")
	}
	if p != nil {
		switch {
		case p.Cleaned >= 2 && Acceptance(*p) >= 0.6:
			return advice(true, fmt.Sprintf("you cleaned this %d of %d times", p.Cleaned, p.Offered))
		case p.Cleaned == 1 && p.Kept == 0 && risk == knowledge.Safe:
			return advice(true, "you cleaned this last time")
		case p.Offered >= 2 && Acceptance(*p) < 0.4:
			return advice(false, fmt.Sprintf("you kept this %d of %d times", p.Kept, p.Offered))
		}
	}
	hotReason := ""
	if hot {
		if p.RegrowPerDay >= hotRegrowPerDay {
			hotReason = fmt.Sprintf("fills up again ~%s/day", knowledge.Size(uint64(p.RegrowPerDay)))
		} else {
			hotReason = fmt.Sprintf("often large: avg %s over %d sessions", knowledge.Size(p.AvgBytes), p.Sessions)
		}
	}
	trusted := risk == knowledge.Safe && !userRule
	if trusted && bytes >= autoSelectBytes {
		if hot {
			return advice(true, hotReason)
		}
		return advice(true, "large and rebuilt on demand")
	}
	if hot {
		return advice(trusted, hotReason)
	}
	return advice(false, "")
}
