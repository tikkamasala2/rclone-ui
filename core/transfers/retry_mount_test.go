package transfers

import (
	"testing"

	"github.com/rclone/rclone-ui/core/operations"
)

// A retried file keeps the drives of its step. Without the destination's, it would be written into
// the folder that an unmounted drive leaves behind, and a move would then delete the source.
func TestRetriedFileKeepsItsDrives(t *testing.T) {
	st := operations.Step{Op: operations.OpMove, Src: "/Volumes/a", Dst: "/Volumes/b", SrcMount: "/Volumes/a", DstMount: "/Volumes/b"}
	got := fileItem(nil, failedFile{name: "f"}, operations.OpMoveFile, st).step
	if got.SrcMount != st.SrcMount || got.DstMount != st.DstMount {
		t.Errorf("mounts %q and %q, want %q and %q", got.SrcMount, got.DstMount, st.SrcMount, st.DstMount)
	}
}
