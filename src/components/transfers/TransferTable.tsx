// A grid of divs: its rows are virtualized and placed absolutely, which a <table> can't do, and
// one row at a time takes the focus.
// biome-ignore-all lint/a11y/useSemanticElements: see above.
// biome-ignore-all lint/a11y/useFocusableInteractive: cells and headers aren't tab stops.

/**
 * A compact, virtualized list of transfers that looks like the file lists: what waits and runs
 * (`view="queue"`), or what has ended (`view="done"`). It calls nothing itself: rows come in as
 * props, and what the user asks for goes out through the callbacks.
 */
import { cn } from '@heroui/react'
import { plural, t } from '@lingui/core/macro'
import { defaultRangeExtractor, type Range, useVirtualizer } from '@tanstack/react-virtual'
import {
    AngleDownSmall as AngleDownSmallIcon,
    AngleRightSmall as AngleRightSmallIcon,
    AngleUpSmall as AngleUpSmallIcon,
    ArchiveBox as ArchiveBoxIcon,
    ArrowDownCircle as ArrowDownCircleIcon,
    ArrowRightSmall as ArrowRightIcon,
    ArrowRotateRight as ArrowRotateRightIcon,
    ArrowsRotate as ArrowsRotateIcon,
    Check as CheckIcon,
    Clock as ClockIcon,
    Plus as CopyIcon,
    DiagramTree as DiagramTreeIcon,
    DownloadBracket as DownloadBracketIcon,
    ExclamationTriangle as ExclamationTriangleIcon,
    Eye as EyeIcon,
    ForwardStep as ForwardStepIcon,
    InfoCircle as InfoCircleIcon,
    LinkSimple as LinkSimpleIcon,
    LockSimple as LockSimpleIcon,
    Pause as PauseIcon,
    Pen as PenIcon,
    PlayCircle as PlayCircleIcon,
    Play as PlayIcon,
    Stop as StopIcon,
    Trash as TrashIcon,
    Xmark as XmarkIcon,
} from '@zappicon/react'
import {
    type ComponentType,
    type CSSProperties,
    type KeyboardEvent,
    type MouseEvent,
    type ReactNode,
    useCallback,
    useEffect,
    useLayoutEffect,
    useMemo,
    useRef,
    useState,
} from 'react'
import { buildReadablePath, formatBytes, formatDate, formatNumber } from '../../../lib/format'
import { baseName } from '../../../lib/paths'
import { ask, platform } from '../../../lib/shell'
import { folderOf } from '../../../lib/transfers/history'
import { clockOf, formatDuration, formatWhen } from '../../pages/History/describe'
import { IconTile } from '../look/IconTile'
import FileContextMenu, { type OpenMenu } from '../navigator/FileContextMenu'
import FileIcon from '../navigator/FileIcon'
import { ROW_HEIGHT } from '../navigator/FileList'
import {
    type Column,
    columnLabel,
    columnsFor,
    gridTemplate,
    nextSort,
    ROOMY_AT,
    type Sort,
    WIDE_AT,
} from './columns'
import {
    barCommands,
    type Chosen,
    type Command,
    commandLabel,
    endsATransfer,
    groupCommandLabel,
    groupMenu,
    has,
    historyMenu,
    hoverCommands,
    isPending,
    itemMenu,
    removeQuestion,
} from './menu'
import {
    type Action,
    distinctFolders,
    endedWord,
    folderHint,
    groupProgress,
    groupTitle,
    type HistoryItem,
    historyLines,
    itemKey,
    itemWord,
    type Line,
    operationWord,
    pauseLimit,
    percentWord,
    type QueueGroup,
    type QueueItem,
    queueLines,
    repeatedNames,
    shareOf,
} from './rows'
import { allOf, clicked, keyCommand, movedIndex, NOTHING, type Selection } from './selection'
import { finishingExplained } from './summary'

export const DATE_HEIGHT = 24

type Common = {
    label: string
    /** The list is near its end, so the next page can be loaded. */
    onEndReached?: () => void
    /** Asked before a removal that can't be undone. */
    confirmRemove?: (count: number) => Promise<boolean>
    className?: string
}

type QueueProps = Common & {
    view: 'queue'
    items: readonly QueueItem[]
    groups: readonly QueueGroup[]
    /** How many items there are, when `items` is only the first pages. */
    total?: number
    /** Every item, loaded or not, once `onSelectingAll(true)` has asked for them. */
    everything?: { refs: readonly Chosen[]; total: number }
    /** The selection reaches beyond the loaded items, or no longer does. */
    onSelectingAll?: (on: boolean) => void
    /** Of an item that isn't loaded, only what `Chosen` has is set. */
    onItemCommand: (command: Command, items: QueueItem[]) => void
    onGroupCommand: (command: Command, group: QueueGroup) => void
    /** Said under "Nothing is waiting": how to start something. */
    emptyHint?: string
}

type DoneProps = Common & {
    view: 'done'
    items: readonly HistoryItem[]
    sort: Sort
    onSort: (sort: Sort) => void
    onItemCommand: (command: Command, items: HistoryItem[]) => void
    /** False when no row can have a time taken. */
    durations?: boolean
    /** Shown under the last row, such as how much is kept. */
    endNote?: ReactNode
}

export type TransferTableProps = QueueProps | DoneProps

type Icon = ComponentType<{ className?: string; variant?: 'filled' | 'regular' }>

/** Outlined, these look like a checkbox or two bars of text. */
const FILLED: ReadonlySet<Command> = new Set<Command>(['pause', 'resume', 'resumeHeld', 'stop'])

const variantOf = (command: Command) => (FILLED.has(command) ? 'filled' : 'regular')

