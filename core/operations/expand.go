package operations

// A copied folder is split into its files, so that each can wait, be held, be skipped and be put
// in order in the board. Moved folders run whole, with rclone's MoveDir.
//
// The folder is listed with rclone's march, and each file that rclone's sync would act on becomes
// an item, which is copied with the function that rclone's sync workers call. At the end rclone's
// own CopyDir makes the empty folders and sets folder times and metadata. That last pass sees the
// source's folders and none of its files, so it can't copy, compare or change a file.
//
// The listing only compares as a dry run does, which changes nothing on either side. A comparison
// that rclone would follow with a change (a new modification time, or on some backends a removal
// and a new upload) is made in the file's own turn, right before the copy that it asks for.
//
// Files that appear in the source while the transfer is open are looked for before the last
// pass, and queued like the others, in at most lateRounds rounds. What is left then, and a file
// whose name differs only in case or form from one that is already known, is reported.
//
// A folder is only split when this gives the same result as CopyDir. When in doubt it runs as one
// (see mayExpand and splittable).

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/accounting"
	"github.com/rclone/rclone/fs/filter"
	"github.com/rclone/rclone/fs/fserrors"
	"github.com/rclone/rclone/fs/march"
	rcops "github.com/rclone/rclone/fs/operations"
	"github.com/rclone/rclone/fs/walk"
	"github.com/rclone/rclone/lib/transform"
	"golang.org/x/text/unicode/norm"

	"github.com/rclone/rclone-ui/core/errs"
	"github.com/rclone/rclone-ui/core/i18n"
	"github.com/rclone/rclone-ui/core/rclone"
)

// A file that was listed longer ago than this is looked up again before it is copied.
var staleAfter = 5 * time.Minute

// lateRounds is how many times files that have appeared in the source are queued.
const lateRounds = 3

// splitOptions are the options that a split folder obeys as CopyDir does. Any other one keeps
// every folder of the plan whole.
var splitOptions = []string{
	"transfers", "checkers", "ignore_existing", "ignore_times", "ignore_size", "size_only",
	"checksum", "update", "metadata", "buffer_size", "bwlimit", "bwlimit_file", "retries",
	"retries_sleep", "low_level_retries", "fast_list", "modify_window", "no_update_modtime",
	"no_update_dir_modtime", "multi_thread_streams", "multi_thread_cutoff", "multi_thread_chunk_size",
	"multi_thread_write_buffer_size",
}

// mayExpand returns, for each step, whether the plan allows it to be split. What the remotes
// allow is only known once they are open (splittable).
func (p Plan) mayExpand() []bool {
	may := make([]bool, len(p.Steps))
	if p.Whole() || p.Concurrency == 1 || p.DryRun() {
		return may
	}
	for name := range p.Config {
		if !slices.Contains(splitOptions, name) {
			return may
		}
	}
	// Two steps that write into each other's folders, or read what another one writes, depend on
	// what rclone finds there when it lists.
	var targets, sources pathSet
	for _, s := range p.Steps {
		targets.add(target(s))
		if s.Src != "" {
			sources.add(joinFs(s.Src, s.SrcRemote))
		}
	}
	for i, s := range p.Steps {
		if s.Op != OpCopy || s.Rename {
			continue
		}
		src, dst := joinFs(s.Src, s.SrcRemote), target(s)
		// Each set holds this step's own path once.
		if targets.overlaps(dst) > 1 || sources.overlaps(dst) > within(dst, src) ||
			targets.overlaps(src) > within(src, dst) {
			continue
		}
		may[i] = true
	}
	return may
}

func target(s Step) string {
	if s.Dst == "" {
		return ""
	}
	return joinFs(s.Dst, s.DstRemote)
}

// pathSet holds paths, and tells how many of them a path is in, is, or holds. Names are compared
// without case, which only keeps more folders whole.
type pathSet struct{ at, under map[string]int }

func foldPath(p string) string {
	return strings.TrimRight(strings.ToLower(norm.NFC.String(p)), "/")
}

func parentPath(p string) (string, bool) {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i], true
	}
	if i := strings.IndexByte(p, ':'); i >= 0 && i+1 < len(p) {
		return p[:i+1], true
	}
	return "", false
}

