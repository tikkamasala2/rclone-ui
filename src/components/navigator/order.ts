/** The order of a panel's rows: folders first, then by the column that the header names. */
import { compareText } from '../../../lib/format'
import { locale } from '../../../lib/i18n'
import type { Entry, Sort } from './types'

const exactCollator = new Intl.Collator(locale())

export function entryOrder(sort: Sort): (a: Entry, b: Entry) => number {
    const direction = sort.direction === 'ascending' ? 1 : -1

    return (a, b) => {
        if (a.isDir !== b.isDir) return a.isDir ? -1 : 1

        const aName = a.displayName ?? a.name
        const bName = b.displayName ?? b.name
        const nameComparison =
            compareText(aName, bName) ||
            exactCollator.compare(aName, bName) ||
            exactCollator.compare(a.key, b.key)

        if (sort.column === 'name') return nameComparison * direction

        const aValue =
            sort.column === 'size'
                ? typeof a.size === 'number' && a.size >= 0
                    ? a.size
                    : undefined
                : a.modTime
                  ? Date.parse(a.modTime)
                  : undefined
        const bValue =
            sort.column === 'size'
                ? typeof b.size === 'number' && b.size >= 0
                    ? b.size
                    : undefined
                : b.modTime
                  ? Date.parse(b.modTime)
                  : undefined
        const normalizedA = aValue !== undefined && Number.isFinite(aValue) ? aValue : undefined
        const normalizedB = bValue !== undefined && Number.isFinite(bValue) ? bValue : undefined

        if (normalizedA === undefined && normalizedB !== undefined) return 1
        if (normalizedA !== undefined && normalizedB === undefined) return -1
        if (normalizedA !== undefined && normalizedB !== undefined && normalizedA !== normalizedB) {
            return (normalizedA - normalizedB) * direction
        }
        return nameComparison
    }
}