const ICONS: Record<Command, Icon> = {
    startNext: ForwardStepIcon,
    up: AngleUpSmallIcon,
    down: AngleDownSmallIcon,
    bottom: ArrowDownCircleIcon,
    startNow: PlayCircleIcon,
    pause: PauseIcon,
    resume: PlayIcon,
    resumeHeld: PlayIcon,
    show: DiagramTreeIcon,
    copyPath: LinkSimpleIcon,
    details: InfoCircleIcon,
    retry: ArrowRotateRightIcon,
    stop: StopIcon,
    remove: XmarkIcon,
}

const ACTION_ICONS: Record<Action, ComponentType<{ className?: string }>> = {
    copied: CopyIcon,
    moved: ArrowRightIcon,
    synced: ArrowsRotateIcon,
    downloaded: DownloadBracketIcon,
    deleted: TrashIcon,
    renamed: PenIcon,
    cleaned: ArchiveBoxIcon,
}

const ROW_ACTION =
    'flex items-center justify-center w-6 h-6 rounded-md text-default-600 outline-hidden hover:bg-default-200/70 hover:text-foreground focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary'

const UNDER_ACTIONS =
    'transition-opacity duration-100 group-hover:opacity-0 group-has-focus-visible:opacity-0'

const CELL = 'min-w-0 pr-3 text-xs truncate tabular-nums text-default-500'

function heightOf(line: Line): number {
    return line.kind === 'date' || line.kind === 'end' ? DATE_HEIGHT : ROW_HEIGHT
}

function askToRemove(count: number, final: boolean): Promise<boolean> {
    return ask(removeQuestion(count, final), {
        kind: 'warning',
        okLabel: t({ message: 'Remove', context: 'button that removes items from the queue' }),
        destructive: true,
    })
}

