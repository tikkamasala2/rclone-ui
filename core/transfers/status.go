package transfers

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/rclone/rclone-ui/core/i18n"
	"github.com/rclone/rclone-ui/core/operations"
)

const outcomeVersion = 1

type outcome struct {
	V      int      `json:"v"`
	Errors []string `json:"errors"`
	// Skipped lists the steps that were removed from the queue, and never ran.
	Skipped []int `json:"skipped,omitempty"`
	// Except lists, for each step that was split into files, the files to leave out if the step
	// runs again. Removed counts the ones that this transfer took out of the queue.
	Except  map[int][]string `json:"except,omitempty"`
	Removed int              `json:"removed,omitempty"`
	// Partial lists the split steps that can only be retried as a whole.
	Partial []int `json:"partial,omitempty"`
	// Emptied lists the split steps that every file was removed from.
	Emptied []int `json:"emptied,omitempty"`
}

func outcomeOf(rec *operations.Record) outcome {
	out := outcome{V: outcomeVersion, Errors: []string{}}
	for i, s := range rec.Steps() {
		out.Errors = append(out.Errors, i18n.Save(s.Err))
		if s.Skipped {
			out.Skipped = append(out.Skipped, i)
		}
		if len(s.Except) > 0 {
			out.except(i, s.Except)
		}
		out.Removed += s.Removed
		if s.Partial {
			out.Partial = append(out.Partial, i)
		}
		if s.Emptied {
			out.Emptied = append(out.Emptied, i)
		}
	}
	return out
}

func (o *outcome) except(step int, files []string) {
	if o.Except == nil {
		o.Except = map[int][]string{}
	}
	o.Except[step] = files
}

// leaveOut returns step i of the plan, leaving out what the outcome says to leave out.
func (o *outcome) leaveOut(i int, st operations.Step) operations.Step {
	if o != nil && len(o.Except[i]) > 0 {
		st.Except = slices.Compact(slices.Sorted(slices.Values(slices.Concat(st.Except, o.Except[i]))))
	}
	return st
}

func parseOutcome(raw []byte) (outcome, bool) {
	var out outcome
	if len(raw) == 0 || json.Unmarshal(raw, &out) != nil || out.V != outcomeVersion {
		return outcome{}, false
	}
	return out, true
}

func words(text string) i18n.Text { return i18n.Saved(text) }

func saveText(text i18n.Text) string { return i18n.SaveText(text) }

func textOf(err error) i18n.Text { return i18n.Saved(i18n.Save(err)) }

type failure struct {
	label string
	err   i18n.Text
}

func failuresOf(p operations.Plan, out outcome) []failure {
	var fs []failure
	for i, e := range out.Errors {
		if e == "" {
			continue
		}
		label := "unknown"
		if i < len(p.Steps) {
			label = p.Steps[i].Label()
		}
		fs = append(fs, failure{label, words(e)})
	}
	return fs
}

func failedSteps(out outcome) int {
	n := 0
	for _, e := range out.Errors {
		if e != "" {
			n++
		}
	}
	return n
}

func summaryError(out outcome) i18n.Text {
	n := failedSteps(out)
	if n == 0 {
		return i18n.Text{}
	}
	// i18n: A transfer's error when some of its steps failed: how many failed, of how many. The plural form follows the first number. In English, "operations" is plural in both forms.
	return i18n.MN("%d of %d operations failed", "%d of %d operations failed", n, n, len(out.Errors))
}

func stateOf(jobErr i18n.Text, out outcome) (State, i18n.Text) {
	if jobErr.IsZero() {
		jobErr = summaryError(out)
	}
	if !jobErr.IsZero() {
		return StateFailed, jobErr
	}
	// Every step, or every file of it, was removed from the queue, so nothing was done.
	if n := len(out.Skipped) + len(out.Emptied); n > 0 && n == len(out.Errors) {
		return StateStopped, i18n.Text{}
	}
	return StateCompleted, i18n.Text{}
}

func launchError(jobErr string, p operations.Plan, out outcome) string {
	if jobErr != "" {
		return jobErr
	}
	fs := failuresOf(p, out)
	if len(fs) == 0 || len(fs) != len(out.Errors) {
		return ""
	}
	lines := make([]string, len(fs))
	for i, f := range fs {
		lines[i] = f.label + ": " + f.err.String()
	}
	return strings.Join(lines, "\n")
}

func jobErrorOf(recorded i18n.Text, out outcome) i18n.Text {
	if !recorded.IsZero() && recorded.String() == summaryError(out).String() {
		return i18n.Text{}
	}
	return recorded
}

func generalErrors(recorded i18n.Text, p operations.Plan, out *outcome, failedErrors map[string]bool) []GeneralError {
	if out == nil {
		if recorded.IsZero() {
			return []GeneralError{}
		}
		return []GeneralError{generalError("", recorded)}
	}
	var all []GeneralError
	jobErr := jobErrorOf(recorded, *out)
	if !jobErr.IsZero() {
		all = append(all, generalError("", jobErr))
	}
	for _, f := range failuresOf(p, *out) {
		if f.err.String() != jobErr.String() {
			all = append(all, generalError(f.label, f.err))
		}
	}
	general := []GeneralError{}
	for _, g := range all {
		if !failedErrors[g.Error] {
			general = append(general, g)
		}
	}
	return general
}
