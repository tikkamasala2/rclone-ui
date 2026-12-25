import { describe, expect, it } from 'vitest'
import type { Bus, Operations } from '../../../lib/core/types'
import { countWords, filesDone } from './counts'

const stats = (over = {}) => ({
    bytes: 0,
    totalBytes: 0,
    transfers: 0,
    checks: 0,
    errors: 0,
    deletes: 0,
    renames: 0,
    durationMs: 0,
    ...over,
})
const of = (operation: string, ended?: ReturnType<typeof stats>, sources = ['/a']) => ({
    operation: operation as Operations.Operation,
    sources,
    stats: ended ?? null,
})
const live = (over: Partial<Bus.TransferProgress>) =>
    ({ files: 0, ...over }) as Bus.TransferProgress
const count = (...args: Parameters<typeof filesDone>) => countWords(filesDone(...args))

describe('filesDone', () => {
    const capped = { total: 500, capped: true }

    it('counts past the listed files', () => {
        expect(count(of('move'), live({ files: 3210 }), capped)).toBe('3,210')
        expect(count(of('copy', stats({ transfers: 3210 })), undefined, capped)).toBe('3,210')
    })

    it('counts a moved file once', () => {
        const ended = stats({ transfers: 12, renames: 12, deletes: 14 })
        expect(count(of('move', ended), undefined, { total: 12 })).toBe('12')
    })

    it('counts files of the same name in several folders', () => {
        const ended = stats({ transfers: 1700, renames: 2000 })
        expect(count(of('move', ended, ['/a', '/b']), undefined, capped)).toBe('2,000')
    })

    it('leaves what a sync deleted out', () => {
        expect(count(of('sync'), live({ files: 2 }), { total: 9 })).toBe('2')
        expect(
            count(of('sync', stats({ transfers: 2, deletes: 7 })), undefined, { total: 9 })
        ).toBe('2')
    })

    it('counts what a deletion deleted', () => {
        expect(count(of('delete'), live({ deletes: 4000 }), capped)).toBe('4,000')
        expect(count(of('delete', stats({ deletes: 4000 })), undefined, capped)).toBe('4,000')
        expect(count(of('delete', stats()), undefined, { total: 1 })).toBe('1')
    })

    it('says that it knows no more without counters', () => {
        expect(count(of('move'), undefined, capped)).toBe('500+')
        expect(count(of('copy'), undefined, { total: 3 })).toBe('3')
    })
})
