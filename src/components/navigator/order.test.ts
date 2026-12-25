import { expect, test } from 'vitest'
import { entryOrder } from './order'
import type { Entry, Sort } from './types'

const entry = (name: string, more: Partial<Entry> = {}): Entry => ({
    key: more.key ?? `r:${name}`,
    name,
    isDir: false,
    fullPath: more.key ?? `r:${name}`,
    ...more,
})

const keys = (rows: Entry[], sort: Sort) => [...rows].sort(entryOrder(sort)).map((row) => row.key)

const rows = [
    entry('b10', { size: 1, modTime: '2024-01-02T00:00:00Z' }),
    entry('b9', { size: 5 }),
    entry('a', { modTime: '2023-01-01T00:00:00Z' }),
    entry('z', { isDir: true }),
    entry('y', { isDir: true, size: 3 }),
]

test('folders come first in both directions', () => {
    expect(keys(rows, { column: 'name', direction: 'ascending' })).toEqual([
        'r:y',
        'r:z',
        'r:a',
        'r:b9',
        'r:b10',
    ])
    expect(keys(rows, { column: 'name', direction: 'descending' })).toEqual([
        'r:z',
        'r:y',
        'r:b10',
        'r:b9',
        'r:a',
    ])
})

test('a missing size or date sorts last, whichever way the column goes', () => {
    for (const direction of ['ascending', 'descending'] as const) {
        expect(keys(rows, { column: 'size', direction }).slice(0, 2)).toEqual(['r:y', 'r:z'])
        expect(keys(rows, { column: 'size', direction }).at(-1)).toBe('r:a')
        expect(keys(rows, { column: 'modTime', direction }).at(-1)).toBe('r:b9')
    }
})

test('equal names are ordered by their keys', () => {
    const same = [entry('a', { key: 'r:2/a' }), entry('a', { key: 'r:1/a' })]
    expect(keys(same, { column: 'name', direction: 'ascending' })).toEqual(['r:1/a', 'r:2/a'])
})
