package main

import (
	"fmt"
	"strings"
	"time"

	"cleanmind/internal/history"
	"cleanmind/internal/knowledge"
)

func stamp(t knowledge.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04")
}

func rfc(t knowledge.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

// --- Text -------------------------------------------------------------------------------------

func printHeader(st *state, s *history.Session) {
	scope := "full scan"
	if s.Mode == history.ModeQuick {
		scope = fmt.Sprintf("quick scan of the %d places learned so far (--full for everything)", len(s.Observed))
	}
	fmt.Printf("cleanmind: %s\n", scope)
	if s.DiskFreeBefore > 0 {
		fmt.Printf("%s %s free\n", s.Drive, knowledge.Size(s.DiskFreeBefore))
	}
	fmt.Println()
}

func printOffers(offers []suggestion, selected []bool) {
	var total, ticked uint64
	count := 0
	fmt.Printf("  %2s  %-3s  %9s  %-6s  %s\n", "#", "", "size", "risk", "what")
	for i, o := range offers {
		box := "[ ]"
		if selected[i] {
			box = "[x]"
			ticked += o.Bytes
			count++
		}
		total += o.Bytes
		label := o.Label
		if o.Advice.Hot {
			label += " *hot*"
		}
		if o.Admin {
			label += " (admin)"
		}
		why := o.Advice.Reason
		if why == "" || o.Risk != knowledge.Safe {
			why = strings.TrimPrefix(why+"; "+o.Note, "; ")
		}
		fmt.Printf("  %2d  %s  %9s  %-6s  %s - %s\n", i+1, box, knowledge.Size(o.Bytes), o.Risk, label, why)
	}
	fmt.Printf("\nTicked: %d of %d, %s of %s\n", count, len(offers), knowledge.Size(ticked), knowledge.Size(total))
}

func printResults(s *history.Session, results []history.Deleted, dryRun bool) {
	fmt.Println()
	var freed uint64
	for _, r := range results {
		mark := "ok  "
		if !r.OK {
			mark = "FAIL"
		}
		line := fmt.Sprintf("  %s  %9s  %s", mark, knowledge.Size(r.Freed), r.Label)
		if r.Message != "" {
			line += " - " + r.Message
		}
		fmt.Println(line)
		freed += r.Freed
	}
	if dryRun {
		fmt.Printf("\nDry run: would free about %s. Nothing was deleted or recorded.\n", knowledge.Size(freed))
		return
	}
	fmt.Printf("\nFreed %s.", knowledge.Size(freed))
	if s.DiskFreeAfter > 0 {
		fmt.Printf(" %s now has %s free.", s.Drive, knowledge.Size(s.DiskFreeAfter))
	}
	fmt.Printf(" Noted in session %s.\n", s.ID)
}

func printNextTime(l *knowledge.Lessons) {
	if l == nil || len(l.Focus) == 0 {
		return
	}
	fmt.Println("\nLearned - next time look first at:")
	for i, f := range l.Focus {
		if i == 5 {
			break
		}
		fmt.Printf("  %d. %s - %s\n", f.Rank, f.Label, f.Reason)
	}
}

func printLessons(l *knowledge.Lessons) {
	if l == nil || (l.Sessions == 0 && len(l.Places) == 0) {
		fmt.Println("Nothing learned yet: there is no session in the history. Run `cleanmind` first.")
		return
	}
	for _, in := range l.Insights {
		fmt.Println(in.Text)
	}
	if len(l.Focus) > 0 {
		fmt.Println("\nFocus (what a quick run measures), best first:")
		for _, f := range l.Focus {
			fmt.Printf("  %2d. %-28s ~%-9s %s\n      %s\n", f.Rank, f.Label, knowledge.Size(f.ExpectBytes), f.Reason, f.ID)
		}
	}
	var hot, keep []string
	for _, p := range l.Places {
		if p.Hot {
			hot = append(hot, fmt.Sprintf("%s (avg %s)", p.Label, knowledge.Size(p.AvgBytes)))
		}
		if p.Habit == knowledge.HabitKeep {
			keep = append(keep, p.Label)
		}
	}
	if len(hot) > 0 {
		fmt.Println("\nHot spots:", strings.Join(hot, ", "))
	}
	if len(keep) > 0 {
		fmt.Println("You usually keep:", strings.Join(keep, ", "))
	}
}

func printSessions(sessions []history.Session) {
	if len(sessions) == 0 {
		fmt.Println("No sessions yet. Run `cleanmind` first.")
		return
	}
	fmt.Printf("  %-15s  %-16s  %-5s  %-7s  %7s  %9s\n", "session", "started", "mode", "status", "deleted", "freed")
	for _, s := range sessions {
		fmt.Printf("  %-15s  %-16s  %-5s  %-7s  %7d  %9s\n", s.ID, stamp(s.Started), s.Mode, s.Status, len(s.Deleted), knowledge.Size(s.FreedBytes))
	}
	fmt.Println("\n`cleanmind history ID` (or `last`) shows what a session deleted and kept.")
}

func printSession(s history.Session) {
	fmt.Printf("Session %s - %s, %s scan, %s\n", s.ID, stamp(s.Started), s.Mode, s.Status)
	if s.DiskFreeBefore > 0 {
		line := fmt.Sprintf("%s free before: %s", s.Drive, knowledge.Size(s.DiskFreeBefore))
		if s.DiskFreeAfter > 0 {
			line += ", after: " + knowledge.Size(s.DiskFreeAfter)
		}
		fmt.Println(line)
	}
	if s.Note != "" {
		fmt.Println("Note:", s.Note)
	}
	if len(s.Deleted) > 0 {
		fmt.Printf("\nDeleted (%s freed):\n", knowledge.Size(s.FreedBytes))
		for _, d := range s.Deleted {
			line := fmt.Sprintf("  %9s  %s  [%s]", knowledge.Size(d.Freed), d.Label, d.ID)
			if !d.OK {
				line += "  FAILED"
			}
			if d.Message != "" {
				line += " - " + d.Message
			}
			fmt.Println(line)
		}
	} else {
		fmt.Println("\nNothing was deleted.")
	}
	if len(s.Kept) > 0 {
		fmt.Println("\nOffered but kept:")
		for _, k := range s.Kept {
			fmt.Printf("  %9s  %s  [%s]\n", knowledge.Size(k.Bytes), k.Label, k.ID)
		}
	}
	fmt.Printf("\nMeasured %d places in total.\n", len(s.Observed))
}

func printKnowledge(st *state) {
	storePath, _ := knowledge.StorePath()
	historyDir, _ := history.Dir()
	builtin, user := 0, 0
	for _, r := range st.base.Rules {
		if r.Source == knowledge.SourceBuiltin {
			builtin++
		} else {
			user++
		}
	}
	fmt.Printf("Knowledge: %s\nHistory:   %s (%d sessions)\n", storePath, historyDir, len(st.sessions))
	fmt.Printf("Rules:     %d built-in, %d loaded; %d kinds of build output\n\n", builtin, user, len(st.base.Artifacts))
	if len(st.base.Prefs) > 0 {
		fmt.Println("Your preferences:")
		for _, p := range st.base.Store.Preferences {
			fmt.Printf("  %-6s %s %s\n", p.Action, p.ID, p.Note)
		}
		fmt.Println()
	}
	printLessons(st.base.Lessons)
}

// --- JSON -------------------------------------------------------------------------------------

type pastJSON struct {
	Offered      int     `json:"offered"`
	Cleaned      int     `json:"cleaned"`
	Kept         int     `json:"kept"`
	FreedBytes   uint64  `json:"freed_bytes"`
	LastCleaned  string  `json:"last_cleaned,omitempty"`
	RegrowPerDay float64 `json:"regrow_bytes_per_day,omitempty"`
	AvgBytes     uint64  `json:"avg_bytes"`
	Sessions     int     `json:"sessions"`
	Habit        string  `json:"habit,omitempty"`
}

func pastView(p *knowledge.Place) *pastJSON {
	if p == nil {
		return nil
	}
	return &pastJSON{
		Offered: p.Offered, Cleaned: p.Cleaned, Kept: p.Kept, FreedBytes: p.Freed, LastCleaned: rfc(p.LastCleaned),
		RegrowPerDay: p.RegrowPerDay, AvgBytes: p.AvgBytes, Sessions: p.Sessions, Habit: p.Habit,
	}
}

type suggestionJSON struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	Label     string         `json:"label"`
	Location  string         `json:"location"`
	SizeBytes uint64         `json:"size_bytes"`
	Size      string         `json:"size"`
	Risk      knowledge.Risk `json:"risk"`
	Note      string         `json:"note"`
	Preselect bool           `json:"preselect"`
	Reason    string         `json:"reason"`
	Hot       bool           `json:"hot"`
	Admin     bool           `json:"needs_admin"`
	UserRule  bool           `json:"user_rule"`
	History   *pastJSON      `json:"history,omitempty"`
}

