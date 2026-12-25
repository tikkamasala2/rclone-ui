package transfers

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"modernc.org/sqlite"

	"github.com/rclone/rclone-ui/core/db"
	"github.com/rclone/rclone-ui/core/i18n"
	"github.com/rclone/rclone-ui/core/operations"
)

const (
	// ViewFiles has one row for each file of a copy, move, sync or download, and one row for
	// every other ended transfer.
	ViewFiles = "files"
	// ViewOperations has one row for each ended transfer.
	ViewOperations = "operations"
)

type HistoryQuery struct {
	// View is "files" (also "") or "operations".
	View string `json:"view"`
	// Actions keeps the rows with one of them. None keeps them all.
	Actions []Action `json:"actions"`
	// State is "", completed, failed or stopped. StateStopped also takes the interrupted ones.
	State  State  `json:"state"`
	Search string `json:"search"`
	// Sort is "finished", "name", "size", "duration", "action" or "destination". "" is the newest
	// first, whatever Desc says.
	Sort   string `json:"sort"`
	Desc   bool   `json:"desc"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

type HistoryPage struct {
	Items []HistoryItem `json:"items"`
	Total int           `json:"total"`
	// Counts and Failed count the rows that State and Search keep, whatever Actions says.
	Counts map[Action]int `json:"counts"`
	Failed map[Action]int `json:"failed"`
}

// HistoryItem is a file of a transfer, or a whole transfer.
type HistoryItem struct {
	Key      string `json:"key"`
	Transfer string `json:"transfer"`
	Seq      int64  `json:"seq"`
	Action   Action `json:"action"`
	// Name is the last name of the file, or of the transfer's first source.
	Name        string `json:"name"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Folder      bool   `json:"folder"`
	// Files is 1 for a file's row. For a transfer it counts what it deleted, or else what it
	// copied, moved or renamed.
	Files int64 `json:"files"`
	// Sources is how many sources the transfer has. Name and Source show the first one.
	Sources    int    `json:"sources"`
	Size       *int64 `json:"size"`
	DurationMs *int64 `json:"durationMs"`
	State      State  `json:"state"`
	// Error is English inside the core, and the API gives it in the app's language.
	Error   string `json:"error"`
	EndedAt int64  `json:"endedAt"`
	Origin  Origin `json:"origin"`
	DryRun  bool   `json:"dryRun"`

	operation operations.Operation
}

const (
	// foldFunc lowers the case of any letter. SQLite's lower only knows ASCII.
	foldFunc = "rcui_fold"
	// nameFunc is the last name in a path.
	nameFunc = "rcui_name"
)

func init() {
	register := func(name string, fn func(string) string) {
		sqlite.MustRegisterDeterministicScalarFunction(name, 1,
			func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
				s, ok := args[0].(string)
				if !ok {
					return args[0], nil
				}
				return fn(s), nil
			})
	}
	register(foldFunc, strings.ToLower)
	register(nameFunc, lastName)
}

// lastName returns the last name in a path: "c" of "a/b/c/", "file" of "remote:file". A path
// without one, such as "remote:" or "/", is its own name.
func lastName(p string) string {
	t := strings.TrimRight(p, "/")
	if i := strings.LastIndexByte(t, '/'); i >= 0 {
		return t[i+1:]
	}
	if i := strings.IndexByte(t, ':'); i >= 0 && i+1 < len(t) {
		return t[i+1:]
	}
	if t == "" {
		return p
	}
	return t
}

type sortKey struct {
	column, expr string
	// missing is true for a value that sorts last in both directions.
	missing string
}

var sortKeys = map[string]sortKey{
	"finished":    {column: "ended", expr: "ended"},
	"name":        {column: "name", expr: foldFunc + "(name)"},
	"size":        {column: "size", expr: "size", missing: "size IS NULL"},
	"duration":    {column: "duration", expr: "duration", missing: "duration IS NULL"},
	"action":      {column: "action", expr: "action"},
	"destination": {column: "destination", expr: foldFunc + "(destination)", missing: "destination = ''"},
}

// joined is the SQL for the path of name in the folder of the rclone fs string f, as the user
// would write it. It is name alone when the folder isn't known.
func joined(f, name string) string {
	p := "CASE WHEN substr(" + f + ", 1, 7) = ':local:' THEN substr(" + f + ", 8) ELSE " + f + " END"
	return "CASE WHEN COALESCE(" + f + ", '') = '' THEN " + name +
		" WHEN substr(" + f + ", -1) IN ('/', ':') THEN (" + p + ") || " + name +
		" ELSE (" + p + ") || '/' || " + name + " END"
}