export default function TransferTable(props: TransferTableProps) {
    const { view, label, onEndReached, className } = props
    const rootRef = useRef<HTMLDivElement>(null)
    const scrollRef = useRef<HTMLDivElement>(null)
    const [width, setWidth] = useState(0)

    useLayoutEffect(() => {
        const root = rootRef.current
        if (!root) return
        setWidth(root.getBoundingClientRect().width)
        const observer = new ResizeObserver((entries) => {
            for (const entry of entries) setWidth(entry.contentRect.width)
        })
        observer.observe(root)
        return () => observer.disconnect()
    }, [])

    const durations = props.view === 'done' ? props.durations : undefined
    const columns = useMemo(() => columnsFor(view, width, durations), [view, width, durations])
    const grid = { gridTemplateColumns: gridTemplate(columns) } satisfies CSSProperties

    const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(new Set())
    const byDate = props.view === 'done' && props.sort.key === 'finished'
    const complete = props.view === 'done' || props.items.length >= (props.total ?? 0)
    const items = props.items
    const groups = props.view === 'queue' ? props.groups : undefined
    const endNote = props.view === 'done' ? props.endNote : undefined

    // A file in a copied folder always says where it is; others when their name repeats.
    const repeated = useMemo(() => repeatedNames(items), [items])
    const apart = useMemo(
        () => (view === 'done' ? distinctFolders(items as readonly HistoryItem[]) : null),
        [view, items]
    )

    const lines = useMemo<Line[]>(() => {
        if (view === 'queue') {
            return queueLines(items as readonly QueueItem[], groups ?? [], collapsed, complete)
        }
        const list = historyLines(items as readonly HistoryItem[], byDate)
        if (endNote && list.length > 0) list.push({ kind: 'end', key: 'end' })
        return list
    }, [view, items, groups, collapsed, complete, byDate, endNote])

    const starts = useMemo(() => {
        let at = 0
        return lines.map((line) => {
            const start = at
            at += heightOf(line)
            return start
        })
    }, [lines])

    /** The lines that take the focus: every row, but no heading. */
    const stops = useMemo(
        () => lines.flatMap((l) => (l.kind === 'date' || l.kind === 'end' ? [] : [l.key])),
        [lines]
    )
    const itemKeys = useMemo(
        () => lines.flatMap((l) => (l.kind === 'item' || l.kind === 'history' ? [l.key] : [])),
        [lines]
    )
    /** Every loaded item's key, including those under a collapsed header. */
    const loadedKeys = useMemo(
        () =>
            view === 'queue'
                ? (items as readonly QueueItem[]).map(itemKey)
                : (items as readonly HistoryItem[]).map((i) => i.key),
        [view, items]
    )

    const [picked, setPicked] = useState<Selection>(NOTHING)
    // `wide` while the selection reaches beyond the loaded items, and `every` from asking for all
    // of them until they are here. `beyond` counts the ones past what one action takes.
    const [wide, setWide] = useState(false)
    const [every, setEvery] = useState(false)
    const [beyond, setBeyond] = useState(0)
    const everything = props.view === 'queue' && wide ? props.everything : undefined
    const awaiting = wide && !everything
    // An item that left the list is no longer selected.
    const selection = useMemo<Selection>(() => {
        const present = new Set(loadedKeys)
        const all = everything?.refs.map(itemKey) ?? []
        for (const key of all) present.add(key)
        const keys = every && everything ? all : [...picked.keys].filter((key) => present.has(key))
        return { keys: new Set(keys), anchor: picked.anchor }
    }, [picked, loadedKeys, everything, every])

    /** Selects what a click or a key did. Only adding or taking out keeps what isn't loaded. */
    const setSelection = (next: Selection, keep = false) => {
        setPicked(next)
        setEvery(false)
        setBeyond(0)
        if (!keep || next.keys.size === 0) setWide(false)
    }
    const selectAll = () => {
        setPicked(allOf(loadedKeys))
        setEvery(!complete)
        setBeyond(0)
        setWide(!complete)
    }
    // Once, so that what is added later isn't selected too.
    useEffect(() => {
        if (!every || !everything) return
        setPicked(allOf(everything.refs.map(itemKey)))
        setBeyond(everything.total - everything.refs.length)
        setEvery(false)
    }, [every, everything])
    const onSelectingAll = props.view === 'queue' ? props.onSelectingAll : undefined
    const asked = useRef(onSelectingAll)
    useLayoutEffect(() => {
        asked.current = onSelectingAll
    })
    useEffect(() => asked.current?.(wide), [wide])

    const [focus, setFocus] = useState<string | null>(null)
    const wantsFocus = useRef(false)
    const lastIndex = useRef(0)
    let tabStop = focus !== null && stops.includes(focus) ? focus : null
    tabStop ??= stops[Math.min(lastIndex.current, stops.length - 1)] ?? null
    const tabIndexOfLine = tabStop === null ? -1 : lines.findIndex((l) => l.key === tabStop)

    const stuck = useRef(-1)
    const rangeExtractor = useCallback(
        (range: Range) => {
            let date = -1
            for (let i = range.startIndex; i >= 0; i--) {
                if (lines[i]?.kind === 'date') {
                    date = i
                    break
                }
            }
            stuck.current = date
            const shown = new Set(defaultRangeExtractor(range))
            // The row that has the focus, or would take it, stays in the DOM.
            if (date >= 0) shown.add(date)
            if (tabIndexOfLine >= 0) shown.add(tabIndexOfLine)
            return [...shown].sort((a, b) => a - b)
        },
        [lines, tabIndexOfLine]
    )

    const virtualizer = useVirtualizer({
        count: lines.length,
        getScrollElement: () => scrollRef.current,
        estimateSize: (i) => heightOf(lines[i]),
        getItemKey: (i) => lines[i].key,
        rangeExtractor,
        overscan: 8,
        scrollPaddingStart: byDate ? DATE_HEIGHT : 0,
    })

    // The done list keeps what is on screen in place when rows arrive above it.
    const anchor = useRef<{ key: string; offset: number } | null>(null)
    const sortId = props.view === 'done' ? `${props.sort.key} ${props.sort.desc}` : ''
    const shownSort = useRef(sortId)
    const noteAnchor = () => {
        const top = scrollRef.current?.scrollTop ?? 0
        let i = starts.length - 1
        while (i > 0 && starts[i] > top) i--
        while (i < lines.length - 1 && lines[i].kind !== 'history') i++
        anchor.current =
            top > 0 && lines[i]?.kind === 'history'
                ? { key: lines[i].key, offset: top - starts[i] }
                : null
    }
    useLayoutEffect(() => {
        const scroller = scrollRef.current
        if (!scroller || view !== 'done') return
        if (shownSort.current !== sortId) {
            shownSort.current = sortId
            anchor.current = null
            scroller.scrollTop = 0
            return
        }
        const held = anchor.current
        if (!held) return
        const i = lines.findIndex((l) => l.key === held.key)
        if (i >= 0) scroller.scrollTop = starts[i] + held.offset
    }, [view, sortId, lines, starts])

    const virtual = virtualizer.getVirtualItems()
    const lastShown = virtualizer.range?.endIndex ?? 0
    const reached = useRef(onEndReached)
    useLayoutEffect(() => {
        reached.current = onEndReached
    })
    useEffect(() => {
        if (lines.length > 0 && lastShown >= lines.length - 20) reached.current?.()
    }, [lastShown, lines.length])

    // Gives the focus to the tab stop, once it is rendered.
    const rowElement = (key: string) =>
        [...(scrollRef.current?.querySelectorAll<HTMLElement>('[data-line]') ?? [])].find(
            (row) => row.dataset.line === key
        )
    /** What has the focus in the list, and stays set when that leaves the DOM. */
    const focused = useRef<Element | null>(null)
    useLayoutEffect(() => {
        if (focus !== null && stops.includes(focus)) lastIndex.current = stops.indexOf(focus)
        // Only a row or button that was removed gives the focus back to the list. Focus that the
        // user took elsewhere stays there.
        const lost =
            focused.current?.isConnected === false && document.activeElement === document.body
        if (!(wantsFocus.current || lost) || tabStop === null) return
        const row = rowElement(tabStop)
        if (!row) return
        wantsFocus.current = false
        row.focus({ preventScroll: true })
    })

    const moveTo = (key: string) => {
        wantsFocus.current = true
        lastIndex.current = stops.indexOf(key)
        setFocus(key)
        const i = lines.findIndex((l) => l.key === key)
        if (i >= 0) virtualizer.scrollToIndex(i, { align: 'auto' })
    }

    /** In the list's order. An item that isn't loaded has only what `Chosen` has. */
    const itemsOf = (keys: ReadonlySet<string>): QueueItem[] => {
        const loaded = items as readonly QueueItem[]
        if (!everything) return loaded.filter((i) => keys.has(itemKey(i)))
        const byKey = new Map(loaded.map((i) => [itemKey(i), i]))
        return everything.refs
            .filter((ref) => keys.has(itemKey(ref)))
            .map((ref) => byKey.get(itemKey(ref)) ?? (ref as QueueItem))
    }
    const historyOf = (keys: ReadonlySet<string>): HistoryItem[] =>
        (items as readonly HistoryItem[]).filter((i) => keys.has(i.key))

    /** Asks only about a removal that can't be undone. */
    const remove = async (count: number, final: boolean, run: () => void) => {
        if (final && !(await (props.confirmRemove?.(count) ?? askToRemove(count, final)))) return
        run()
        // What an undo puts back isn't selected again.
        setSelection(NOTHING)
    }

    const runItems = (command: Command, keys: ReadonlySet<string>) => {
        if (props.view === 'done') {
            const chosen = historyOf(keys)
            if (chosen.length > 0) props.onItemCommand(command, chosen)
            return
        }
        const chosen = itemsOf(keys)
        if (command === 'remove') {
            const pending = chosen.filter(isPending)
            if (pending.length === 0) return
            const final = endsATransfer(pending, props.groups)
            remove(pending.length, final, () => props.onItemCommand(command, pending))
            return
        }
        // Pause and Resume of a mixed selection each take the items that they apply to.
        const wanted =
            command === 'pause' || command === 'resume'
                ? chosen.filter((i) => i.state === (command === 'pause' ? 'waiting' : 'held'))
                : chosen
        if (wanted.length > 0) props.onItemCommand(command, wanted)
    }

    const runGroup = (command: Command, group: QueueGroup) => {
        if (props.view !== 'queue') return
        if (command === 'remove') {
            // A waiting transfer that is removed is stopped, which nothing undoes.
            remove(group.total - group.done, true, () => props.onGroupCommand(command, group))
        } else {
            props.onGroupCommand(command, group)
        }
    }

    const toggleGroup = (transfer: string, open?: boolean) => {
        setCollapsed((previous) => {
            const next = new Set(previous)
            if (open ?? previous.has(transfer)) next.delete(transfer)
            else next.add(transfer)
            return next
        })
    }

    /** The rows that a command on `key` acts on: the selection when the row is part of it. */
    const targets = (key: string): ReadonlySet<string> =>
        selection.keys.has(key) ? selection.keys : new Set([key])

    const [menu, setMenu] = useState<OpenMenu | null>(null)
    const closeMenu = useCallback(() => {
        setMenu(null)
        // After the menu has put the focus back on its trigger, which is no control.
        setTimeout(() => {
            if (document.activeElement !== document.body) return
            scrollRef.current
                ?.querySelector<HTMLElement>('[data-line][tabindex="0"]')
                ?.focus({ preventScroll: true })
        }, 0)
    }, [])

    const openMenu = (line: Line, x: number, y: number) => {
        let sections: Command[][]
        let title: string
        let run: (command: Command) => void
        if (line.kind === 'group') {
            sections = groupMenu(line.group)
            title = groupTitle(line.group)
            run = (command) => runGroup(command, line.group)
        } else if (line.kind === 'item' || line.kind === 'history') {
            const keys = targets(line.key)
            const count = keys.size
            sections = line.kind === 'item' ? itemMenu(itemsOf(keys)) : historyMenu(historyOf(keys))
            title =
                count > 1
                    ? plural(count, { one: '# selected', other: '# selected' })
                    : line.item.name
            run = (command) => runItems(command, keys)
        } else {
            return
        }
        setMenu({
            x,
            y,
            title,
            sections: sections.map((section) =>
                section.map((command) => ({
                    key: command,
                    label:
                        line.kind === 'group'
                            ? groupCommandLabel(command, line.group)
                            : commandLabel(command),
                    icon: ICONS[command],
                    danger: command === 'remove' || command === 'stop',
                    onPress: () => run(command),
                }))
            ),
        })
    }

    const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
        const row = (event.target as Element).closest<HTMLElement>('[data-line]')
        // A button in a row keeps its own keys.
        if (!row || (event.target !== row && (event.key === ' ' || event.key === 'Enter'))) return
        const line = lines.find((l) => l.key === row.dataset.line)
        const asked = keyCommand(event.nativeEvent, platform() === 'macos')
        if (!line || !asked) return
        // What isn't here yet can't be acted on.
        if (awaiting && asked.kind === 'remove') return
        if (asked.kind === 'clear' && selection.keys.size === 0) return
        event.preventDefault()
        event.stopPropagation()
        const selectable = line.kind === 'item' || line.kind === 'history'
        switch (asked.kind) {
            case 'move': {
                const page = Math.floor((scrollRef.current?.clientHeight ?? 0) / ROW_HEIGHT) - 1
                const at = stops.indexOf(line.key)
                const next =
                    stops[movedIndex(at, stops.length, asked.to, Math.max(1, page))] ?? line.key
                if (asked.extend && itemKeys.includes(next)) {
                    const from =
                        selection.anchor !== null && itemKeys.includes(selection.anchor)
                            ? selection
                            : { keys: selection.keys, anchor: selectable ? line.key : next }
                    setSelection(clicked(from, itemKeys, next, { range: true }))
                }
                moveTo(next)
                break
            }
            case 'toggle':
                if (line.kind === 'group') toggleGroup(line.group.transfer)
                else setSelection(clicked(selection, itemKeys, line.key, { toggle: true }), true)
                break
            case 'open':
                if (line.kind === 'group') toggleGroup(line.group.transfer)
                else runItems('details', new Set([line.key]))
                break
            case 'all':
                // Done rows are selected as far as they are loaded.
                if (view === 'queue') selectAll()
                else setSelection(allOf(itemKeys))
                break
            case 'clear':
                setSelection(NOTHING)
                break
            case 'collapse':
            case 'expand':
                if (line.kind === 'group') {
                    toggleGroup(line.group.transfer, asked.kind === 'expand')
                }
                break
            case 'remove':
                if (line.kind === 'group') {
                    // Never stops a running transfer.
                    if (line.group.queuePosition > 0) runGroup('remove', line.group)
                } else if (view === 'queue') {
                    runItems('remove', targets(line.key))
                }
                break
            default: {
                const box = row.getBoundingClientRect()
                openMenu(line, box.left + 32, box.top + 24)
                break
            }
        }
    }

    const onRowClick = (event: MouseEvent, line: Line) => {
        if ((event.target as Element).closest('button')) return
        const mac = platform() === 'macos'
        // ctrl click is macOS's right click.
        if (mac && event.ctrlKey) return
        lastIndex.current = stops.indexOf(line.key)
        wantsFocus.current = true
        setFocus(line.key)
        if (line.kind !== 'item' && line.kind !== 'history') return
        const toggle = mac ? event.metaKey : event.ctrlKey
        setSelection(
            clicked(selection, itemKeys, line.key, { toggle, range: event.shiftKey }),
            toggle
        )
    }

    const empty = lines.length === 0
    const chosen = view === 'queue' && selection.keys.size > 0 ? itemsOf(selection.keys) : []
    const selected = selection.keys.size
    const selectedWords = () => {
        if (awaiting) return t`Selecting…`
        // One action takes only so many items.
        if (beyond > 0) {
            const some = formatNumber(selected)
            const all = formatNumber(selected + beyond)
            return t`${some} of ${all} selected`
        }
        return plural(selected, { one: '# selected', other: '# selected' })
    }

    return (
        <div
            ref={rootRef}
            className={cn(
                'group/table no-window-drag relative flex flex-col w-full h-full min-h-0 overflow-hidden select-none',
                className
            )}
        >
            <div
                role="grid"
                aria-label={label}
                aria-multiselectable={true}
                aria-rowcount={lines.length + 1}
                className="flex flex-col flex-1 min-h-0"
                onKeyDown={onKeyDown}
                onFocus={(event) => {
                    focused.current = event.target
                    const key = (event.target as Element).closest<HTMLElement>('[data-line]')
                        ?.dataset.line
                    if (key === undefined) return
                    lastIndex.current = stops.indexOf(key)
                    setFocus(key)
                }}
                onBlur={(event) => {
                    if (event.target.isConnected) focused.current = null
                }}
            >
                <div
                    role="row"
                    aria-rowindex={1}
                    data-header={true}
                    // An empty queue has nothing to head.
                    className={cn(
                        'grid items-stretch h-8 px-1.5 border-b shrink-0 border-divider',
                        empty && view === 'queue' && 'hidden'
                    )}
                    style={grid}
                >
                    {columns.map((column) => (
                        <HeaderCell
                            key={column.id}
                            column={column}
                            sort={props.view === 'done' ? props.sort : undefined}
                            onSort={props.view === 'done' ? props.onSort : undefined}
                        />
                    ))}
                </div>

                <div
                    ref={scrollRef}
                    role="rowgroup"
                    className={cn(
                        'flex-1 min-h-0 overflow-x-hidden overflow-y-auto',
                        empty && 'hidden'
                    )}
                    onScroll={view === 'done' ? noteAnchor : undefined}
                >
                    <div
                        role="presentation"
                        className="relative w-full"
                        style={{ height: virtualizer.getTotalSize() }}
                    >
                        {virtual.map((at) => {
                            const line = lines[at.index]
                            const sticky = line.kind === 'date' && at.index === stuck.current
                            const style: CSSProperties = sticky
                                ? { height: at.size }
                                : { height: at.size, transform: `translateY(${at.start}px)` }
                            const place = sticky
                                ? 'sticky top-0 z-20'
                                : 'absolute top-0 left-0 w-full'
                            const common = {
                                role: 'row',
                                'aria-rowindex': at.index + 2,
                                style,
                            }
                            if (line.kind === 'date' || line.kind === 'end') {
                                return (
                                    <div
                                        {...common}
                                        key={line.key}
                                        className={cn(
                                            place,
                                            'flex items-center px-4 text-[11px] truncate',
                                            line.kind === 'date'
                                                ? 'font-semibold text-default-500 bg-content1'
                                                : 'justify-center text-default-400'
                                        )}
                                    >
                                        <div role="gridcell" className="truncate">
                                            {line.kind === 'date' ? line.label : endNote}
                                        </div>
                                    </div>
                                )
                            }
                            const isTabStop = line.key === tabStop
                            return (
                                <div
                                    {...common}
                                    key={line.key}
                                    data-line={line.key}
                                    tabIndex={isTabStop ? 0 : -1}
                                    aria-selected={
                                        line.kind === 'group'
                                            ? undefined
                                            : selection.keys.has(line.key)
                                    }
                                    aria-expanded={
                                        line.kind === 'group' ? !line.collapsed : undefined
                                    }
                                    className={cn(place, 'group/row outline-hidden')}
                                    onClick={(event) => onRowClick(event, line)}
                                    onDoubleClick={(event) => {
                                        if ((event.target as Element).closest('button')) return
                                        if (line.kind === 'group') {
                                            toggleGroup(line.group.transfer)
                                        } else {
                                            runItems('details', new Set([line.key]))
                                        }
                                    }}
                                    onContextMenu={(event) => {
                                        event.preventDefault()
                                        event.stopPropagation()
                                        openMenu(line, event.clientX, event.clientY)
                                    }}
                                >
                                    {line.kind === 'group' ? (
                                        <GroupRow
                                            group={line.group}
                                            collapsed={line.collapsed}
                                            roomy={width >= ROOMY_AT}
                                            tabbable={isTabStop}
                                            onToggle={() => toggleGroup(line.group.transfer)}
                                            onCommand={(command) => runGroup(command, line.group)}
                                        />
                                    ) : line.kind === 'item' ? (
                                        <QueueRow
                                            item={line.item}
                                            hint={
                                                line.item.item.includes('/') ||
                                                repeated.has(line.item.name)
                                                    ? folderHint(line.item)
                                                    : ''
                                            }
                                            columns={columns}
                                            grid={grid}
                                            selected={selection.keys.has(line.key)}
                                            roomy={width >= ROOMY_AT}
                                            tabbable={isTabStop}
                                            onCommand={(command) =>
                                                runItems(command, new Set([line.key]))
                                            }
                                        />
                                    ) : (
                                        <HistoryRow
                                            item={line.item}
                                            hint={
                                                // The paths column says it already.
                                                columns.some((c) => c.id === 'paths')
                                                    ? ''
                                                    : (apart?.get(line.item.source) ?? '')
                                            }
                                            columns={columns}
                                            grid={grid}
                                            selected={selection.keys.has(line.key)}
                                            byDate={byDate}
                                            wide={width >= WIDE_AT}
                                        />
                                    )}
                                </div>
                            )
                        })}
                    </div>
                </div>
            </div>

            {empty && (
                <div className="flex flex-col items-center justify-center flex-1 min-h-0 gap-3 px-8 text-center">
                    <IconTile
                        icon={view === 'queue' ? ClockIcon : CheckIcon}
                        tone="graphite"
                        size="lg"
                    />
                    <p className="text-sm font-semibold">
                        {view === 'queue' ? t`Nothing is waiting` : t`Nothing here yet`}
                    </p>
                    {props.view === 'queue' && props.emptyHint && (
                        <p className="max-w-64 text-xs leading-relaxed text-default-500 text-pretty">
                            {props.emptyHint}
                        </p>
                    )}
                </div>
            )}

            {chosen.length > 0 && (
                <div
                    role="toolbar"
                    aria-label={t`Selected items`}
                    className="flex items-center h-8 gap-1 px-3 text-xs border-t shrink-0 border-divider"
                >
                    <span className="mr-auto font-medium truncate text-primary tabular-nums">
                        {selectedWords()}
                    </span>
                    {(awaiting ? [] : barCommands(chosen)).map((command) => {
                        const Icon = ICONS[command]
                        const name = commandLabel(command)
                        return (
                            <button
                                key={command}
                                type="button"
                                aria-label={name}
                                title={name}
                                className={cn(
                                    'flex items-center h-6 gap-1 px-1.5 rounded-md shrink-0 outline-hidden hover:bg-default-100 focus-visible:ring-2 focus-visible:ring-primary',
                                    command === 'remove' ? 'text-danger' : 'text-default-700'
                                )}
                                onClick={() => runItems(command, selection.keys)}
                            >
                                <Icon className="size-3.5 shrink-0" variant={variantOf(command)} />
                                {width >= 480 && <span>{name}</span>}
                            </button>
                        )
                    })}
                </div>
            )}

            <FileContextMenu menu={menu} onClose={closeMenu} />
        </div>
    )
}