func (s *pathSet) add(p string) {
	if p == "" {
		return
	}
	if s.at == nil {
		s.at, s.under = map[string]int{}, map[string]int{}
	}
	p = foldPath(p)
	s.at[p]++
	for up, ok := parentPath(p); ok; up, ok = parentPath(up) {
		s.under[up]++
	}
}

func (s *pathSet) overlaps(p string) int {
	p = foldPath(p)
	n := s.at[p] + s.under[p]
	for up, ok := parentPath(p); ok; up, ok = parentPath(up) {
		n += s.at[up]
	}
	return n
}

// within is 1 when one of the two paths holds the other, else 0.
func within(a, b string) int {
	var s pathSet
	s.add(b)
	return min(s.overlaps(a), 1)
}

// splittable reports whether a copied folder can be split, given its open remotes and the options
// in effect, which include the app's own settings.
func splittable(ctx context.Context, src, dst fs.Fs) bool {
	ci, fi := fs.GetConfig(ctx), filter.GetConfig(ctx)
	switch {
	case ci.DryRun, ci.Interactive, ci.BackupDir != "", ci.Suffix != "", len(ci.CompareDest) > 0,
		len(ci.CopyDest) > 0, ci.MaxTransfer >= 0, ci.MaxDelete >= 0, ci.MaxDeleteSize >= 0,
		ci.MaxDuration > 0, ci.Immutable, ci.OrderBy != "", ci.CheckFirst, ci.FixCase,
		ci.NoTraverse, ci.NoCheckDest, ci.TrackRenames, len(ci.NameTransform) > 0, ci.IgnoreErrors,
		transform.Transforming(ctx):
		return false
	}
	// A random part is chosen again each time the filter is made.
	if strings.Contains(fi.Opt.HashFilter, "@") {
		return false
	}
	if rcops.Same(dst, src) || rcops.OverlappingFilterCheck(ctx, dst, src) || caseOnlyDirs(src, dst) {
		return false
	}
	to := dst.Features()
	// A split folder's subfolders are made by the uploads into them, and get their time and
	// metadata afterwards. A backend that can only set those while it makes a folder can't.
	dirTimes := !ci.NoUpdateDirModTime && src.Features().CanHaveEmptyDirectories &&
		(to.WriteDirSetModTime || to.MkdirMetadata != nil || to.DirSetModTime != nil)
	if dirTimes && !to.WriteDirSetModTime && to.DirSetModTime == nil {
		return false
	}
	// Folders that carry metadata aren't split: CopyDir sets it on a folder as it makes it, and
	// the last pass would find the folder made, which some backends treat otherwise. A local disk
	// then applies the permissions that CopyDir leaves out.
	if ci.Metadata && to.WriteDirMetadata && src.Features().ReadDirMetadata {
		return false
	}
	return true
}

// folderRun is a folder step that runs file by file.
type folderRun struct {
	ctx    context.Context // cancelled by a fatal error
	cancel context.CancelFunc
	step   Step
	i      int
	id     string
	rec    *Record
	board  *Board
	src    fs.Fs
	dst    fs.Fs
	check  context.Context // of the listing's comparisons: a dry run
	view   listing

	// only is set after the first listing: the files that a later one is to queue.
	only map[string]bool

	mu sync.Mutex
	// The errors of files, in rclone's order of precedence: fatal, plain, not to be retried.
	fatal, plain, noRetry error
	failed                int
	// partial is set when some files weren't attempted, or their failures weren't recorded.
	partial bool
	// touched holds the folders that a file was copied into, or should have been.
	touched map[string]bool
}

// listing is what the listing of a split folder found, beside its files.
type listing struct {
	mu sync.Mutex
	// seen is set once an entry of the source has come up.
	seen bool
	at   map[string]time.Time    // when the listing of each source folder began
	dirs map[string]fs.Directory // the source's subfolders
	// known holds the source's files that a listing has dealt with, listed the folders that the
	// first one has read, and first the folders that it has found.
	known, listed, first map[string]bool
	// unlisted holds the destination folders that couldn't be listed, without case: a file
	// under one of them may well be there.
	unlisted map[string]bool
}