// A file's row takes its ends from its plan step, p, when rclone's don't say them: a delete has no
// fs, and a single file's step may give it another name in the destination.
var (
	// A sync's deleted files are in its destination.
	fileSrc = joined("COALESCE(NULLIF(f.src_fs, ''), CASE WHEN t.action != 'synced' THEN p.src "+
		"WHEN f.what = 'deleting' THEN p.dst END)", "f.name")
	fileDst = "CASE WHEN p.op IN ('copyfile', 'movefile') THEN " + joined("p.dst", "p.dstRemote") +
		" ELSE " + joined("COALESCE(NULLIF(f.dst_fs, ''), CASE WHEN t.action = 'moved' THEN p.dst END)", "f.name") + " END"
)

// historyColumns are the columns of a History row, as a file's row and as a transfer's row.
var historyColumns = []struct{ name, file, op string }{
	{"tid", "t.id", "t.id"},
	{"rid", "f.rowid", "0"},
	{"seq", "t.seq", "t.seq"},
	{"operation", "t.operation", "t.operation"},
	{"action", `CASE f.what WHEN 'deleting' THEN CASE t.action WHEN 'moved' THEN 'moved' ELSE 'deleted' END
		WHEN 'renaming' THEN 'renamed' ELSE t.action END`, "t.action"},
	{"state", `CASE WHEN f.outcome != 'failed' THEN 'completed'
		WHEN t.state IN ('stopped', 'interrupted') AND instr(f.error, 'context canceled') > 0 THEN 'stopped'
		ELSE 'failed' END`, "t.state"},
	{"name", nameFunc + "(f.name)", nameFunc + "(t.source)"},
	{"source", fileSrc, "t.source"},
	{"destination", fileDst, "COALESCE(t.destination, '')"},
	{"folder", "0", `COALESCE(t.op0 IN ('copy', 'move', 'sync', 'bisync', 'delete', 'purge')
		OR (json_valid(t.args) AND json_extract(t.args, '$.items[0].isDir')), 0)
		OR t.operation = 'purge' OR substr(t.source, -1) = '/'`},
	{"files", "1", `COALESCE(NULLIF(CASE WHEN t.action = 'deleted' THEN json_extract(t.stats, '$.deletes')
		WHEN t.operation = 'move' AND t.sources > 1 THEN MAX(json_extract(t.stats, '$.transfers'), json_extract(t.stats, '$.renames'))
		WHEN t.operation = 'move' THEN json_extract(t.stats, '$.transfers')
		ELSE json_extract(t.stats, '$.transfers') + json_extract(t.stats, '$.renames') END, 0),
		(SELECT COUNT(*) FROM transfer_files c WHERE c.transfer_id = t.id AND c.outcome = 'transferred'
			AND NOT (c.what IS 'deleting' AND t.operation = 'move'))
		+ CASE WHEN t.operation = 'move' THEN (SELECT COUNT(*) FROM (
			SELECT name FROM transfer_files WHERE transfer_id = t.id AND outcome = 'transferred' AND what IS 'deleting'
			EXCEPT SELECT name FROM transfer_files
				WHERE transfer_id = t.id AND outcome = 'transferred' AND what IS NOT 'deleting')) ELSE 0 END)`},
	{"sources", "t.sources", "t.sources"},
	{"size", "CASE WHEN f.size >= 0 THEN f.size END",
		"CASE WHEN json_extract(t.stats, '$.transfers') > 0 THEN json_extract(t.stats, '$.bytes') END"},
	{"duration", "NULL", "COALESCE(json_extract(t.stats, '$.durationMs'), t.ended_ms - t.started_ms)"},
	{"error", "COALESCE(f.error, '')", "COALESCE(t.error, '')"},
	{"ended", "COALESCE(f.completed_ms, t.ended_ms)", "t.ended_ms"},
	{"origin_kind", "t.origin_kind", "t.origin_kind"},
	{"origin_id", "COALESCE(t.origin_id, '')", "COALESCE(t.origin_id, '')"},
	{"origin_name", "COALESCE(t.origin_name, '')", "COALESCE(t.origin_name, '')"},
	{"dry_run", "t.is_dry_run", "t.is_dry_run"},
}

