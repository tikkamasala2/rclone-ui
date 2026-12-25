package transfers

import (
	"encoding/csv"
	"strconv"
	"strings"

	"github.com/rclone/rclone/fs/fspath"

	"github.com/rclone/rclone-ui/core/i18n"
	"github.com/rclone/rclone-ui/core/operations"
)

// Export is the pending list as a CSV file, and how many items are in it.
type Export struct {
	Text  string `json:"text"`
	Count int    `json:"count"`
}

// ExportPending writes what the open transfers still have to do as CSV, for the user's records.
// The files of a folder that hasn't been listed aren't known, so the folder stands for them.
// Nothing reads it back: a plan can carry options that run programs.
func (s *Service) ExportPending() (Export, error) {
	var b strings.Builder
	w := csv.NewWriter(&b)
	out := Export{}
	write := func(cells ...string) error {
		for i, c := range cells {
			cells[i] = safeCell(c)
		}
		return w.Write(cells)
	}
	err := write(
		// i18n: A column of the exported list of pending items: the transfer's number.
		i18n.T("Transfer"),
		// i18n: A column of the exported list of pending items: copy, move, sync…
		i18n.T("Action"),
		i18n.T("Source"), i18n.T("Destination"),
		// i18n: A column of the exported list of pending items: the size in bytes.
		i18n.T("Size (bytes)"),
		// i18n: A column of the exported list of pending items: waiting, paused, in progress.
		i18n.T("State"))
	if err != nil {
		return out, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ids, _ := s.openOrder()
	for _, id := range ids {
		p := s.open[id]
		items, _ := p.board.List(operations.Filter{States: pendingStates}, 0, 0)
		for _, it := range items {
			size := ""
			if it.Size >= 0 {
				size = strconv.FormatInt(it.Size, 10)
			}
			if err := write("#"+strconv.FormatInt(p.seq, 10), OperationName(p.rw.operation), plainPath(it.Source),
				plainPath(it.Destination), size, stateName(it.State)); err != nil {
				return out, err
			}
			out.Count++
		}
	}
	w.Flush()
	out.Text = b.String()
	return out, w.Error()
}

func stateName(state operations.ItemState) string {
	switch state {
	case operations.ItemRunning:
		// i18n: The state of an item in the exported list.
		return i18n.T("In progress")
	case operations.ItemHeld:
		// i18n: The state of an item in the exported list.
		return i18n.T("Paused")
	case operations.ItemListing:
		// i18n: The state of a folder in the exported list, while its files are being listed.
		return i18n.T("Listing")
	}
	// i18n: The state of an item in the exported list.
	return i18n.T("Waiting")
}

// plainPath leaves out the backend of a path of this computer.
func plainPath(f string) string {
	if parsed, err := fspath.Parse(f); err == nil && parsed.Name == ":local" {
		return parsed.Path
	}
	return f
}

// safeCell keeps a spreadsheet from reading a name as a formula.
func safeCell(c string) string {
	if c != "" && strings.ContainsRune("=+-@\t\r", rune(c[0])) {
		return "'" + c
	}
	return c
}
