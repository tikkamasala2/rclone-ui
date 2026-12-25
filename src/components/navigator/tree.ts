/** The rows of folders that expand in place, and where each of them is. */
import { foldCase } from '../../../lib/format'
import { currentHost, type Host, parsePath, separatorOf } from '../../../lib/paths'
import { isInside, landsOnItself, namesOf } from './drops'
import type { Selection } from './selection'
import type { Entry, SelectItem } from './types'
import { placeOf } from './utils'

/**
 * The folder that opening a folder row shows, from the row's full path. A row's place is never
 * made from the panel's folder and the row's name: a nested row isn't in the panel's folder.
 */
export function folderCwd(entry: Pick<Entry, 'fullPath'>, host: Host = currentHost()): string {
    return placeOf(entry.fullPath, host).cwd
}

/**
 * The path of a row from the panel's folder, such as `sub/x.txt`, for a question about a nested
 * row, whose name alone doesn't say which it is. `depth` is 0 for the panel's own rows.
 */
export function relativeName(
    entry: Pick<Entry, 'fullPath'>,
    depth: number,
    host: Host = currentHost()
): string {
    const parsed = parsePath(entry.fullPath, host)
    const path = parsed.kind === 'remote' ? parsed.path : entry.fullPath
    const names = path.split(separatorOf(host)).filter(Boolean)
    return names.slice(-(depth + 1)).join('/')
}

/** What a folder's status row says. */
export type RowStatus =
    | { kind: 'waiting' | 'loading' | 'empty' }
    | { kind: 'error'; message: string }
    | { kind: 'capped'; count: number }

export interface Children {
    /** Sorted. */
    entries: readonly Entry[]
    status: RowStatus | null
}

export type EntryRow = {
    kind: 'entry'
    /** The row's own key. It is the entry's, unless two rows have one path. */
    key: string
    entry: Entry
    /** 0 for the panel's own rows. */
    depth: number
    parentKey: string | null
    posinset: number
    setsize: number
    expandable: boolean
    expanded: boolean
}

export type StatusRow = {
    kind: 'status'
    key: string
    depth: number
    parentKey: string
    /** The folder's full path. */
    folder: string
    status: RowStatus
}

export type TreeRow = EntryRow | StatusRow

const insideOf = new WeakMap<Entry, { folder: string; inside: boolean }>()

/**
 * A folder expands only when its path is below its parent's. A row that would list its parent
 * again (an object store's `a//`) would put each path in the tree twice.
 */
export function expandable(entry: Entry, folder: string, host: Host = currentHost()): boolean {
    if (!entry.isDir) return false
    const known = insideOf.get(entry)
    if (known?.folder === folder) return known.inside
    const inside = isInside(entry.fullPath, folder, host)
    insideOf.set(entry, { folder, inside })
    return inside
}

/** The rows of the tree, top to bottom: the panel's rows, each open folder's below its row. */
export function flatten({
    root,
    folder,
    isOpen,
    childrenOf,
    host = currentHost(),
}: {
    /** The panel's rows, sorted. */
    root: readonly Entry[]
    /** The path of the folder that they are in. */
    folder: string
    isOpen: (path: string) => boolean
    childrenOf: (path: string) => Children | undefined
    host?: Host
}): TreeRow[] {
    const rows: TreeRow[] = []
    const seen = new Set<string>()
    type Level = {
        entries: readonly Entry[]
        at: number
        folder: string
        parentKey: string | null
        status: RowStatus | null
    }
    const levels: Level[] = [{ entries: root, at: 0, folder, parentKey: null, status: null }]
    while (levels.length > 0) {
        const level = levels[levels.length - 1]
        const depth = levels.length - 1
        if (level.at >= level.entries.length) {
            levels.pop()
            if (level.status && level.parentKey !== null) {
                rows.push({
                    kind: 'status',
                    key: `\0status:${level.parentKey}`,
                    depth,
                    parentKey: level.parentKey,
                    folder: level.folder,
                    status: level.status,
                })
            }
            continue
        }
        const index = level.at++
        const entry = level.entries[index]
        const repeated = seen.has(entry.key)
        let key = entry.key
        for (let n = 2; seen.has(key); n++) key = `${entry.key}\0${n}`
        seen.add(key)
        const canExpand = !repeated && expandable(entry, level.folder, host)
        const expanded = canExpand && isOpen(entry.fullPath)
        rows.push({
            kind: 'entry',
            key,
            entry,
            depth,
            parentKey: level.parentKey,
            posinset: index + 1,
            setsize: level.entries.length,
            expandable: canExpand,
            expanded,
        })
        if (expanded) {
            const children = childrenOf(entry.fullPath)
            levels.push({
                entries: children?.entries ?? [],
                at: 0,
                folder: entry.fullPath,
                parentKey: key,
                status: children ? children.status : { kind: 'waiting' },
            })
        }
    }
    return rows
}

const chains = new WeakMap<Entry, string>()

function placeKey(at: string, names: readonly string[]): string {
    return `${at}\u0001${names.join('\u0000')}`
}

/**
 * What the selection does to the rows. `included` maps a row below a selected folder's row to
 * that folder. `partly` holds the unselected folder rows that have something selected inside.
 */
