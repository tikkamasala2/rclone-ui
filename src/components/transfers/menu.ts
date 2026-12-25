/**
 * What can be done with queue items, a whole transfer, or finished rows, as sections of
 * commands. The right-click menu, the hover buttons and the selection bar all come from here.
 */
import { plural, t } from '@lingui/core/macro'
import type { HistoryItem, QueueGroup, QueueItem } from './rows'

export type Command =
    | 'startNext'
    | 'up'
    | 'down'
    | 'bottom'
    | 'startNow'
    | 'pause'
    | 'resume'
    | 'resumeHeld'
    | 'show'
    | 'copyPath'
    | 'details'
    | 'retry'
    | 'stop'
    | 'remove'

const ORDER: Command[] = ['startNext', 'up', 'down', 'bottom']

/** What a selection needs to know of an item: one that isn't loaded has no more. */
export type Chosen = Pick<QueueItem, 'transfer' | 'item' | 'state' | 'movable'>

/** A running or settled item can't be ordered, paused or removed, nor can one rclone manages. */
export function isPending(item: Chosen): boolean {
    return item.movable && (item.state === 'waiting' || item.state === 'held')
}

export function itemMenu(items: readonly Chosen[]): Command[][] {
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
    if (group.wholeHeld) change.push('resume')
    else if (group.pausable) change.push('pause')
    // Items paused one by one, which the transfer's own Resume doesn't stand for.
    if (!group.wholeHeld && group.held > 0) change.push('resumeHeld')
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
export function barCommands(items: readonly Chosen[]): Command[] {
    const sections = itemMenu(items)
    return (['startNext', 'pause', 'resume', 'remove'] as const).filter((c) => has(sections, c))
}

/** A transfer's menu says how many items its Resume of them releases. */
export function groupCommandLabel(command: Command, group: QueueGroup): string {
    if (command !== 'resumeHeld') return commandLabel(command)
    return plural(group.held, {
        one: 'Resume # paused item',
        other: 'Resume # paused items',
    })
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
        case 'resumeHeld':
            return t`Resume paused items`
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

/**
 * Whether removing these items leaves a transfer with nothing to do. It then ends, and they
 * can't be put back.
 */
export function endsATransfer(chosen: readonly Chosen[], groups: readonly QueueGroup[]): boolean {
    return groups.some((group) => {
        const count = chosen.filter((i) => i.transfer === group.transfer).length
        // What neither waits, is held, runs nor is done is still being listed.
        const listing = group.total - group.done - group.waiting - group.held - group.running
        return count > 0 && !group.running && !listing && count >= group.waiting + group.held
    })
}

/** `final` is set when it can't be undone. */
export function removeQuestion(count: number, final = false): string {
    if (final) {
        return plural(count, {
            one: "Remove # item from the queue? A transfer with nothing left ends, so this can't be undone.",
            other: "Remove # items from the queue? A transfer with nothing left ends, so this can't be undone.",
        })
    }
    return plural(count, {
        one: "Remove # item from the queue? It won't be started.",
        other: "Remove # items from the queue? They won't be started.",
    })
}

/** What to say when an item had started, or ended, before the change got to it. */
export function goneWords(count: number): string {
    return plural(count, { one: '# had already started', other: '# had already started' })
}