func (p Plan) runFolder(ctx context.Context, i int, id string, s Step, rec *Record, board *Board) error {
	ctx, src, dst, err := p.openStep(ctx, i, s, rec)
	if err != nil {
		return err
	}
	if !splittable(ctx, src, dst) {
		if !board.Unsplit(id) {
			return errHeldBack
		}
		return p.transferDir(rec.hear(ctx, i), s, excepted(s, src), dst)
	}
	board.Open(id)
	f := &folderRun{
		step: s, i: i, id: id, rec: rec, board: board, src: src, dst: dst, touched: map[string]bool{},
		view: listing{
			at: map[string]time.Time{}, dirs: map[string]fs.Directory{}, known: map[string]bool{},
			listed: map[string]bool{}, unlisted: map[string]bool{},
		},
	}
	f.ctx, f.cancel = context.WithCancel(ctx)
	defer func() {
		f.cancel()
		board.Drain(id)
		removed := board.Removed(id)
		emptied := board.Emptied(id)
		partial := f.isPartial()
		rec.update(i, func(r *StepRecord) {
			r.Partial, r.Removed, r.Emptied = partial, len(removed), emptied
			if len(removed) > 0 {
				r.Except = slices.Compact(slices.Sorted(slices.Values(slices.Concat(s.Except, removed))))
			}
		})
	}()

	group, _ := accounting.StatsGroupFromContext(ctx)
	listed := newStats(ctx, group, "list", i)
	defer rclone.DeleteGroup(context.Background(), listed.group)
	// A comparison that fails is no listing that failed, so the two count apart.
	compared := newStats(ctx, group, "check", i)
	defer rclone.DeleteGroup(context.Background(), compared.group)
	listErr := f.list(listed.group, compared.group)
	f.view.firstDone()
	board.Listed(id)
	countErrors := func(n int64) { accounting.Stats(ctx).Errors(n) }
	// cause is why the folder can't go on: a file's fatal error, or the stop of the job.
	cause := func() error {
		countErrors(listed.stats.GetErrors())
		countErrors(compared.stats.GetErrors())
		f.mu.Lock()
		defer f.mu.Unlock()
		f.partial = true
		if f.fatal != nil && ctx.Err() == nil {
			return f.fatal
		}
		return ctx.Err()
	}
	if listErr != nil && !f.view.sawAny() && f.ctx.Err() == nil {
		countErrors(listed.stats.GetErrors())
		countErrors(compared.stats.GetErrors())
		f.markPartial()
		return listErr
	}
	// left are the files that appeared in the source and aren't copied, and kept is what the
	// last check for them listed.
	var left []string
	var kept map[string]fs.DirEntries
	for round := 0; ; round++ {
		if f.ctx.Err() != nil || !board.Finish(f.ctx, id) {
			return cause()
		}
		// A listing that failed makes the step fail, to be run again as a whole.
		if listErr != nil || listed.stats.GetErrors() > 0 {
			break
		}
		fresh, twins, found, err := f.recheck(listed.group)
		if err != nil {
			listErr = err
			break
		}
		if len(fresh) == 0 || round == lateRounds {
			left, kept = append(twins, fresh...), found
			break
		}
		f.only = map[string]bool{}
		for _, remote := range fresh {
			f.only[remote] = true
		}
		board.Relist(id)
		listErr = f.list(listed.group, compared.group)
		board.Listed(id)
	}
	if f.ctx.Err() != nil {
		return cause()
	}
	listErrors := listed.stats.GetErrors()
	countErrors(compared.stats.GetErrors())
	if listErr != nil || listErrors > 0 {
		f.markPartial()
	}
	var lateErr error
	if n := len(left); n > 0 {
		f.markPartial()
		fs.Logf(f.src, "Added after the copy started and not copied: %q", left)
		// i18n: Why a copied folder failed: the value is a number of files.
		lateErr = errs.Sentence(i18n.MN("%d file was added after the copy started and wasn't copied. Run it again to copy it.", "%d files were added after the copy started and weren't copied. Run it again to copy them.", n, n))
	}
	f.mu.Lock()
	fileErr := f.plain
	if fileErr == nil {
		fileErr = f.noRetry
	}
	failed := f.failed
	f.mu.Unlock()

	// The last pass counts apart, so that its errors can be told from the listing's.
	last := newStats(ctx, group, "dirs", i)
	defer rclone.DeleteGroup(context.Background(), last.group)
	lastCtx := accounting.WithStatsGroup(ctx, last.group)
	lastErr := p.transferDir(lastCtx, s, f.withoutFiles(kept, f.view.newDirs(left)), f.forLastPass())
	// setFolderTimes sets some of them again, which counts no second time.
	checks, met := last.stats.GetChecks(), last.stats.GetErrors()
	if ctx.Err() == nil {
		if err := f.setFolderTimes(lastCtx); err != nil && failed == 0 {
			lastErr = errors.Join(lastErr, err)
		}
	}
	// The last pass lists the same folders, and meets an error that lasts once more. One that it
	// didn't meet was passing, and left entries out of the listing without failing it.
	countErrors(max(last.stats.GetErrors(), listErrors))
	// The folders that it set the times of count as checks.
	for range checks {
		accounting.Stats(ctx).DoneChecking("")
	}
	if listErr == nil && listErrors > met {
		listErr = fmt.Errorf("couldn't list every file: %w", listed.stats.GetLastError())
	}
	var all []error
	for _, err := range []error{fileErr, listErr, lastErr, lateErr} {
		if err != nil && !slices.ContainsFunc(all, func(have error) bool { return have.Error() == err.Error() }) {
			all = append(all, err)
		}
	}
	if lastErr != nil {
		f.markPartial()
	}
	if len(all) == 1 {
		return all[0]
	}
	return errors.Join(all...)
}

