package transfers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/rclone/rclone-ui/core/db"
	"github.com/rclone/rclone-ui/core/errs"
	"github.com/rclone/rclone-ui/core/i18n"
	"github.com/rclone/rclone-ui/core/operations"
)

var fileOps = map[string]string{
	operations.OpCopy: operations.OpCopyFile,
	operations.OpMove: operations.OpMoveFile,
}

type failedFile struct {
	srcFs, name, what, dstFs, err string
	step                          *int
}

type retrySource struct {
	plan     operations.Plan
	out      *outcome
	failed   []failedFile
	recorded i18n.Text
	errors   int64
	// cut is set for a transfer that was stopped or interrupted. left is what was recorded of
	// its steps, and ran that it had started.
	cut, ran bool
	left     *outcome
}

func (s *Service) retrySource(ctx context.Context, id string) (retrySource, error) {
	var src retrySource
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		var (
			request                string
			state                  State
			output, errText, final sql.NullString
		)
		err := tx.QueryRowContext(ctx, `SELECT request, state, job_output, error, final_stats,
			started_ms IS NOT NULL FROM transfers WHERE id = ?`, id).
			Scan(&request, &state, &output, &errText, &final, &src.ran)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		src.recorded = words(errText.String)
		var summary Summary
		if final.Valid && json.Unmarshal([]byte(final.String), &summary) == nil {
			src.errors = summary.Errors
		}
		if src.plan, err = operations.ParsePlan([]byte(request)); err != nil {
			return nil
		}
		src.cut = state == StateStopped || state == StateInterrupted
		switch out, ok := parseOutcome([]byte(output.String)); {
		case ok && src.cut:
			src.left = &out
		case ok:
			src.out = &out
		}
		rows, err := tx.QueryContext(ctx, `SELECT src_fs, name, what, dst_fs, error, input
			FROM transfer_files WHERE transfer_id = ? AND outcome = 'failed' ORDER BY name, src_fs`, id)
		if err != nil {
			return err
		}
		src.failed, err = db.Collect(rows, func(r db.Scanner) (failedFile, error) {
			var (
				f                   failedFile
				what, dst, errText2 sql.NullString
				step                sql.NullInt64
			)
			if err := r.Scan(&f.srcFs, &f.name, &what, &dst, &errText2, &step); err != nil {
				return failedFile{}, err
			}
			f.what, f.dstFs, f.err = what.String, dst.String, errText2.String
			if step.Valid {
				i := int(step.Int64)
				f.step = &i
			}
			return f, nil
		})
		return err
	})
	return src, err
}

func (s *Service) Retryable(ctx context.Context, id string) (Retryable, error) {
	t, err := s.get(ctx, id)
	if err != nil {
		return Retryable{}, err
	}
	r := Retryable{Items: []RetryItem{}, General: []GeneralError{}}
	if t.EndedAt == nil {
		return r, nil
	}
	src, err := s.retrySource(ctx, id)
	if err != nil {
		return Retryable{}, err
	}
	if r.Continued, err = s.continued(ctx, id); err != nil {
		return Retryable{}, err
	}
	if r.Continued == nil {
		if r.Items, err = s.retryItems(ctx, id, src); err != nil {
			return Retryable{}, err
		}
	}
	if len(r.Items) > 0 {
		if err := retryOf(r.Items, src.plan).Check(); err != nil {
			r.Items, r.refused = []RetryItem{}, cantRun(t.Operation, err)
			r.Refused = r.refused.String()
		}
	}
	shown := map[string]bool{}
	for _, f := range src.failed {
		shown[f.err] = true
	}
	r.General = generalErrors(src.recorded, src.plan, src.out, shown)
	return r, nil
}

