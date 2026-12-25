import { describe, expect, it } from 'vitest'
import type { Transfers } from '../../../lib/core/types'
import type { LiveNumbers } from '../../../lib/transfers'
import { queueWords, totalsOf, withLive } from './summary'

const queue = (over: Partial<Transfers.QueueState>) =>
    ({ paused: false, running: 0, waiting: 0, held: 0, ...over }) as Transfers.QueueState

const item = (over: Partial<Transfers.PendingItem>) =>
    ({
        transfer: 'a',
        item: '0',
        name: 'clip.mov',
        source: 'drive:a/clip.mov',
        folder: false,
        size: -1,
        state: 'running',
        ...over,
    }) as Transfers.PendingItem

const job = (over: object) =>
    ({
        state: 'running',
        bytes: 50,
        totalBytes: 200,
        speed: 10,
        eta: 15,
        sizesKnown: true,
        paused: false,
        transferring: [{ name: 'clip.mov', size: 80, bytes: 20, speed: 4 }],
        ...over,
    }) as unknown as NonNullable<LiveNumbers[string]>

describe('queueWords', () => {
    it('names what is in progress, waiting and paused', () => {
        expect(queueWords(queue({ running: 8, waiting: 27, held: 3 }))).toBe(
            '8 in progress · 27 waiting · 3 paused'
        )
        expect(queueWords(queue({ paused: true, waiting: 27 }))).toBe('Paused · 27 waiting')
        expect(queueWords(queue({}))).toBe('')
    })
})

describe('totalsOf', () => {
    it('has no total or time left while a size is unknown', () => {
        const totals = totalsOf({ a: job({}), b: job({ sizesKnown: false }) }, [
            { id: 'a' },
            { id: 'b' },
        ])
        expect(totals).toEqual({ bytes: 100, totalBytes: 0, speed: 20, eta: 0 })
    })

    it('leaves out the numbers kept of an ended transfer', () => {
        expect(totalsOf({ a: job({}) }, []).speed).toBe(0)
    })
})

describe('withLive', () => {
    it('gives a file in progress its own numbers', () => {
        const [row] = withLive([item({})], [{ transfer: 'a', total: 3 }], { a: job({}) })
        expect(row).toMatchObject({ size: 80, bytes: 20, speed: 4 })
    })

    it('finds it by the whole path, which tells two of one name apart', () => {
        const live = {
            a: job({
                transferring: [
                    { name: 'x/clip.mov', size: 1, bytes: 1, speed: 1 },
                    { name: 'y/clip.mov', size: 2, bytes: 2, speed: 2 },
                ],
            }),
        }
        const [row] = withLive(
            [item({ source: ':local:/y/clip.mov' })],
            [{ transfer: 'a', total: 2 }],
            live
        )
        expect(row.bytes).toBe(2)
    })

    it("gives a lone folder the transfer's numbers, and no other folder any", () => {
        const folder = item({ name: 'trip', folder: true })
        const live = { a: job({}) }
        expect(withLive([folder], [{ transfer: 'a', total: 1 }], live)[0]).toMatchObject({
            size: 200,
            bytes: 50,
        })
        expect(withLive([folder], [{ transfer: 'a', total: 2 }], live)[0].bytes).toBeUndefined()
    })

    it('leaves what waits alone', () => {
        const waiting = item({ state: 'waiting' as Transfers.PendingItem['state'] })
        const [row] = withLive([waiting], [{ transfer: 'a', total: 1 }], { a: job({}) })
        expect(row.bytes).toBeUndefined()
    })
})
