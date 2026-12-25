/**
 * The ended transfers and their files, as the core's History query gives them: sorted and filtered
 * there, and read one page at a time.
 */
import { useEffect, useState, useSyncExternalStore } from 'react'
import { transfers as api } from '../core/api'
import type { Transfers } from '../core/types'
import { onLive, onResync } from '../live'
import {
    currentHost,
    formatRemote,
    type Host,
    localParentDir,
    parsePath,
    remoteParentDir,
} from '../paths'

export const HISTORY_PAGE = 200

/** How long after an end the list is read again, so that a burst of ends reads it once. */
const QUIET = 250

export type HistoryView = 'files' | 'operations'

export type HistoryState = '' | 'completed' | 'failed' | 'stopped'

export const ACTIONS = [
    'copied',
    'moved',
    'synced',
    'downloaded',
    'deleted',
    'renamed',
    'cleaned',
] as const

export type HistoryAction = (typeof ACTIONS)[number]

export const HISTORY_SORTS = [
    'finished',
    'name',
    'size',
    'duration',
    'action',
    'destination',
] as const

export type HistorySort = { key: (typeof HISTORY_SORTS)[number]; desc: boolean }

export const NEWEST_FIRST: HistorySort = { key: 'finished', desc: true }

export type HistoryAsk = {
    view: HistoryView
    /** None keeps them all. */
    actions: readonly HistoryAction[]
    state: HistoryState
    search: string
    sort: HistorySort
}

/** The groups that the filter offers. */
export const ACTION_GROUPS = {
    transfers: ['copied', 'moved', 'synced', 'downloaded'],
    deletions: ['deleted'],
    other: ['renamed', 'cleaned'],
    all: [],
} as const satisfies Record<string, readonly HistoryAction[]>

export function sameActions(a: readonly string[], b: readonly string[]): boolean {
    return a.length === b.length && a.every((action) => b.includes(action))
}

/** The stored filter, which may be from another version. */
export function actionsOf(stored: unknown): HistoryAction[] {
    if (!Array.isArray(stored)) return [...ACTION_GROUPS.transfers]
    const known = ACTIONS.filter((action) => stored.includes(action))
    // A filter of actions that are all unknown would otherwise show everything.
    return stored.length > 0 && known.length === 0 ? [...ACTION_GROUPS.transfers] : known
}

export function sortOf(stored: unknown): HistorySort {
    const sort = stored as Partial<HistorySort> | null | undefined
    const key = HISTORY_SORTS.find((known) => known === sort?.key)
    return key ? { key, desc: sort?.desc === true } : NEWEST_FIRST
}

/** How many rows the given actions have, or all rows for none. */
export function countOf(
    counts: Partial<Record<string, number>>,
    actions: readonly HistoryAction[]
): number {
    const wanted = actions.length > 0 ? actions : ACTIONS
    return wanted.reduce((sum, action) => sum + (counts[action] ?? 0), 0)
}

/**
 * Whether the rows can have a time taken. A file of a transfer has none, so the files view has
 * one only when its filter keeps no action that lists files.
 */
export function hasDurations(view: HistoryView, actions: readonly HistoryAction[]): boolean {
    if (view === 'operations') return true
    const listsFiles: readonly string[] = ACTION_GROUPS.transfers
    return actions.length > 0 && !actions.some((action) => listsFiles.includes(action))
}

export function isDeletion(operation: string): boolean {
    return ['delete', 'purge', 'delete-folder', 'delete-entries'].includes(operation)
}

/**
 * A path without the marks of rclone's names for filesystems: the `{hash}` of a remote with
 * options of its own, and the `:local:` of this computer.
 */
export function plainPath(path: string): string {
    return path.replace(RCLONE_HASH, '$1:').replace(LOCAL_REMOTE, '')
}

const RCLONE_HASH = /^(:?[^:{}/\\]+)\{[A-Za-z0-9_-]+\}:/
const LOCAL_REMOTE = /^:local:/

/** The folder that holds the file or folder at `path`. */
export function folderOf(path: string, host: Host = currentHost()): string {
    const trimmed = path.length > 1 ? path.replace(/\/+$/, '') : path
    const parsed = parsePath(trimmed, host)
    if (parsed.kind === 'remote') {
        return formatRemote(parsed.name + parsed.params, remoteParentDir(parsed.path, host))
    }
    return localParentDir(trimmed, host)
}

export type HistoryFetch = (query: Transfers.HistoryQuery) => Promise<Transfers.HistoryPage>

export type HistorySnapshot = {
    items: Transfers.HistoryItem[]
    total: number
    counts: Partial<Record<string, number>>
    failed: Partial<Record<string, number>>
    /** What `items` answer, which lags behind the question while it is asked. */
    ask: HistoryAsk | null
    loading: boolean
    error: unknown
}

