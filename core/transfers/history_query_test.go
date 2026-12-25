package transfers

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rclone/rclone-ui/core/operations"
)

func TestEveryRecordedOperationHasAnAction(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "../operations/form.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	ast.Inspect(file, func(node ast.Node) bool {
		spec, ok := node.(*ast.ValueSpec)
		if !ok || len(spec.Values) != 1 || !strings.HasPrefix(spec.Names[0].Name, "Operation") {
			return true
		}
		lit, ok := spec.Values[0].(*ast.BasicLit)
		if !ok {
			return true
		}
		name, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatal(err)
		}
		op := operations.Operation(name)
		if operations.IsRecordedOperation(operations.RecordedOperation(op)) {
			n++
			for _, o := range []operations.Operation{op, operations.RecordedOperation(op)} {
				if !operationActions[o].valid() {
					t.Errorf("%s has no action", o)
				}
			}
		}
		return true
	})
	if n < 12 {
		t.Fatalf("only %d operations found in form.go", n)
	}
}

func (f *fixture) history(q HistoryQuery) HistoryPage {
	f.t.Helper()
	page, err := f.s.History(f.ctx, q)
	if err != nil {
		f.t.Fatalf("History(%+v): %v", q, err)
	}
	return page
}

func (f *fixture) all(q HistoryQuery) []HistoryItem {
	f.t.Helper()
	var out []HistoryItem
	for {
		q.Offset, q.Limit = len(out), maxPage
		page := f.history(q)
		out = append(out, page.Items...)
		if len(out) >= page.Total || len(page.Items) == 0 {
			if len(out) != page.Total {
				f.t.Fatalf("%d rows joined, total %d", len(out), page.Total)
			}
			return out
		}
	}
}