export function marks(
    rows: readonly TreeRow[],
    selected: Selection,
    host: Host = currentHost()
): { included: Map<string, string>; partly: Set<string> } {
    const included = new Map<string, string>()
    const partly = new Set<string>()
    if (selected.size === 0) return { included, partly }

    // The folders above anything that is selected.
    const above = new Set<string>()
    for (const path of selected.keys()) {
        const place = namesOf(path, host)
        if (!place) continue
        for (let n = place.names.length - 1; n >= 0; n--) {
            const key = placeKey(place.at, place.names.slice(0, n))
            // What is above a folder that was noted is noted too.
            if (above.has(key)) break
            above.add(key)
        }
    }

    // By depth, the selected folder that holds the rows below that depth.
    const holders: (string | undefined)[] = []
    for (const row of rows) {
        if (row.kind !== 'entry') continue
        const { entry, depth, key } = row
        const holder = depth > 0 ? holders[depth - 1] : undefined
        if (holder !== undefined) included.set(key, holder)
        holders[depth] = holder ?? (selected.get(entry.key) === 'folder' ? entry.key : undefined)
        if (holder !== undefined || !entry.isDir || selected.has(entry.key)) continue
        let own = chains.get(entry)
        if (own === undefined) {
            const place = namesOf(entry.fullPath, host)
            own = place ? placeKey(place.at, place.names) : ''
            chains.set(entry, own)
        }
        if (above.has(own)) partly.add(key)
    }
    return { included, partly }
}

/**
 * The row that Shift with a movement key selects to, from the row at `from`. It is the row at
 * `to`, unless that is a status row: then the next entry's row in the direction of travel, or
 * when there is none that way, the last one short of `to`. -1 when no row is an entry's.
 */
export function extendTarget(rows: readonly TreeRow[], from: number, to: number): number {
    const step = to < from ? -1 : 1
    for (let i = to; i >= 0 && i < rows.length; i += step) {
        if (rows[i].kind === 'entry') return i
    }
    for (let i = to - step; i >= 0 && i < rows.length; i -= step) {
        if (rows[i].kind === 'entry') return i
    }
    return -1
}

/** The row that had the focus when it was renamed, and the name to find it by afterwards. */
export interface Renamed {
    parentKey: string | null
    /** The row's key before. */
    key: string
    name: string
}

/**
 * Where a renamed row is now: the row of that name beside where it was, which is the row itself
 * when the rename didn't happen. -1 while there is none. This only places the focus: a path is
 * never made from the name.
 */
export function renamedRow(rows: readonly TreeRow[], { parentKey, name }: Renamed): number {
    return rows.findIndex(
        (row) => row.kind === 'entry' && row.parentKey === parentKey && row.entry.name === name
    )
}

/**
 * The row that typing finds: the next whose name starts with what was typed, from the focused
 * one on. One letter typed again and again goes from match to match. -1 when nothing matches.
 */
export function typeAhead(names: readonly string[], from: number, typed: string): number {
    const count = names.length
    const find = (start: number, wanted: string) => {
        for (let i = 0; i < count; i++) {
            const at = (start + i) % count
            if (foldCase(names[at]).startsWith(wanted)) return at
        }
        return -1
    }
    const wanted = foldCase(typed)
    const found = find(Math.max(0, from), wanted)
    const [first, ...rest] = [...wanted]
    if (rest.length === 0 || rest.some((c) => c !== first)) return found
    // The same letter again: the next match, unless a name starts with all of it.
    return found >= 0 ? found : find(from + 1, first)
}

type Keys = Pick<KeyboardEvent, 'key' | 'metaKey' | 'ctrlKey' | 'altKey' | 'shiftKey'>

type Move = 'up' | 'down' | 'pageUp' | 'pageDown' | 'start' | 'end'

export type TreeCommand =
    | { kind: 'move'; to: Move; extend: boolean }
    | { kind: 'expand' | 'collapse' | 'open' | 'toggle' }
    | { kind: 'type'; char: string }

const MOVES: Record<string, Move> = {
    ArrowUp: 'up',
    ArrowDown: 'down',
    PageUp: 'pageUp',
    PageDown: 'pageDown',
    Home: 'start',
    End: 'end',
}

/**
 * What a key pressed on a row of the tree asks for, or null to leave it to the window. The menu
 * key is left to the browser, whose `contextmenu` event opens the menu.
 */
export function treeKey(e: Keys, typing: boolean): TreeCommand | null {
    if (e.metaKey || e.ctrlKey || e.altKey) return null
    if (Object.hasOwn(MOVES, e.key)) return { kind: 'move', to: MOVES[e.key], extend: e.shiftKey }
    const character = [...e.key].length === 1
    if (character && e.key !== ' ') return { kind: 'type', char: e.key }
    if (e.key === ' ' && typing) return { kind: 'type', char: ' ' }
    if (e.shiftKey) return null
    if (e.key === ' ') return { kind: 'toggle' }
    if (e.key === 'Enter') return { kind: 'open' }
    if (e.key === 'ArrowLeft') return { kind: 'collapse' }
    if (e.key === 'ArrowRight') return { kind: 'expand' }
    return null
}

/**
 * What a drag over a row would do: the folder that would take the items, and whether it refuses
 * them. Null for a row that takes no drop of its own, which leaves it to the panel. `items` is
 * null while what is dragged isn't known.
 */
export function rowDrop(
    row: TreeRow,
    items: readonly SelectItem[] | null,
    host: Host = currentHost()
): { destination: string; refused: boolean } | null {
    // Only a folder that is below its parent, which `expandable` says.
    if (row.kind !== 'entry' || !row.expandable) return null
    const destination = row.entry.fullPath
    return { destination, refused: !!items && landsOnItself(items, destination, host) }
}
