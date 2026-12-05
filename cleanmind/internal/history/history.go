// Package history keeps one XML file per session under ~/.cache-cleaner/history: what was
// measured, what was offered, what the user deleted and what they kept. It is the single
// source of truth the learn phase derives its lessons from.
package history

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"cleanmind/internal/knowledge"
)

const (
	StatusOffered = "offered" // scanned and shown; nothing deleted (yet)
	StatusCleaned = "cleaned"

	ModeFull  = "full"
	ModeQuick = "quick"
)

type Session struct {
	XMLName        xml.Name       `xml:"session"`
	ID             string         `xml:"id,attr"`
	Started        knowledge.Time `xml:"started,attr"`
	Mode           string         `xml:"mode,attr"`
	Status         string         `xml:"status,attr"`
	Cleaned        knowledge.Time `xml:"cleaned,attr"`
	Drive          string         `xml:"drive,attr,omitempty"`
	DiskFreeBefore uint64         `xml:"diskFreeBefore,attr,omitempty"`
	DiskFreeAfter  uint64         `xml:"diskFreeAfter,attr,omitempty"`
	FreedBytes     uint64         `xml:"freedBytes,attr,omitempty"`
	Note           string         `xml:"note,omitempty"`
	Observed       []Observed     `xml:"observed>item"`
	Deleted        []Deleted      `xml:"deleted>item"`
	Kept           []Kept         `xml:"kept>item"`
}

// Observed is one place as measured by the scan.
type Observed struct {
	ID           string         `xml:"id,attr"`
	Label        string         `xml:"label,attr"`
	Kind         string         `xml:"kind,attr"`
	Risk         knowledge.Risk `xml:"risk,attr"`
	Bytes        uint64         `xml:"bytes,attr"`
	Location     string         `xml:"location,attr,omitempty"`
	Project      string         `xml:"project,attr,omitempty"`
	ArtifactKind string         `xml:"artifactKind,attr,omitempty"`
	// Offered: shown to the user as a suggestion (big enough). Only offered places count as
	// "kept" when the user cleans something else.
	Offered   bool `xml:"offered,attr,omitempty"`
	Preselect bool `xml:"preselect,attr,omitempty"`
	Hot       bool `xml:"hot,attr,omitempty"`
}

// Deleted is one place the user chose to clean, with the outcome.
type Deleted struct {
	ID       string         `xml:"id,attr"`
	Label    string         `xml:"label,attr"`
	Location string         `xml:"location,attr,omitempty"`
	At       knowledge.Time `xml:"at,attr"`
	Bytes    uint64         `xml:"bytes,attr"` // size right before deleting
	Freed    uint64         `xml:"freed,attr"`
	OK       bool           `xml:"ok,attr"`
	Message  string         `xml:",chardata"`
}

type Kept struct {
	ID    string `xml:"id,attr"`
	Label string `xml:"label,attr"`
	Bytes uint64 `xml:"bytes,attr"`
}

func (s *Session) Find(id string) *Observed {
	for i := range s.Observed {
		if s.Observed[i].ID == id {
			return &s.Observed[i]
		}
	}
	return nil
}

// WasDeleted reports whether id was (at least partly) removed in this session.
func (s *Session) WasDeleted(id string) bool {
	for _, d := range s.Deleted {
		if d.ID == id && (d.OK || d.Freed > 0) {
			return true
		}
	}
	return false
}

// RecordClean adds the outcome of a clean and recomputes what was kept: every offered place
// that no clean of this session touched.
func (s *Session) RecordClean(results []Deleted, at time.Time) {
	s.Deleted = append(s.Deleted, results...)
	s.Status = StatusCleaned
	s.Cleaned = knowledge.At(at)
	attempted := map[string]bool{}
	s.FreedBytes = 0
	for _, d := range s.Deleted {
		attempted[d.ID] = true
		s.FreedBytes += d.Freed
	}
	s.Kept = nil
	for _, o := range s.Observed {
		if o.Offered && !attempted[o.ID] {
			s.Kept = append(s.Kept, Kept{ID: o.ID, Label: o.Label, Bytes: o.Bytes})
		}
	}
}

func Dir() (string, error) {
	home, err := knowledge.Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "history"), nil
}

// NewID is the timestamp of the session start, so files sort chronologically.
func NewID(at time.Time) string { return at.Format("20060102-150405") }

func path(id string) (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "session-"+id+".xml"), nil
}

func Save(s *Session) error {
	p, err := path(s.ID)
	if err != nil {
		return err
	}
	return knowledge.WriteXML(p, s)
}