type focusJSON struct {
	Rank        int    `json:"rank"`
	ID          string `json:"id"`
	Label       string `json:"label"`
	ExpectBytes uint64 `json:"expect_bytes"`
	Expect      string `json:"expect"`
	Reason      string `json:"reason"`
}

func focusView(l *knowledge.Lessons) []focusJSON {
	out := []focusJSON{}
	if l == nil {
		return out
	}
	for _, f := range l.Focus {
		out = append(out, focusJSON{f.Rank, f.ID, f.Label, f.ExpectBytes, knowledge.Size(f.ExpectBytes), f.Reason})
	}
	return out
}

func suggestView(st *state, s *history.Session, offers []suggestion) any {
	list := []suggestionJSON{}
	var total, ticked uint64
	for _, o := range offers {
		total += o.Bytes
		if o.Advice.Preselect {
			ticked += o.Bytes
		}
		list = append(list, suggestionJSON{
			ID: o.ID, Kind: o.Kind, Label: o.Label, Location: o.Location, SizeBytes: o.Bytes, Size: knowledge.Size(o.Bytes),
			Risk: o.Risk, Note: o.Note, Preselect: o.Advice.Preselect, Reason: o.Advice.Reason, Hot: o.Advice.Hot,
			Admin: o.Admin, UserRule: o.UserRule, History: pastView(st.base.Lessons.Find(o.ID)),
		})
	}
	return map[string]any{
		"session":           s.ID,
		"mode":              s.Mode,
		"drive":             s.Drive,
		"disk_free_bytes":   s.DiskFreeBefore,
		"disk_free":         knowledge.Size(s.DiskFreeBefore),
		"measured_places":   len(s.Observed),
		"suggestions":       list,
		"total_bytes":       total,
		"total":             knowledge.Size(total),
		"preselected_bytes": ticked,
		"preselected":       knowledge.Size(ticked),
	}
}

