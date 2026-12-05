// Package knowledge is the XML knowledge base: rules (where junk lives), artifact kinds,
// the user's preferences and the lessons learned from past sessions.
//
// Two sources are merged at start-up: the catalog embedded in the binary and the user's store
// at ~/.cache-cleaner/knowledge.xml (rules added with `load`, preferences, lessons).
package knowledge

import (
	_ "embed"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

//go:embed windows11.xml
var windows11 []byte

type Risk string

const (
	Safe   Risk = "safe"
	Review Risk = "review"
	Danger Risk = "danger"
)

func (r Risk) Valid() bool { return r == Safe || r == Review || r == Danger }

// Time is a time.Time written as an RFC 3339 attribute; the zero time is omitted.
type Time struct{ time.Time }

func At(t time.Time) Time { return Time{t.Truncate(time.Second)} }

func (t Time) MarshalXMLAttr(name xml.Name) (xml.Attr, error) {
	if t.IsZero() {
		return xml.Attr{}, nil
	}
	return xml.Attr{Name: name, Value: t.Format(time.RFC3339)}, nil
}

func (t *Time) UnmarshalXMLAttr(attr xml.Attr) error {
	if attr.Value == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, attr.Value)
	if err != nil {
		return fmt.Errorf("attribute %s: %w", attr.Name.Local, err)
	}
	t.Time = parsed
	return nil
}

// File is one knowledge document: the embedded catalog, the user's store, or a file to load.
type File struct {
	XMLName     xml.Name       `xml:"knowledge"`
	Version     int            `xml:"version,attr"`
	Platform    string         `xml:"platform,attr,omitempty"`
	Rules       []Rule         `xml:"rules>rule"`
	Artifacts   []ArtifactKind `xml:"artifacts>artifact"`
	Preferences []Preference   `xml:"preferences>prefer"`
	Lessons     *Lessons       `xml:"lessons"`
}

const (
	SourceBuiltin = "builtin"
	SourceUser    = "user"

	ActionRecycleBin = "recycle-bin"
)

type Rule struct {
	ID          string     `xml:"id,attr"`
	Label       string     `xml:"label,attr"`
	Risk        Risk       `xml:"risk,attr"`
	Action      string     `xml:"action,attr,omitempty"`
	MinAgeHours int        `xml:"minAgeHours,attr,omitempty"`
	Admin       bool       `xml:"admin,attr,omitempty"`
	Note        string     `xml:"note"`
	Paths       []PathSpec `xml:"path"`
	// Source says who vouches for the paths; never read from a file.
	Source string `xml:"-"`
}

type PathSpec struct {
	Env   string `xml:"env,attr,omitempty"`
	Mode  string `xml:"mode,attr,omitempty"` // "" = directory contents, "files" = matched files
	Value string `xml:",chardata"`
}

type ArtifactKind struct {
	Name    string `xml:"name,attr"`
	Markers string `xml:"markers,attr"` // comma-separated; one must sit next to the directory
	Risk    Risk   `xml:"risk,attr"`
	Note    string `xml:"note"`
}

func (a ArtifactKind) MarkerList() []string {
	var out []string
	for _, m := range strings.Split(a.Markers, ",") {
		if m = strings.TrimSpace(m); m != "" {
			out = append(out, m)
		}
	}
	return out
}

const (
	PreferAlways = "always" // pre-select every time (never applies to danger)
	PreferNever  = "never"  // do not scan or suggest
)

type Preference struct {
	ID     string `xml:"id,attr"`
	Action string `xml:"action,attr"`
	At     Time   `xml:"at,attr"`
	Note   string `xml:",chardata"`
}

// Lessons is everything the learn phase derived from history. Regenerated as a whole.
type Lessons struct {
	LearnedAt  Time        `xml:"learnedAt,attr"`
	Sessions   int         `xml:"sessions,attr"`
	Cleans     int         `xml:"cleans,attr"`
	TotalFreed uint64      `xml:"totalFreed,attr"`
	Focus      []FocusItem `xml:"focus>target"`
	Insights   []Insight   `xml:"insight"`
	Places     []Place     `xml:"place"`
}

// FocusItem is one place worth checking first next time, best first.
type FocusItem struct {
	Rank        int    `xml:"rank,attr"`
	ID          string `xml:"id,attr"`
	Label       string `xml:"label,attr"`
	ExpectBytes uint64 `xml:"expectBytes,attr"`
	Reason      string `xml:",chardata"`
}

type Insight struct {
	Key  string `xml:"key,attr"`
	Text string `xml:",chardata"`
}

const (
	KindRule     = "rule"
	KindArtifact = "artifact"

	HabitClean = "clean"
	HabitKeep  = "keep"
)

