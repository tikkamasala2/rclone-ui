/** The list's columns, which depend on its view and on how wide it is. */
import { t } from '@lingui/core/macro'

export type View = 'queue' | 'done'

export type SortKey = 'finished' | 'name' | 'size' | 'duration' | 'action' | 'destination'

export type Sort = { key: SortKey; desc: boolean }

export type ColumnId =
    | 'name'
    | 'action'
    | 'destination'
    | 'paths'
    | 'size'
    | 'speed'
    | 'status'
    | 'time'
    | 'took'
    | 'finished'

export type Column = {
    id: ColumnId
    /** A CSS grid track. */
    track: string
    end?: boolean
    /** The done list sorts by it when its header is pressed. */
    sort?: SortKey
}

/** From this width on, the list has the History window's columns. */
export const WIDE_AT = 720

/** From this width on, the sidebar's status has room for the speed. */
export const ROOMY_AT = 360

/** Narrower than this, the queue has no Size column: the name's tooltip has the size instead. */
export const SIZE_AT = 400

const NAME = 'minmax(0, 1fr)'

/** `durations` is false when the done list's rows have no time taken, which hides its column. */
export function columnsFor(view: View, width: number, durations = true): Column[] {
    const wide = width >= WIDE_AT
    if (view === 'queue') {
        if (!wide) {
            const name: Column = { id: 'name', track: NAME }
            // As wide as each row's words, so that none is cut in any language.
            if (width < SIZE_AT) {
                return [name, { id: 'status', track: 'fit-content(60%)', end: true }]
            }
            return [
                name,
                { id: 'size', track: '4.75rem', end: true },
                { id: 'status', track: '9rem', end: true },
            ]
        }
        return [
            { id: 'name', track: 'minmax(0, 2fr)' },
            { id: 'action', track: '6rem' },
            { id: 'destination', track: 'minmax(0, 1.5fr)' },
            { id: 'size', track: '6rem', end: true },
            { id: 'speed', track: '6.5rem', end: true },
            { id: 'status', track: '7rem', end: true },
        ]
    }
    if (!wide) {
        const list: Column[] = [
            { id: 'name', track: NAME, sort: 'name' },
            { id: 'size', track: '4.75rem', end: true, sort: 'size' },
            { id: 'time', track: '4.5rem', end: true, sort: 'finished' },
        ]
        return width < ROOMY_AT ? list.filter((column) => column.id !== 'size') : list
    }
    const done: Column[] = [
        { id: 'name', track: 'minmax(0, 2fr)', sort: 'name' },
        { id: 'action', track: '8rem', sort: 'action' },
        { id: 'paths', track: 'minmax(0, 2.5fr)', sort: 'destination' },
        { id: 'size', track: '6rem', end: true, sort: 'size' },
        { id: 'took', track: '6rem', end: true, sort: 'duration' },
        { id: 'finished', track: '8.5rem', end: true, sort: 'finished' },
    ]
    return durations ? done : done.filter((column) => column.id !== 'took')
}

export function gridTemplate(columns: readonly Column[]): string {
    return columns.map((column) => column.track).join(' ')
}

export function columnLabel(id: ColumnId): string {
    switch (id) {
        case 'name':
            return t({ message: 'Name', comment: 'The name of a file.' })
        case 'action':
            return t({ message: 'Action', comment: 'Column: what was done, such as "Copied".' })
        case 'destination':
            return t({ message: 'To', comment: 'Column: where a file is copied to.' })
        case 'paths':
            return t({ message: 'From → To', comment: 'Column: the source and the destination.' })
        case 'size':
            return t({ message: 'Size', comment: 'The size of a file.' })
        case 'speed':
            return t({ message: 'Speed', comment: 'Column: how fast a file is copied.' })
        case 'status':
            return t({ message: 'Status', comment: 'Column: the state of a queued file.' })
        case 'time':
            return t({ message: 'Time', comment: 'Column: when a transfer finished.' })
        case 'took':
            return t({ message: 'Time taken', comment: 'Column: how long a transfer took.' })
        default:
            return t({ message: 'Finished', comment: 'Column: when a transfer finished.' })
    }
}

/** The sort that pressing a header gives: the other direction for the sorted one. */
export function nextSort(sort: Sort, key: SortKey): Sort {
    if (sort.key === key) return { key, desc: !sort.desc }
    return { key, desc: key === 'finished' || key === 'size' || key === 'duration' }
}
