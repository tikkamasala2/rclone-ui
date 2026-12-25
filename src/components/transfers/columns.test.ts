import { describe, expect, it } from 'vitest'
import { columnLabel, columnsFor, gridTemplate, nextSort } from './columns'

const ids = (...args: Parameters<typeof columnsFor>) => columnsFor(...args).map((c) => c.id)

describe('columns', () => {
    it('has the sidebar’s columns while narrow', () => {
        for (const width of [420, 719]) {
            expect(ids('queue', width)).toEqual(['name', 'size', 'status'])
            expect(ids('done', width)).toEqual(['name', 'size', 'time'])
        }
    })

    it('leaves the size to the tooltip when there is no room for it', () => {
        expect(ids('queue', 280)).toEqual(['name', 'status'])
        expect(ids('queue', 360)).toEqual(['name', 'status'])
        expect(ids('done', 280)).toEqual(['name', 'time'])
        expect(ids('done', 360)).toEqual(['name', 'size', 'time'])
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

    // A fixed track cut "Finishing · 3 min" short.
    it('fits the status to its words while narrow, and never past most of the row', () => {
        for (const width of [280, 360]) {
            expect(gridTemplate(columnsFor('queue', width))).toBe('minmax(0, 1fr) fit-content(60%)')
        }
        expect(columnsFor('queue', 420).at(-1)?.track).toBe('9rem')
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