// Place is what was learned about one suggestion id.
type Place struct {
	ID              string  `xml:"id,attr"`
	Label           string  `xml:"label,attr"`
	Kind            string  `xml:"kind,attr"`
	Risk            Risk    `xml:"risk,attr"`
	Location        string  `xml:"location,attr,omitempty"`
	Project         string  `xml:"project,attr,omitempty"`
	ArtifactKind    string  `xml:"artifactKind,attr,omitempty"`
	Sessions        int     `xml:"sessions,attr"`
	AvgBytes        uint64  `xml:"avgBytes,attr"`
	LastBytes       uint64  `xml:"lastBytes,attr"`
	MaxBytes        uint64  `xml:"maxBytes,attr"`
	LastSeen        Time    `xml:"lastSeen,attr"`
	Offered         int     `xml:"offered,attr"`
	Cleaned         int     `xml:"cleaned,attr"`
	Kept            int     `xml:"kept,attr"`
	Freed           uint64  `xml:"freed,attr"`
	LastCleaned     Time    `xml:"lastCleaned,attr"`
	LeftAfterClean  uint64  `xml:"leftAfterClean,attr,omitempty"`
	RegrowPerDay    float64 `xml:"regrowPerDay,attr,omitempty"`
	Hot             bool    `xml:"hot,attr,omitempty"`
	Habit           string  `xml:"habit,attr,omitempty"`
	ExpectNextBytes uint64  `xml:"expectNextBytes,attr,omitempty"`
}

func (l *Lessons) Find(id string) *Place {
	if l == nil {
		return nil
	}
	for i := range l.Places {
		if l.Places[i].ID == id {
			return &l.Places[i]
		}
	}
	return nil
}

// --- Store ------------------------------------------------------------------------------------

// Home is the data directory: $CLEANMIND_HOME, else ~/.cache-cleaner.
func Home() (string, error) {
	if dir := os.Getenv("CLEANMIND_HOME"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot find home directory: %w", err)
	}
	return filepath.Join(home, ".cache-cleaner"), nil
}

func StorePath() (string, error) {
	home, err := Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "knowledge.xml"), nil
}

// Parse reads one knowledge document.
func Parse(data []byte) (*File, error) {
	var f File
	if err := xml.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	for i := range f.Rules {
		f.Rules[i].Note = strings.TrimSpace(f.Rules[i].Note)
		for j := range f.Rules[i].Paths {
			f.Rules[i].Paths[j].Value = strings.TrimSpace(f.Rules[i].Paths[j].Value)
		}
	}
	for i := range f.Artifacts {
		f.Artifacts[i].Note = strings.TrimSpace(f.Artifacts[i].Note)
	}
	for i := range f.Preferences {
		f.Preferences[i].Note = strings.TrimSpace(f.Preferences[i].Note)
	}
	return &f, nil
}

// LoadStore reads the user's store; a missing file is an empty store. A corrupt file is an
// error: it holds what was learned and must not be silently replaced.
func LoadStore() (*File, error) {
	path, err := StorePath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &File{Version: 1}, nil
	}
	if err != nil {
		return nil, err
	}
	f, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("corrupt knowledge file %s: %w", path, err)
	}
	return f, nil
}

// SaveStore writes the store atomically.
func SaveStore(f *File) error {
	path, err := StorePath()
	if err != nil {
		return err
	}
	f.Version = 1
	f.Platform = runtime.GOOS
	return WriteXML(path, f)
}