function HeaderCell({
    column,
    sort,
    onSort,
}: {
    column: Column
    sort?: Sort
    onSort?: (sort: Sort) => void
}) {
    const name = columnLabel(column.id)
    const sorted = sort && sort.key === column.sort
    const inner = cn(
        'flex items-center w-full h-full min-w-0 gap-1 text-xs font-medium',
        column.id === 'name' ? 'pl-2.5' : 'pr-3',
        column.end && 'justify-end',
        sorted ? 'text-foreground' : 'text-default-500'
    )
    const Arrow = sort?.desc ? AngleDownSmallIcon : AngleUpSmallIcon
    return (
        <div
            role="columnheader"
            aria-sort={sorted ? (sort.desc ? 'descending' : 'ascending') : undefined}
            className="min-w-0"
        >
            {column.sort && sort && onSort ? (
                <button
                    type="button"
                    className={cn(
                        inner,
                        'rounded-md outline-hidden transition-colors duration-100 hover:text-foreground focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary'
                    )}
                    onClick={() => onSort(nextSort(sort, column.sort as Sort['key']))}
                >
                    <span className="truncate">{name}</span>
                    {sorted && (
                        <Arrow className="size-3.5 shrink-0 text-primary" aria-hidden="true" />
                    )}
                </button>
            ) : (
                <span className={inner}>
                    <span className="truncate">{name}</span>
                </span>
            )}
        </div>
    )
}

