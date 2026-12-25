/** One row of the tree. It holds what a row of `FileList` holds: keep the two alike. */
// biome-ignore-all lint/a11y/useSemanticElements: a treegrid's rows and cells, laid out as a grid, not a <table>
// biome-ignore-all lint/a11y/useFocusableInteractive: the row takes the focus, through `frame`, and its cells don't
// biome-ignore-all lint/style/useFilenamingConvention: both kinds of row are here
import { Button, Checkbox, cn } from '@heroui/react'
import { t } from '@lingui/core/macro'
import { Trans } from '@lingui/react/macro'
import {
    AngleRightSmall as AngleRightSmallIcon,
    DownloadBracket as DownloadBracketIcon,
    Pen as PenIcon,
    Share as ShareIcon,
    Star as StarIcon,
    Trash as TrashIcon,
} from '@zappicon/react'
import {
    type CSSProperties,
    type HTMLAttributes,
    type DragEvent as ReactDragEvent,
    useEffect,
    useLayoutEffect,
    useRef,
    useState,
} from 'react'
import { formatBytes, formatNumber } from '../../../lib/format'
import { baseName } from '../../../lib/paths'
import FileIcon from './FileIcon'
import { ROW_ACTION, ROW_GRID, RowName, RowTooltip, UNDER_ACTIONS } from './FileList'
import type { EntryRow, RowStatus, StatusRow } from './tree'
import type { Entry } from './types'
import { formatModTime } from './utils'

export interface RowHandlers {
    onToggle: (row: EntryRow) => void
    /** A click on the row, or Enter: opens a folder, or previews a file. */
    onOpen: (row: EntryRow) => void
    onToggleSelect: (entry: Entry) => void
    onDragStart: (row: EntryRow, event: ReactDragEvent) => void
    onDragEnd: () => void
    /** A drag over a row, out of it, and a drop on it, where rows take drops. */
    onDragOver?: (row: EntryRow, event: ReactDragEvent) => void
    onDragLeave?: (row: EntryRow, event: ReactDragEvent) => void
    onDrop?: (row: EntryRow, event: ReactDragEvent) => void
    onRetry: (folder: string) => void
    onToggleFavorite?: (entry: Entry, isFavorited: boolean) => void
    onDownload?: (entry: Entry) => void
    onShare?: (entry: Entry) => void
    onRename?: (entry: Entry) => void
    onDelete?: (entry: Entry) => void
}

/** The ARIA attributes and focus of a row, which the list gives it. */
export type RowFrame = HTMLAttributes<HTMLDivElement> & { style: CSSProperties }

/** Deeper rows than this are indented no further. */
export const DEEPEST = 8

const level = (depth: number) => ({ '--level': Math.min(depth, DEEPEST) }) as CSSProperties

// The cell that names a row is measured (`cqw`), so that the indent never takes the name's room:
// a tree too deep for its column has all its levels indented less, down to none. The step is set
// on the cell, whose own query is the panel's.
const NAME_CELL = '@container/name min-w-0 [--step:14px] @max-lg:[--step:10px]'

// The base clears the checkbox's hit area, which reaches past its column, so that a press on the
// chevron never picks the row. `--levels` is the deepest level in the list, and `--reserved` what
// the chevron, the icon and a short name take. A narrow cell has no icon, and reserves less.
const INDENT = cn(
    'ps-[calc(0.625rem+var(--level)*min(var(--step),max(0px,(100cqw-var(--reserved))/var(--levels))))]',
    '[--reserved:7.75rem] @max-[10rem]/name:[--reserved:5.625rem]'
)

