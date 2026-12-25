/**
 * The folders that are expanded in place, and their listings. A folder is listed only while its
 * row is in the tree (`sync`), at most `EXPAND_PARALLEL` at a time.
 */
import type { Browse } from '../../../lib/core/types'
import { currentHost, type Host } from '../../../lib/paths'
import { isInside } from './drops'
import { listedFolders, measured } from './folderSizes'
import { JobRunner } from './jobs'
import { LIST_CAP } from './listing'
import { RUNS, type Run } from './streams'

export const EXPAND_PARALLEL = 4
/** Loaded rows per panel. Past this, nothing more is expanded. */
export const TREE_CAP = 100_000

export interface FolderListing {
    phase: 'waiting' | 'running' | 'done' | 'failed'
    /** While a folder is listed again, the rows of its last listing. */
    rows: readonly Browse.Row[]
    capped: boolean
    error: string | undefined
    notFound: boolean
    reconnect: string | undefined
    fetchedAt: number | undefined
    /** The sizes of the folders in it, where they are counted. */
    sizes: ReadonlyMap<string, number> | undefined
}

export type Listings = ReadonlyMap<string, FolderListing>

interface Node {
    view: FolderListing
    /** Whether `view.rows` are a whole listing, which stays until the next one is done. */
    held: boolean
    fileDates: boolean
    stop: (() => void) | null
    queued: boolean
    /** The next run asks rclone to list again, past its cache. */
    fresh: boolean
    /** It changed while it was being listed, so it is listed once more. */
    again: boolean
    stopSizes: (() => void) | null
    /** The listing whose folders have been sized, or are being. */
    sized: string | null
}

const WAITING: FolderListing = {
    phase: 'waiting',
    rows: [],
    capped: false,
    error: undefined,
    notFound: false,
    reconnect: undefined,
    fetchedAt: undefined,
    sizes: undefined,
}

export class ExpansionStore {
    private open = new Set<string>()
    private nodes = new Map<string, Node>()
    private queue: string[] = []
    /** Expanded folders that weren't being listed at a refresh, and are listed afresh next. */
    private stale = new Set<string>()
    private listeners = new Set<() => void>()
    private state: { open: ReadonlySet<string>; listings: Listings } = {
        open: new Set(),
        listings: new Map(),
    }

    /** Set where folders are sized: on this computer, with the setting on. */
    private measure: { hidden: boolean } | null = null

    private readonly run: Run<Browse.Row>
    private readonly sizeRun: Run<Browse.FolderSize>
    private readonly host: Host
    private readonly batchMs: number | undefined

    constructor(
        run: Run<Browse.Row> = RUNS.list as Run<Browse.Row>,
        host: Host = currentHost(),
        batchMs?: number,
        sizeRun: Run<Browse.FolderSize> = RUNS.sizes as Run<Browse.FolderSize>
    ) {
        this.sizeRun = sizeRun
        this.run = run
        this.host = host
        this.batchMs = batchMs
    }

    subscribe = (listener: () => void) => {
        this.listeners.add(listener)
        return () => {
            this.listeners.delete(listener)
        }
    }

    snapshot = () => this.state

    private emit() {
        this.state = {
            open: new Set(this.open),
            listings: new Map([...this.nodes].map(([path, node]) => [path, node.view])),
        }
        for (const listener of this.listeners) listener()
    }

    isOpen(path: string) {
        return this.open.has(path)
    }

    paths(): string[] {
        return [...this.nodes.keys()]
    }

    loaded(): number {
        let rows = 0
        for (const node of this.nodes.values()) rows += node.view.rows.length
        return rows
    }

    /** False when the tree already holds as much as it may. `shown` is the folder's own rows. */
    expand(path: string, shown = 0): boolean {
        if (this.open.has(path)) return true
        if (shown + this.loaded() >= TREE_CAP) return false
        this.open.add(path)
        this.emit()
        return true
    }

    /** Stops listing a folder and everything below it. What was expanded below stays expanded. */
    collapse(path: string) {
        if (!this.open.delete(path)) return
        for (const listed of [...this.nodes.keys()]) {
            if (listed === path || isInside(listed, path, this.host)) this.drop(listed)
        }
        this.pump()
        this.pumpSizes()
        this.emit()
    }

    /** Forgets folders that their parent no longer holds. */
    forget(paths: readonly string[]) {
        let changed = false
        for (const path of paths) {
            if (!this.open.delete(path)) continue
            changed = true
            this.drop(path)
        }
        if (!changed) return
        this.pump()
        this.pumpSizes()
        this.emit()
    }

    /**
     * Lists what has its row in the tree: `reachable` holds the expanded folders in the order of
     * their rows. The listing of any other folder is stopped and dropped.
     */
    sync(
        reachable: readonly string[],
        fileDates: boolean,
        measure: { hidden: boolean } | null = null
    ) {
        const remeasure = measure?.hidden !== this.measure?.hidden || !measure !== !this.measure
        this.measure = measure
        const wanted = new Set(reachable.filter((path) => this.open.has(path)))
        let changed = false
        if (remeasure) {
            for (const node of this.nodes.values()) {
                this.haltSizes(node)
                if (!measure) node.view = { ...node.view, sizes: undefined }
            }
            changed = this.nodes.size > 0
        }
        for (const path of [...this.nodes.keys()]) {
            if (wanted.has(path)) continue
            this.drop(path)
            changed = true
        }
        // In the order in which they were expanded.
        for (const path of this.open) {
            if (!wanted.has(path)) continue
            let node = this.nodes.get(path)
            if (!node) {
                node = {
                    view: WAITING,
                    held: false,
                    fileDates,
                    stop: null,
                    queued: false,
                    fresh: this.stale.delete(path),
                    again: false,
                    stopSizes: null,
                    sized: null,
                }
                this.nodes.set(path, node)
                this.enqueue(path, node)
                changed = true
            } else if (node.fileDates !== fileDates) {
                node.fileDates = fileDates
                this.halt(node)
                this.enqueue(path, node)
                changed = true
            }
        }
        if (!changed) return
        this.pump()
        this.pumpSizes()
        this.emit()
    }