// WriteXML marshals v to path through a temp file, so an interrupted run never leaves half a file.
func WriteXML(path string, v any) error {
	body, err := xml.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append([]byte(xml.Header), append(body, '\n')...), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Base is the merged knowledge the commands work from.
type Base struct {
	Rules     []Rule
	Artifacts []ArtifactKind
	Prefs     map[string]Preference
	Lessons   *Lessons
	Store     *File
}

// Load merges the built-in catalog for this platform with the user's store. A store rule with
// the id of a built-in one replaces it (and is trusted as a user rule, not as a built-in).
func Load() (*Base, error) {
	store, err := LoadStore()
	if err != nil {
		return nil, err
	}
	base := &Base{Prefs: map[string]Preference{}, Lessons: store.Lessons, Store: store}
	if runtime.GOOS == "windows" {
		builtin, err := Parse(windows11)
		if err != nil {
			return nil, fmt.Errorf("built-in catalog: %w", err)
		}
		for _, r := range builtin.Rules {
			r.Source = SourceBuiltin
			base.Rules = append(base.Rules, r)
		}
		base.Artifacts = builtin.Artifacts
	}
	for _, r := range store.Rules {
		r.Source = SourceUser
		base.Rules = upsertRule(base.Rules, r)
	}
	for _, a := range store.Artifacts {
		base.Artifacts = upsertArtifact(base.Artifacts, a)
	}
	for _, p := range store.Preferences {
		base.Prefs[p.ID] = p
	}
	return base, nil
}

func (b *Base) Rule(id string) *Rule {
	for i := range b.Rules {
		if b.Rules[i].ID == id {
			return &b.Rules[i]
		}
	}
	return nil
}

func (b *Base) Artifact(name string) *ArtifactKind {
	for i := range b.Artifacts {
		if b.Artifacts[i].Name == name {
			return &b.Artifacts[i]
		}
	}
	return nil
}

func upsertRule(rules []Rule, r Rule) []Rule {
	for i := range rules {
		if rules[i].ID == r.ID {
			rules[i] = r
			return rules
		}
	}
	return append(rules, r)
}

func upsertArtifact(kinds []ArtifactKind, a ArtifactKind) []ArtifactKind {
	for i := range kinds {
		if kinds[i].Name == a.Name {
			kinds[i] = a
			return kinds
		}
	}
	return append(kinds, a)
}

// SetPreference records (or with action "" removes) a preference in the store.
func SetPreference(store *File, pref Preference) {
	kept := store.Preferences[:0]
	for _, p := range store.Preferences {
		if p.ID != pref.ID {
			kept = append(kept, p)
		}
	}
	store.Preferences = kept
	if pref.Action != "" {
		store.Preferences = append(store.Preferences, pref)
	}
}

// --- Loading someone else's knowledge -----------------------------------------------------------

// MergeReport says what `load` did with a file.
type MergeReport struct {
	Rules       []string `json:"rules"`
	Artifacts   []string `json:"artifacts"`
	Preferences []string `json:"preferences"`
	Rejected    []string `json:"rejected"`
	Ignored     []string `json:"ignored"`
}

// Merge adds the rules, artifact kinds and preferences of incoming to store. Anything that
// fails validation is rejected with a reason; nothing else in the file is affected.
// Lessons are never imported: they are derived from this machine's own history.
func Merge(store, incoming *File) MergeReport {
	var report MergeReport
	for _, r := range incoming.Rules {
		if err := ValidateUserRule(r); err != nil {
			report.Rejected = append(report.Rejected, fmt.Sprintf("rule %q: %v", r.ID, err))
			continue
		}
		store.Rules = upsertRule(store.Rules, r)
		report.Rules = append(report.Rules, r.ID)
	}
	for _, a := range incoming.Artifacts {
		if err := validateArtifact(a); err != nil {
			report.Rejected = append(report.Rejected, fmt.Sprintf("artifact %q: %v", a.Name, err))
			continue
		}
		store.Artifacts = upsertArtifact(store.Artifacts, a)
		report.Artifacts = append(report.Artifacts, a.Name)
	}
	for _, p := range incoming.Preferences {
		if p.ID == "" || (p.Action != PreferAlways && p.Action != PreferNever) {
			report.Rejected = append(report.Rejected, fmt.Sprintf("preference %q: action must be always or never", p.ID))
			continue
		}
		SetPreference(store, p)
		report.Preferences = append(report.Preferences, p.ID+"="+p.Action)
	}
	if incoming.Lessons != nil {
		report.Ignored = append(report.Ignored, "lessons (derived from this machine's history; run `cleanmind learn`)")
	}
	return report
}

// ValidateUserRule checks a rule that did not come from the built-in catalog.
func ValidateUserRule(r Rule) error {
	if r.ID == "" || strings.ContainsAny(r.ID, " \t\r\n") {
		return errors.New("id is required and cannot contain spaces")
	}
	if strings.HasPrefix(r.ID, "artifact:") {
		return errors.New(`ids starting with "artifact:" are reserved`)
	}
	if r.Label == "" {
		return errors.New("label is required")
	}
	if !r.Risk.Valid() {
		return fmt.Errorf("risk must be safe, review or danger (got %q)", r.Risk)
	}
	if r.Action != "" {
		return errors.New("actions are only available to built-in rules")
	}
	if r.MinAgeHours < 0 {
		return errors.New("minAgeHours cannot be negative")
	}
	if len(r.Paths) == 0 {
		return errors.New("at least one <path> is required")
	}
	for _, p := range r.Paths {
		if p.Mode != "" && p.Mode != "files" {
			return fmt.Errorf("path mode must be empty or files (got %q)", p.Mode)
		}
		expanded, ok := Expand(p)
		if !ok {
			// An unset variable on this machine: the rule simply never matches here.
			continue
		}
		if err := CheckPattern(expanded, p.Mode); err != nil {
			return err
		}
		check := expanded
		if p.Mode == "files" {
			check = filepath.Dir(expanded)
		}
		if err := Protected(check, false); err != nil {
			return err
		}
	}
	return nil
}

func validateArtifact(a ArtifactKind) error {
	if a.Name == "" || strings.ContainsAny(a.Name, `/\*?`) || a.Name == "." || a.Name == ".." || a.Name == ".git" {
		return errors.New("name must be a plain directory name")
	}
	if len(a.MarkerList()) == 0 {
		return errors.New("markers is required (a file that must sit next to the directory)")
	}
	if !a.Risk.Valid() {
		return fmt.Errorf("risk must be safe, review or danger (got %q)", a.Risk)
	}
	return nil
}