/** A file's or folder's icon, with a corner mark for what is done to it. */
function RowIcon({
    name,
    folder,
    mark: Mark,
    markClass,
}: {
    name: string
    folder: boolean
    mark: ComponentType<{ className?: string }>
    markClass?: string
}) {
    return (
        <span aria-hidden={true} className="relative flex shrink-0">
            <FileIcon entry={{ key: name, name, fullPath: name, isDir: folder }} size="md" />
            <span className="absolute -right-1 -bottom-0.5 flex items-center justify-center size-3 rounded-full bg-content1">
                <Mark className={cn('size-2.5 text-default-600', markClass)} />
            </span>
        </span>
    )
}

const rowBox = (selected: boolean) =>
    cn(
        'relative grid items-center w-full h-full rounded-lg group',
        selected
            ? 'bg-default-200/70 dark:bg-white/10 group-focus-within/table:bg-primary/12 dark:group-focus-within/table:bg-primary/25'
            : 'hover:bg-default-100 dark:hover:bg-white/6',
        'group-focus-visible/row:ring-2 group-focus-visible/row:ring-inset group-focus-visible/row:ring-primary'
    )

const shownName = (name: string, folder: boolean) => (folder ? `${name}/` : name)

/** Where a file is, in quieter text after its name. */
function Hint({ children, title }: { children: string; title: string }) {
    if (!children) return null
    return (
        <span
            data-hint={true}
            className="shrink-0 max-w-[45%] truncate text-xs text-default-400"
            title={title}
        >
            {children}
        </span>
    )
}

