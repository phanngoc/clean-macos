package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"cleanmind/internal/knowledge"
)

// Result is the outcome of cleaning one candidate.
type Result struct {
	Before  uint64
	Freed   uint64
	OK      bool
	Message string
}

// Clean deletes what the candidate points at and reports what that freed. Locked files and
// places that need admin rights are left behind and reported, not fatal. With dryRun nothing
// is deleted and Freed is what a real run would try to free.
func Clean(c Candidate, dryRun bool) Result {
	now := time.Now()
	before := measure(c.targets, now)
	if dryRun {
		return Result{Before: before, Freed: before, OK: true, Message: "dry run: nothing deleted"}
	}
	if len(c.targets) == 0 {
		return Result{OK: true, Message: "nothing there"}
	}

	var firstErr error
	note := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, t := range c.targets {
		if err := guard(t, c.UserRule); err != nil {
			note(err)
			continue
		}
		switch t.mode {
		case file:
			note(os.Remove(t.path))
		case whole:
			note(os.RemoveAll(t.path))
		case contents:
			for _, child := range eligibleChildren(t, now) {
				note(os.RemoveAll(child))
			}
		}
	}

	after := measure(c.targets, now)
	result := Result{Before: before, OK: true}
	if before > after {
		result.Freed = before - after
	}
	switch {
	case after > 0 && result.Freed == 0 && before > 0:
		result.OK = false
		result.Message = "nothing could be deleted"
	case after > 0:
		result.Message = knowledge.Size(after) + " left (in use or needs admin)"
	}
	if firstErr != nil && after > 0 {
		result.Message += ": " + firstErr.Error()
	}
	if c.Admin && after > 0 {
		result.Message += "; run from an elevated terminal for the rest"
	}
	return result
}

// guard re-checks a target right before deleting: the path may have changed since the scan.
func guard(t target, userRule bool) error {
	switch t.mode {
	case whole:
		if !isRealDir(t.path) {
			return fmt.Errorf("%s: no longer a plain directory", t.path)
		}
		if !hasMarker(filepath.Dir(t.path), t.markers) {
			return fmt.Errorf("%s: its project manifest is gone; not deleting", t.path)
		}
		return nil
	case file:
		return knowledge.Protected(filepath.Dir(t.path), !userRule)
	default:
		if !isRealDir(t.path) {
			return fmt.Errorf("%s: no longer a plain directory", t.path)
		}
		return knowledge.Protected(t.path, !userRule)
	}
}
