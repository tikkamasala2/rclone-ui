import { describe, expect, it } from 'vitest'
import type { Transfers } from '../core/types'
import {
    ACTION_GROUPS,
    actionsOf,
    countOf,
    folderOf,
    type HistoryAsk,
    type HistoryFetch,
    HistoryStore,
    hasDurations,
    NEWEST_FIRST,
    plainPath,
    sortOf,
} from './history'

const row = (key: string) => ({ key }) as Transfers.HistoryItem

const ASK: HistoryAsk = {
    view: 'files',
    actions: ACTION_GROUPS.transfers,
    state: '',
    search: '',
    sort: NEWEST_FIRST,
}

/** A core with the given rows, newest first. */
function core(keys: string[]) {
    const asked: Transfers.HistoryQuery[] = []
    const fetch: HistoryFetch = async (query) => {
        asked.push(query)
        return {
            items: keys.slice(query.offset, query.offset + query.limit).map(row),
            total: keys.length,
            counts: { copied: keys.length },
            failed: {},
        } as Transfers.HistoryPage
    }
    return { fetch, asked, keys }
}

const names = (n: number) => Array.from({ length: n }, (_, i) => `${i}`)
const keysOf = (store: HistoryStore) => store.snapshot().items.map((item) => item.key)

describe('HistoryStore', () => {
    it('loads the first page, then appends', async () => {
        const { fetch, asked } = core(names(5))
        const store = new HistoryStore(fetch, 2)
        await store.setAsk(ASK)
        expect(keysOf(store)).toEqual(['0', '1'])
        expect(store.snapshot().total).toBe(5)
        await store.more()
        expect(keysOf(store)).toEqual(['0', '1', '2', '3'])
        expect(asked.map((q) => q.offset)).toEqual([0, 2])
        expect(asked[0]).toMatchObject({ view: 'files', sort: 'finished', desc: true, limit: 2 })
    })

    it('reads the loaded pages again, and drops repeated keys', async () => {
        const server = core(names(5))
        const store = new HistoryStore(server.fetch, 2)
        await store.setAsk(ASK)
        await store.more()
        server.keys.unshift('new')
        await store.refresh()
        expect(keysOf(store)).toEqual(['new', '0', '1', '2'])
        // A row that moved into the next page between two reads is kept once.
        server.keys.unshift('newer')
        await store.more()
        expect(keysOf(store)).toEqual(['new', '0', '1', '2', '3'])
    })

    it('drops the answer to an older question', async () => {
        const answers: ((keys: string[]) => void)[] = []
        const fetch: HistoryFetch = (query) =>
            new Promise((resolve) => {
                answers.push((keys) =>
                    resolve({
                        items: keys.map(row),
                        total: keys.length,
                        counts: {},
                        failed: { [query.sort]: 1 },
                    } as Transfers.HistoryPage)
                )
            })
        const store = new HistoryStore(fetch, 2)
        const done = store.setAsk(ASK)
        store.setAsk({ ...ASK, sort: { key: 'name', desc: false } })
        answers[0](['old'])
        await new Promise((resolve) => setTimeout(resolve))
        expect(keysOf(store)).toEqual([])
        answers[1](['new'])
        await done
        expect(keysOf(store)).toEqual(['new'])
        expect(store.snapshot().ask?.sort.key).toBe('name')
        expect(store.snapshot().failed).toEqual({ name: 1 })
    })

    it('reads again after an end that came during a read', async () => {
        const server = core(names(1))
        const store = new HistoryStore(server.fetch, 2)
        const done = store.setAsk(ASK)
        store.refresh()
        await done
        expect(server.asked).toHaveLength(2)
    })

    it('keeps the error, and asks for no more until a refresh', async () => {
        let fail = false
        const server = core(names(5))
        const store = new HistoryStore(async (query) => {
            if (fail) throw new Error('down')
            return server.fetch(query)
        }, 2)
        await store.setAsk(ASK)
        fail = true
        await store.more()
        expect(store.snapshot().error).toBeInstanceOf(Error)
        fail = false
        await store.more()
        expect(keysOf(store)).toHaveLength(2)
        await store.refresh()
        expect(store.snapshot().error).toBeNull()
    })
})

describe('the stored choices', () => {
    it('start at the transfers, newest first', () => {
        expect(actionsOf(undefined)).toEqual(ACTION_GROUPS.transfers)
        expect(actionsOf(['nope'])).toEqual(ACTION_GROUPS.transfers)
        expect(actionsOf([])).toEqual([])
        expect(actionsOf(['deleted', 'nope'])).toEqual(['deleted'])
        expect(sortOf(undefined)).toEqual(NEWEST_FIRST)
        expect(sortOf({ key: 'nope', desc: true })).toEqual(NEWEST_FIRST)
        expect(sortOf({ key: 'name', desc: false })).toEqual({ key: 'name', desc: false })
    })
})

describe('countOf', () => {
    it('adds the counts of the actions, or of all', () => {
        const counts = { copied: 3, moved: 1, deleted: 5 }
        expect(countOf(counts, ACTION_GROUPS.transfers)).toBe(4)
        expect(countOf(counts, ACTION_GROUPS.all)).toBe(9)
    })
})

describe('hasDurations', () => {
    it('is false while the list has files, which have none', () => {
        expect(hasDurations('files', ACTION_GROUPS.transfers)).toBe(false)
        expect(hasDurations('files', ACTION_GROUPS.all)).toBe(false)
        expect(hasDurations('files', ACTION_GROUPS.deletions)).toBe(true)
        expect(hasDurations('operations', ACTION_GROUPS.transfers)).toBe(true)
    })
})

describe('folderOf', () => {
    const host = { windows: false }
    it('names the folder that holds a path', () => {
        expect(folderOf('gdrive:Photos/2026/a.jpg', host)).toBe('gdrive:Photos/2026')
        expect(folderOf('gdrive:a.jpg', host)).toBe('gdrive:')
        expect(folderOf('/Users/me/Photos/', host)).toBe('/Users/me')
        expect(folderOf('/a.txt', host)).toBe('/')
    })
})

describe('plainPath', () => {
    it('drops the marks of rclone’s own names', () => {
        expect(plainPath(':local{Qmlrs}:/tmp/a')).toBe('/tmp/a')
        expect(plainPath(':local:/tmp/a')).toBe('/tmp/a')
        expect(plainPath('gdrive{aB3_x}:Photos/a{1}.jpg')).toBe('gdrive:Photos/a{1}.jpg')
        expect(plainPath('/tmp/a{b}:c')).toBe('/tmp/a{b}:c')
        expect(plainPath('')).toBe('')
    })
})