type deletedJSON struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Location    string `json:"location,omitempty"`
	At          string `json:"at,omitempty"`
	BeforeBytes uint64 `json:"before_bytes"`
	FreedBytes  uint64 `json:"freed_bytes"`
	Freed       string `json:"freed"`
	OK          bool   `json:"ok"`
	Message     string `json:"message,omitempty"`
}

func deletedView(items []history.Deleted) []deletedJSON {
	out := []deletedJSON{}
	for _, d := range items {
		out = append(out, deletedJSON{d.ID, d.Label, d.Location, rfc(d.At), d.Bytes, d.Freed, knowledge.Size(d.Freed), d.OK, d.Message})
	}
	return out
}

func cleanView(st *state, s *history.Session, results []history.Deleted, dryRun bool) any {
	var freed uint64
	for _, r := range results {
		freed += r.Freed
	}
	view := map[string]any{
		"session":     s.ID,
		"dry_run":     dryRun,
		"results":     deletedView(results),
		"freed_bytes": freed,
		"freed":       knowledge.Size(freed),
	}
	if !dryRun {
		view["disk_free_bytes"] = s.DiskFreeAfter
		view["disk_free"] = knowledge.Size(s.DiskFreeAfter)
		view["kept"] = s.Kept
		view["learned"] = lessonsView(st.base.Lessons)
	}
	return view
}

