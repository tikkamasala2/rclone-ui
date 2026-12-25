/**
 * What the transfer list shows: its row types, which match the core's pending and history
 * queries, the words for each action and state, and the lines of the list.
 */
import { plural, t } from '@lingui/core/macro'
import { formatNumber } from '../../../lib/format'
import { dayOf } from '../../pages/History/describe'
import { finishingWords } from './summary'

export type Action =
    'copied' | 'moved' | 'synced' | 'downloaded' | 'deleted' | 'renamed' | 'cleaned'

export type ItemState = 'waiting' | 'held' | 'listing' | 'running' | 'done' | 'failed' | 'skipped'

export type EndState = 'completed' | 'failed' | 'stopped' | 'interrupted'

/** One thing a transfer still has to do. `bytes` and `speed` are the live numbers. */
export type QueueItem = {
    transfer: string
    item: string
    seq: number
    action: Action
    name: string
    source: string
    destination: string
    folder: boolean
    /** -1 when unknown. */
    size: number
    state: ItemState
    /** False when rclone, or the plan, decides the order: no pause, move or removal. */
    movable: boolean
    bytes?: number
    speed?: number
    /** Set while its data is all read and it isn't done: since when, in ms. */
    finishingSince?: number
}

export type QueueGroup = {
    transfer: string
    seq: number
    operation: string
    action: Action
    destination: string
    waiting: number
    held: number
    running: number
    done: number
    total: number
    /** Set while folders are still to be listed, so that `total` is still growing. */
    growing?: boolean
    /** The files that a sync still has to copy. */
    filesWaiting?: number
    /** 0 when the transfer is running. */
    queuePosition: number
    wholeHeld: boolean
    /** Whether a pause would keep anything of it from starting. */
    pausable: boolean
    /** Set while all that runs of it is finishing: since when, in ms. */
    finishingSince?: number
    /** A folder runs that no pause can stop. */
    runningFolder: boolean
    restored: boolean
    /** Items of a restored transfer that resuming it leaves paused. */
    ownHeld?: number
}

export type HistoryItem = {
    key: string
    transfer: string
    seq: number
    action: Action
    name: string
    source: string
    destination: string
    folder: boolean
    files: number
    /** How many sources the transfer has. `name` and `source` show the first. */
    sources?: number
    size: number | null
    durationMs: number | null
    state: EndState
    error: string
    endedAt: number
    origin: { kind: string; id?: string; name?: string }
    dryRun: boolean
}

export function itemKey(item: Pick<QueueItem, 'transfer' | 'item'>): string {
    return `${item.transfer}/${item.item}`
}

export const groupKey = (transfer: string) => `g:${transfer}`

/** The operation that does an action: "Copy". */
export function operationWord(action: Action): string {
    switch (action) {
        case 'copied':
            return t({ message: 'Copy', context: 'operation in a transfer list' })
        case 'moved':
            return t({ message: 'Move', context: 'operation in a transfer list' })
        case 'synced':
            return t({ message: 'Sync', context: 'operation in a transfer list' })
        case 'downloaded':
            return t({ message: 'Download', context: 'operation in a transfer list' })
        case 'deleted':
            return t({ message: 'Delete', context: 'operation in a transfer list' })
        case 'renamed':
            return t({ message: 'Rename', context: 'operation in a transfer list' })
        default:
            return t({
                message: 'Cleanup',
                context: 'operation in a transfer list',
                comment: "Emptying a remote's trash.",
            })
    }
}

function doneWord(action: Action): string {
    switch (action) {
        case 'copied':
            return t`Copied`
        case 'moved':
            return t`Moved`
        case 'synced':
            return t`Synced`
        case 'downloaded':
            return t`Downloaded`
        case 'deleted':
            return t`Deleted`
        case 'renamed':
            return t`Renamed`
        default:
            return t`Cleaned up`
    }
}

function failedWord(action: Action): string {
    switch (action) {
        case 'copied':
            return t`Couldn't copy`
        case 'moved':
            return t`Couldn't move`
        case 'synced':
            return t`Couldn't sync`
        case 'downloaded':
            return t`Couldn't download`
        case 'deleted':
            return t`Couldn't delete`
        case 'renamed':
            return t`Couldn't rename`
        default:
            return t`Couldn't clean up`
    }
}

