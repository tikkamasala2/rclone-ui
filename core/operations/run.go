package operations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/rclone/rclone/cmd/bisync"
	"github.com/rclone/rclone/cmd/bisync/bilib"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/accounting"
	"github.com/rclone/rclone/fs/cache"
	"github.com/rclone/rclone/fs/filter"
	rcops "github.com/rclone/rclone/fs/operations"
	"github.com/rclone/rclone/fs/rc"
	rcsync "github.com/rclone/rclone/fs/sync"

	"github.com/rclone/rclone-ui/core/metadatamap"
	"github.com/rclone/rclone-ui/core/rclone"
)

const MaxFailures = 1000

type Record struct {
	mu       sync.Mutex
	steps    []StepRecord
	failed   []Failure
	failures int
	noted    noted
}

type StepRecord struct {
	SrcFs, DstFs string
	Ended        bool
	// Skipped is set on a step that was taken out of the queue, and never ran.
	Skipped bool
	Err     error
	// Removed counts the files of a split folder that were taken out of the queue. Except lists
	// them, with the ones that the step already left out.
	Removed int
	Except  []string
	// Partial is set on a split folder that didn't attempt or record every file, so that only
	// the whole folder can be retried.
	Partial bool
	// Emptied is set on a split folder that every file was removed from.
	Emptied bool
}

// Failures are recorded here because rclone keeps only the last maxCompleted snapshots of a
// group. A sync that checks thousands of unchanged files a second would push a failure out before
// anything reads it.
type Failure struct {
	SrcFs, Name, DstFs, Err string
	Size                    int64
	At                      time.Time
	// Step is the plan step of a file of a split folder.
	Step *int
}

func NewRecord(p Plan) *Record { return &Record{steps: make([]StepRecord, len(p.Steps))} }

func (r *Record) Steps() []StepRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]StepRecord(nil), r.steps...)
}

func (r *Record) Failures() ([]Failure, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Failure(nil), r.failed...), r.failures
}

// rclone calls the logger from its sync goroutines, where no job runner recovers a panic, so it
// only checks types and appends. It notes the files that a sync has found to copy. Copy and move steps don't get a logger, because when any logger
// is set, rclone walks every folder that exists only on the destination (NoProcessDstOnly in
// fs/sync).
func (r *Record) syncLogger(i int) rcops.LoggerFn {
	return func(ctx context.Context, sigil rcops.Sigil, src, _ fs.DirEntry, err error) {
		o, ok := src.(fs.ObjectInfo)
		if !ok {
			return
		}
		switch {
		case sigil == rcops.MissingOnDst && err == nil,
			// An immutable file that differs is an error, and isn't copied.
			sigil == rcops.Differ && err == nil && !fs.GetConfig(ctx).Immutable:
			if _, file := src.(fs.Object); file {
				r.note(o.Remote(), o.Size())
			}
			return
		case sigil != rcops.TransferError || err == nil || o.Fs() == nil:
			return
		}
		r.Finished(o.Remote())
		f := Failure{
			SrcFs: fs.ConfigString(o.Fs()),
			Name:  o.Remote(), Err: err.Error(), Size: o.Size(), At: time.Now(),
		}
		r.fail(i, f)
	}
}

// fail records a failed file of step i. It reports false when the record is full.
func (r *Record) fail(i int, f Failure) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failures++
	if len(r.failed) == MaxFailures {
		return false
	}
	f.DstFs = r.steps[i].DstFs
	r.failed = append(r.failed, f)
	return true
}

func (r *Record) update(i int, fn func(*StepRecord)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fn(&r.steps[i])
}