type apart struct {
	group string
	stats *accounting.StatsInfo
}

// newStats makes a stats group for a part of step i, beside the plan's group. It is made here,
// because rclone makes two when two goroutines ask for a new one at once.
func newStats(ctx context.Context, group, part string, i int) apart {
	name := group + "/" + part + "/" + strconv.Itoa(i)
	return apart{name, accounting.StatsGroup(ctx, name)}
}

func (f *folderRun) markPartial() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.partial = true
}

func (f *folderRun) isPartial() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.partial
}

// list adds the folder's files that need attention to the board. It lists as CopyDir does.
func (f *folderRun) list(group, compared string) error {
	ctx := accounting.WithStatsGroup(f.ctx, group)
	check, ci := fs.AddConfig(accounting.WithStatsGroup(f.ctx, compared))
	ci.DryRun = true
	f.check = check
	src := newListedFs(f.src, func(ctx context.Context, dir string) (fs.DirEntries, error) {
		at := time.Now()
		entries, err := f.src.List(ctx, dir)
		if err != nil {
			return nil, err
		}
		entries = leaveOut(entries, f.step.Except)
		f.view.sawSource(dir, at, entries, f.only == nil)
		return entries, nil
	})
	dst := newListedFs(f.dst, func(listCtx context.Context, dir string) (fs.DirEntries, error) {
		entries, err := f.dst.List(listCtx, dir)
		// march cancels the listing of the destination once it has all of the source.
		if err != nil && !errors.Is(err, fs.ErrorDirNotFound) &&
			!(errors.Is(err, context.Canceled) && ctx.Err() == nil) {
			f.view.cantList(dir)
		}
		return entries, err
	})
	m := &march.March{
		Ctx:                    ctx,
		Fdst:                   dst,
		Fsrc:                   src,
		Callback:               f,
		DstIncludeAll:          filter.GetConfig(ctx).Opt.DeleteExcluded,
		NoUnicodeNormalization: ci.NoUnicodeNormalization,
		NoProcessDstOnly:       true,
	}
	return m.Run(ctx)
}

// SrcOnly is march's: an entry that only the source has.
func (f *folderRun) SrcOnly(src fs.DirEntry) bool {
	if !f.takes(src) {
		return false
	}
	switch x := src.(type) {
	case fs.Object:
		// march says so too of each file in a folder that it couldn't list.
		if f.view.missingIsUnknown(x.Remote()) {
			f.markPartial()
			return false
		}
		f.add(x, nil, false)
	case fs.Directory:
		return true
	}
	return false
}