/** How an action ended, as a verb: "Copied", "Couldn't delete", "Stopped". */
export function endedWord(action: Action, state: EndState): string {
    switch (state) {
        case 'completed':
            return doneWord(action)
        case 'failed':
            return failedWord(action)
        case 'stopped':
            return t({ message: 'Stopped', context: 'state of a transfer' })
        default:
            return t({ message: 'Interrupted', context: 'state of a transfer' })
    }
}

/**
 * The folder that a row's file is in, to tell files of one name apart: "Photos", or
 * "Photos/…/day 2" for one further down. It starts at the folder that was copied.
 */
export function folderHint(item: Pick<QueueItem, 'item' | 'source'>): string {
    const slash = item.item.indexOf('/')
    const inside = slash < 0 ? '' : item.item.slice(slash + 1)
    const path = item.source.replace(/\/+$/, '')
    // What is above the file, or above the folder that it is in and its own folders.
    const root =
        inside && path.endsWith(inside)
            ? path.slice(0, -inside.length)
            : path.slice(0, path.lastIndexOf('/') + 1)
    const top = root.replace(/\/+$/, '').split(/[/:]/).filter(Boolean).pop()
    const below = inside.split('/').slice(0, -1)
    return shortened([top, ...below].filter(Boolean) as string[])
}

function shortened(folders: readonly string[]): string {
    if (folders.length > 2) return `${folders[0]}/…/${folders[folders.length - 1]}`
    return folders.join('/')
}

/** The names that more than one of these rows has. */
export function repeatedNames(rows: readonly { name: string }[]): Set<string> {
    const seen = new Set<string>()
    const repeated = new Set<string>()
    for (const { name } of rows) (seen.has(name) ? repeated : seen).add(name)
    return repeated
}

/**
 * For rows whose name repeats, by their source: as few of the folders above each file as tell it
 * apart from the others of its name, "sub", or "folder1/sub" beside another "sub".
 */
export function distinctFolders(
    rows: readonly { name: string; source: string }[]
): Map<string, string> {
    const repeated = repeatedNames(rows)
    const above = new Map<string, Map<string, string[]>>()
    for (const { name, source } of rows) {
        if (!repeated.has(name)) continue
        const folders = source.split(/[/:]/).filter(Boolean).slice(0, -1)
        if (!above.has(name)) above.set(name, new Map())
        above.get(name)?.set(source, folders)
    }
    const hints = new Map<string, string>()
    for (const sources of above.values()) {
        for (const [source, folders] of sources) {
            const others = [...sources.values()].filter((o) => o.join('/') !== folders.join('/'))
            let n = 1
            const tail = (of: readonly string[]) => of.slice(-n).join('/')
            while (n < folders.length && others.some((o) => tail(o) === tail(folders))) n++
            hints.set(source, shortened(folders.slice(-n)))
        }
    }
    return hints
}

export function percentWord(
    item: Pick<QueueItem, 'bytes' | 'size' | 'finishingSince'>
): string | null {
    const share = shareOf(item)
    return share === null ? null : formatNumber(share, { style: 'percent' })
}

/** How much of an item has moved, from 0 to 1, or null when unknown. */
export function shareOf({
    bytes,
    size,
    finishingSince,
}: Pick<QueueItem, 'bytes' | 'size' | 'finishingSince'>): number | null {
    // All bytes are read, which says nothing of how far the rest is.
    if (finishingSince || bytes === undefined || size <= 0) return null
    return Math.min(1, Math.max(0, bytes / size))
}

/** The state of a queue row, in words. A running one shows its percentage when known. */
export function itemWord(item: QueueItem): string {
    switch (item.state) {
        case 'waiting':
            return t({ message: 'Waiting', context: 'state of a queued item' })
        case 'held':
            return t({ message: 'Paused', context: 'state of a queued item' })
        case 'listing':
            return t({
                message: 'Listing',
                context: 'state of a queued item',
                comment: "A folder whose files are being listed before they're copied.",
            })
        case 'running':
            if (item.finishingSince) return finishingWords(item.finishingSince)
            return percentWord(item) ?? t({ message: 'Active', context: 'state of a queued item' })
        case 'done':
            return doneWord(item.action)
        case 'failed':
            return failedWord(item.action)
        default:
            return t({
                message: 'Removed',
                context: 'state of a queued item',
                comment: 'Removed from the queue before it started.',
            })
    }
}

