import { describe, expect, it } from 'vitest'
import type { Bus } from '../../../lib/core/types'
import { progressFigure } from './progress'

const GB = 1024 ** 3

const live = (over: Partial<Bus.TransferProgress> = {}) =>
    ({
        bytes: 0,
        totalBytes: 0,
        pct: 0,
        files: 0,
        totalFiles: 0,
        listing: 0,
        ...over,
    }) as Bus.TransferProgress

describe('progressFigure', () => {
    it('says the same with the percentage, the bytes and the bar', () => {
        expect(progressFigure('running', live({ bytes: GB, totalBytes: 4 * GB, pct: 25 }))).toEqual(
            { value: '25%', sub: '1 GB of 4 GB', share: 0.25 }
        )
    })

    it('gives no share of an unknown total', () => {
        const moving = live({ bytes: 72 * GB, items: 4, itemsDone: 3 })
        expect(progressFigure('running', moving)).toEqual({
            value: '72 GB',
            sub: '3 of 4 items done',
        })
        expect(progressFigure('running', live())).toEqual({ value: '—' })
        expect(progressFigure('running', undefined)).toEqual({ value: '—' })
    })

    it('counts files while folders are listed', () => {
        expect(
            progressFigure('running', live({ bytes: GB, listing: 1, files: 3, totalFiles: 45 }))
        ).toEqual({ value: '3 of 45+ files', sub: '1 GB' })
    })

    it('has no bar while it waits or finishes', () => {
        expect(progressFigure('queued', undefined)).toEqual({ value: 'Queued' })
        const sent = live({ bytes: GB, totalBytes: GB, pct: 99, finishingSince: Date.now() })
        expect(progressFigure('running', sent).share).toBeUndefined()
    })
})