// takes notes an entry of the source, and reports whether this listing is to deal with it.
func (f *folderRun) takes(src fs.DirEntry) bool {
	f.view.saw()
	if _, ok := src.(fs.Object); ok && f.only != nil && !f.only[src.Remote()] {
		return false
	}
	f.view.note(src)
	return true
}

// DstOnly is march's. A copy leaves what only the destination has.
func (f *folderRun) DstOnly(fs.DirEntry) bool { return false }

// Match is march's: an entry that both have. It decides as rclone's checkers do, as a dry run.
// A file that rclone would act on is an item: one that it would copy, and one whose time it would
// bring up to date, which it decides in the file's turn.
func (f *folderRun) Match(_ context.Context, dst, src fs.DirEntry) bool {
	if !f.takes(src) {
		return false
	}
	switch x := src.(type) {
	case fs.Object:
		o, ok := dst.(fs.Object)
		if !ok {
			return false
		}
		if x.Storable() {
			switch {
			case rcops.NeedTransfer(f.check, o, x):
				f.add(x, o, false)
				return false
			case wouldTouch(f.check, o, x):
				f.add(x, o, true)
				return false
			}
		}
		// Counted and listed as checked, as rclone's checker does.
		accounting.Stats(f.ctx).NewCheckingTransfer(x, "checking").Done(f.ctx, nil)
	case fs.Directory:
		_, ok := dst.(fs.Directory)
		return ok
	}
	return false
}

// wouldTouch reports whether rclone, finding that src needs no transfer to dst, might still
// change dst: it brings the time of an equal file up to date, and some backends can only do that
// by uploading the file again. It only reads the times.
func wouldTouch(ctx context.Context, dst, src fs.Object) bool {
	ci := fs.GetConfig(ctx)
	if ci.IgnoreExisting || ci.SizeOnly || ci.CheckSum || ci.NoUpdateModTime {
		return false
	}
	window := fs.GetModifyWindow(ctx, src.Fs(), dst.Fs())
	if window == fs.ModTimeNotSupported {
		return false
	}
	dt := dst.ModTime(ctx).Sub(src.ModTime(ctx))
	// update skips a newer file without comparing.
	if ci.UpdateOlder && dt >= window {
		return false
	}
	return dt >= window || dt <= -window
}

func (f *folderRun) add(src, dst fs.Object, check bool) {
	remote := src.Remote()
	to := remote
	if dst != nil {
		to = dst.Remote()
	}
	f.board.Add(f.ctx, f.id, Item{
		Name: path.Base(remote), Source: joinFs(f.step.Src, remote),
		Destination: joinFs(f.step.Dst, to), Size: src.Size(),
	}, &fileWork{folder: f, remote: remote, src: src, dst: dst, check: check, listed: f.view.listedAt(remote)})
}

// fileWork is a listed file that waits for its turn.
type fileWork struct {
	folder   *folderRun
	remote   string
	src, dst fs.Object // dst is nil when the destination didn't have the file
	// check is set when rclone's comparison is still to be made, for what it may change.
	check  bool
	listed time.Time
	// copied is set once the file is copied, which a comparison may make needless.
	copied bool
}

// run transfers the item id and settles it.
func (w *fileWork) run(id string) {
	f := w.folder
	err := f.ctx.Err()
	done := false
	// Deferred, so that a fatal error of rclone's, which panics, settles the item too.
	defer func() {
		if !done {
			err = fserrors.FatalError(fmt.Errorf("copying %q broke off", w.remote))
		}
		f.ended(w, err)
		f.board.Settle(id, err)
	}()
	if err == nil {
		err = w.transfer(f.ctx)
	}
	done = true
}