func Remove(id string) error {
	p, err := path(id)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// LoadAll returns every session, oldest first. An unreadable session file is an error: silently
// skipping it would make the learn phase forget what happened.
func LoadAll() ([]Session, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(dir, "session-*.xml"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	sessions := make([]Session, 0, len(files))
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		var s Session
		if err := xml.Unmarshal(data, &s); err != nil {
			return nil, fmt.Errorf("corrupt session file %s: %w", file, err)
		}
		for i := range s.Deleted {
			s.Deleted[i].Message = strings.TrimSpace(s.Deleted[i].Message)
		}
		sessions = append(sessions, s)
	}
	sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].Started.Before(sessions[j].Started.Time) })
	return sessions, nil
}

// --- Prior: what an older tool had already learned ---------------------------------------------

// Prior seeds the learn phase with counters that have no session behind them (imported from
// the Rust CLI's memory.json).
type Prior struct {
	XMLName    xml.Name       `xml:"prior"`
	Source     string         `xml:"source,attr"`
	ImportedAt knowledge.Time `xml:"importedAt,attr"`
	Places     []PriorPlace   `xml:"place"`
}

type PriorPlace struct {
	ID           string         `xml:"id,attr"`
	Label        string         `xml:"label,attr"`
	Kind         string         `xml:"kind,attr"`
	Location     string         `xml:"location,attr,omitempty"`
	Project      string         `xml:"project,attr,omitempty"`
	ArtifactKind string         `xml:"artifactKind,attr,omitempty"`
	Offered      int            `xml:"offered,attr"`
	Cleaned      int            `xml:"cleaned,attr"`
	Kept         int            `xml:"kept,attr"`
	Freed        uint64         `xml:"freed,attr"`
	LastCleaned  knowledge.Time `xml:"lastCleaned,attr"`
	RegrowPerDay float64        `xml:"regrowPerDay,attr,omitempty"`
	Samples      []Sample       `xml:"sample"`
}

type Sample struct {
	At    knowledge.Time `xml:"at,attr"`
	Bytes uint64         `xml:"bytes,attr"`
}

func priorPath() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "prior-legacy.xml"), nil
}

func LoadPrior() (*Prior, error) {
	p, err := priorPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var prior Prior
	if err := xml.Unmarshal(data, &prior); err != nil {
		return nil, fmt.Errorf("corrupt prior file %s: %w", p, err)
	}
	return &prior, nil
}

func SavePrior(prior *Prior) error {
	p, err := priorPath()
	if err != nil {
		return err
	}
	return knowledge.WriteXML(p, prior)
}

// ImportLegacy converts the Rust CLI's memory.json. Places this CLI cannot clean (WSL build
// output, large stale folders, custom scanners) are skipped and returned by id.
func ImportLegacy(data []byte, now time.Time) (*Prior, []string, error) {
	var legacy struct {
		Entries map[string]struct {
			Target struct {
				Kind         string `json:"kind"`
				Path         string `json:"path"`
				ArtifactKind string `json:"artifact_kind"`
				Project      string `json:"project"`
			} `json:"target"`
			Label        string   `json:"label"`
			Location     string   `json:"location"`
			TimesOffered int      `json:"times_offered"`
			TimesCleaned int      `json:"times_cleaned"`
			TimesKept    int      `json:"times_kept"`
			TotalFreed   uint64   `json:"total_freed"`
			LastCleaned  *int64   `json:"last_cleaned"`
			Regrow       *float64 `json:"regrow_per_day"`
			Samples      []struct {
				At    int64  `json:"at"`
				Bytes uint64 `json:"bytes"`
			} `json:"samples"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(data, &legacy); err != nil {
		return nil, nil, fmt.Errorf("not a memory.json: %w", err)
	}
	prior := &Prior{Source: "memory.json", ImportedAt: knowledge.At(now)}
	var skipped []string
	ids := make([]string, 0, len(legacy.Entries))
	for id := range legacy.Entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		e := legacy.Entries[id]
		place := PriorPlace{
			ID: id, Label: e.Label, Location: e.Location,
			Offered: e.TimesOffered, Cleaned: e.TimesCleaned, Kept: e.TimesKept, Freed: e.TotalFreed,
		}
		switch {
		case e.Target.Kind == "cache":
			place.Kind = knowledge.KindRule
		case e.Target.Kind == "artifact" && !strings.HasPrefix(e.Target.Path, "wsl:"):
			place.Kind = knowledge.KindArtifact
			place.Project, place.ArtifactKind = e.Target.Project, e.Target.ArtifactKind
		default:
			skipped = append(skipped, id)
			continue
		}
		if e.LastCleaned != nil {
			place.LastCleaned = knowledge.At(time.Unix(*e.LastCleaned, 0))
		}
		if e.Regrow != nil {
			place.RegrowPerDay = *e.Regrow
		}
		for _, s := range e.Samples {
			place.Samples = append(place.Samples, Sample{At: knowledge.At(time.Unix(s.At, 0)), Bytes: s.Bytes})
		}
		prior.Places = append(prior.Places, place)
	}
	return prior, skipped, nil
}
