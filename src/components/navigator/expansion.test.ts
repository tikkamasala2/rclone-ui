import { expect, test } from 'vitest'
import type { Browse } from '../../../lib/core/types'
import { coreFailure } from '../../../lib/errors.testing'
import { POSIX } from '../../../lib/paths'
import { EXPAND_PARALLEL, ExpansionStore, TREE_CAP } from './expansion'
import type { Run, Sink } from './streams'

const row = (path: string, isDir = false): Browse.Row =>
    ({ path, name: path.split('/').pop(), isDir, size: 0 }) as Browse.Row

function fake() {
    const runs: {
        path: string
        fresh: boolean
        signal: AbortSignal
        sink: Sink<Browse.Row>
        fail: (error: unknown) => void
    }[] = []
    const run: Run<Browse.Row> = (args, fresh, signal, sink) =>
        new Promise<void>((resolve, reject) => {
            signal.addEventListener('abort', () => resolve())
            runs.push({ path: String(args.path), fresh, signal, sink, fail: reject })
        })
    const store = new ExpansionStore(run, POSIX, 0)
    const running = () => runs.filter((r) => !r.signal.aborted).length
    const finish = (path: string, rows: Browse.Row[] = []) => {
        const last = runs.filter((r) => r.path === path).at(-1)
        if (!last) throw new Error(`not listed: ${path}`)
        if (rows.length > 0) last.sink.add(rows)
        last.sink.end({ fetchedAt: 1 })
    }
    const open = (...paths: string[]) => {
        for (const path of paths) store.expand(path)
        store.sync(paths, false)
    }
    return { store, run, runs, running, finish, open }
}

const names = (n: number) => Array.from({ length: n }, (_, i) => `r:a/d${i}`)

test('at most four folders are listed at once, in the order they were expanded', () => {
    const { store, runs, finish, open } = fake()
    open(...names(6))
    expect(runs.map((r) => r.path)).toEqual(names(EXPAND_PARALLEL))
    expect(store.snapshot().listings.get('r:a/d4')?.phase).toBe('waiting')
    expect(store.snapshot().listings.get('r:a/d0')?.phase).toBe('running')
    finish('r:a/d1')
    expect(runs.map((r) => r.path)).toEqual(names(5))
    finish('r:a/d0')
    finish('r:a/d2')
    expect(runs.map((r) => r.path)).toEqual(names(6))
})

test('collapsing stops the folder and what is below it, and starts the next', () => {
    const { store, runs, open } = fake()
    open('r:a/d0', 'r:a/d0/sub', 'r:a/d1', 'r:a/d2', 'r:a/d3', 'r:a/d4')
    store.collapse('r:a/d0')
    expect(runs[0].signal.aborted).toBe(true)
    expect(runs[1].signal.aborted).toBe(true)
    expect(runs.map((r) => r.path).slice(4)).toEqual(['r:a/d3', 'r:a/d4'])
    // What was expanded below is remembered.
    expect(store.isOpen('r:a/d0/sub')).toBe(true)
    expect(store.isOpen('r:a/d0')).toBe(false)
})

test('only a folder with its row in the tree is listed', () => {
    const { store, runs, running } = fake()
    store.expand('r:a/d0')
    store.expand('r:b/d1')
    store.sync(['r:a/d0'], false)
    expect(runs.map((r) => r.path)).toEqual(['r:a/d0'])
    store.sync(['r:b/d1'], false)
    expect(runs[0].signal.aborted).toBe(true)
    expect(running()).toBe(1)
    store.stopAll()
    expect(running()).toBe(0)
    expect(store.isOpen('r:a/d0')).toBe(true)
    store.clear()
    expect(store.isOpen('r:a/d0')).toBe(false)
})

test('listing again keeps the old rows until the new ones are whole', () => {
    const { store, runs, finish, open } = fake()
    open('r:a')
    finish('r:a', [row('r:a/one')])
    store.refresh()
    expect(runs.at(-1)?.fresh).toBe(true)
    runs.at(-1)?.sink.add([row('r:a/two')])
    expect(
        store
            .snapshot()
            .listings.get('r:a')
            ?.rows.map((r) => r.path)
    ).toEqual(['r:a/one'])
    finish('r:a')
    expect(
        store
            .snapshot()
            .listings.get('r:a')
            ?.rows.map((r) => r.path)
    ).toEqual(['r:a/two'])
})

