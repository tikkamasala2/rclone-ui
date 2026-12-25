/** The list of a folder with folders that expand in place: a virtualised treegrid. */
// biome-ignore-all lint/a11y/useSemanticElements: a virtualised treegrid, which a <table> can't be
import { t } from '@lingui/core/macro'
import { defaultRangeExtractor, type Range, useVirtualizer } from '@tanstack/react-virtual'
import {
    type CSSProperties,
    type DragEvent as ReactDragEvent,
    type FocusEvent as ReactFocusEvent,
    type KeyboardEvent as ReactKeyboardEvent,
    type RefObject,
    useCallback,
    useEffect,
    useLayoutEffect,
    useMemo,
    useRef,
    useState,
} from 'react'
import { movedIndex } from '../transfers/selection'
import { ROW_HEIGHT, startDrag } from './FileList'
import { DEEPEST, EntryTreeRow, type RowHandlers, StatusTreeRow } from './TreeRow'
import {
    type EntryRow,
    extendTarget,
    type Renamed,
    renamedRow,
    type TreeRow,
    treeKey,
    typeAhead,
} from './tree'
import type { Entry } from './types'
import { dragStateRef } from './utils'

/** What a panel keeps of its tree while the list shows something else. */
export interface TreeMemory {
    /** The folder that `top` is of. Null takes the folder that is shown first. */
    folder: string | null
    top: number
    /** Whether a row had the focus. */
    focused: boolean
}

const TYPE_RESET = 1000

/** How often, and for how long, a renamed row is looked for. */
const RENAMED_EVERY = 100
const RENAMED_WAIT = 5000
/** How long after its old row went that its parent gets the focus. */
const RENAMED_GONE = 1000

