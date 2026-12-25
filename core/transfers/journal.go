package transfers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"sync"

	"github.com/rclone/rclone-ui/core/db"
	"github.com/rclone/rclone-ui/core/operations"
)

// movingPrefix starts the meta keys that say what each file looked like that a transfer set out to
// move. A move that a kill interrupted is proven with it to have happened, and nothing else is
// taken for done. The key is written before the file is touched.
const movingPrefix = "transfers.moving."

type journal struct {
	s  *Service
	id string
	mu sync.Mutex
	// seen has the items by their ids in the board.
	seen map[string]operations.Seen
}

func (s *Service) newJournal(id string, seen map[string]operations.Seen) *journal {
	j := &journal{s: s, id: id, seen: map[string]operations.Seen{}}
	maps.Copy(j.seen, seen)
	return j
}

func (j *journal) Seen(item string) (operations.Seen, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	seen, ok := j.seen[item]
	return seen, ok
}

// Moving writes what was seen. If it can't, the move goes on, and a kill leaves it unproven.
func (j *journal) Moving(item string, seen operations.Seen) {
	j.mu.Lock()
	j.seen[item] = seen
	j.mu.Unlock()
	ctx := context.Background()
	err := j.s.db.Write(ctx, func(tx *sql.Tx) error { return keepMoving(ctx, tx, j.id, item, seen) })
	if err != nil {
		j.s.log.WarnContext(ctx, "noting a file that is being moved", "transfer", j.id, "error", err)
	}
}

// Moved marks an item as moved, at once: the board is written only every few seconds, and a move
// that isn't known to be done runs again. It is one small row, so it costs little beside the move.
func (j *journal) Moved(item string) {
	seen, _ := j.Seen(item)
	seen.Done = true
	j.Moving(item, seen)
}

func keepMoving(ctx context.Context, tx *sql.Tx, id, item string, seen operations.Seen) error {
	var open bool
	err := tx.QueryRowContext(ctx, `SELECT ended_ms IS NULL FROM transfers WHERE id = ?`, id).Scan(&open)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !open {
		return nil
	}
	if err != nil {
		return err
	}
	raw, err := json.Marshal(seen)
	if err != nil {
		return err
	}
	return db.SetMeta(ctx, tx, movingPrefix+id+"."+item, string(raw))
}