function QueueRow({
    item,
    hint,
    columns,
    grid,
    selected,
    roomy,
    tabbable,
    onCommand,
}: {
    item: QueueItem
    hint: string
    columns: Column[]
    grid: CSSProperties
    selected: boolean
    roomy: boolean
    tabbable: boolean
    onCommand: (command: Command) => void
}) {
    const name = shownName(item.name, item.folder)
    const running = item.state === 'running'
    const speed =
        running && item.speed && !item.finishingSince ? `${formatBytes(item.speed)}/s` : ''
    const size = item.size >= 0 ? formatBytes(item.size) : ''
    const hover = hoverCommands(item)
    const under = hover.length > 0 && UNDER_ACTIONS
    const share = shareOf(item)
    const open = ['waiting', 'listing', 'running'].includes(item.state)
    // A folder that is being listed can't be moved either, but its files can.
    const locked = !item.movable && open && item.state !== 'listing'
    const why = t`rclone orders these files itself.`
    const wide = columns.some((c) => c.id === 'speed')
    const tip = [[item.source, item.destination].filter(Boolean).join(' → '), size]
        .filter(Boolean)
        .join('\n')

    const cell = (column: Column): ReactNode => {
        switch (column.id) {
            case 'name':
                return (
                    <div
                        role="gridcell"
                        key={column.id}
                        className="flex items-center h-full min-w-0 gap-2.5 pl-2.5 pr-2"
                    >
                        <RowIcon
                            name={item.name}
                            folder={item.folder}
                            mark={item.state === 'held' ? PauseIcon : ACTION_ICONS[item.action]}
                        />
                        <span className="truncate text-[13px] leading-5" title={tip}>
                            {name}
                        </span>
                        <Hint title={tip}>{hint}</Hint>
                        <span className="sr-only">{operationWord(item.action)}</span>
                    </div>
                )
            case 'action':
                return (
                    <div role="gridcell" key={column.id} className={cn(CELL, 'pl-0', under)}>
                        {operationWord(item.action)}
                    </div>
                )
            case 'destination':
                return (
                    <div
                        role="gridcell"
                        key={column.id}
                        className={cn(CELL, under)}
                        title={item.destination}
                    >
                        {item.destination && buildReadablePath(folderOf(item.destination))}
                    </div>
                )
            case 'size':
                return (
                    <div role="gridcell" key={column.id} className={cn(CELL, 'text-right', under)}>
                        {size}
                    </div>
                )
            case 'speed':
                return (
                    <div role="gridcell" key={column.id} className={cn(CELL, 'text-right', under)}>
                        {speed}
                    </div>
                )
            default: {
                // The sidebar at its narrowest has no room for "Couldn't download".
                const word =
                    item.state === 'failed' && !roomy
                        ? t({ message: 'Failed', context: 'state of a queued item' })
                        : itemWord(item)
                return (
                    <div
                        role="gridcell"
                        key={column.id}
                        className={cn(
                            CELL,
                            'flex items-center justify-end gap-1',
                            item.state === 'failed' && 'text-danger-600 dark:text-danger-500',
                            under
                        )}
                        title={
                            locked
                                ? why
                                : running && item.finishingSince
                                  ? finishingExplained()
                                  : itemWord(item)
                        }
                    >
                        {locked && (
                            <>
                                <LockSimpleIcon className="size-3 shrink-0" aria-hidden={true} />
                                <span className="sr-only">{why}</span>
                            </>
                        )}
                        <span className="truncate">
                            {!wide && roomy && speed ? `${word} · ${speed}` : word}
                        </span>
                    </div>
                )
            }
        }
    }

    return (
        <div className="h-full px-1.5 py-px">
            <div className={rowBox(selected)} style={grid}>
                {columns.map(cell)}
                {running && (
                    <div
                        role="presentation"
                        className="absolute bottom-0 h-0.5 overflow-hidden rounded-full inset-x-2.5 bg-default-200/80 dark:bg-white/10"
                    >
                        <div
                            data-progress={percentWord(item) ?? 'unknown'}
                            className={cn(
                                'absolute inset-y-0 left-0 rounded-full bg-primary',
                                share === null
                                    ? 'w-1/3 animate-[tone-progress_1.4s_ease-in-out_infinite] motion-reduce:animate-none'
                                    : 'motion-safe:transition-[width] motion-safe:duration-500'
                            )}
                            style={share === null ? undefined : { width: `${share * 100}%` }}
                        />
                    </div>
                )}
                {hover.length > 0 && (
                    <div
                        role="gridcell"
                        className={cn(
                            'absolute right-0 top-1/2 -translate-y-1/2 flex items-center gap-px p-px rounded-lg',
                            'bg-content1 shadow-[0_0_0_1px_rgb(0_0_0/0.06),0_2px_8px_-2px_rgb(0_0_0/0.16)] dark:bg-zinc-800 dark:shadow-[0_0_0_1px_rgb(255_255_255/0.1),0_2px_8px_-2px_rgb(0_0_0/0.6)]',
                            'opacity-0 pointer-events-none transition-opacity duration-100',
                            'group-hover:opacity-100 group-hover:pointer-events-auto group-has-focus-visible:opacity-100 group-has-focus-visible:pointer-events-auto'
                        )}
                    >
                        {hover.map((command) => (
                            <RowButton
                                key={command}
                                command={command}
                                subject={name}
                                tabbable={tabbable}
                                onPress={() => onCommand(command)}
                            />
                        ))}
                    </div>
                )}
            </div>
        </div>
    )
}

