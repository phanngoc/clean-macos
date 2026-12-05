// cleanmind frees disk space from what it knows and what it learned about you.
//
// Knowledge is XML: a built-in catalog for Windows 11 plus ~/.cache-cleaner/knowledge.xml.
// Every session is noted in ~/.cache-cleaner/history, and a learning phase turns that history
// into lessons: what you clean, what you keep, what fills up again, where to look first.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"cleanmind/internal/history"
	"cleanmind/internal/knowledge"
)

const help = `cleanmind - clean this PC from what it knows and what it learned about you

  cleanmind                 scan, show suggestions (ticked from your habits), clean what you confirm
  cleanmind run [flags]     the same; --yes cleans the ticked ones without asking
  cleanmind suggest         scan only: list suggestions (--json for scripts and the Claude skill)
  cleanmind clean --select ID [--select ID ...]
                            delete exactly these ids from the last scan (--dry-run to preview)
  cleanmind learn           re-run the learning phase over the whole history
  cleanmind history [ID|last]
                            sessions, or what one session deleted and kept
  cleanmind knowledge       what is known: rules, preferences, focus, hot spots (--xml, --json)
  cleanmind load FILE       load knowledge: an XML rules file, or the old CLI's memory.json
  cleanmind prefer ID always|never|auto
                            always tick / never suggest a place / back to learned behaviour

Scan flags (run, suggest):
  --quick           only the focus places learned so far (default while a full scan is recent)
  --full            scan everything
  --min-mb N        hide suggestions smaller than N MB (default 50)
  --root PATH       extra folder to search for build output of idle projects (repeatable)
  --idle-days N     a project is idle after N days without changes (default 30)
  --no-artifacts    skip build output (node_modules, target, .venv, ...)

Data lives in ~/.cache-cleaner (or $CLEANMIND_HOME): knowledge.xml and history/session-*.xml.
Exit codes: 0 ok, 1 failure, 2 wrong usage (e.g. an id that was not in the last scan).
`

func main() {
	args := os.Args[1:]
	command := "run"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command, args = args[0], args[1:]
	}
	commands := map[string]func([]string) error{
		"run": cmdRun, "suggest": cmdSuggest, "clean": cmdClean, "learn": cmdLearn,
		"history": cmdHistory, "knowledge": cmdKnowledge, "load": cmdLoad, "prefer": cmdPrefer,
	}
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") && command == "run" {
		command = "help"
	}
	if command == "help" {
		fmt.Print(help)
		return
	}
	run, ok := commands[command]
	if !ok {
		fmt.Fprintf(os.Stderr, "cleanmind: unknown command %q\n\n%s", command, help)
		os.Exit(2)
	}
	if err := run(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "cleanmind:", strings.TrimPrefix(err.Error(), "usage: "))
		if errors.Is(err, errUsage) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

// parse accepts flags before, between and after positional arguments.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Print(help)
				return nil, err
			}
			return nil, usagef("%v (see `cleanmind help`)", err)
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func scanFlagSet(name string, f *scanFlags) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.BoolVar(&f.quick, "quick", false, "")
	fs.BoolVar(&f.full, "full", false, "")
	fs.IntVar(&f.minMB, "min-mb", 50, "")
	fs.IntVar(&f.idleDays, "idle-days", 30, "")
	fs.BoolVar(&f.noArtifacts, "no-artifacts", false, "")
	fs.Var((*multi)(&f.roots), "root", "")
	return fs
}