// transfer copies the file as rclone's sync does, with what the listing found. When the listing
// is old, or the queue was paused or held since, both sides are looked up and compared again.
func (w *fileWork) transfer(ctx context.Context) error {
	f := w.folder
	src, dst, check := w.src, w.dst, w.check
	if time.Since(w.listed) > staleAfter || f.board.Stale(w.listed) {
		var err error
		if src, err = f.src.NewObject(ctx, w.remote); err != nil {
			return err
		}
		to := w.remote
		if dst != nil {
			to = dst.Remote()
		}
		dst, err = f.dst.NewObject(ctx, to)
		switch {
		case errors.Is(err, fs.ErrorObjectNotFound):
			dst = nil
		case err != nil:
			return err
		}
		// As the listing does, which leaves out what the filters exclude, also in the
		// destination.
		if fi := filter.GetConfig(ctx); dst != nil && !fi.Opt.DeleteExcluded && !fi.IncludeObject(ctx, dst) {
			dst = nil
		}
		check = dst != nil
	}
	// A file that both sides have is counted and listed as checked, as by rclone's checkers.
	if dst != nil {
		tr := accounting.Stats(ctx).NewCheckingTransfer(src, "checking")
		// rclone's own comparison, which may change dst. The copy that it asks for follows
		// at once.
		need := !check || rcops.NeedTransfer(ctx, dst, src)
		tr.Done(ctx, nil)
		if !need {
			return nil
		}
	}
	f.touch(w.remote)
	_, err := rcops.Copy(ctx, f.dst, dst, src.Remote(), src)
	w.copied = err == nil
	return err
}

// touch notes that a file is copied into its folder.
func (f *folderRun) touch(remote string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.touched[path.Dir(remote)] = true
}

// ended records a file's end.
func (f *folderRun) ended(w *fileWork, err error) {
	if err == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed++
	fatal := fserrors.IsFatalError(err)
	switch {
	case fatal:
		f.fatal = err
	case fserrors.IsNoRetryError(err):
		f.noRetry = err
	default:
		f.plain = err
	}
	// A file that a stop interrupted isn't a failure of its own. Any other one is recorded here,
	// because rclone records none when it can't look the file up.
	if !errors.Is(err, context.Canceled) || f.ctx.Err() == nil {
		step := f.i
		if !f.rec.fail(f.i, Failure{
			SrcFs: fs.ConfigString(w.src.Fs()), Name: w.remote, Err: err.Error(), Size: w.src.Size(),
			At: time.Now(), Step: &step,
		}) {
			f.partial = true
		}
	}
	if fatal {
		f.cancel()
	}
}

// setFolderTimes gives the destination folders that received files the time of their sources. CopyDir does this for each folder that it copies into, even when it finds the two
// times equal, which the last pass can't know about: with ignore_existing, size_only or update it
// would leave the time of the upload.
func (f *folderRun) setFolderTimes(ctx context.Context) error {
	ci := fs.GetConfig(ctx)
	from, to := f.src.Features(), f.dst.Features()
	setTime := !ci.NoUpdateDirModTime && from.CanHaveEmptyDirectories &&
		(to.WriteDirSetModTime || to.MkdirMetadata != nil || to.DirSetModTime != nil)
	// Otherwise the uploads don't change a folder's time.
	after := !f.step.CreateEmptySrcDirs || from.CanHaveEmptyDirectories && to.DirModTimeUpdatesOnWrite
	if !setTime || !after {
		return nil
	}
	all := map[string]bool{}
	f.mu.Lock()
	for dir := range f.touched {
		for ; dir != "."; dir = path.Dir(dir) {
			all[dir] = true
		}
	}
	f.mu.Unlock()
	dirs := slices.Collect(maps.Keys(all))
	// The deepest first.
	slices.SortFunc(dirs, func(a, b string) int { return strings.Count(b, "/") - strings.Count(a, "/") })
	var failed error
	for _, dir := range dirs {
		source, ok := f.view.dir(dir)
		if !ok {
			continue
		}
		if _, err := rcops.SetDirModTime(ctx, f.dst, nil, dir, source.ModTime(ctx)); err != nil {
			fs.Errorf(dir, "Failed to update directory timestamp: %v", err)
			failed = err
		}
	}
	return failed
}