// Run runs p's steps in the order that board hands them out, and records them in rec. A nil
// rec or board is made here.
func (p Plan) Run(ctx context.Context, exe string, rec *Record, board *Board) error {
	if rec == nil {
		rec = NewRecord(p)
	}
	if board == nil {
		board = NewBoard(p)
	}
	ctx, ci := fs.AddConfig(ctx)
	if err := setOptions(blockMain, runnableConfig(p.Config, exe), ci); err != nil {
		return err
	}
	folderCtx := ctx
	if len(p.Filter) > 0 {
		opt := filter.GetConfig(ctx).Opt
		if err := setOptions(blockFilter, p.Filter, &opt); err != nil {
			return err
		}
		fi, err := filter.NewFilter(&opt)
		if err != nil {
			return err
		}
		folderCtx = filter.ReplaceConfig(ctx, fi)
	}
	concurrency := p.Concurrency
	if concurrency <= 0 {
		concurrency = ci.Transfers
	}
	// Each step runs as its own job in the plan's stats group, because rclone only turns a fatal
	// error into a recoverable one on a goroutine that its job runner manages.
	group, _ := accounting.StatsGroupFromContext(ctx)
	files := newWorkers(ctx, group)
	board.setLimit(max(concurrency, 1))
	stepContext := func(s Step) context.Context {
		if s.Folder() {
			return folderCtx
		}
		return ctx
	}
	var wg sync.WaitGroup
	for {
		item, ok := board.Next(ctx)
		if !ok {
			break
		}
		if w := item.file; w != nil {
			files.do(w, item.ID)
			continue
		}
		i := item.Step
		s := p.Steps[i]
		stepCtx := stepContext(s)
		// What was removed from the queue before a restart stays out.
		if removed := board.Removed(item.ID); len(removed) > 0 {
			s.Except = slices.Compact(slices.Sorted(slices.Values(slices.Concat(s.Except, removed))))
			rec.update(i, func(r *StepRecord) { r.Removed, r.Except = len(removed), s.Except })
		}
		wg.Go(func() {
			err := stepCtx.Err()
			heldBack := false
			if err == nil {
				_, err = rclone.Run(stepCtx, rclone.CallOpts{Group: group}, func(ctx context.Context) error {
					if board.Ran() && alreadyMoved(ctx, s) {
						return nil
					}
					if item.expand {
						err := p.runFolder(ctx, i, item.ID, s, rec, board)
						if heldBack = errors.Is(err, errHeldBack); heldBack {
							return nil
						}
						return err
					}
					return p.runStep(ctx, i, s, rec)
				})
			}
			// It is in the queue again.
			if heldBack {
				return
			}
			// Record before Settle, which may let Next return for the last time.
			rec.update(i, func(r *StepRecord) { r.Ended, r.Err = true, err })
			board.Settle(item.ID, err)
		})
	}
	wg.Wait()
	files.close()
	// What is left was skipped, was stopped before its turn, or was done before a restart.
	for _, item := range board.unrun() {
		rec.update(item.Step, func(r *StepRecord) {
			switch {
			case r.Ended:
			case item.State == ItemSkipped:
				r.Ended, r.Skipped = true, true
			case item.State == ItemDone:
				r.Ended = true
			default:
				r.Ended, r.Err = true, stepContext(p.Steps[item.Step]).Err()
			}
		})
	}
	if p.Whole() {
		return rec.Steps()[0].Err
	}
	return nil
}

// errHeldBack is runFolder's answer for a folder that can't be split and has held files.
var errHeldBack = errors.New("the folder is held")

// alreadyMoved reports whether a move's source is gone and its destination is there, which is how
// a move that ran just before the app was killed looks.
func alreadyMoved(ctx context.Context, s Step) bool {
	if s.Op != OpMove && s.Op != OpMoveFile {
		return false
	}
	src, err := cache.Get(ctx, s.Src)
	if err != nil {
		return false
	}
	dst, err := cache.Get(ctx, s.Dst)
	if err != nil {
		return false
	}
	if s.Op == OpMoveFile {
		if _, err := src.NewObject(ctx, s.SrcRemote); !errors.Is(err, fs.ErrorObjectNotFound) && !errors.Is(err, fs.ErrorDirNotFound) {
			return false
		}
		_, err = dst.NewObject(ctx, s.DstRemote)
		return err == nil
	}
	if _, err := src.List(ctx, ""); !errors.Is(err, fs.ErrorDirNotFound) {
		return false
	}
	_, err = dst.List(ctx, "")
	return err == nil
}

func runnableConfig(config Options, exe string) Options {
	v, ok := config["metadata_mapper"]
	if !ok {
		return config
	}
	argv, err := valueOf(fs.SpaceSepList{}, v)
	if err != nil {
		return config
	}
	out := maps.Clone(config)
	out["metadata_mapper"] = metadatamap.Runnable(argv.(fs.SpaceSepList), exe)
	return out
}