func checkScanFlags(f scanFlags, positional []string) error {
	switch {
	case len(positional) > 0:
		return usagef("unexpected argument %q", positional[0])
	case f.quick && f.full:
		return usagef("--quick and --full exclude each other")
	case f.minMB < 0 || f.idleDays < 1:
		return usagef("--min-mb cannot be negative and --idle-days must be at least 1")
	}
	return nil
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func progressTo(w io.Writer) func(string) {
	return func(msg string) { fmt.Fprintln(w, "  ...", msg) }
}

// --- run --------------------------------------------------------------------------------------

func cmdRun(args []string) error {
	var f scanFlags
	fs := scanFlagSet("run", &f)
	yes := fs.Bool("yes", false, "")
	dryRun := fs.Bool("dry-run", false, "")
	positional, err := parse(fs, args)
	if err != nil {
		return err
	}
	if err := checkScanFlags(f, positional); err != nil {
		return err
	}
	st, err := loadState()
	if err != nil {
		return err
	}
	session, offers, err := st.scan(f, progressTo(os.Stderr))
	if err != nil {
		return err
	}
	printHeader(st, session)
	if len(offers) == 0 {
		fmt.Printf("Nothing of %d MB or more to clean.\n", f.minMB)
		return nil
	}

	selected := make([]bool, len(offers))
	for i, o := range offers {
		selected[i] = o.Advice.Preselect
	}
	if !*yes {
		ok, err := choose(offers, selected)
		if err != nil || !ok {
			return err
		}
	} else {
		printOffers(offers, selected)
	}
	var ids []string
	for i, o := range offers {
		if selected[i] {
			ids = append(ids, o.ID)
		}
	}
	if len(ids) == 0 {
		fmt.Println("Nothing selected; nothing deleted.")
		return nil
	}
	session, results, err := st.clean(ids, *dryRun, "")
	if err != nil {
		return err
	}
	printResults(session, results, *dryRun)
	if !*dryRun {
		printNextTime(st.base.Lessons)
	}
	return nil
}

// choose lets the user toggle rows by number; true when they confirmed a clean.
func choose(offers []suggestion, selected []bool) (bool, error) {
	in := bufio.NewScanner(os.Stdin)
	for {
		printOffers(offers, selected)
		fmt.Print("\nEnter = clean the ticked ones | numbers toggle (2 5-7) | a = all safe | n = none | q = quit\n> ")
		if !in.Scan() {
			fmt.Println("\nNo input; nothing deleted.")
			return false, in.Err()
		}
		line := strings.ToLower(strings.TrimSpace(in.Text()))
		switch line {
		case "":
			count, bytes := 0, uint64(0)
			for i, o := range offers {
				if selected[i] {
					count++
					bytes += o.Bytes
				}
			}
			if count == 0 {
				return true, nil
			}
			fmt.Printf("Delete %d items, about %s? [y/N] ", count, knowledge.Size(bytes))
			if in.Scan() && strings.HasPrefix(strings.ToLower(strings.TrimSpace(in.Text())), "y") {
				return true, nil
			}
			fmt.Println("Not confirmed.")
		case "q", "quit", "exit":
			fmt.Println("Nothing deleted.")
			return false, nil
		case "a":
			for i, o := range offers {
				selected[i] = o.Risk == knowledge.Safe
			}
		case "n":
			for i := range selected {
				selected[i] = false
			}
		default:
			if err := toggle(line, offers, selected); err != nil {
				fmt.Println("  ?", err)
			}
		}
	}
}

// toggle flips the rows named by "2 5-7,9".
func toggle(line string, offers []suggestion, selected []bool) error {
	for _, token := range strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ' ' }) {
		var from, to int
		if n, _ := fmt.Sscanf(token, "%d-%d", &from, &to); n != 2 {
			if n, _ := fmt.Sscanf(token, "%d", &from); n != 1 {
				return fmt.Errorf("%q is not a row number, a range, a, n or q", token)
			}
			to = from
		}
		if from < 1 || to > len(offers) || from > to {
			return fmt.Errorf("%q is outside 1-%d", token, len(offers))
		}
		for i := from - 1; i < to; i++ {
			selected[i] = !selected[i]
			if selected[i] && offers[i].Risk == knowledge.Danger {
				fmt.Printf("  ! %s: %s\n", offers[i].Label, offers[i].Note)
			}
		}
	}
	return nil
}

// --- suggest ----------------------------------------------------------------------------------

func cmdSuggest(args []string) error {
	var f scanFlags
	fs := scanFlagSet("suggest", &f)
	asJSON := fs.Bool("json", false, "")
	positional, err := parse(fs, args)
	if err != nil {
		return err
	}
	if err := checkScanFlags(f, positional); err != nil {
		return err
	}
	st, err := loadState()
	if err != nil {
		return err
	}
	progress := progressTo(os.Stderr)
	if *asJSON {
		progress = nil
	}
	session, offers, err := st.scan(f, progress)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(suggestView(st, session, offers))
	}
	printHeader(st, session)
	if len(offers) == 0 {
		fmt.Printf("Nothing of %d MB or more to clean.\n", f.minMB)
		return nil
	}
	selected := make([]bool, len(offers))
	for i, o := range offers {
		selected[i] = o.Advice.Preselect
	}
	printOffers(offers, selected)
	fmt.Println("\nNothing deleted. `cleanmind` (no arguments) to pick and clean, or `cleanmind clean --select ID`.")
	return nil
}