// recheck lists the source once more for files that no listing has seen. It returns the ones to
// queue, and the ones whose name is taken to be that of a file that is known: copying one of
// those could overwrite it. kept holds what the last pass needs of each folder listed, so that
// it needn't list it again, and can't find anything that wasn't looked at here.
func (f *folderRun) recheck(group string) (fresh, twins []string, kept map[string]fs.DirEntries, err error) {
	ctx := accounting.WithStatsGroup(f.ctx, group)
	var mu sync.Mutex
	var found []string
	kept = map[string]fs.DirEntries{}
	src := newListedFs(f.src, func(ctx context.Context, dir string) (fs.DirEntries, error) {
		entries, err := f.src.List(ctx, dir)
		if err != nil {
			return nil, err
		}
		entries = leaveOut(entries, f.step.Except)
		markers := filter.GetConfig(ctx).Opt.ExcludeFile
		mu.Lock()
		defer mu.Unlock()
		for _, e := range entries {
			if _, isDir := e.(fs.Directory); isDir || slices.Contains(markers, path.Base(e.Remote())) {
				kept[dir] = append(kept[dir], e)
			}
		}
		if kept[dir] == nil {
			kept[dir] = fs.DirEntries{}
		}
		return entries, nil
	})
	err = walk.ListR(ctx, src, "", false, -1, walk.ListObjects, func(entries fs.DirEntries) error {
		mu.Lock()
		defer mu.Unlock()
		for _, e := range entries {
			found = append(found, e.Remote())
		}
		return nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	fresh, twins = f.view.unknown(found, f.step.Except)
	return fresh, twins, kept, nil
}

// withoutFiles returns the source as the last pass is to see it: its folders, without the ones in
// hidden, and none of its files. A file that marks a folder as excluded stays, because hiding it
// would include the folder. kept has the folders that are listed already.
func (f *folderRun) withoutFiles(kept map[string]fs.DirEntries, hidden map[string]bool) fs.Fs {
	return newListedFs(f.src, func(ctx context.Context, dir string) (fs.DirEntries, error) {
		entries, ok := kept[dir]
		if !ok {
			var err error
			if entries, err = f.src.List(ctx, dir); err != nil {
				return nil, err
			}
		}
		markers := filter.GetConfig(ctx).Opt.ExcludeFile
		return slices.DeleteFunc(slices.Clone(entries), func(e fs.DirEntry) bool {
			if _, isDir := e.(fs.Directory); isDir {
				return hidden[e.Remote()]
			}
			return !slices.Contains(markers, path.Base(e.Remote()))
		}), nil
	})
}

// forLastPass returns the destination as the last pass is to see it. It lists folders that the
// listing has listed, or found missing, a second time, which CopyDir doesn't: no file depends on
// this one, so its failure is no failure of the copy, and the folder is taken to be new.
func (f *folderRun) forLastPass() fs.Fs {
	return newListedFs(f.dst, func(ctx context.Context, dir string) (fs.DirEntries, error) {
		entries, err := f.dst.List(ctx, dir)
		if err != nil && !errors.Is(err, fs.ErrorDirNotFound) && ctx.Err() == nil && !f.view.cantTell(dir) {
			fs.Logf(f.dst, "Listing %q again failed, going on as CopyDir would: %v", dir, err)
			return nil, fs.ErrorDirNotFound
		}
		return entries, err
	})
}

// leaveOut drops the files named in except, by their exact path: on a disk that tells names apart
// by case, "a.txt" and "A.txt" are two files.
func leaveOut(entries fs.DirEntries, except []string) fs.DirEntries {
	if len(except) == 0 {
		return entries
	}
	out := map[string]bool{}
	for _, remote := range except {
		out[remote] = true
	}
	return slices.DeleteFunc(entries, func(e fs.DirEntry) bool {
		_, isDir := e.(fs.Directory)
		return !isDir && out[e.Remote()]
	})
}

// excepted returns src without the files that the step leaves out, for a folder that runs as one.
func excepted(s Step, src fs.Fs) fs.Fs {
	if len(s.Except) == 0 {
		return src
	}
	return newListedFs(src, func(ctx context.Context, dir string) (fs.DirEntries, error) {
		entries, err := src.List(ctx, dir)
		if err != nil {
			return nil, err
		}
		return leaveOut(entries, s.Except), nil
	})
}

// listedFs is a remote whose listings go through list. Everything else, and every object that it
// returns, is the remote's own.
type listedFs struct {
	fs.Fs
	list     func(ctx context.Context, dir string) (fs.DirEntries, error)
	features *fs.Features
}

func newListedFs(f fs.Fs, list func(context.Context, string) (fs.DirEntries, error)) *listedFs {
	features := *f.Features()
	// Every listing goes through List.
	features.ListP, features.ListR = nil, nil
	return &listedFs{Fs: f, list: list, features: &features}
}

func (f *listedFs) Features() *fs.Features { return f.features }

func (f *listedFs) List(ctx context.Context, dir string) (fs.DirEntries, error) {
	return f.list(ctx, dir)
}

// sawSource records a listing of a source folder. With all, its files are all dealt with by the
// listing; else only the ones that march is told of.
func (l *listing) sawSource(dir string, at time.Time, entries fs.DirEntries, all bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.at[dir] = at
	if all {
		l.listed[dir] = true
	}
	for _, e := range entries {
		switch x := e.(type) {
		case fs.Directory:
			if all {
				l.dirs[x.Remote()] = x
			}
		default:
			if all {
				l.known[x.Remote()] = true
			}
		}
	}
}

// firstDone keeps the folders that the first listing found.
func (l *listing) firstDone() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.first = map[string]bool{}
	for dir := range l.dirs {
		l.first[dir] = true
	}
}

func (l *listing) note(e fs.DirEntry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch x := e.(type) {
	case fs.Directory:
		l.dirs[x.Remote()] = x
	default:
		l.known[x.Remote()] = true
	}
}

// unknown sorts out the files of found that no listing has seen. except are left out on purpose,
// and so are the files of a folder that the listing found and didn't read: rclone takes one of
// two folders whose names it takes to be one.
func (l *listing) unknown(found, except []string) (fresh, twins []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	taken := map[string]bool{}
	for remote := range l.known {
		taken[foldPath(remote)] = true
	}
	for _, remote := range except {
		taken[foldPath(remote)] = true
	}
	for _, remote := range found {
		switch {
		case l.known[remote] || slices.Contains(except, remote) || l.passedOver(remote):
		case taken[foldPath(remote)]:
			twins = append(twins, remote)
		default:
			fresh = append(fresh, remote)
		}
	}
	return fresh, twins
}

func (l *listing) passedOver(remote string) bool {
	for dir := path.Dir(remote); dir != "."; dir = path.Dir(dir) {
		if l.first[dir] && !l.listed[dir] {
			return true
		}
	}
	return false
}

// newDirs returns the folders above files that the first listing didn't find, and that hold no
// file that is dealt with.
func (l *listing) newDirs(files []string) map[string]bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	held := map[string]bool{}
	for remote := range l.known {
		for dir := path.Dir(remote); dir != "."; dir = path.Dir(dir) {
			held[dir] = true
		}
	}
	out := map[string]bool{}
	for _, remote := range files {
		for dir := path.Dir(remote); dir != "."; dir = path.Dir(dir) {
			if !l.first[dir] && !held[dir] {
				out[dir] = true
			}
		}
	}
	return out
}

// cantTell reports whether the listing couldn't list the destination folder dir, or one above it.
func (l *listing) cantTell(dir string) bool {
	l.mu.Lock()
	here := l.unlisted[foldPath(dir)]
	l.mu.Unlock()
	return here || l.missingIsUnknown(dir)
}

func (l *listing) saw() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen = true
}

func (l *listing) sawAny() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seen
}

// listedAt is when the listing that found remote began, which is how old what is known of the
// file is: a listing that waits for room in the board hands its files on much later.
func (l *listing) listedAt(remote string) time.Time {
	dir := path.Dir(remote)
	if dir == "." {
		dir = ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.at[dir]
}

func (l *listing) dir(remote string) (fs.Directory, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	d, ok := l.dirs[remote]
	return d, ok
}

func (l *listing) cantList(dir string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.unlisted[foldPath(dir)] = true
}

// missingIsUnknown reports whether a folder above remote couldn't be listed in the destination.
func (l *listing) missingIsUnknown(remote string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.unlisted) == 0 {
		return false
	}
	for dir := foldPath(remote); dir != ""; {
		i := strings.LastIndexByte(dir, '/')
		dir = dir[:max(i, 0)]
		if l.unlisted[dir] {
			return true
		}
	}
	return false
}
