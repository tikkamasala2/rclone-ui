import type { Transfers } from '../core/types'

export type QueueMoveTo = 'top' | 'up' | 'down' | 'bottom'

type Placed = Pick<Transfers.Transfer, 'createdAt' | 'id' | 'queuePosition'>

/**
 * The order of the transfers that haven't ended: the ones that don't wait, newest first, then the
 * waiting ones in the order of their turns.
 */
export function inRunningOrder(a: Placed, b: Placed): number {
    const first = a.queuePosition ?? 0
    const second = b.queuePosition ?? 0
    if (first !== second) return first - second
    return b.createdAt - a.createdAt || b.id.localeCompare(a.id)
}

/** The transfers that wait for their turn, the next one first. */
export function waitingOf<T extends Placed>(transfers: T[]): T[] {
    return transfers.filter((transfer) => !!transfer.queuePosition).sort(inRunningOrder)
}

/** Where a transfer at `position` (from 1) of `waiting` ones can be moved. */
export function movesOf(position: number, waiting: number): QueueMoveTo[] {
    if (position < 1) return []
    const moves: QueueMoveTo[] = []
    if (position > 1) moves.push('top', 'up')
    if (position < waiting) moves.push('down', 'bottom')
    return moves
}