export function EntryTreeRow({
    row,
    frame,
    tabbable,
    isSelected,
    includedWith,
    partly,
    isFavorited,
    isDisabled,
    folderOnly,
    draggable,
    dropState,
    handlers,
}: {
    row: EntryRow
    frame: RowFrame
    /** Whether the controls inside the row take the Tab key: only the focused row's do. */
    tabbable: boolean
    isSelected: boolean
    /** The selected folder above that holds this row. */
    includedWith: string | undefined
    partly: boolean
    isFavorited: boolean
    isDisabled: boolean
    folderOnly: boolean
    draggable: boolean
    /** Whether a drag is over this folder, and whether it would take it. */
    dropState: 'accept' | 'refuse' | undefined
    handlers: RowHandlers
}) {
    const { entry, depth, expandable, expanded } = row
    // HeroUI's checkbox takes no tab index, so its input is given one here.
    const picker = useRef<HTMLDivElement>(null)
    useLayoutEffect(() => {
        const input = picker.current?.querySelector('input')
        if (input) input.tabIndex = tabbable ? 0 : -1
    })
    const label = entry.displayName ?? entry.name
    const out = !tabbable
    const holder = includedWith ? baseName(includedWith) || includedWith : undefined
    // What a file that can't be picked offers nothing for.
    const acts = !folderOnly
    const canFavorite = entry.isDir && !!handlers.onToggleFavorite
    const canDownload = !!handlers.onDownload && acts
    const canShare = !!handlers.onShare && acts
    const canRename = !!handlers.onRename && acts
    const canDelete = !!handlers.onDelete && acts
    const hasActions = canFavorite || canDownload || canShare || canRename || canDelete
    const size = typeof entry.size === 'number' && entry.size >= 0 ? formatBytes(entry.size) : '—'
    const modified = formatModTime(entry.modTime)

    return (
        <div
            {...frame}
            role="row"
            aria-label={holder ? t`${label}, included with ${holder}` : undefined}
            aria-selected={holder ? undefined : isSelected}
            aria-expanded={expandable ? expanded : undefined}
            aria-disabled={folderOnly || undefined}
            className="group/row px-1.5 py-px outline-hidden"
            onClick={(e) => {
                if ((e.target as Element).closest('button, label, input')) return
                if (!folderOnly) handlers.onOpen(row)
            }}
            onDragOver={(e) => handlers.onDragOver?.(row, e)}
            onDragLeave={(e) => handlers.onDragLeave?.(row, e)}
            onDrop={(e) => handlers.onDrop?.(row, e)}
        >
            <RowTooltip folderOnly={folderOnly}>
                <div
                    className={cn(
                        'relative grid items-center w-full h-full rounded-lg group cursor-pointer',
                        ROW_GRID,
                        isSelected
                            ? 'bg-default-200/70 dark:bg-white/10 group-data-[focused=true]/panel:bg-primary/12 dark:group-data-[focused=true]/panel:bg-primary/25'
                            : 'hover:bg-default-100 dark:hover:bg-white/6',
                        folderOnly && 'opacity-disabled cursor-not-allowed',
                        'group-focus-visible/row:ring-2 group-focus-visible/row:ring-inset group-focus-visible/row:ring-primary',
                        dropState === 'accept' && 'ring-2 ring-inset ring-primary bg-primary/5',
                        dropState === 'refuse' && 'ring-2 ring-inset ring-danger/60 bg-danger/5'
                    )}
                    data-row-key={row.key}
                    draggable={draggable}
                    onDragStart={(e) => handlers.onDragStart(row, e)}
                    onDragEnd={handlers.onDragEnd}
                >
                    <div
                        ref={picker}
                        role="gridcell"
                        className="flex items-center justify-end cursor-default"
                        onPointerDown={(e) => e.stopPropagation()}
                        onClick={(e) => e.stopPropagation()}
                    >
                        <Checkbox
                            size="sm"
                            isSelected={isSelected || !!holder}
                            isIndeterminate={partly}
                            isDisabled={isDisabled || folderOnly}
                            onValueChange={() => handlers.onToggleSelect(entry)}
                            aria-label={
                                holder ? t`${label}, included with ${holder}` : t`Select ${label}`
                            }
                            classNames={{ base: holder && 'opacity-50', wrapper: 'me-0' }}
                        />
                    </div>

                    <div role="gridcell" className={cn(NAME_CELL, 'h-full')}>
                        <div
                            className={cn(
                                'flex items-center h-full min-w-0 gap-1 pr-2 @max-[10rem]/name:pr-1',
                                INDENT
                            )}
                            style={level(depth)}
                        >
                            {expandable ? (
                                <button
                                    type="button"
                                    tabIndex={-1}
                                    aria-label={
                                        expanded ? t`Collapse ${label}` : t`Expand ${label}`
                                    }
                                    className="flex items-center justify-center rounded size-4 shrink-0 cursor-pointer text-default-500 hover:text-foreground"
                                    onClick={(e) => {
                                        e.stopPropagation()
                                        handlers.onToggle(row)
                                    }}
                                >
                                    <AngleRightSmallIcon
                                        aria-hidden={true}
                                        className={cn(
                                            'size-3.5 motion-safe:transition-transform',
                                            expanded && 'rotate-90'
                                        )}
                                    />
                                </button>
                            ) : (
                                <span className="size-4 shrink-0" />
                            )}
                            <span className="flex items-center min-w-0 gap-2.5">
                                <span className="contents @max-[10rem]/name:hidden">
                                    <FileIcon entry={entry} size="md" />
                                </span>
                                <RowName
                                    label={label}
                                    title={folderOnly ? undefined : entry.fullPath}
                                />
                                {isFavorited && canFavorite && (
                                    <StarIcon
                                        variant="filled"
                                        aria-hidden={true}
                                        className="size-3 shrink-0 text-warning @max-[14rem]/name:hidden"
                                    />
                                )}
                            </span>
                        </div>
                    </div>

                    <div
                        role="gridcell"
                        aria-label={t`Size: ${size}`}
                        className={cn(
                            'pr-3 text-xs text-right truncate tabular-nums text-default-500',
                            hasActions && UNDER_ACTIONS
                        )}
                    >
                        {size}
                    </div>

                    <div
                        role="gridcell"
                        aria-label={t`Last Modified: ${modified}`}
                        className={cn(
                            'text-xs truncate tabular-nums text-default-500 @max-lg:hidden',
                            hasActions && UNDER_ACTIONS
                        )}
                    >
                        {modified}
                    </div>

                    <div />

                    {hasActions && (
                        <div
                            className={cn(
                                'absolute right-0 top-1/2 -translate-y-1/2 flex items-center gap-px p-px rounded-lg',
                                'bg-content1 shadow-[0_0_0_1px_rgb(0_0_0/0.06),0_2px_8px_-2px_rgb(0_0_0/0.16)] dark:bg-zinc-800 dark:shadow-[0_0_0_1px_rgb(255_255_255/0.1),0_2px_8px_-2px_rgb(0_0_0/0.6)]',
                                'opacity-0 pointer-events-none transition-opacity duration-100',
                                'group-hover:opacity-100 group-hover:pointer-events-auto group-has-focus-visible:opacity-100 group-has-focus-visible:pointer-events-auto'
                            )}
                        >
                            {canFavorite && (
                                <Button
                                    isIconOnly={true}
                                    size="sm"
                                    variant="light"
                                    excludeFromTabOrder={out}
                                    className={cn(ROW_ACTION, isFavorited && 'text-warning')}
                                    aria-label={
                                        isFavorited
                                            ? t`Remove ${label} from favorites`
                                            : t`Add ${label} to favorites`
                                    }
                                    onPress={() => handlers.onToggleFavorite?.(entry, isFavorited)}
                                >
                                    <StarIcon
                                        variant={isFavorited ? 'filled' : 'regular'}
                                        className="size-4"
                                    />
                                </Button>
                            )}
                            {canDownload && (
                                <Button
                                    isIconOnly={true}
                                    size="sm"
                                    variant="light"
                                    excludeFromTabOrder={out}
                                    className={ROW_ACTION}
                                    aria-label={t`Download ${label}`}
                                    onPress={() => handlers.onDownload?.(entry)}
                                >
                                    <DownloadBracketIcon className="size-4" />
                                </Button>
                            )}
                            {canShare && (
                                <Button
                                    isIconOnly={true}
                                    size="sm"
                                    variant="light"
                                    excludeFromTabOrder={out}
                                    className={ROW_ACTION}
                                    aria-label={t`Share ${label}`}
                                    onPress={() => handlers.onShare?.(entry)}
                                >
                                    <ShareIcon className="size-4" />
                                </Button>
                            )}
                            {canRename && (
                                <Button
                                    isIconOnly={true}
                                    size="sm"
                                    variant="light"
                                    excludeFromTabOrder={out}
                                    className={ROW_ACTION}
                                    aria-label={t`Rename ${label}`}
                                    onPress={() => handlers.onRename?.(entry)}
                                >
                                    <PenIcon className="size-4" />
                                </Button>
                            )}
                            {canDelete && (
                                <Button
                                    isIconOnly={true}
                                    size="sm"
                                    variant="light"
                                    color="danger"
                                    excludeFromTabOrder={out}
                                    className={cn(ROW_ACTION, 'text-danger')}
                                    aria-label={t`Delete ${label}`}
                                    onPress={() => handlers.onDelete?.(entry)}
                                >
                                    <TrashIcon className="size-4" />
                                </Button>
                            )}
                        </div>
                    )}
                </div>
            </RowTooltip>
        </div>
    )
}

