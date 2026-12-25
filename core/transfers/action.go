package transfers

import (
	"maps"
	"slices"
	"strings"

	"github.com/rclone/rclone-ui/core/operations"
)

// Action is what History says a row did.
type Action string

const (
	ActionCopied     Action = "copied"
	ActionMoved      Action = "moved"
	ActionSynced     Action = "synced"
	ActionDownloaded Action = "downloaded"
	ActionDeleted    Action = "deleted"
	ActionRenamed    Action = "renamed"
	ActionCleaned    Action = "cleaned"
)

// A rename is recorded as a move, so renameSQL tells the two apart.
var operationActions = map[operations.Operation]Action{
	operations.OperationCopy:          ActionCopied,
	operations.OperationMove:          ActionMoved,
	operations.OperationSync:          ActionSynced,
	operations.OperationBisync:        ActionSynced,
	operations.OperationDownload:      ActionDownloaded,
	operations.OperationSave:          ActionDownloaded,
	operations.OperationDelete:        ActionDeleted,
	operations.OperationPurge:         ActionDeleted,
	operations.OperationDeleteFolder:  ActionDeleted,
	operations.OperationDeleteEntries: ActionDeleted,
	operations.OperationRename:        ActionRenamed,
	operations.OperationCleanup:       ActionCleaned,
}

// transferActions are the actions of the group "transfers". History lists their files, and keeps
// them apart from the deletions and the others (retain).
var transferActions = []Action{ActionCopied, ActionMoved, ActionSynced, ActionDownloaded}

func (a Action) valid() bool {
	return slices.Contains(transferActions, a) || a == ActionDeleted || a == ActionRenamed || a == ActionCleaned
}

// renameSQL is true for a row of transfers that is a rename: its form's items have a new name, or
// its plan's steps are renames.
const renameSQL = `(operation = 'move' AND COALESCE(
	CASE WHEN json_valid(args) THEN json_extract(args, '$.items[0].newName') END,
	CASE WHEN json_valid(request) THEN json_extract(request, '$.steps[0].rename') END) IS NOT NULL)`

// actionSQL is the Action of a row of transfers.
var actionSQL = func() string {
	var b strings.Builder
	b.WriteString("CASE WHEN " + renameSQL + " THEN '" + string(ActionRenamed) + "'")
	for _, op := range slices.Sorted(maps.Keys(operationActions)) {
		b.WriteString(" WHEN operation = '" + string(op) + "' THEN '" + string(operationActions[op]) + "'")
	}
	b.WriteString(" ELSE '" + string(ActionCleaned) + "' END")
	return b.String()
}()

// isTransferSQL is true for an action of the group "transfers".
func isTransferSQL(action string) string {
	quoted := make([]string, len(transferActions))
	for i, a := range transferActions {
		quoted[i] = "'" + string(a) + "'"
	}
	return "(" + action + ") IN (" + strings.Join(quoted, ", ") + ")"
}
