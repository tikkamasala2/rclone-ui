import { describe, expect, it } from 'vitest'
import { columnLabel, columnsFor, gridTemplate, nextSort } from './columns'

const ids = (...args: Parameters<typeof columnsFor>) => columnsFor(...args).map((c) => c.id)

describe('columns', () => {
    it('has the sidebar’s columns while narrow', () => {
        for (const width of [280, 420, 719]) {
            expect(ids('queue', width)).toEqual(['name', 'size', 'status'])
            expect(ids('done', width)).toEqual(['name', 'size', 'time'])
        }
    })

    it('has the History window’s columns when wide', () => {
        expect(ids('queue', 1200)).toEqual([
            'name',
            'action',
            'destination',
            'size',
            'speed',
            'status',
        ])
        expect(ids('done', 720)).toEqual(['name', 'action', 'paths', 'size', 'took', 'finished'])
    })

    it('leaves out the time taken while no row has one', () => {
        expect(ids('done', 1200, false)).toEqual(['name', 'action', 'paths', 'size', 'finished'])
    })

    it('gives the status room for the speed only from 360 px', () => {
        const status = (width: number) => columnsFor('queue', width).at(-1)?.track
        expect(status(280)).not.toBe(status(420))
    })

    it('leaves the name what the fixed columns don’t take at 280 px', () => {
        const fixed = gridTemplate(columnsFor('queue', 280)).match(/[\d.]+rem/g) ?? []
        const rem = fixed.reduce((sum, track) => sum + Number.parseFloat(track), 0)
        expect(280 - rem * 16).toBeGreaterThan(110)
    })

    it('names every column, and sorts only the done list', () => {
        for (const view of ['queue', 'done'] as const) {
            for (const column of [...columnsFor(view, 280), ...columnsFor(view, 1200)]) {
                expect(columnLabel(column.id)).not.toBe('')
                if (view === 'queue') expect(column.sort).toBeUndefined()
                else expect(column.sort).toBeDefined()
            }
        }
    })

    it('turns the sorted column around, and starts numbers and times largest first', () => {
        const finished = { key: 'finished', desc: true } as const
        expect(nextSort(finished, 'finished')).toEqual({ key: 'finished', desc: false })
        expect(nextSort(finished, 'name')).toEqual({ key: 'name', desc: false })
        expect(nextSort(finished, 'size')).toEqual({ key: 'size', desc: true })
    })
})