export function groupTitle(group: QueueGroup): string {
    const operation = operationWord(group.action)
    const seq = group.seq
    return t({
        message: `#${seq} ${operation}`,
        comment: 'A transfer, by its number and its operation: "#41 Copy".',
    })
}

/** "8/35", with how many are paused when any are. */
export function groupProgress(group: QueueGroup, roomy: boolean): string {
    // A sync is one item, whose files rclone orders: how many wait says more than "0/1".
    if (group.filesWaiting) {
        const count = formatNumber(group.filesWaiting)
        return t`${count} waiting`
    }
    const more = group.growing ? '+' : ''
    const share = `${formatNumber(group.done)}/${formatNumber(group.total)}${more}`
    const held = group.held
    if (!roomy) return share
    if (group.finishingSince) return `${share} · ${finishingWords(group.finishingSince)}`
    if (held > 0) return `${share} · ${plural(held, { one: '# paused', other: '# paused' })}`
    if (group.queuePosition === 0) return share
    const queued = t({ message: 'Queued', context: 'state of a transfer' })
    return `${share} · ${queued}`
}

/** Why a running transfer can't be paused, or not all of it, or null when there's no reason to say. */
export function pauseLimit(group: QueueGroup): string | null {
    if (group.queuePosition > 0) return null
    if (group.action === 'synced') return t`rclone can't pause it between files.`
    if (!group.runningFolder) return null
    return t`rclone can't pause this folder once it has started. You can stop it.`
}

export type Line =
    | { kind: 'group'; key: string; group: QueueGroup; collapsed: boolean }
    | { kind: 'date'; key: string; label: string }
    | { kind: 'item'; key: string; item: QueueItem }
    | { kind: 'history'; key: string; item: HistoryItem }
    | { kind: 'end'; key: 'end' }

/** Whether a row has its own buttons to pause and order it. */
const isQueued = (item: QueueItem) =>
    item.movable && (item.state === 'waiting' || item.state === 'held')

/**
 * The queue's lines: each transfer's header and then its items, in the order of `groups`. There
 * is no header for a single transfer whose single item still waits: a running one needs the
 * header's Stop. While more items are to be loaded, the
 * headers stop at the last transfer that has one.
 */
export function queueLines(
    items: readonly QueueItem[],
    groups: readonly QueueGroup[],
    collapsed: ReadonlySet<string>,
    complete: boolean
): Line[] {
    const lineOf = (item: QueueItem): Line => ({ kind: 'item', key: itemKey(item), item })
    if (groups.length === 1 && groups[0].total <= 1 && items.length <= 1 && items.every(isQueued)) {
        return items.map(lineOf)
    }
    const of = new Map<string, QueueItem[]>()
    for (const item of items) {
        const list = of.get(item.transfer)
        if (list) list.push(item)
        else of.set(item.transfer, [item])
    }
    let last = groups.length - 1
    if (!complete) {
        while (last >= 0 && !of.has(groups[last].transfer)) last--
    }
    const lines: Line[] = []
    for (const group of groups.slice(0, last + 1)) {
        const closed = collapsed.has(group.transfer)
        lines.push({ kind: 'group', key: groupKey(group.transfer), group, collapsed: closed })
        if (!closed) for (const item of of.get(group.transfer) ?? []) lines.push(lineOf(item))
    }
    return lines
}

/** The done list's lines, with a heading over each day when it is sorted by the finish time. */
export function historyLines(
    items: readonly HistoryItem[],
    byDate: boolean,
    now = Date.now()
): Line[] {
    const lines: Line[] = []
    let day = ''
    for (const item of items) {
        if (byDate) {
            const label = dayOf(item.endedAt, now)
            if (label !== day) {
                day = label
                lines.push({ kind: 'date', key: `d:${label}:${item.key}`, label })
            }
        }
        lines.push({ kind: 'history', key: item.key, item })
    }
    return lines
}