// rcValue converts a parameter to the type that rclone's rc would get from JSON. Its getters
// accept a number as an int64 or a float64, but not as the json.Number that a stored plan is
// decoded with.
func rcValue(v any) any {
	n, ok := v.(json.Number)
	if !ok {
		return v
	}
	if i, err := n.Int64(); err == nil {
		return i
	}
	if f, err := n.Float64(); err == nil {
		return f
	}
	return n.String()
}

func (p Plan) bisyncBase(ctx context.Context, path1, path2 fs.Fs) string {
	workDir, _ := p.Bisync["workdir"].(string)
	if workDir == "" {
		workDir = bisync.DefaultWorkdir
	}
	workDir, err := filepath.Abs(workDir)
	if err != nil {
		return ""
	}
	return bilib.BasePath(ctx, workDir, path1, path2)
}

func (p Plan) firstBisync(ctx context.Context, path1, path2 fs.Fs) bool {
	if resync, _ := p.Bisync["resync"].(bool); resync {
		return false
	}
	base := p.bisyncBase(ctx, path1, path2)
	if base == "" {
		return false
	}
	for _, listing := range []string{base + ".path1.lst", base + ".path2.lst"} {
		if _, err := os.Stat(listing); err != nil {
			return true
		}
	}
	return false
}

// NeedsBaseline reports whether p is a bisync that will abort as soon as it runs, because
// rclone has no listings of its two folders yet and it isn't a resync.
func (p Plan) NeedsBaseline(ctx context.Context) bool {
	if !p.Whole() || p.Steps[0].Op != OpBisync {
		return false
	}
	first := false
	_, err := rclone.Run(ctx, rclone.CallOpts{}, func(ctx context.Context) error {
		path1, err := cache.Get(ctx, p.Steps[0].Src)
		if err != nil {
			return err
		}
		path2, err := cache.Get(ctx, p.Steps[0].Dst)
		if err != nil {
			return err
		}
		first = p.firstBisync(ctx, path1, path2)
		return nil
	})
	return err == nil && first
}

// rclone's cache pins the Fs until the job ends.
func open(ctx context.Context, path string, set func(name string)) (fs.Fs, error) {
	f, err := cache.Get(ctx, path)
	if err != nil {
		return nil, err
	}
	set(fs.ConfigString(f))
	return f, nil
}

// An operating system keeps these folders at the top of a drive: the Spotlight index, trash, file
// events, document versions and temporary items of macOS, the trash and restore points of Windows,
// and the folder that fsck fills on Linux. They aren't the user's files. rclone can't read most of
// them, and counts an error for each one, so a sync to or from the drive deletes nothing. A sync to
// the drive deletes the ones that it can read.
var systemFolders = []string{
	".Spotlight-V100", ".Trashes", ".fseventsd", ".DocumentRevisions-V100", ".TemporaryItems",
	"$RECYCLE.BIN", "System Volume Information", "lost+found",
}

// A filter makes rclone move a folder file by file, so a step gets rules only for the system
// folders that are there.
func leaveOutSystemFolders(ctx context.Context, fses ...fs.Fs) (context.Context, error) {
	var rules []string
	for _, f := range fses {
		if f == nil || !f.Features().IsLocal {
			continue
		}
		for _, name := range systemFolders {
			rule := "- /" + name + "/**"
			if _, err := f.NewObject(ctx, name); errors.Is(err, fs.ErrorIsDir) && !slices.Contains(rules, rule) {
				rules = append(rules, rule)
			}
		}
	}
	if len(rules) == 0 {
		return ctx, nil
	}
	// bisync makes its filter again from these options.
	opt := filter.GetConfig(ctx).Opt
	opt.FilterRule = append(rules, opt.FilterRule...)
	fi, err := filter.NewFilter(&opt)
	if err != nil {
		return nil, err
	}
	return filter.ReplaceConfig(ctx, fi), nil
}