const INITIAL: HistorySnapshot = {
    items: [],
    total: 0,
    counts: {},
    failed: {},
    ask: null,
    loading: false,
    error: null,
}

function unique(items: Transfers.HistoryItem[]): Transfers.HistoryItem[] {
    const seen = new Set<string>()
    return items.filter((item) => !seen.has(item.key) && seen.add(item.key))
}

export class HistoryStore {
    private state = INITIAL
    private readonly watchers = new Set<() => void>()
    private ask: HistoryAsk | null = null
    /** How many rows a refresh reads again: the pages that were loaded. */
    private size: number
    /** Raised by every new question, so that the answers to the old one are dropped. */
    private generation = 0
    private wantsAll = false
    private wantsMore = false
    private running: Promise<void> | null = null

    constructor(
        private readonly fetch: HistoryFetch,
        private readonly limit = HISTORY_PAGE
    ) {
        this.size = limit
    }

    subscribe = (watcher: () => void) => {
        this.watchers.add(watcher)
        return () => {
            this.watchers.delete(watcher)
        }
    }

    snapshot = () => this.state

    setAsk(ask: HistoryAsk) {
        if (JSON.stringify(ask) === JSON.stringify(this.ask)) return this.run()
        this.ask = ask
        this.generation += 1
        this.size = this.limit
        this.wantsAll = true
        this.wantsMore = false
        return this.run()
    }

    /** Reads the loaded pages again. */
    refresh = () => {
        this.wantsAll = this.ask !== null
        return this.run()
    }

    /** Reads the next page. */
    more = () => {
        const { items, total, error, ask } = this.state
        if (error || ask === null || items.length >= total) return this.run()
        this.wantsMore = true
        return this.run()
    }

    private set(next: Partial<HistorySnapshot>) {
        this.state = { ...this.state, ...next }
        for (const watcher of this.watchers) watcher()
    }

    /** Does what is wanted, one read at a time. */
    private run(): Promise<void> {
        if (this.running) return this.running
        if (!this.wantsAll && !this.wantsMore) return Promise.resolve()
        this.running = this.work().finally(() => {
            this.running = null
        })
        return this.running
    }

    private async work() {
        this.set({ loading: true })
        while (this.wantsAll || this.wantsMore) {
            const all = this.wantsAll
            if (all) this.wantsAll = false
            else this.wantsMore = false
            const generation = this.generation
            try {
                await (all ? this.readAll(generation) : this.readMore(generation))
            } catch (error) {
                if (generation === this.generation) this.set({ error, ask: this.ask })
            }
        }
        this.set({ loading: false })
    }

    private page(offset: number) {
        const { sort, actions, state, ...ask } = this.ask as HistoryAsk
        return this.fetch({
            ...ask,
            actions: [...actions] as Transfers.Action[],
            state: state as Transfers.State,
            sort: sort.key,
            desc: sort.desc,
            offset,
            limit: this.limit,
        })
    }

    private async readAll(generation: number) {
        const ask = this.ask
        const rows: Transfers.HistoryItem[] = []
        let page: Transfers.HistoryPage
        do {
            page = await this.page(rows.length)
            if (generation !== this.generation) return
            rows.push(...page.items)
        } while (page.items.length > 0 && rows.length < Math.min(this.size, page.total))
        const { total, counts, failed } = page
        this.set({ items: unique(rows), total, counts, failed, ask, error: null })
    }

    private async readMore(generation: number) {
        const held = this.state.items
        const page = await this.page(held.length)
        if (generation !== this.generation) return
        const items = unique([...held, ...page.items])
        this.size = Math.max(this.size, held.length + this.limit)
        const { total, counts, failed } = page
        this.set({ items, total, counts, failed, error: null })
    }
}

/** The history that answers `ask`, read again when a transfer ends. None is asked while null. */
export function useHistory(ask: HistoryAsk | null) {
    const [store] = useState(() => new HistoryStore((query) => api.History(query)))
    const question = JSON.stringify(ask)
    useEffect(() => {
        const asked = JSON.parse(question) as HistoryAsk | null
        if (asked) store.setAsk(asked)
    }, [store, question])
    useEffect(() => {
        let timer: ReturnType<typeof setTimeout> | null = null
        const later = () => {
            timer ??= setTimeout(() => {
                timer = null
                store.refresh()
            }, QUIET)
        }
        const offs = [
            onLive('transfers.changed', (change) => {
                if (!['queued', 'running'].includes(change.state)) later()
            }),
            onResync(later),
        ]
        return () => {
            if (timer !== null) clearTimeout(timer)
            for (const off of offs) off()
        }
    }, [store])
    const snapshot = useSyncExternalStore(store.subscribe, store.snapshot)
    return { ...snapshot, store }
}
