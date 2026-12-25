package operations

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/rclone/rclone/backend/local"
	rclonefs "github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/accounting"
	"github.com/rclone/rclone/fs/cache"
	"github.com/rclone/rclone/fs/fspath"
	"github.com/rclone/rclone/fs/hash"
	rcops "github.com/rclone/rclone/fs/operations"
	"github.com/rclone/rclone/lib/encoder"

	"github.com/rclone/rclone-ui/core/errs"
)

// The deletions of local folders never go through a link. rclone's local backend opens a path
// that is a link to a folder as that folder, and with copy_links it does the same for each link
// inside, so its purge and delete remove the files that a link points to. Here a folder is only
// opened once it is known to be the folder itself, and everything is removed by name from inside
// it, with os.Root, so a link that takes a folder's place meanwhile changes nothing.
//
// The links in the path that leads to what is deleted are followed, as they were to list it.

var errLink = errors.New("a link, not a folder")

// A Windows junction is reported as irregular.
func isLink(mode fs.FileMode) bool {
	link := fs.ModeSymlink
	if runtime.GOOS == "windows" {
		link |= fs.ModeIrregular
	}
	return mode&link != 0
}

// onDisk turns a path that rclone uses into the one that the system uses.
func onDisk(p string) string {
	p = filepath.FromSlash(p)
	volume := filepath.VolumeName(p)
	return volume + filepath.FromSlash(encoder.OS.FromStandardPath(filepath.ToSlash(p[len(volume):])))
}

// localRoot returns the folder that f is rooted at, when f is rclone's local backend.
func localRoot(f rclonefs.Fs) (string, bool) {
	if _, ok := f.(*local.Fs); !ok {
		return "", false
	}
	return onDisk(f.Root()), true
}

// openSame opens the folder name in parent, which info describes, and fails if something else
// has taken its place.
func openSame(parent *os.Root, name string, info fs.FileInfo) (*os.Root, error) {
	if isLink(info.Mode()) {
		return nil, errLink
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := child.Stat(".")
	if err == nil && !os.SameFile(info, opened) {
		err = errLink
	}
	if err != nil {
		child.Close()
		return nil, err
	}
	return child, nil
}

// openWithin opens the folder rel under top without going through a link. The caller closes what
// it returns, which is never top.
func openWithin(top *os.Root, rel string) (*os.Root, error) {
	at, err := top.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	for _, name := range strings.Split(rel, "/") {
		if name == "." || name == "" {
			continue
		}
		name = onDisk(name)
		info, err := at.Lstat(name)
		var next *os.Root
		if err == nil {
			next, err = openSame(at, name, info)
		}
		at.Close()
		if err != nil {
			return nil, err
		}
		at = next
	}
	return at, nil
}

// removeName removes a file or a link. Windows refuses while another program has it open.
func removeName(ctx context.Context, dir *os.Root, name string) error {
	const sharingViolation = syscall.Errno(32)
	err := ctx.Err()
	for try := 0; err == nil; try++ {
		if err = dir.Remove(name); runtime.GOOS != "windows" || try == 10 || !errors.Is(err, sharingViolation) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
		err = ctx.Err()
	}
	return err
}

// deleteFiles is rclone's Delete, which removes the files and keeps the folders, except that
// nothing behind a link is removed.
func deleteFiles(ctx context.Context, f rclonefs.Fs) error {
	folder, ok := localRoot(f)
	if !ok {
		return rcops.Delete(ctx, f)
	}
	parent, err := os.OpenRoot(filepath.Dir(folder))
	if err != nil {
		return rclonefs.CountError(ctx, err)
	}
	defer parent.Close()
	info, err := parent.Lstat(filepath.Base(folder))
	if err != nil {
		return rclonefs.CountError(ctx, err)
	}
	top, err := openSame(parent, filepath.Base(folder), info)
	if err != nil {
		return rclonefs.CountError(ctx, err)
	}
	defer top.Close()

	found := make(rclonefs.ObjectsChan, rclonefs.GetConfig(ctx).Checkers)
	deleted := make(chan error, 1)
	go func() { deleted <- rcops.DeleteFiles(ctx, found) }()
	err = rcops.ListFn(ctx, f, func(o rclonefs.Object) {
		// With copy_links, the listing goes into the folders that links point to.
		dir, err := openWithin(top, path.Dir(o.Remote()))
		if err != nil {
			return
		}
		dir.Close()
		found <- confined{o, top}
	})
	close(found)
	if delErr := <-deleted; err == nil {
		err = delErr
	}
	return err
}

// confined is an object that is removed without going through a link.
type confined struct {
	rclonefs.Object
	top *os.Root
}

func (o confined) Remove(ctx context.Context) error {
	dir, err := openWithin(o.top, path.Dir(o.Remote()))
	if err != nil {
		return err
	}
	defer dir.Close()
	// With the links option, rclone adds its suffix to a link's name.
	name := onDisk(path.Base(o.Remote()))
	if _, err := dir.Lstat(name); errors.Is(err, fs.ErrNotExist) {
		name = strings.TrimSuffix(name, rclonefs.LinkSuffix)
	}
	return removeName(ctx, dir, name)
}

// purger removes a local folder with everything in it. Of a link it removes the link.
type purger struct {
	f rclonefs.Fs
	// device is set with one_file_system, and keeps the purge off other file systems.
	device func(fs.FileInfo) bool
}

func purge(ctx context.Context, f rclonefs.Fs, s Step) error {
	root, ok := localRoot(f)
	if !ok {
		return rcops.Purge(ctx, f, s.SrcRemote)
	}
	remote := strings.Trim(s.SrcRemote, "/")
	full := filepath.Join(root, onDisk(remote))
	parent, err := os.OpenRoot(filepath.Dir(full))
	if err != nil {
		return rclonefs.CountError(ctx, err)
	}
	defer parent.Close()
	name := filepath.Base(full)
	info, err := parent.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return rclonefs.CountError(ctx, rclonefs.ErrorDirNotFound)
	case err != nil:
		return rclonefs.CountError(ctx, err)
	}
	p := purger{f: f}
	if isLink(info.Mode()) {
		return rcops.DeleteFile(ctx, p.entry(parent, name, remote, info))
	}
	if !info.IsDir() {
		return rclonefs.CountError(ctx, rclonefs.ErrorIsFile)
	}
	if _, _, _, config, err := rclonefs.ParseRemote(s.Src); err == nil {
		if v, _ := config.Get("one_file_system"); v == "true" {
			p.device = sameDevice(info)
		}
	}
	return p.folder(ctx, parent, name, remote, info)
}