function statusWords(status: RowStatus, late: boolean): string | false {
    if (status.kind === 'error') return status.message
    if (status.kind === 'capped') {
        const count = formatNumber(status.count)
        return t`Showing the first ${count} entries`
    }
    if (status.kind === 'empty') return t`Empty folder`
    return late && (status.kind === 'waiting' ? t`Waiting…` : t`Loading…`)
}

/** How long a folder is listed before its row says so, as for the panel's own listing. */
const LOADING_DELAY = 200

export function StatusTreeRow({
    row,
    frame,
    tabbable,
    onRetry,
}: {
    row: StatusRow
    frame: RowFrame
    tabbable: boolean
    onRetry: (folder: string) => void
}) {
    const { status, depth } = row
    const busy = status.kind === 'waiting' || status.kind === 'loading'
    const [late, setLate] = useState(false)
    useEffect(() => {
        if (!busy) return
        const timer = setTimeout(() => setLate(true), LOADING_DELAY)
        return () => clearTimeout(timer)
    }, [busy])

    return (
        <div {...frame} role="row" className="group/row px-1.5 py-px outline-hidden">
            <div
                role="gridcell"
                className="flex items-center h-full min-w-0 gap-1 pr-2 rounded-lg group-focus-visible/row:ring-2 group-focus-visible/row:ring-inset group-focus-visible/row:ring-primary"
            >
                {/* Past the checkbox's column, then indented as the folder's rows are. */}
                <span className="w-9 shrink-0" />
                <span className={cn(NAME_CELL, 'flex-1')}>
                    <span
                        className={cn(
                            'flex items-center min-w-0 gap-2 text-xs text-default-500',
                            INDENT
                        )}
                        style={level(depth)}
                    >
                        <span className="size-4 shrink-0" />
                        {busy && late && (
                            <span
                                aria-hidden={true}
                                className="border-2 rounded-full size-3 shrink-0 border-default-300 border-t-default-500 motion-safe:animate-spin"
                            />
                        )}
                        <span
                            className="truncate"
                            title={status.kind === 'error' ? status.message : ''}
                        >
                            {statusWords(status, late)}
                        </span>
                        {status.kind === 'error' && (
                            <Button
                                size="sm"
                                variant="flat"
                                excludeFromTabOrder={!tabbable}
                                className="h-5 min-w-0 px-2 text-xs shrink-0"
                                onPress={() => onRetry(row.folder)}
                            >
                                <Trans>Try again</Trans>
                            </Button>
                        )}
                    </span>
                </span>
            </div>
        </div>
    )
}