// historySource returns a query for the rows of view with the given columns, or all of them for
// none. With keys, it only has those rows.
func historySource(view string, columns []string, keys []historyKey) (string, []any) {
	var file, op []string
	for _, c := range historyColumns {
		if columns == nil || slices.Contains(columns, c.name) {
			file, op = append(file, c.file+" AS "+c.name), append(op, c.op+" AS "+c.name)
		}
	}
	var (
		args                          []any
		ofKeys, fileWhere, otherWhere string
		join                          = "CROSS JOIN"
	)
	if keys != nil {
		var ids, rowids, whole []any
		for _, k := range keys {
			ids = append(ids, k.transfer)
			if k.rowid == 0 {
				whole = append(whole, k.transfer)
			} else {
				rowids = append(rowids, k.rowid)
			}
		}
		ofKeys = " AND id IN (" + marks(len(ids)) + ")"
		fileWhere = " AND f.rowid IN (" + marks(len(rowids)) + ")"
		otherWhere = " AND t.id IN (" + marks(len(whole)) + ")"
		args = append(append(append(args, ids...), rowids...), whole...)
		// SQLite picks the order, so that it can look the files up by rowid.
		join = "JOIN"
	}

	q := `WITH t AS MATERIALIZED (SELECT id, seq, operation, state, started_ms, ended_ms, destination,
		sources AS sources_json, error, args, request, is_dry_run, origin_kind, origin_id, origin_name,
		json_array_length(sources) AS sources,
		COALESCE(json_extract(sources, '$[0]'), '') AS source,
		CASE WHEN json_valid(final_stats) THEN final_stats ELSE '{}' END AS stats,
		CASE WHEN json_valid(request) THEN json_array_length(request, '$.steps') END AS steps,
		CASE WHEN json_valid(request) THEN json_extract(request, '$.steps[0].op') END AS op0,
		` + actionSQL + ` AS action
		FROM transfers WHERE ended_ms IS NOT NULL` + ofKeys + `)`
	const listed = `f.outcome IN ('transferred', 'failed')`
	ofTransfers := isTransferSQL("t.action")
	if view == ViewOperations {
		return q + ` SELECT ` + strings.Join(op, ", ") + ` FROM t WHERE 1` + otherWhere, args
	}
	// The row for a move's source delete is left out when the file has a row of its own.
	q += `, moved AS MATERIALIZED (SELECT f.transfer_id, f.name FROM t CROSS JOIN transfer_files f
		ON f.transfer_id = t.id AND ` + listed + ` WHERE t.action = 'moved' AND f.what IS NOT 'deleting')`
	// The steps are read only for the columns that need them.
	var steps string
	if columns == nil || slices.Contains(columns, "source") || slices.Contains(columns, "destination") {
		q += `, p AS MATERIALIZED (SELECT t.id AS tid, s.key AS step, json_extract(s.value, '$.op') AS op,
			json_extract(s.value, '$.src') AS src, json_extract(s.value, '$.dst') AS dst,
			json_extract(s.value, '$.dstRemote') AS dstRemote
			FROM t, json_each(CASE WHEN json_valid(t.request) THEN t.request ELSE '{}' END, '$.steps') s)`
		steps = ` LEFT JOIN p ON p.tid = t.id AND p.step = COALESCE(f.input, CASE WHEN t.steps = 1 THEN 0 END)`
	}
	q += ` SELECT ` + strings.Join(file, ", ") + ` FROM t ` + join + ` transfer_files f
		ON f.transfer_id = t.id AND ` + listed + steps + ` WHERE ` + ofTransfers + `
		AND NOT (t.action = 'moved' AND f.what IS 'deleting' AND (f.transfer_id, f.name) IN moved)` + fileWhere + `
		UNION ALL SELECT ` + strings.Join(op, ", ") + ` FROM t WHERE (NOT ` + ofTransfers + `
		OR NOT EXISTS (SELECT 1 FROM transfer_files f WHERE f.transfer_id = t.id AND ` + listed + `))` + otherWhere
	return q, args
}

func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?, ", n), ", ") }

type historyKey struct {
	transfer string
	rowid    int64
}

func stateFilter(state State) (string, error) {
	switch state {
	case "":
		return "1", nil
	case StateCompleted, StateFailed:
		return "state = '" + string(state) + "'", nil
	case StateStopped:
		return "state IN ('stopped', 'interrupted')", nil
	}
	return "", fmt.Errorf("%w: %q", ErrNotAnEnd, state)
}