test('a folder that was stopped at a refresh is listed afresh when it comes back', () => {
    const { store, runs, finish, open } = fake()
    open('r:a')
    finish('r:a')
    // The panel's own listing failed, which stops what is expanded, and then was refreshed.
    store.sync([], false)
    store.refresh()
    store.sync(['r:a'], false)
    expect(runs.at(-1)?.fresh).toBe(true)
    finish('r:a')
    store.sync([], false)
    store.sync(['r:a'], false)
    expect(runs.at(-1)?.fresh).toBe(false)
})

test('a change during a listing lists the folder once more', () => {
    const { store, runs, finish, open } = fake()
    open('r:a')
    store.reask('r:a')
    store.reask('r:a')
    expect(runs).toHaveLength(1)
    finish('r:a', [row('r:a/one')])
    expect(runs).toHaveLength(2)
    expect(runs[1].fresh).toBe(false)
    expect(store.snapshot().listings.get('r:a')?.rows).toHaveLength(1)
    finish('r:a')
    expect(runs).toHaveLength(2)
})

test('a failed listing says why, and can be tried again', async () => {
    const { store, runs, finish, open } = fake()
    open('r:a')
    runs[0].fail(coreFailure('not_found', 'directory not found'))
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(store.snapshot().listings.get('r:a')).toMatchObject({
        phase: 'failed',
        notFound: true,
        rows: [],
    })
    store.retry('r:a')
    expect(runs).toHaveLength(2)
    finish('r:a', [row('r:a/one')])
    expect(store.snapshot().listings.get('r:a')?.phase).toBe('done')
})

test('a folder that its parent no longer holds is forgotten', () => {
    const { store, runs, open } = fake()
    open('r:a', 'r:a/b')
    store.forget(['r:a/b'])
    expect(store.isOpen('r:a/b')).toBe(false)
    expect(runs[1].signal.aborted).toBe(true)
})

test('past the cap nothing more is expanded', () => {
    const { store, finish, open } = fake()
    open('r:a')
    finish('r:a', [row('r:a/one')])
    expect(store.expand('r:b', TREE_CAP - 2)).toBe(true)
    expect(store.expand('r:c', TREE_CAP - 1)).toBe(false)
    expect(store.isOpen('r:c')).toBe(false)
})

function sizing() {
    const listing = fake()
    const asked: { paths: string[]; signal: AbortSignal; sink: Sink<Browse.FolderSize> }[] = []
    const sizeRun: Run<Browse.FolderSize> = (args, _fresh, signal, sink) =>
        new Promise<void>((resolve) => {
            signal.addEventListener('abort', () => resolve())
            asked.push({ paths: args.paths as string[], signal, sink })
        })
    const store = new ExpansionStore(listing.run, POSIX, 0, sizeRun)
    const open = (paths: string[], measure: { hidden: boolean } | null) => {
        for (const path of paths) store.expand(path)
        store.sync(paths, false, measure)
    }
    return { ...listing, store, asked, open }
}

test('the folders inside are sized one listing at a time, and collapsing stops it', () => {
    const { store, asked, finish, open } = sizing()
    open(['/a', '/b'], { hidden: false })
    finish('/a', [row('/a/one', true), row('/a/.two', true), row('/a/f')])
    finish('/b', [row('/b/three', true)])
    expect(asked.map((a) => a.paths)).toEqual([['/a/one']])
    asked[0].sink.add([{ path: '/a/one', bytes: 7 } as Browse.FolderSize])
    expect(store.snapshot().listings.get('/a')?.sizes?.get('/a/one')).toBe(7)
    asked[0].sink.end({})
    expect(asked.map((a) => a.paths)).toEqual([['/a/one'], ['/b/three']])
    store.collapse('/b')
    expect(asked[1].signal.aborted).toBe(true)
    expect(asked).toHaveLength(2)
})

test('nothing is sized where folder sizes are off', () => {
    const { store, asked, finish, open } = sizing()
    open(['/a'], null)
    finish('/a', [row('/a/one', true)])
    expect(asked).toHaveLength(0)
    store.sync(['/a'], false, { hidden: false })
    expect(asked).toHaveLength(1)
    store.sync(['/a'], false, null)
    expect(asked[0].signal.aborted).toBe(true)
})