// --- clean ------------------------------------------------------------------------------------

func cmdClean(args []string) error {
	fs := flag.NewFlagSet("clean", flag.ContinueOnError)
	var ids multi
	fs.Var(&ids, "select", "")
	dryRun := fs.Bool("dry-run", false, "")
	asJSON := fs.Bool("json", false, "")
	note := fs.String("note", "", "")
	positional, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return usagef("unexpected argument %q; pass ids with --select", positional[0])
	}
	if len(ids) == 0 {
		return usagef("nothing to clean: pass --select ID (ids come from `cleanmind suggest`)")
	}
	st, err := loadState()
	if err != nil {
		return err
	}
	session, results, err := st.clean(ids, *dryRun, *note)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(cleanView(st, session, results, *dryRun))
	}
	printResults(session, results, *dryRun)
	if !*dryRun {
		printNextTime(st.base.Lessons)
	}
	return nil
}

// --- learn ------------------------------------------------------------------------------------

func cmdLearn(args []string) error {
	fs := flag.NewFlagSet("learn", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	if positional, err := parse(fs, args); err != nil {
		return err
	} else if len(positional) > 0 {
		return usagef("unexpected argument %q", positional[0])
	}
	st, err := loadState()
	if err != nil {
		return err
	}
	if err := st.relearn(); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(lessonsView(st.base.Lessons))
	}
	printLessons(st.base.Lessons)
	return nil
}

// --- history ----------------------------------------------------------------------------------

func cmdHistory(args []string) error {
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	limit := fs.Int("limit", 20, "")
	positional, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 1 {
		return usagef("history takes one session id (or `last`)")
	}
	sessions, err := history.LoadAll()
	if err != nil {
		return err
	}
	if len(positional) == 1 {
		var found *history.Session
		for i := range sessions {
			if sessions[i].ID == positional[0] || (positional[0] == "last" && i == len(sessions)-1) {
				found = &sessions[i]
			}
		}
		if found == nil {
			return usagef("no session %q; `cleanmind history` lists them", positional[0])
		}
		if *asJSON {
			return printJSON(sessionView(*found, true))
		}
		printSession(*found)
		return nil
	}
	if *limit > 0 && len(sessions) > *limit {
		sessions = sessions[len(sessions)-*limit:]
	}
	if *asJSON {
		views := make([]sessionJSON, 0, len(sessions))
		for _, s := range sessions {
			views = append(views, sessionView(s, false))
		}
		return printJSON(views)
	}
	printSessions(sessions)
	return nil
}

// --- knowledge --------------------------------------------------------------------------------

func cmdKnowledge(args []string) error {
	fs := flag.NewFlagSet("knowledge", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	asXML := fs.Bool("xml", false, "")
	if positional, err := parse(fs, args); err != nil {
		return err
	} else if len(positional) > 0 {
		return usagef("unexpected argument %q", positional[0])
	}
	st, err := loadState()
	if err != nil {
		return err
	}
	storePath, _ := knowledge.StorePath()
	switch {
	case *asXML:
		data, err := os.ReadFile(storePath)
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s does not exist yet; run a scan first", storePath)
		}
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(data)
		return err
	case *asJSON:
		return printJSON(knowledgeView(st))
	}
	printKnowledge(st)
	return nil
}

// --- load -------------------------------------------------------------------------------------