function RowButton({
    command,
    label,
    subject,
    tabbable,
    onPress,
}: {
    command: Command
    /** When the command's own name doesn't say enough. */
    label?: string
    subject: string
    tabbable: boolean
    onPress: () => void
}) {
    const Icon = ICONS[command]
    const action = label ?? commandLabel(command)
    return (
        <button
            type="button"
            tabIndex={tabbable ? 0 : -1}
            aria-label={t({
                message: `${action}: ${subject}`,
                comment: 'A button of a list row, read aloud: "Pause: IMG_01.mov".',
            })}
            title={action}
            className={ROW_ACTION}
            onClick={onPress}
        >
            <Icon className="size-4" variant={variantOf(command)} />
        </button>
    )
}

function GroupRow({
    group,
    collapsed,
    roomy,
    tabbable,
    onToggle,
    onCommand,
}: {
    group: QueueGroup
    collapsed: boolean
    roomy: boolean
    tabbable: boolean
    onToggle: () => void
    onCommand: (command: Command) => void
}) {
    const title = groupTitle(group)
    const destination = group.destination
        ? baseName(group.destination) || group.destination
        : undefined
    const sections = groupMenu(group)
    const commands = (['resume', 'resumeHeld', 'pause', 'stop', 'remove'] as const).filter((c) =>
        has(sections, c)
    )
    const Chevron = collapsed ? AngleRightSmallIcon : AngleDownSmallIcon
    const why = pauseLimit(group)
    return (
        <div
            role="gridcell"
            className="flex items-center h-full gap-1 pl-2 pr-1.5 border-b border-divider bg-default-50/70 dark:bg-white/[0.03] group-focus-visible/row:ring-2 group-focus-visible/row:ring-inset group-focus-visible/row:ring-primary"
        >
            <button
                type="button"
                tabIndex={-1}
                aria-label={collapsed ? t`Expand ${title}` : t`Collapse ${title}`}
                className="flex items-center justify-center rounded-md size-5 shrink-0 text-default-500"
                onClick={onToggle}
            >
                <Chevron className="size-4" />
            </button>
            <span className="min-w-0 text-xs font-semibold truncate" title={group.destination}>
                {title}
                {destination && (
                    <span className="font-normal text-default-500">
                        {' → '}
                        {destination}
                    </span>
                )}
            </span>
            {why && (
                <span className="flex shrink-0 text-default-500" title={why}>
                    <LockSimpleIcon className="size-3" aria-hidden={true} />
                    <span className="sr-only">{why}</span>
                </span>
            )}
            <span
                className="ml-auto text-xs whitespace-nowrap pl-1 text-default-500 tabular-nums"
                title={group.finishingSince ? finishingExplained() : undefined}
            >
                {groupProgress(group, roomy)}
            </span>
            {commands.map((command) => (
                <RowButton
                    key={command}
                    command={command}
                    label={groupCommandLabel(command, group)}
                    subject={title}
                    tabbable={tabbable}
                    onPress={() => onCommand(command)}
                />
            ))}
        </div>
    )
}