// History returns one page of the ended transfers, or of their files, sorted and filtered over
// all that is kept.
func (s *Service) History(ctx context.Context, q HistoryQuery) (HistoryPage, error) {
	switch q.View {
	case "":
		q.View = ViewFiles
	case ViewFiles, ViewOperations:
	default:
		return HistoryPage{}, fmt.Errorf("unknown view %q", q.View)
	}
	if q.Sort == "" {
		q.Sort, q.Desc = "finished", true
	}
	key, ok := sortKeys[q.Sort]
	if !ok {
		return HistoryPage{}, fmt.Errorf("unknown sort %q", q.Sort)
	}
	for _, a := range q.Actions {
		if !a.valid() {
			return HistoryPage{}, fmt.Errorf("unknown action %q", a)
		}
	}
	states, err := stateFilter(q.State)
	if err != nil {
		return HistoryPage{}, err
	}
	if q.Limit <= 0 || q.Limit > maxPage {
		q.Limit = maxPage
	}
	q.Offset = max(q.Offset, 0)
	dir := " ASC"
	if q.Desc {
		dir = " DESC"
	}
	order := key.expr + dir + ", ended" + dir + ", tid" + dir + ", rid" + dir
	if key.missing != "" {
		order = key.missing + ", " + order
	}

	page := HistoryPage{Items: []HistoryItem{}, Counts: map[Action]int{}, Failed: map[Action]int{}}
	wanted := func(a Action) bool { return len(q.Actions) == 0 || slices.Contains(q.Actions, a) }
	count := func(a Action, state State, n int) {
		page.Counts[a] += n
		if state == StateFailed {
			page.Failed[a] += n
		}
		if wanted(a) {
			page.Total += n
		}
	}
	if needle := strings.ToLower(strings.TrimSpace(q.Search)); needle != "" {
		src, args := historySource(q.View, nil, nil)
		err = s.db.Read(ctx, func(tx *sql.Tx) error {
			return eachItem(ctx, tx, `SELECT * FROM (`+src+`) WHERE `+states+` ORDER BY `+order, args,
				func(it HistoryItem) {
					if !it.matches(needle) {
						return
					}
					count(it.Action, it.State, 1)
					if wanted(it.Action) && page.Total > q.Offset && len(page.Items) < q.Limit {
						page.Items = append(page.Items, it)
					}
				})
		})
		if err != nil {
			return HistoryPage{}, err
		}
		return page, nil
	}

	// Each of the two reads every row, so they run side by side.
	counted := make(chan error, 1)
	go func() {
		counted <- s.db.Read(ctx, func(tx *sql.Tx) error {
			src, args := historySource(q.View, []string{"action", "state"}, nil)
			rows, err := tx.QueryContext(ctx, `SELECT action, state, COUNT(*) FROM (`+src+`) WHERE `+states+
				` GROUP BY action, state`, args...)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var (
					a     Action
					state State
					n     int
				)
				if err := rows.Scan(&a, &state, &n); err != nil {
					return err
				}
				count(a, state, n)
			}
			return rows.Err()
		})
	}()
	var items []HistoryItem
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		// First only what the order needs, then the whole of the rows on the page.
		src, args := historySource(q.View, []string{"tid", "rid", "action", "state", "ended", key.column}, nil)
		where := states
		if len(q.Actions) > 0 {
			where += " AND action IN (" + marks(len(q.Actions)) + ")"
			for _, a := range q.Actions {
				args = append(args, a)
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT tid, rid FROM (`+src+`) WHERE `+where+
			` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(args, q.Limit, q.Offset)...)
		if err != nil {
			return err
		}
		keys, err := db.Collect(rows, func(r db.Scanner) (historyKey, error) {
			var k historyKey
			err := r.Scan(&k.transfer, &k.rowid)
			return k, err
		})
		if err != nil || len(keys) == 0 {
			return err
		}
		src, args = historySource(q.View, nil, keys)
		return eachItem(ctx, tx, `SELECT * FROM (`+src+`) ORDER BY `+order, args,
			func(it HistoryItem) { items = append(items, it) })
	})
	if err := errors.Join(<-counted, err); err != nil {
		return HistoryPage{}, err
	}
	page.Items = append(page.Items, items...)
	return page, nil
}

// eachItem runs a query that selects all of historyColumns.
func eachItem(ctx context.Context, tx *sql.Tx, query string, args []any, fn func(HistoryItem)) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			it             HistoryItem
			rowid          int64
			size, duration sql.NullInt64
		)
		if err := rows.Scan(&it.Transfer, &rowid, &it.Seq, &it.operation, &it.Action, &it.State, &it.Name,
			&it.Source, &it.Destination, &it.Folder, &it.Files, &it.Sources, &size, &duration, &it.Error,
			&it.EndedAt, &it.Origin.Kind, &it.Origin.ID, &it.Origin.Name, &it.DryRun); err != nil {
			return err
		}
		it.Key = it.Transfer
		if rowid != 0 {
			it.Key += ":" + strconv.FormatInt(rowid, 10)
		}
		if size.Valid {
			it.Size = &size.Int64
		}
		if duration.Valid {
			it.DurationMs = &duration.Int64
		}
		fn(it)
	}
	return rows.Err()
}

// matches reports whether the lowered needle is found in the row, as Matches does for a transfer.
func (it HistoryItem) matches(needle string) bool {
	name := operationName(it.operation)
	texts := []string{"#" + strconv.FormatInt(it.Seq, 10), string(it.operation), name.String(), name.Local(),
		it.Name, it.Source, it.Destination, it.Error, i18n.Saved(it.Error).Local(), it.Origin.Name}
	return slices.ContainsFunc(texts, func(text string) bool {
		return strings.Contains(strings.ToLower(text), needle)
	})
}