export default function TreeList({
    rows,
    folder,
    sortId,
    memory,
    included,
    partly,
    selectedKeys,
    favoritedKeys,
    allowMultiple,
    foldersOnly,
    draggable,
    onScrollTopChange,
    onExtend,
    onFocusMove,
    dropTarget,
    renamed,
    onRenamedFollowed,
    ...actions
}: {
    rows: readonly TreeRow[]
    folder: string
    /** Changes with the sort, which moves rows that are not to be followed. */
    sortId: string
    memory: RefObject<TreeMemory>
    included: ReadonlyMap<string, string>
    partly: ReadonlySet<string>
    selectedKeys: ReadonlySet<string>
    favoritedKeys: Record<string, boolean>
    allowMultiple: boolean
    foldersOnly: boolean
    draggable: boolean
    onScrollTopChange?: (scrollTop: number) => void
    /** Shift with a movement key: selects from the anchor to `to`. */
    onExtend: (from: Entry, to: Entry) => void
    /** A movement key without Shift, which moves the anchor too. */
    onFocusMove: (to: Entry) => void
    /** The folder row that a drag is over. */
    dropTarget: { key: string; refused: boolean } | null
    /** A row that the focus goes back to, once a rename's dialog and listing are done. */
    renamed: Renamed | null
    onRenamedFollowed: () => void
} & Omit<RowHandlers, 'onDragStart' | 'onDragEnd'>) {
    const scroller = useRef<HTMLDivElement>(null)
    // The focused row's key, with the folder it was focused in: another folder starts at its top.
    const [focus, setFocus] = useState<{ folder: string; key: string | null } | null>(null)
    const focusKey = focus?.folder === folder ? focus.key : null
    const setFocusKey = (key: string | null) => setFocus({ folder, key })
    const [dragKey, setDragKey] = useState<string | null>(null)

    // The deepest level shown, which the rows' indents share the room by.
    const levels = useMemo(
        () => rows.reduce((deepest, row) => Math.max(deepest, Math.min(row.depth, DEEPEST)), 1),
        [rows]
    )
    const indexOfKey = useMemo(() => new Map(rows.map((row, i) => [row.key, i])), [rows])
    // Where the focused row was, for when it is gone.
    const last = useRef<{ folder: string; index: number; parentKey: string | null }>({
        folder,
        index: 0,
        parentKey: null,
    })
    if (last.current.folder !== folder) last.current = { folder, index: 0, parentKey: null }
    let tabIndexAt = focusKey === null ? undefined : indexOfKey.get(focusKey)
    if (tabIndexAt === undefined && focusKey !== null) {
        const parent = last.current.parentKey
        tabIndexAt = parent === null ? undefined : indexOfKey.get(parent)
    }
    tabIndexAt ??= Math.min(last.current.index, rows.length - 1)
    const tabRow = rows[tabIndexAt]
    const dragIndex = dragKey === null ? undefined : indexOfKey.get(dragKey)

    const rangeExtractor = useCallback(
        (range: Range) => {
            const shown = new Set(defaultRangeExtractor(range))
            // The focused row stays, and so does the dragged one, which hears the drag end.
            shown.add(tabIndexAt)
            if (dragIndex !== undefined) shown.add(dragIndex)
            return [...shown].filter((i) => i >= 0 && i < rows.length).sort((a, b) => a - b)
        },
        [tabIndexAt, dragIndex, rows.length]
    )
    const virtualizer = useVirtualizer({
        count: rows.length,
        getScrollElement: () => scroller.current,
        estimateSize: () => ROW_HEIGHT,
        getItemKey: useCallback((i: number) => rows[i].key, [rows]),
        overscan: 8,
        paddingEnd: 2 * ROW_HEIGHT,
        rangeExtractor,
    })

    // The position is restored once the rows are tall enough, unless the user scrolls first.
    const pending = useRef<number | undefined>(undefined)
    const shownFolder = useRef<string | null>(null)
    const anchor = useRef<{ key: string; offset: number } | null>(null)
    const shownSort = useRef(sortId)
    const noteAnchor = useCallback(() => {
        const top = scroller.current?.scrollTop ?? 0
        const i = Math.floor(top / ROW_HEIGHT)
        anchor.current =
            top > 0 && rows[i] ? { key: rows[i].key, offset: top - i * ROW_HEIGHT } : null
    }, [rows])

    const report = useRef(onScrollTopChange)
    useLayoutEffect(() => {
        report.current = onScrollTopChange
    })

    useLayoutEffect(() => {
        const element = scroller.current
        if (!element) return
        if (shownFolder.current !== folder) {
            const first = shownFolder.current === null
            shownFolder.current = folder
            const kept = memory.current
            const wanted = kept.folder === folder || (first && kept.folder === null) ? kept.top : 0
            kept.folder = folder
            kept.top = wanted
            anchor.current = null
            element.scrollTop = 0
            pending.current = wanted || undefined
            // Focus that was in the list, and went with the last folder's rows, comes back.
            if (kept.focused && document.activeElement === document.body) wantsFocus.current = true
        }
        if (pending.current !== undefined) {
            element.scrollTop = pending.current
            if (element.scrollHeight - element.clientHeight >= pending.current) {
                pending.current = undefined
            }
        } else if (shownSort.current !== sortId) {
            noteAnchor()
        } else if (anchor.current) {
            // Rows that arrived above the view leave the first row of the view where it was.
            const i = indexOfKey.get(anchor.current.key)
            if (i !== undefined) element.scrollTop = i * ROW_HEIGHT + anchor.current.offset
            noteAnchor()
        }
        shownSort.current = sortId
    }, [folder, indexOfKey, sortId, memory, noteAnchor])

    const userScrolls = () => {
        pending.current = undefined
    }
    const handleScroll = () => {
        if (pending.current !== undefined) return
        noteAnchor()
        const top = scroller.current?.scrollTop ?? 0
        memory.current.top = top
        report.current?.(top)
    }

    // Gives the focus to the tab stop, once it is rendered.
    const wantsFocus = useRef(false)
    const focused = useRef<Element | null>(null)
    useLayoutEffect(() => {
        const lost =
            focused.current?.isConnected === false && document.activeElement === document.body
        if (!(wantsFocus.current || lost) || !tabRow) return
        const element = [
            ...(scroller.current?.querySelectorAll<HTMLElement>('[data-tree-row]') ?? []),
        ].find((row) => row.dataset.treeRow === tabRow.key)
        if (!element) return
        wantsFocus.current = false
        element.focus({ preventScroll: true })
    })

    const moveTo = (index: number) => {
        const row = rows[index]
        if (!row) return
        wantsFocus.current = true
        last.current = { folder, index, parentKey: row.parentKey }
        setFocusKey(row.key)
        pending.current = undefined
        virtualizer.scrollToIndex(index, { align: 'auto' })
    }

    // The dialog closes and the folder is listed again in their own time, so this looks until
    // the focus is free and the row is there.
    const follow = useRef({ rows, moveTo })
    const followed = useRef(onRenamedFollowed)
    useLayoutEffect(() => {
        follow.current = { rows, moveTo }
        followed.current = onRenamedFollowed
    })
    useEffect(() => {
        if (!renamed) return
        let waited = 0
        let gone = 0
        // Once: a list that is mounted again must not take the focus for an old rename.
        const stop = () => {
            clearInterval(timer)
            followed.current()
        }
        const timer = setInterval(() => {
            const active = document.activeElement
            if (active?.closest('[role="dialog"], [role="alertdialog"]')) return
            const { rows, moveTo } = follow.current
            waited += RENAMED_EVERY
            // The user went somewhere else.
            const at = active?.closest<HTMLElement>('[data-tree-row]')?.dataset.treeRow
            const elsewhere =
                active !== document.body &&
                (at === undefined || (at !== renamed.key && at !== renamed.parentKey))
            if (elsewhere) {
                stop()
                return
            }
            let index = renamedRow(rows, renamed)
            if (index < 0) {
                if (rows.some((row) => row.key === renamed.key)) gone = 0
                else gone += RENAMED_EVERY
                if (gone < RENAMED_GONE && waited < RENAMED_WAIT) return
                index = rows.findIndex((row) => row.key === renamed.parentKey)
            }
            stop()
            if (index >= 0) moveTo(index)
        }, RENAMED_EVERY)
        return () => clearInterval(timer)
    }, [renamed])

    const typed = useRef({ text: '', at: 0 })
    const handleKeyDown = (event: ReactKeyboardEvent) => {
        const target = event.target as Element
        // A button or checkbox inside a row keeps its own Space and Enter.
        const control = target.closest('button, input') !== null
        if (control && (event.key === ' ' || event.key === 'Enter')) return
        if (event.nativeEvent.isComposing) return
        const element = target.closest<HTMLElement>('[data-tree-row]')
        const at = element ? indexOfKey.get(element.dataset.treeRow ?? '') : undefined
        if (at === undefined) return
        const now = event.timeStamp
        const typing = typed.current.text !== '' && now - typed.current.at < TYPE_RESET
        const command = treeKey(event, typing)
        if (!command) return
        event.preventDefault()
        userScrolls()
        const row = rows[at]
        switch (command.kind) {
            case 'move': {
                const page = Math.max(
                    1,
                    Math.floor((scroller.current?.clientHeight ?? 0) / ROW_HEIGHT) - 1
                )
                const extending = command.extend && allowMultiple
                let to = movedIndex(at, rows.length, command.to, page)
                // A selection goes past a status row, and the focus with it.
                if (extending) to = Math.max(0, extendTarget(rows, at, to))
                const next = rows[to]
                if (next?.kind === 'entry') {
                    if (extending) {
                        onExtend(row.kind === 'entry' ? row.entry : next.entry, next.entry)
                    } else {
                        onFocusMove(next.entry)
                    }
                }
                moveTo(to)
                break
            }
            case 'expand':
                if (row.kind !== 'entry' || !row.expandable) return
                if (!row.expanded) actions.onToggle(row)
                else if (rows[at + 1]?.parentKey === row.key) moveTo(at + 1)
                break
            case 'collapse':
                if (row.kind === 'entry' && row.expanded) actions.onToggle(row)
                else if (row.parentKey !== null) moveTo(indexOfKey.get(row.parentKey) ?? at)
                break
            case 'toggle':
                if (row.kind === 'entry' && !isUnpickable(row) && !isDisabledRow(row)) {
                    actions.onToggleSelect(row.entry)
                }
                break
            case 'open':
                if (row.kind === 'status') {
                    if (row.status.kind === 'error') actions.onRetry(row.folder)
                } else if (!isUnpickable(row)) {
                    actions.onOpen(row)
                }
                break
            case 'type': {
                typed.current = {
                    text: typing ? typed.current.text + command.char : command.char,
                    at: now,
                }
                const names = rows.map((r) =>
                    r.kind === 'entry' ? (r.entry.displayName ?? r.entry.name) : ''
                )
                const found = typeAhead(names, at, typed.current.text)
                if (found >= 0) {
                    const next = rows[found]
                    if (next.kind === 'entry') onFocusMove(next.entry)
                    moveTo(found)
                }
                break
            }
            default:
                break
        }
    }

    const handleFocus = (event: ReactFocusEvent) => {
        focused.current = event.target
        memory.current.focused = true
        const key = (event.target as Element).closest<HTMLElement>('[data-tree-row]')?.dataset
            .treeRow
        const index = key === undefined ? undefined : indexOfKey.get(key)
        if (index === undefined) return
        last.current = { folder, index, parentKey: rows[index].parentKey }
        setFocusKey(key ?? null)
    }
    const handleBlur = (event: ReactFocusEvent) => {
        const next = event.relatedTarget as Node | null
        if (next && !event.currentTarget.contains(next)) memory.current.focused = false
    }

    const anySelected = selectedKeys.size > 0
    const isUnpickable = (row: EntryRow) => foldersOnly && !row.entry.isDir
    const isDisabledRow = (row: EntryRow) =>
        !allowMultiple && anySelected && !selectedKeys.has(row.entry.key)

    const handlers: RowHandlers = {
        ...actions,
        onDragStart: (row: EntryRow, event: ReactDragEvent) => {
            if (!draggable) return
            setDragKey(row.key)
            const listed = rows.flatMap((r) => (r.kind === 'entry' ? [r.entry] : []))
            startDrag(event, row.entry, listed, selectedKeys)
        },
        onDragEnd: () => {
            dragStateRef.current = null
            setDragKey(null)
        },
    }

    return (
        <div className="w-full h-full pt-1">
            <div
                ref={scroller}
                role="treegrid"
                aria-label={t`Files`}
                aria-multiselectable={allowMultiple}
                aria-rowcount={rows.length}
                className="w-full h-full overflow-x-hidden overflow-y-auto"
                style={{ '--levels': levels } as CSSProperties}
                onScroll={handleScroll}
                onWheel={userScrolls}
                onTouchStart={userScrolls}
                onPointerDown={userScrolls}
                onKeyDown={handleKeyDown}
                onFocus={handleFocus}
                onBlur={handleBlur}
            >
                <div
                    role="rowgroup"
                    className="relative w-full"
                    style={{ height: virtualizer.getTotalSize() }}
                >
                    {virtualizer.getVirtualItems().map((item) => {
                        const row = rows[item.index]
                        const tabbable = row.key === tabRow?.key
                        const frame = {
                            'data-tree-row': row.key,
                            'aria-rowindex': item.index + 1,
                            'aria-level': row.depth + 1,
                            tabIndex: tabbable ? 0 : -1,
                            style: {
                                position: 'absolute' as const,
                                insetInline: 0,
                                top: 0,
                                height: ROW_HEIGHT,
                                transform: `translateY(${item.start}px)`,
                            },
                        }
                        if (row.kind === 'status') {
                            return (
                                <StatusTreeRow
                                    key={row.key}
                                    row={row}
                                    frame={frame}
                                    tabbable={tabbable}
                                    onRetry={actions.onRetry}
                                />
                            )
                        }
                        return (
                            <EntryTreeRow
                                key={row.key}
                                row={row}
                                frame={{
                                    ...frame,
                                    'aria-posinset': row.posinset,
                                    'aria-setsize': row.setsize,
                                }}
                                tabbable={tabbable}
                                isSelected={selectedKeys.has(row.entry.key)}
                                includedWith={included.get(row.key)}
                                partly={partly.has(row.key)}
                                isFavorited={favoritedKeys[row.entry.key] ?? false}
                                isDisabled={isDisabledRow(row)}
                                folderOnly={isUnpickable(row)}
                                draggable={draggable && !isUnpickable(row)}
                                dropState={
                                    dropTarget?.key === row.key
                                        ? dropTarget.refused
                                            ? 'refuse'
                                            : 'accept'
                                        : undefined
                                }
                                handlers={handlers}
                            />
                        )
                    })}
                </div>
            </div>
        </div>
    )
}