    /** Stops every listing. The folders stay expanded. */
    stopAll() {
        if (this.nodes.size === 0) return
        for (const path of [...this.nodes.keys()]) this.drop(path)
        this.emit()
    }

    /** Stops every listing, and forgets what was expanded. */
    clear() {
        if (this.open.size === 0 && this.nodes.size === 0) return
        this.open.clear()
        this.stale.clear()
        for (const path of [...this.nodes.keys()]) this.drop(path)
        this.emit()
    }

    /** Lists every expanded folder again, as asked by hand. */
    refresh() {
        for (const path of this.open) if (!this.nodes.has(path)) this.stale.add(path)
        for (const [path, node] of this.nodes) this.restart(path, node)
        this.pump()
        this.emit()
    }

    retry(path: string) {
        const node = this.nodes.get(path)
        if (!node) return
        this.restart(path, node)
        this.pump()
        this.emit()
    }

    /** Lists a folder again because it changed. A running listing finishes first. */
    reask(path: string) {
        const node = this.nodes.get(path)
        if (!node || node.queued) return
        if (node.stop) {
            node.again = true
            return
        }
        this.enqueue(path, node)
        this.pump()
        this.emit()
    }

    private restart(path: string, node: Node) {
        this.halt(node)
        node.fresh = true
        this.enqueue(path, node)
    }

    private enqueue(path: string, node: Node) {
        if (!node.held) node.view = WAITING
        if (node.queued) return
        node.queued = true
        this.queue.push(path)
    }

    private haltSizes(node: Node) {
        node.stopSizes?.()
        node.stopSizes = null
        node.sized = null
    }

    private halt(node: Node) {
        this.haltSizes(node)
        node.stop?.()
        node.stop = null
        node.again = false
    }

    private drop(path: string) {
        const node = this.nodes.get(path)
        if (!node) return
        this.halt(node)
        this.nodes.delete(path)
        this.queue = this.queue.filter((queued) => queued !== path)
    }

    private pump() {
        let running = 0
        for (const node of this.nodes.values()) if (node.stop) running++
        while (running < EXPAND_PARALLEL) {
            const path = this.queue.shift()
            if (path === undefined) return
            const node = this.nodes.get(path)
            if (!node) continue
            node.queued = false
            running++
            this.start(path, node)
        }
    }

    private start(path: string, node: Node) {
        const job = new JobRunner<Browse.Row>(this.run, LIST_CAP, this.batchMs)
        const fresh = node.fresh
        node.fresh = false
        if (!node.held) node.view = { ...WAITING, phase: 'running' }
        const take = () => {
            const state = job.snapshot()
            const { phase } = state
            if (phase === 'running' && (node.held || state.items.length === 0)) return
            if (phase === 'idle') return
            const over = phase !== 'running'
            node.view = {
                phase,
                rows: phase === 'failed' ? [] : state.items,
                sizes: node.view.sizes,
                capped: state.capped,
                error: state.error,
                notFound: state.notFound,
                reconnect: state.reconnect,
                fetchedAt: state.fetchedAt,
            }
            if (over) {
                node.held = phase === 'done'
                off()
                node.stop = null
                if (node.again) {
                    node.again = false
                    this.enqueue(path, node)
                }
                this.pump()
                this.pumpSizes()
            }
            this.emit()
        }
        const off = job.subscribe(take)
        node.stop = () => {
            off()
            job.stop()
        }
        job.start({ path, fileDates: node.fileDates }, fresh)
    }

    /** Sizes the folders of one listing at a time, once the listing is whole. */
    private pumpSizes() {
        if (!this.measure) return
        const nodes = [...this.nodes]
        if (nodes.some(([, node]) => node.stopSizes)) return
        for (const [path, node] of nodes) {
            const { phase, rows, fetchedAt } = node.view
            if (phase !== 'done' || node.stop || node.queued) continue
            const asked = listedFolders(
                { phase, items: rows as Browse.Row[], fetchedAt },
                path,
                this.measure.hidden
            )
            if (!asked) continue
            const sized = JSON.stringify([asked.fetchedAt, asked.paths])
            if (node.sized === sized) continue
            node.sized = sized
            this.size(node, asked)
            return
        }
    }

    private size(node: Node, asked: { paths: string[]; fetchedAt: number }) {
        const job = new JobRunner<Browse.FolderSize>(this.sizeRun, undefined, this.batchMs)
        const take = () => {
            const { phase, items } = job.snapshot()
            if (phase === 'idle' || (phase === 'running' && items.length === 0)) return
            // The last sizes of a folder that isn't counted yet stay until it is.
            const sizes = new Map([...(node.view.sizes ?? []), ...measured(items)])
            node.view = { ...node.view, sizes }
            if (phase !== 'running') {
                off()
                node.stopSizes = null
                this.pumpSizes()
            }
            this.emit()
        }
        const off = job.subscribe(take)
        node.stopSizes = () => {
            off()
            job.stop()
        }
        job.start({ paths: asked.paths, fetchedAt: asked.fetchedAt })
    }
}