func lessonsView(l *knowledge.Lessons) any {
	if l == nil {
		l = &knowledge.Lessons{}
	}
	type placeJSON struct {
		ID    string         `json:"id"`
		Label string         `json:"label"`
		Risk  knowledge.Risk `json:"risk"`
		pastJSON
		ExpectNextBytes uint64 `json:"expect_next_bytes"`
	}
	hot, keeps, cleans := []placeJSON{}, []placeJSON{}, []placeJSON{}
	insights := map[string]string{}
	for i := range l.Places {
		p := &l.Places[i]
		view := placeJSON{p.ID, p.Label, p.Risk, *pastView(p), p.ExpectNextBytes}
		if p.Hot {
			hot = append(hot, view)
		}
		switch p.Habit {
		case knowledge.HabitKeep:
			keeps = append(keeps, view)
		case knowledge.HabitClean:
			cleans = append(cleans, view)
		}
	}
	for _, in := range l.Insights {
		insights[in.Key] = in.Text
	}
	return map[string]any{
		"learned_at":        rfc(l.LearnedAt),
		"sessions":          l.Sessions,
		"cleans":            l.Cleans,
		"total_freed_bytes": l.TotalFreed,
		"total_freed":       knowledge.Size(l.TotalFreed),
		"focus":             focusView(l),
		"hot_spots":         hot,
		"usually_cleaned":   cleans,
		"usually_kept":      keeps,
		"insights":          insights,
		"known_places":      len(l.Places),
	}
}

type sessionJSON struct {
	ID             string         `json:"id"`
	Started        string         `json:"started"`
	Mode           string         `json:"mode"`
	Status         string         `json:"status"`
	Cleaned        string         `json:"cleaned,omitempty"`
	Drive          string         `json:"drive,omitempty"`
	DiskFreeBefore uint64         `json:"disk_free_before_bytes,omitempty"`
	DiskFreeAfter  uint64         `json:"disk_free_after_bytes,omitempty"`
	FreedBytes     uint64         `json:"freed_bytes"`
	Freed          string         `json:"freed"`
	DeletedCount   int            `json:"deleted_count"`
	KeptCount      int            `json:"kept_count"`
	Measured       int            `json:"measured_places"`
	Note           string         `json:"note,omitempty"`
	Deleted        []deletedJSON  `json:"deleted,omitempty"`
	Kept           []history.Kept `json:"kept,omitempty"`
}

func sessionView(s history.Session, detail bool) sessionJSON {
	view := sessionJSON{
		ID: s.ID, Started: rfc(s.Started), Mode: s.Mode, Status: s.Status, Cleaned: rfc(s.Cleaned), Drive: s.Drive,
		DiskFreeBefore: s.DiskFreeBefore, DiskFreeAfter: s.DiskFreeAfter, FreedBytes: s.FreedBytes,
		Freed: knowledge.Size(s.FreedBytes), DeletedCount: len(s.Deleted), KeptCount: len(s.Kept),
		Measured: len(s.Observed), Note: s.Note,
	}
	if detail {
		view.Deleted, view.Kept = deletedView(s.Deleted), s.Kept
	}
	return view
}

func knowledgeView(st *state) any {
	type ruleJSON struct {
		ID     string         `json:"id"`
		Label  string         `json:"label"`
		Risk   knowledge.Risk `json:"risk"`
		Source string         `json:"source"`
		Note   string         `json:"note"`
	}
	rules := []ruleJSON{}
	for _, r := range st.base.Rules {
		rules = append(rules, ruleJSON{r.ID, r.Label, r.Risk, r.Source, r.Note})
	}
	type prefJSON struct {
		ID     string `json:"id"`
		Action string `json:"action"`
		Note   string `json:"note,omitempty"`
	}
	prefs := []prefJSON{}
	for _, p := range st.base.Store.Preferences {
		prefs = append(prefs, prefJSON{p.ID, p.Action, p.Note})
	}
	kinds := []string{}
	for _, a := range st.base.Artifacts {
		kinds = append(kinds, a.Name)
	}
	storePath, _ := knowledge.StorePath()
	historyDir, _ := history.Dir()
	return map[string]any{
		"knowledge_file": storePath,
		"history_dir":    historyDir,
		"sessions":       len(st.sessions),
		"rules":          rules,
		"artifact_kinds": kinds,
		"preferences":    prefs,
		"lessons":        lessonsView(st.base.Lessons),
	}
}
