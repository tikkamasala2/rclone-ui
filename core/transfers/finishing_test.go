package transfers

import (
	"testing"

	"github.com/rclone/rclone-ui/core/bus"
)

func TestFinishingFiles(t *testing.T) {
	eta := int64(0)
	progress := func(second int64) bus.TransferProgress {
		return bus.TransferProgress{
			Bytes: 100 + second, TotalBytes: 150, Pct: 100, Speed: 5, ETASeconds: &eta,
			Transferring: []bus.TransferringFile{
				{Name: "a", Size: 100, Bytes: 100, Speed: 5},
				{Name: "b", Size: 50, Bytes: second, Speed: 5},
			},
		}
	}
	p := progress(10)
	since := markFinishing(&p, nil, 1000)
	if a, b := p.Transferring[0], p.Transferring[1]; a.FinishingSince != 1000 || a.Speed != 0 || b.FinishingSince != 0 || b.Speed != 5 {
		t.Fatalf("%+v %+v", a, b)
	}
	if p.FinishingSince != 0 || p.ETASeconds == nil {
		t.Fatalf("the transfer is finishing: %+v", p)
	}
	p = progress(50)
	since = markFinishing(&p, since, 2000)
	if p.Transferring[0].FinishingSince != 1000 || p.Transferring[1].FinishingSince != 2000 {
		t.Fatalf("%+v", p.Transferring)
	}
	if p.FinishingSince != 1000 || p.Speed != 0 || p.ETASeconds != nil || p.Pct != 99 {
		t.Fatalf("%+v", p)
	}
	// A retry starts the file again, and the time with it.
	p = progress(10)
	p.Transferring[0].Bytes = 1
	if markFinishing(&p, since, 3000); p.Transferring[0].FinishingSince != 0 || p.FinishingSince != 0 {
		t.Fatalf("%+v", p)
	}
}