// retryItems is what a retry of id offers. A transfer that was stopped or interrupted may have been
// carried on by others, and what one of them has done, or the user removed from it, isn't offered
// again.
func (s *Service) retryItems(ctx context.Context, id string, src retrySource) ([]RetryItem, error) {
	items := retryPlan(src)
	if !src.cut || len(items) == 0 {
		return items, nil
	}
	rows, err := s.db.R.QueryContext(ctx, `WITH RECURSIVE later(id) AS (
			SELECT id FROM transfers WHERE retry_of = ?
			UNION SELECT t.id FROM transfers t JOIN later ON t.retry_of = later.id)
		SELECT request, job_output, started_ms IS NOT NULL FROM transfers WHERE id IN (SELECT id FROM later)`, id)
	if err != nil {
		return nil, err
	}
	// A step is the same one in another plan when it goes from and to the same places.
	same := func(st operations.Step) [6]string {
		return [6]string{st.Op, st.Src, st.SrcRemote, st.Dst, st.DstRemote, st.URL}
	}
	gone, except := map[[6]string]bool{}, map[[6]string][]string{}
	type after struct {
		request string
		output  sql.NullString
		ran     bool
	}
	all, err := db.Collect(rows, func(r db.Scanner) (after, error) {
		var x after
		err := r.Scan(&x.request, &x.output, &x.ran)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	for _, x := range all {
		plan, err := operations.ParsePlan([]byte(x.request))
		if err != nil {
			continue
		}
		out, ok := parseOutcome([]byte(x.output.String))
		ok = ok && len(out.Errors) == len(plan.Steps)
		for i, st := range plan.Steps {
			key := same(st)
			except[key] = append(except[key], st.Except...)
			if !ok {
				continue
			}
			except[key] = append(except[key], out.Except[i]...)
			if slices.Contains(out.Skipped, i) || slices.Contains(out.Emptied, i) ||
				x.ran && out.Errors[i] == "" && !slices.Contains(out.Partial, i) {
				gone[key] = true
			}
		}
	}
	items = slices.DeleteFunc(items, func(it RetryItem) bool { return gone[same(it.step)] })
	for i, it := range items {
		if more := except[same(it.step)]; len(more) > 0 {
			items[i].step.Except = slices.Compact(slices.Sorted(slices.Values(slices.Concat(it.step.Except, more))))
		}
	}
	return items, nil
}

// continued returns the open transfer that goes on from the interrupted one id, directly or
// through others, or nil.
func (s *Service) continued(ctx context.Context, id string) (*Ref, error) {
	var ref Ref
	err := s.db.R.QueryRowContext(ctx, `WITH RECURSIVE later(id) AS (
			SELECT id FROM transfers WHERE retry_of = ?
			UNION SELECT t.id FROM transfers t JOIN later ON t.retry_of = later.id)
		SELECT id, seq, state FROM transfers WHERE id IN (SELECT id FROM later) AND ended_ms IS NULL
			AND (SELECT state FROM transfers WHERE id = ?) = 'interrupted'
		ORDER BY seq DESC LIMIT 1`, id, id).Scan(&ref.ID, &ref.Seq, &ref.State)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ref, nil
}

func cantRun(operation operations.Operation, err error) i18n.Text {
	switch operation {
	case operations.OperationCopy:
		return i18n.M("Copy can't run: %v", err)
	case operations.OperationMove:
		return i18n.M("Move can't run: %v", err)
	case operations.OperationSync:
		return i18n.M("Sync can't run: %v", err)
	case operations.OperationBisync:
		return i18n.M("Bisync can't run: %v", err)
	case operations.OperationDelete:
		return i18n.M("Delete can't run: %v", err)
	case operations.OperationPurge:
		return i18n.M("Purge can't run: %v", err)
	case operations.OperationDownload:
		return i18n.M("Download can't run: %v", err)
	case operations.OperationCleanup:
		// i18n: Why a cleanup (emptying a remote's trash) can't be retried. The value is the reason.
		return i18n.M("Cleanup can't run: %v", err)
	}
	// i18n: Why a transfer can't be retried. The value is the reason.
	return i18n.M("This transfer can't run: %v", err)
}

func (s *Service) Retry(ctx context.Context, id string, keys [][2]string) (Started, error) {
	t, err := s.get(ctx, id)
	if err != nil {
		return Started{}, err
	}
	if t.EndedAt == nil {
		return Started{}, ErrNotEnded
	}
	src, err := s.retrySource(ctx, id)
	if err != nil {
		return Started{}, err
	}
	if on, err := s.continued(ctx, id); err != nil {
		return Started{}, err
	} else if on != nil {
		return Started{}, errs.Errorf("Transfer #%d already goes on from this one", on.Seq)
	}
	items, err := s.retryItems(ctx, id, src)
	if err != nil {
		return Started{}, err
	}
	if len(keys) > 0 {
		items = slices.DeleteFunc(items, func(it RetryItem) bool { return !slices.Contains(keys, it.Key) })
	}
	if len(items) == 0 {
		return Started{}, ErrNoRetry
	}
	plan := retryOf(items, src.plan)
	sources := make([]string, len(items))
	for i, it := range items {
		sources[i] = it.Source
	}
	moved, err := s.movesOf(ctx, id)
	if err != nil {
		return Started{}, err
	}
	var moving map[string]operations.Seen
	for i, it := range items {
		if it.Step != nil && it.step.Op == operations.OpMoveFile {
			if seen, ok := moved[strconv.Itoa(*it.Step)]; ok {
				if moving == nil {
					moving = map[string]operations.Seen{}
				}
				moving[strconv.Itoa(i)] = seen
			}
		}
	}
	return s.Start(ctx, Spec{
		Form: operations.Form{Operation: t.Operation}, Plan: &plan, Sources: sources,
		Destination: t.Destination, RetryOf: id, moving: moving,
	})
}

func retryPlan(src retrySource) []RetryItem {
	items := []RetryItem{}
	var failed []failedFile
	for _, f := range src.failed {
		if f.name != "" && (f.what == "" || f.what == "transferring") {
			failed = append(failed, f)
		}
	}
	slices.SortStableFunc(failed, func(a, b failedFile) int { return strings.Compare(a.name, b.name) })
	steps := src.plan.Steps

	if src.plan.Whole() {
		// A sync's failed files are copied. The sync itself is never re-run limited to those
		// files, because with delete_excluded that would delete everything else at the
		// destination. Bisync keeps its own record of both sides, so the way to retry it is to
		// run it again.
		if steps[0].Op == operations.OpSync {
			for _, f := range failed {
				items = append(items, fileItem(nil, f, operations.OpCopyFile, steps[0]))
			}
		}
		return items
	}
	if src.cut {
		return leftOver(src)
	}

	errorOf := func(i int) string {
		if src.out != nil && i < len(src.out.Errors) {
			return src.out.Errors[i]
		}
		return ""
	}
	missed := src.errors > int64(len(src.failed))
	var folders []int
	for i, st := range steps {
		if _, ok := fileOps[st.Op]; ok && (src.out == nil || errorOf(i) != "") {
			folders = append(folders, i)
		}
	}
	filesOf := map[int][]failedFile{}
	for _, f := range failed {
		home := -1
		switch {
		case f.step != nil:
			if slices.Contains(folders, *f.step) {
				home = *f.step
			}
		case len(folders) == 1:
			home = folders[0]
		}
		if home >= 0 {
			filesOf[home] = append(filesOf[home], f)
		}
	}
	for i, st := range steps {
		partial := src.out != nil && slices.Contains(src.out.Partial, i)
		if files := filesOf[i]; files != nil && (!missed || errorOf(i) == "") && !partial {
			for _, f := range files {
				items = append(items, fileItem(&i, f, fileOps[st.Op], st))
			}
			continue
		}
		if e := errorOf(i); e != "" {
			items = append(items, stepItem(i, src.out.leaveOut(i, st), e))
		}
	}
	return items
}

// leftOver offers, of a transfer that was stopped or interrupted, each copy and move step that
// isn't known to have succeeded, as a whole: what never started is recorded nowhere, and rclone
// skips the files that have arrived. What was removed from the queue stays out.
func leftOver(src retrySource) []RetryItem {
	items := []RetryItem{}
	out := src.left
	for i, st := range src.plan.Steps {
		switch st.Op {
		case operations.OpCopy, operations.OpMove, operations.OpCopyFile, operations.OpMoveFile, operations.OpCopyURL:
		default:
			continue
		}
		err := ""
		if out != nil && len(out.Errors) == len(src.plan.Steps) {
			err = out.Errors[i]
			// The errors of a transfer that never ran say nothing of a success.
			if slices.Contains(out.Skipped, i) || slices.Contains(out.Emptied, i) ||
				src.ran && err == "" && !slices.Contains(out.Partial, i) {
				continue
			}
		}
		items = append(items, stepItem(i, out.leaveOut(i, st), err))
	}
	return items
}

func fileItem(index *int, f failedFile, op string, st operations.Step) RetryItem {
	var stepIndex *int
	if index != nil {
		i := *index
		stepIndex = &i
	}
	return RetryItem{
		Key: [2]string{f.srcFs, f.name}, Kind: "file", Label: f.name,
		Source: operations.Step{Src: st.Src, SrcRemote: f.name}.Source(), Error: f.err, What: f.what,
		Step: stepIndex, DstFs: f.dstFs,
		step: operations.Step{Op: op, Src: st.Src, SrcRemote: f.name, Dst: st.Dst, DstRemote: f.name,
			SrcMount: st.SrcMount, DstMount: st.DstMount},
	}
}

func stepItem(i int, st operations.Step, err string) RetryItem {
	f, remote := st.Src, st.SrcRemote
	if f == "" {
		f, remote = st.Dst, st.DstRemote
	}
	text := words(err)
	return RetryItem{
		Key: [2]string{f, remote}, Kind: "step", Label: st.Label(),
		Source: st.Source(), Error: text.String(), Step: &i, DstFs: st.Dst, step: st, text: text,
	}
}

func resumeOf(p operations.Plan, output []byte) operations.Plan {
	out, ok := parseOutcome(output)
	if !ok || len(out.Errors) != len(p.Steps) {
		return p
	}
	left := p
	left.Steps = nil
	for i, st := range p.Steps {
		if out.Errors[i] != "" {
			left.Steps = append(left.Steps, out.leaveOut(i, st))
		}
	}
	return left
}

func retryOf(items []RetryItem, of operations.Plan) operations.Plan {
	steps := make([]operations.Step, len(items))
	for i, it := range items {
		steps[i] = it.step
		steps[i].Again = true
	}
	return operations.Plan{
		V: operations.PlanVersion, Steps: steps, Config: of.Config, Filter: of.Filter,
		Concurrency: of.Concurrency,
	}
}