// openStep opens the step's remotes, and returns the context that the step runs in.
func (p Plan) openStep(ctx context.Context, i int, s Step, rec *Record) (context.Context, fs.Fs, fs.Fs, error) {
	if s.Op == OpDelete {
		if err := refuseLinkedFolder(ctx, s.Src); err != nil {
			return ctx, nil, nil, err
		}
	}
	var src, dst fs.Fs
	if s.Src != "" {
		f, err := open(ctx, s.Src, func(name string) { rec.update(i, func(r *StepRecord) { r.SrcFs = name }) })
		if err != nil {
			return ctx, nil, nil, err
		}
		src = f
	}
	if s.Dst != "" {
		f, err := open(ctx, s.Dst, func(name string) { rec.update(i, func(r *StepRecord) { r.DstFs = name }) })
		if err != nil {
			return ctx, nil, nil, err
		}
		dst = f
	}
	if s.Folder() {
		filtered, err := leaveOutSystemFolders(ctx, src, dst)
		if err != nil {
			return ctx, nil, nil, err
		}
		ctx = filtered
	}
	return ctx, src, dst, nil
}

// transferDir copies or moves a folder as one.
func (p Plan) transferDir(ctx context.Context, s Step, src, dst fs.Fs) error {
	if s.Op == OpCopy {
		return rcsync.CopyDir(ctx, dst, src, s.CreateEmptySrcDirs)
	}
	// operations.DirMove is not used, because its fallback runs the moves on a context of
	// its own, outside the job's stats group, and they keep going after a stop.
	if caseOnlyDirs(src, dst) {
		return moveDirCaseOnly(ctx, s, src, dst)
	}
	if err := rcsync.MoveDir(ctx, dst, src, s.DeleteEmptySrcDirs, s.CreateEmptySrcDirs); err != nil || !(s.Rename || s.RemoveSrc) {
		return err
	}
	removeEmptied(ctx, src)
	return nil
}

func (p Plan) runStep(ctx context.Context, i int, s Step, rec *Record) error {
	ctx, src, dst, err := p.openStep(ctx, i, s, rec)
	if err != nil {
		return err
	}
	switch s.Op {
	case OpCopy, OpMove:
		return p.transferDir(ctx, s, excepted(s, src), dst)
	case OpSync:
		rec.setNoting(ctx, false)
		err := rcsync.Sync(rcops.WithLogger(ctx, rec.syncLogger(i)), dst, src, s.CreateEmptySrcDirs)
		// rclone only logs the errors that made it skip the deletes. The last one is added as text
		// only, because errs.Of reads a canceled error anywhere in the chain as a cancel.
		if last := accounting.Stats(ctx).GetLastError(); errors.Is(err, fs.ErrorNotDeleting) && last != nil {
			err = fmt.Errorf("%w: %v", err, last)
		}
		return err
	case OpBisync:
		rec.setNoting(ctx, true)
		// sync/bisync is where rclone turns these parameters into bisync's options. It checks
		// them, fills in defaults, and sets the dry run in both places that bisync reads it.
		in := rc.Params{"path1": s.Src, "path2": s.Dst}
		for name, v := range p.Bisync {
			in[name] = rcValue(v)
		}
		first := p.firstBisync(ctx, src, dst)
		heard := hearBisync(bilib.FsPath(src), bilib.FsPath(dst), p.bisyncBase(ctx, src, dst))
		_, err := rclone.CallIn(ctx, "sync/bisync", in)
		said := heard()
		if first && errors.Is(err, bisync.ErrBisyncAborted) {
			// bisync only logs why it aborted.
			return fmt.Errorf("%s: %w", noListings, err)
		}
		return p.bisyncError(ctx, err, src, dst, said)
	case OpCopyFile:
		return rcops.CopyFile(ctx, dst, src, s.DstRemote, s.SrcRemote)
	case OpMoveFile:
		if s.Rename {
			return renameFile(ctx, dst, src, s.DstRemote, s.SrcRemote)
		}
		return MoveFileCaseSafe(ctx, dst, src, s.DstRemote, s.SrcRemote)
	case OpDelete:
		return deleteFiles(ctx, src)
	case OpDeleteFile:
		o, err := src.NewObject(ctx, s.SrcRemote)
		if err != nil {
			return err
		}
		return rcops.DeleteFile(ctx, o)
	case OpPurge:
		return purge(ctx, src, s)
	case OpCleanup:
		return rcops.CleanUp(ctx, src)
	case OpCopyURL:
		_, err := rcops.CopyURL(ctx, dst, s.DstRemote, s.URL, false, false, false)
		return err
	}
	return fmt.Errorf("%q is not an operation of rclone's", s.Op)
}
