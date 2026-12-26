package rclone

import "github.com/rclone/rclone/fs/rc"

// Reporter gives the numbers that rclone's rc reports for a stats group.
type Reporter interface {
	RemoteStats(short bool) (rc.Params, error)
}

// AddStats adds up the numbers of several groups that work at the same time.
func AddStats(all []Stats) Stats {
	var sum Stats
	for _, st := range all {
		sum.TotalBytes += st.TotalBytes
		sum.TotalTransfers += st.TotalTransfers
		sum.Listed += st.Listed
		sum.Speed += st.Speed
		sum.Checking = append(sum.Checking, st.Checking...)
		sum.Transferring = append(sum.Transferring, st.Transferring...)
	}
	return sum
}

// Params gives st in the form that ReadStats reads.
func (st Stats) Params() rc.Params {
	return rc.Params{
		"totalBytes": st.TotalBytes, "totalTransfers": st.TotalTransfers, "listed": st.Listed,
		"speed": st.Speed, "eta": st.ETASeconds, "checking": st.Checking, "transferring": st.Transferring,
	}
}