func (p purger) folder(ctx context.Context, parent *os.Root, name, remote string, info fs.FileInfo) error {
	if err := p.empty(ctx, parent, name, remote, info); err != nil {
		return err
	}
	if rcops.SkipDestructive(ctx, rclonefs.LogDirName(p.f, remote), "remove directory") {
		return nil
	}
	err := parent.Remove(name)
	// https://github.com/golang/go/issues/26295
	if runtime.GOOS == "windows" && errors.Is(err, fs.ErrPermission) && parent.Chmod(name, 0o600) == nil {
		err = parent.Remove(name)
	}
	if err != nil {
		return rclonefs.CountError(ctx, err)
	}
	accounting.Stats(ctx).DeletedDirs(1)
	return nil
}

// empty removes what is in the folder, going on past what fails.
func (p purger) empty(ctx context.Context, parent *os.Root, name, remote string, info fs.FileInfo) error {
	dir, err := openSame(parent, name, info)
	if err != nil {
		return rclonefs.CountError(ctx, err)
	}
	defer dir.Close()
	names, err := namesIn(dir)
	if err != nil {
		return rclonefs.CountError(ctx, err)
	}
	var files []rclonefs.Object
	folders := map[string]fs.FileInfo{}
	var first error
	for _, name := range names {
		info, err := dir.Lstat(name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			first = rclonefs.CountError(ctx, err)
		case info.IsDir() && !isLink(info.Mode()):
			folders[name] = info
		default:
			files = append(files, p.entry(dir, name, path.Join(remote, encoder.OS.ToStandardName(name)), info))
		}
	}
	found := make(rclonefs.ObjectsChan, len(files))
	for _, o := range files {
		found <- o
	}
	close(found)
	if err := rcops.DeleteFiles(ctx, found); err != nil {
		first = err
	}
	for name, info := range folders {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.device != nil && !p.device(info) {
			continue
		}
		if err := p.folder(ctx, dir, name, path.Join(remote, encoder.OS.ToStandardName(name)), info); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func namesIn(dir *os.Root) ([]string, error) {
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Readdirnames(-1)
}

func (p purger) entry(dir *os.Root, name, remote string, info fs.FileInfo) rclonefs.Object {
	return &entryObject{f: p.f, dir: dir, name: name, remote: remote, size: info.Size(), modTime: info.ModTime()}
}

// entryObject is a file or a link that a purge removes, as rclone's DeleteFile takes it.
type entryObject struct {
	f       rclonefs.Fs
	dir     *os.Root
	name    string
	remote  string
	size    int64
	modTime time.Time
}

var errRemoveOnly = errors.New("only removal is possible")

func (o *entryObject) String() string                    { return o.remote }
func (o *entryObject) Remote() string                    { return o.remote }
func (o *entryObject) Fs() rclonefs.Info                 { return o.f }
func (o *entryObject) Size() int64                       { return o.size }
func (o *entryObject) ModTime(context.Context) time.Time { return o.modTime }
func (o *entryObject) Storable() bool                    { return true }
func (o *entryObject) Remove(ctx context.Context) error  { return removeName(ctx, o.dir, o.name) }

func (o *entryObject) Hash(context.Context, hash.Type) (string, error) {
	return "", hash.ErrUnsupported
}

func (o *entryObject) SetModTime(context.Context, time.Time) error { return errRemoveOnly }

func (o *entryObject) Open(context.Context, ...rclonefs.OpenOption) (io.ReadCloser, error) {
	return nil, errRemoveOnly
}

func (o *entryObject) Update(context.Context, io.Reader, rclonefs.ObjectInfo, ...rclonefs.OpenOption) error {
	return errRemoveOnly
}

// refuseLinkedFolder refuses to delete the files of a folder that is a link. It runs before the
// folder is opened, which the links option refuses for another reason.
func refuseLinkedFolder(ctx context.Context, folder string) error {
	parent, leaf, err := fspath.Split(strings.TrimRight(folder, "/"))
	if err != nil || leaf == "" {
		return err
	}
	if parent == "" {
		parent = "."
	}
	f, err := cache.Get(ctx, parent)
	if err != nil {
		// Opening the folder reports what is wrong.
		return nil
	}
	root, ok := localRoot(f)
	if !ok {
		return nil
	}
	if info, err := os.Lstat(filepath.Join(root, onDisk(leaf))); err == nil && isLink(info.Mode()) {
		return errs.Errorf("%s is a link to a folder. Deleting its files would delete them where the link points.", folder)
	}
	return nil
}