func (f *fixture) file(transfer, outcome, srcFs, name string, set ...any) {
	f.t.Helper()
	v := map[string]any{"input": nil, "what": "transferring", "dst_fs": "dst:", "size": 1, "error": nil, "completed_ms": 1}
	for i := 0; i+1 < len(set); i += 2 {
		v[set[i].(string)] = set[i+1]
	}
	f.exec(`INSERT INTO transfer_files (transfer_id, outcome, src_fs, name, input, what, dst_fs, size,
		error, completed_ms) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, transfer, outcome, srcFs, name,
		v["input"], v["what"], v["dst_fs"], v["size"], v["error"], v["completed_ms"])
}

func TestHistoryKeepsCopiesPastDeletes(t *testing.T) {
	f := newFixture(t)
	for i := range 20 {
		f.seed(fmt.Sprintf("%d-copy", 100+i), int64(100+i), nil)
	}
	for i := range 700 {
		f.seed(fmt.Sprintf("%d-del", 1000+i), int64(1000+i), map[string]any{"operation": "delete"})
	}
	// A rename is recorded as a move, and counts with the deletions.
	f.seed("5000-ren", 5000, map[string]any{"operation": "move",
		"args": `{"items":[{"path":"/a/b","newName":"c"}]}`})
	f.s.retain(context.Background())
	page := f.history(HistoryQuery{View: ViewOperations})
	if page.Counts[ActionCopied] != 20 || page.Counts[ActionDeleted] != keepEnded-1 || page.Counts[ActionRenamed] != 1 {
		t.Errorf("counts %v", page.Counts)
	}
}

func TestHistorySorts(t *testing.T) {
	f := newFixture(t)
	names := []string{"Éclair.txt", "éclair2.txt", "apple", "Banana", "zulu", "Ärger"}
	for i, op := range []string{"copy", "move", "download"} {
		id := fmt.Sprintf("%d-t", i+1)
		f.seed(id, int64(i+1), map[string]any{"operation": op})
		for j := range 500 {
			var size any
			if j%7 != 0 {
				size = j * 13 % 101
			} else {
				size = -1
			}
			f.file(id, "transferred", "src:/p", fmt.Sprintf("d%d/%s-%03d", j%5, names[j%len(names)], j*31%500),
				"dst_fs", fmt.Sprintf("Dst%d:", (i+j)%3), "size", size, "completed_ms", j%40)
		}
	}
	// Two transfer rows: one without a size or a destination.
	f.seed("4-t", 4, map[string]any{"operation": "purge", "sources": `["r:x/Photos/"]`,
		"final_stats": `{"deletes":9,"durationMs":50}`})
	f.seed("5-t", 5, map[string]any{"destination": "r:out", "sources": `["r:file"]`})

	unsorted := f.all(HistoryQuery{})
	if len(unsorted) != 1502 {
		t.Fatalf("%d rows", len(unsorted))
	}
	rowid := func(it HistoryItem) int64 {
		_, n, _ := strings.Cut(it.Key, ":")
		v, _ := strconv.ParseInt(n, 10, 64)
		return v
	}
	optional := func(a, b *int64, dir int) (int, bool) {
		switch {
		case a == nil && b == nil:
			return 0, false
		case a == nil:
			return 1, true
		case b == nil:
			return -1, true
		}
		c := cmp.Compare(*a, *b) * dir
		return c, c != 0
	}
	for sortBy := range sortKeys {
		for _, desc := range []bool{false, true} {
			dir := 1
			if desc {
				dir = -1
			}
			want := slices.Clone(unsorted)
			slices.SortFunc(want, func(a, b HistoryItem) int {
				switch sortBy {
				case "name":
					if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
						return c * dir
					}
				case "size":
					if c, ok := optional(a.Size, b.Size, dir); ok {
						return c
					}
				case "duration":
					if c, ok := optional(a.DurationMs, b.DurationMs, dir); ok {
						return c
					}
				case "action":
					if c := cmp.Compare(a.Action, b.Action); c != 0 {
						return c * dir
					}
				case "destination":
					if (a.Destination == "") != (b.Destination == "") {
						if a.Destination == "" {
							return 1
						}
						return -1
					}
					if c := strings.Compare(strings.ToLower(a.Destination), strings.ToLower(b.Destination)); c != 0 {
						return c * dir
					}
				}
				return dir * cmp.Or(cmp.Compare(a.EndedAt, b.EndedAt), cmp.Compare(a.Transfer, b.Transfer),
					cmp.Compare(rowid(a), rowid(b)))
			})
			got := f.all(HistoryQuery{Sort: sortBy, Desc: desc})
			for i := range want {
				if got[i].Key != want[i].Key {
					t.Fatalf("%s desc=%v: row %d is %+v, want %+v", sortBy, desc, i, got[i], want[i])
				}
			}
			// A search goes another way, and has to give the same order.
			searched := f.all(HistoryQuery{Sort: sortBy, Desc: desc, Search: "éCLAIR"})
			var keys, wantKeys []string
			for _, it := range searched {
				keys = append(keys, it.Key)
			}
			for _, it := range want {
				if strings.Contains(strings.ToLower(it.Source), "éclair") {
					wantKeys = append(wantKeys, it.Key)
				}
			}
			if len(wantKeys) == 0 || !slices.Equal(keys, wantKeys) {
				t.Fatalf("%s desc=%v: search gave %d rows, want %d", sortBy, desc, len(keys), len(wantKeys))
			}
		}
	}
}

func TestHistoryRows(t *testing.T) {
	f := newFixture(t)
	f.seed("1-purge", 1, map[string]any{"operation": "purge", "sources": `["r:x/Photos/"]`,
		"final_stats": `{"deletes":1000,"durationMs":50}`})
	for i := range 1000 {
		f.file("1-purge", "transferred", "r:", fmt.Sprintf("x/Photos/%d", i), "what", "deleting")
	}
	f.seed("2-sync", 2, map[string]any{"operation": "sync",
		"request": `{"v":1,"steps":[{"op":"sync","src":":local:/s","dst":"r:d"}]}`})
	f.file("2-sync", "transferred", "", "gone.txt", "what", "deleting", "dst_fs", "")
	f.file("2-sync", "transferred", ":local:/s", "new.txt", "dst_fs", "r:d")
	f.seed("3-quick", 3, map[string]any{"operation": "delete", "request": `{"v":1}`, "sources": `["r:a.txt"]`})
	f.seed("4-move", 4, map[string]any{"operation": "move", "request": `{"v":1,"steps":[
		{"op":"move","src":":local:/s/A","dst":"r:d/A"},{"op":"movefile","src":":local:/","dst":"r:"}]}`})
	f.file("4-move", "transferred", ":local:/s/A", "both", "input", 0, "dst_fs", "r:d/A")
	f.file("4-move", "transferred", "", "both", "what", "deleting", "dst_fs", "")
	f.file("4-move", "transferred", "", "same", "input", 0, "what", "deleting", "dst_fs", "")
	f.seed("5-stop", 5, map[string]any{"state": "stopped"})
	f.file("5-stop", "failed", "r:", "cut", "error", "context canceled")
	f.seed("6-fail", 6, map[string]any{"state": "failed", "error": "no such host", "destination": "r:o",
		"request": `{"v":1,"steps":[{"op":"copyfile","src":"r:","srcRemote":"a","dst":"r:","dstRemote":"o/a"}]}`})
	f.seed("7-open", 7, map[string]any{"state": "running", "ended_ms": nil})

	page := f.history(HistoryQuery{})
	got := map[string]string{}
	for _, it := range page.Items {
		got[it.Transfer+" "+it.Name] = fmt.Sprintf("%s %s %s>%s files=%d folder=%v", it.Action, it.State,
			it.Source, it.Destination, it.Files, it.Folder)
	}
	want := map[string]string{
		"1-purge Photos":  "deleted completed r:x/Photos/> files=1000 folder=true",
		"2-sync gone.txt": "deleted completed r:d/gone.txt>gone.txt files=1 folder=false",
		"2-sync new.txt":  "synced completed /s/new.txt>r:d/new.txt files=1 folder=false",
		"3-quick a.txt":   "deleted completed r:a.txt> files=0 folder=false",
		"4-move both":     "moved completed /s/A/both>r:d/A/both files=1 folder=false",
		"4-move same":     "moved completed /s/A/same>r:d/A/same files=1 folder=false",
		"5-stop cut":      "copied stopped r:cut>dst:cut files=1 folder=false",
		"6-fail a":        "copied failed /a>r:o files=0 folder=false",
	}
	// The sync's deleted file is in the destination, and went nowhere.
	want["2-sync gone.txt"] = "deleted completed r:d/gone.txt>gone.txt files=1 folder=false"
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q", k, got[k], v)
		}
	}
	if len(got) != len(want) || page.Total != len(want) {
		t.Errorf("rows %v", got)
	}
	if page.Failed[ActionCopied] != 1 || page.Counts[ActionDeleted] != 3 {
		t.Errorf("counts %v, failed %v", page.Counts, page.Failed)
	}

	only := f.history(HistoryQuery{Actions: []Action{ActionDeleted}})
	if only.Total != 3 || only.Counts[ActionMoved] != 2 {
		t.Errorf("deletions: total %d, counts %v", only.Total, only.Counts)
	}
	stopped := f.history(HistoryQuery{State: StateStopped})
	if stopped.Total != 1 || stopped.Counts[ActionDeleted] != 0 {
		t.Errorf("stopped %+v", stopped)
	}
	searched := f.history(HistoryQuery{Search: "no such", Actions: []Action{ActionMoved}})
	if searched.Total != 0 || searched.Counts[ActionCopied] != 1 || searched.Failed[ActionCopied] != 1 {
		t.Errorf("searched %+v", searched)
	}
	if n := f.history(HistoryQuery{View: ViewOperations}).Total; n != 6 {
		t.Errorf("%d operations", n)
	}
	for _, q := range []HistoryQuery{{View: "x"}, {Sort: "size; DROP TABLE transfers"}, {Actions: []Action{"x"}}, {State: StateRunning}} {
		if _, err := f.s.History(f.ctx, q); err == nil {
			t.Errorf("%+v was accepted", q)
		}
	}
}

// What rclone really records for a move and a rename.
func TestHistoryOfRealMoves(t *testing.T) {
	f := newFixture(t)
	dir := t.TempDir()
	writeFile(t, dir+"/src/A/x.txt", 3)
	writeFile(t, dir+"/src/y.txt", 4)
	to := memory()
	for _, form := range []operations.Form{
		formOf(t, operations.OperationMove, operations.MoveArgs{Sources: []string{dir + "/src/A/", dir + "/src/y.txt"}, Destination: to}),
		formOf(t, operations.OperationRename, operations.RenameArgs{Items: []operations.RenameItem{{Path: to + "/y.txt", NewName: "z.txt"}}}),
	} {
		st, err := f.s.Start(f.ctx, Spec{Form: form, Origin: page})
		if err != nil {
			t.Fatal(err)
		}
		f.wait(st.ID)
	}
	got := f.history(HistoryQuery{})
	if got.Total != 3 || got.Counts[ActionMoved] != 2 || got.Counts[ActionRenamed] != 1 {
		t.Fatalf("%+v", got)
	}
	for _, it := range got.Items {
		if it.Action == ActionMoved && (!strings.HasPrefix(it.Source, dir) || !strings.HasPrefix(it.Destination, to)) {
			t.Errorf("%+v", it)
		}
		if it.Action == ActionMoved && it.Name == "y.txt" && it.Destination != to+"/y.txt" {
			t.Errorf("destination %q", it.Destination)
		}
	}
}

func TestHistoryOfManyFiles(t *testing.T) {
	if os.Getenv("RCUI_TIMINGS") == "" {
		t.Skip("set RCUI_TIMINGS to time a page of 200,000 files")
	}
	f := newFixture(t)
	for i := range 200 {
		f.seed(fmt.Sprintf("%d-t", 1000+i), int64(1000+i), map[string]any{
			"request": `{"v":1,"steps":[{"op":"copy","src":"/a","dst":"r:b"}]}`})
	}
	if err := f.db.Write(f.ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 199999)
			INSERT INTO transfer_files (transfer_id, outcome, src_fs, name, what, dst_fs, size, completed_ms)
			SELECT (1000 + i / 1000) || '-t', 'transferred', ':local:/a',
			'some/folder/photo-' || ((i * 7919) % 200000) || '.jpg', 'transferring', 'r:b', (i * 31) % 100003, i
			FROM n`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	timed := func(q HistoryQuery) {
		t.Helper()
		var best time.Duration
		for range 3 {
			began := time.Now()
			if page := f.history(q); page.Total == 0 || len(page.Items) == 0 {
				t.Fatalf("%+v: empty", q)
			}
			if d := time.Since(began); best == 0 || d < best {
				best = d
			}
		}
		t.Logf("sort=%q offset=%d search=%q: %s", q.Sort, q.Offset, q.Search, best)
		if q.Search == "" && best > 300*time.Millisecond {
			t.Errorf("%+v took %s", q, best)
		}
	}
	for sortBy := range sortKeys {
		timed(HistoryQuery{Sort: sortBy, Desc: true})
	}
	timed(HistoryQuery{Offset: 199_800})
	timed(HistoryQuery{Search: "photo-1234"})
}