/** A run that changed nothing: in words where there is room, else as a mark. */
function DryRunMark({ wide }: { wide: boolean }) {
    const word = t({
        message: 'Dry run',
        comment: 'A transfer that only showed what it would do, without changing files.',
    })
    if (wide) return <span className="text-[11px] shrink-0 text-warning-600">{word}</span>
    return (
        <span className="flex shrink-0 text-warning-600" title={word}>
            <EyeIcon className="size-3.5" aria-hidden={true} />
            <span className="sr-only">{word}</span>
        </span>
    )
}

function HistoryRow({
    item,
    hint,
    columns,
    grid,
    selected,
    byDate,
    wide,
}: {
    item: HistoryItem
    hint: string
    columns: Column[]
    grid: CSSProperties
    selected: boolean
    byDate: boolean
    wide: boolean
}) {
    const failed = item.state === 'failed'
    const cut = item.state === 'stopped' || item.state === 'interrupted'
    const name = shownName(item.name, item.folder)
    const word = endedWord(item.action, item.state)
    const paths = [item.source, item.destination].filter(Boolean).join(' → ')
    // The name column has a file's name, so its paths are the folders. Long ones keep their ends.
    const file = item.key !== item.transfer
    const shortPaths = [item.source, item.destination]
        .filter(Boolean)
        .map((path) => buildReadablePath(file ? folderOf(path) : path))
        .join(' → ')
    const count = item.files
    // rclone's count of deletions has the folders too.
    const files =
        count <= 1
            ? ''
            : item.action === 'deleted'
              ? plural(count, { one: '# item', other: '# items' })
              : plural(count, { one: '# file', other: '# files' })
    const danger = failed && 'text-danger-600 dark:text-danger-500'
    const today = new Date(item.endedAt).toDateString() === new Date().toDateString()
    const size = item.size !== null && item.size >= 0 ? formatBytes(item.size) : ''

    const cell = (column: Column): ReactNode => {
        switch (column.id) {
            case 'name':
                return (
                    <div
                        role="gridcell"
                        key={column.id}
                        className="flex items-center h-full min-w-0 gap-2.5 pl-2.5 pr-2"
                    >
                        <RowIcon
                            name={item.name}
                            folder={item.folder}
                            mark={
                                failed
                                    ? ExclamationTriangleIcon
                                    : cut
                                      ? StopIcon
                                      : ACTION_ICONS[item.action]
                            }
                            markClass={failed ? 'text-danger' : undefined}
                        />
                        <span
                            className={cn('truncate text-[13px] leading-5', danger)}
                            title={[`${word}: ${paths}`, size, files, item.error]
                                .filter(Boolean)
                                .join('\n')}
                        >
                            {name}
                        </span>
                        <Hint title={paths}>{hint}</Hint>
                        {!file && (item.sources ?? 1) > 1 && (
                            <span className="text-xs shrink-0 text-default-500 tabular-nums">
                                +{formatNumber((item.sources ?? 1) - 1)}
                            </span>
                        )}
                        {item.dryRun && <DryRunMark wide={wide} />}
                        {!wide && <span className="sr-only">{word}</span>}
                    </div>
                )
            case 'action':
                return (
                    <div
                        role="gridcell"
                        key={column.id}
                        className={cn(CELL, danger)}
                        title={item.error || word}
                    >
                        {word}
                    </div>
                )
            case 'paths':
                return (
                    <div role="gridcell" key={column.id} className={CELL} title={paths}>
                        {shortPaths}
                    </div>
                )
            case 'size':
                return (
                    <div role="gridcell" key={column.id} className={cn(CELL, 'text-right')}>
                        {size || files || '—'}
                    </div>
                )
            case 'took':
                return (
                    <div role="gridcell" key={column.id} className={cn(CELL, 'text-right')}>
                        {item.durationMs === null ? '—' : formatDuration(item.durationMs)}
                    </div>
                )
            default:
                return (
                    <div
                        role="gridcell"
                        key={column.id}
                        className={cn(CELL, 'text-right')}
                        title={formatDate(item.endedAt)}
                    >
                        {byDate || (!wide && today)
                            ? clockOf(item.endedAt)
                            : wide
                              ? formatWhen(item.endedAt)
                              : formatDate(item.endedAt, {
                                    day: 'numeric',
                                    month: 'short',
                                })}
                    </div>
                )
        }
    }

    return (
        <div className="h-full px-1.5 py-px">
            <div className={rowBox(selected)} style={grid}>
                {columns.map(cell)}
            </div>
        </div>
    )
}
