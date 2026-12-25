/**
 * What can be done with queue items, a whole transfer, or finished rows, as sections of
 * commands. The right-click menu, the hover buttons and the selection bar all come from here.
 */
import { plural, t } from '@lingui/core/macro'
import { type HistoryItem, isUnpausable, type QueueGroup, type QueueItem } from './rows'

export type Command =
    | 'startNext'
    | 'up'
    | 'down'
    | 'bottom'
    | 'startNow'
    | 'pause'
    | 'resume'
    | 'show'
    | 'copyPath'
    | 'details'
    | 'retry'
    | 'stop'
    | 'remove'

const ORDER: Command[] = ['startNext', 'up', 'down', 'bottom']

/** A running or settled item can't be ordered, paused or removed, nor can one rclone manages. */
export function isPending(item: QueueItem): boolean {
    return item.movable && (item.state === 'waiting' || item.state === 'held')
}

export function itemMenu(items: readonly QueueItem[]): Command[][] {
    if (items.length === 0) return []
    const allPending = items.every(isPending)
    const some = (state: QueueItem['state']) => items.some((i) => isPending(i) && i.state === state)
    const change: Command[] = []
    if (allPending) change.push('startNow')
    if (some('waiting')) change.push('pause')
    if (some('held')) change.push('resume')
    const look: Command[] = []
    if (items.length === 1) look.push('show', 'copyPath')
    if (items.every((i) => i.transfer === items[0].transfer)) look.push('details')
    return [
        allPending ? ORDER : [],
        change,
        look,
        items.some(isPending) ? (['remove'] as const) : [],
    ].map((section) => [...section])
}

export function groupMenu(group: QueueGroup): Command[][] {
    const queued = group.queuePosition > 0
    const change: Command[] = queued ? ['startNow'] : []
    if (!isUnpausable(group)) change.push(group.wholeHeld ? 'resume' : 'pause')
    return [queued ? [...ORDER] : [], change, ['details'], [queued ? 'remove' : 'stop']]
}

export function historyMenu(items: readonly HistoryItem[]): Command[][] {
    if (items.length === 0) return []
    const one = items.length === 1
    const look: Command[] = one ? ['show', 'copyPath'] : ['copyPath']
    if (items.every((i) => i.transfer === items[0].transfer)) look.push('details')
    const retry: Command[] = one && items[0].state === 'failed' ? ['retry'] : []
    return [look, retry]
}

export function has(sections: Command[][], command: Command): boolean {
    return sections.some((section) => section.includes(command))
}

/** The buttons of a row under the pointer: Start next, and Pause or Resume. */
export function hoverCommands(item: QueueItem): Command[] {
    if (!isPending(item)) return []
    return ['startNext', item.state === 'held' ? 'resume' : 'pause']
}

/** The buttons of the bar under a selection. */
export function barCommands(items: readonly QueueItem[]): Command[] {
    const sections = itemMenu(items)
    return (['startNext', 'pause', 'resume', 'remove'] as const).filter((c) => has(sections, c))
}

export function commandLabel(command: Command): string {
    switch (command) {
        case 'startNext':
            return t`Start next`
        case 'up':
            return t`Move up`
        case 'down':
            return t`Move down`
        case 'bottom':
            return t`Move to bottom`
        case 'startNow':
            return t`Start now`
        case 'pause':
            return t({ message: 'Pause', context: 'button on a queued transfer' })
        case 'resume':
            return t({ message: 'Resume', context: 'button on a queued transfer' })
        case 'show':
            return t`Show in Commander`
        case 'copyPath':
            return t`Copy path`
        case 'details':
            return t({ message: 'Details', context: "button that opens a transfer's page" })
        case 'retry':
            return t({ message: 'Retry', context: 'menu entry for a failed transfer' })
        case 'stop':
            return t({ message: 'Stop', context: 'button on a running transfer' })
        default:
            return t`Remove from queue`
    }
}

export function removeQuestion(count: number): string {
    return plural(count, {
        one: "Remove # item from the queue? It won't be started.",
        other: "Remove # items from the queue? They won't be started.",
    })
}