func cmdLoad(args []string) error {
	fs := flag.NewFlagSet("load", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	dryRun := fs.Bool("dry-run", false, "")
	positional, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return usagef("load takes one file: knowledge XML, or the old CLI's memory.json")
	}
	data, err := os.ReadFile(positional[0])
	if err != nil {
		return err
	}
	st, err := loadState()
	if err != nil {
		return err
	}

	if strings.EqualFold(filepath.Ext(positional[0]), ".json") {
		prior, skipped, err := history.ImportLegacy(data, st.now)
		if err != nil {
			return err
		}
		// Drop what this CLI has no rule for (Docker, WSL caches): it could never measure them,
		// so they must not end up in the focus list.
		known := prior.Places[:0]
		for _, p := range prior.Places {
			if p.Kind == knowledge.KindRule && st.base.Rule(p.ID) == nil {
				skipped = append(skipped, p.ID)
				continue
			}
			known = append(known, p)
		}
		prior.Places = known
		if !*dryRun {
			if err := history.SavePrior(prior); err != nil {
				return err
			}
			st.prior = prior
			if err := st.relearn(); err != nil {
				return err
			}
		}
		if *asJSON {
			return printJSON(map[string]any{"imported_places": len(prior.Places), "skipped": skipped, "dry_run": *dryRun})
		}
		verb := "Imported"
		if *dryRun {
			verb = "Would import"
		}
		fmt.Printf("%s what the old CLI learned about %d places.\n", verb, len(prior.Places))
		if len(skipped) > 0 {
			fmt.Printf("Skipped %d this CLI cannot clean yet (WSL, large folders, Docker):\n", len(skipped))
			for _, id := range skipped {
				fmt.Println("  -", id)
			}
		}
		if !*dryRun {
			printLessons(st.base.Lessons)
		}
		return nil
	}

	incoming, err := knowledge.Parse(data)
	if err != nil {
		return fmt.Errorf("%s is not knowledge XML: %w", positional[0], err)
	}
	report := knowledge.Merge(st.base.Store, incoming)
	if !*dryRun {
		if err := knowledge.SaveStore(st.base.Store); err != nil {
			return err
		}
	}
	if *asJSON {
		return printJSON(report)
	}
	verb := "Loaded"
	if *dryRun {
		verb = "Would load"
	}
	fmt.Printf("%s %d rules, %d artifact kinds, %d preferences.\n", verb, len(report.Rules), len(report.Artifacts), len(report.Preferences))
	for _, id := range report.Rules {
		fmt.Println("  + rule", id)
	}
	for _, name := range report.Artifacts {
		fmt.Println("  + artifact", name)
	}
	for _, p := range report.Preferences {
		fmt.Println("  + prefer", p)
	}
	for _, r := range report.Rejected {
		fmt.Println("  x rejected:", r)
	}
	for _, i := range report.Ignored {
		fmt.Println("  - ignored:", i)
	}
	if len(report.Rules) > 0 {
		fmt.Println("Loaded rules are never ticked for you until you have cleaned them yourself.")
	}
	if len(report.Rejected) > 0 {
		return errors.New("some entries were rejected")
	}
	return nil
}

// --- prefer -----------------------------------------------------------------------------------

func cmdPrefer(args []string) error {
	fs := flag.NewFlagSet("prefer", flag.ContinueOnError)
	note := fs.String("note", "", "")
	positional, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(positional) != 2 {
		return usagef("prefer takes an id and one of: always, never, auto")
	}
	id, action := positional[0], positional[1]
	st, err := loadState()
	if err != nil {
		return err
	}
	known := st.base.Rule(id) != nil || st.base.Lessons.Find(id) != nil
	if !known {
		return usagef("%q is not a rule and was never seen in a scan", id)
	}
	switch action {
	case knowledge.PreferAlways, knowledge.PreferNever:
	case "auto":
		action = ""
	default:
		return usagef("action must be always, never or auto (got %q)", action)
	}
	pref := knowledge.Preference{ID: id, Action: action, At: knowledge.At(st.now), Note: *note}
	knowledge.SetPreference(st.base.Store, pref)
	if action == "" {
		delete(st.base.Prefs, id)
	} else {
		st.base.Prefs[id] = pref
	}
	if err := st.relearn(); err != nil {
		return err
	}
	switch action {
	case knowledge.PreferAlways:
		fmt.Printf("%s will be ticked every time (unless it is marked danger).\n", id)
	case knowledge.PreferNever:
		fmt.Printf("%s will no longer be scanned or suggested.\n", id)
	default:
		fmt.Printf("%s is back to learned behaviour.\n", id)
	}
	return nil
}
