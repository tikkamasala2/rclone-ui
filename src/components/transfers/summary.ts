/** The queue in words, and its live numbers, for the Commander's bar and the transfer list. */
import { plural, t } from '@lingui/core/macro'
import type { Transfers } from '../../../lib/core/types'
import { formatBytes, formatNumber } from '../../../lib/format'
import type { LiveNumbers } from '../../../lib/transfers'
import { formatDuration } from '../../pages/History/describe'
import type { QueueGroup, QueueItem } from './rows'

/** The share of `totals` that is done, for a bar: never full while something is left. */
export function shareDone({ bytes, totalBytes, unfinished }: Totals): number {
    return Math.min(unfinished ? 0.99 : 1, bytes / totalBytes)
}

/** "8 in progress · 27 waiting · 3 paused", "Paused · 27 waiting", or "" when nothing is. */
export function queueWords(queue: Transfers.QueueState | undefined): string {
    if (!queue) return ''
    const { paused, running, waiting, held } = queue
    const parts: string[] = []
    if (paused) parts.push(t({ message: 'Paused', context: 'state of the whole queue' }))
    // Folders that aren't listed yet will add to what waits.
    const more = queue.growing ? '+' : ''
    if (running > 0) {
        parts.push(plural(running, { one: '# in progress', other: '# in progress' }))
    }
    if (waiting > 0) {
        const count = `${formatNumber(waiting)}${more}`
        parts.push(t`${count} waiting`)
    }
    if (held > 0) parts.push(plural(held, { one: '# paused', other: '# paused' }))
    return parts.join(' · ')
}

/**
 * Whether "Resume all" is offered: everything is paused, although the queue itself isn't. The
 * queue's own Resume never releases what was paused by hand.
 */
export function offersResumeAll(queue: Transfers.QueueState | undefined): boolean {
    return !!queue && !queue.paused && !!queue.stalled
}

/** The name of "Resume all", which says what it releases of the pauses that the user made. */
export function resumeAllWords(heldByUser: number): string {
    return heldByUser > 0
        ? plural(heldByUser, {
              one: 'Resume all, including # that you paused',
              other: 'Resume all, including # that you paused',
          })
        : t`Resume all`
}

export type Totals = {
    bytes: number
    /** 0 while a size is unknown, because a share of it would jump. */
    totalBytes: number
    /** Set while something waits or is paused, so that nothing shows as all done. */
    unfinished?: boolean
    speed: number
    /** Seconds, 0 when unknown or paused. */
    eta: number
    /** Set while every transfer that reports numbers is finishing: since when, in ms. */
    finishingSince?: number
}

/** `open` are the transfers that haven't ended: the last numbers of the others are kept. */
export function totalsOf(live: LiveNumbers, open: readonly { id: string }[]): Totals {
    const ids = new Set(open.map((transfer) => transfer.id))
    const totals: Totals = { bytes: 0, totalBytes: 0, speed: 0, eta: 0 }
    let known = true
    let paused = false
    let jobs = 0
    let finishing: number[] = []
    for (const [id, job] of Object.entries(live)) {
        if (!job || !ids.has(id)) continue
        totals.bytes += job.bytes
        totals.totalBytes += job.totalBytes
        totals.speed += job.speed
        totals.eta = Math.max(totals.eta, job.eta ?? 0)
        known &&= job.sizesKnown !== false
        paused ||= job.paused
        if ((job.waiting ?? 0) + (job.held ?? 0) > 0) totals.unfinished = true
        // One that only waits has no file to finish.
        if (job.transferring.length === 0 && job.paused) continue
        jobs++
        if (job.finishingSince) finishing = [...finishing, job.finishingSince]
    }
    if (!known) totals.totalBytes = 0
    if (paused || !known) totals.eta = 0
    if (jobs > 0 && finishing.length === jobs) {
        // No share or speed says anything about a file that is being checked.
        Object.assign(totals, { totalBytes: 0, speed: 0, eta: 0 })
        totals.finishingSince = Math.min(...finishing)
    }
    return totals
}

export function speedWords(bytesPerSecond: number): string {
    const size = formatBytes(bytesPerSecond)
    return t({ message: `${size}/s`, comment: 'A transfer speed: "1.5 MB/s".' })
}

export function timeLeft(seconds: number): string {
    if (seconds < 60) {
        const s = formatNumber(Math.max(1, Math.round(seconds)))
        return t({
            message: `${s} s left`,
            comment: 'The time a transfer still needs, in seconds.',
        })
    }
    const total = Math.round(seconds / 60)
    if (total < 60) {
        const min = formatNumber(total)
        return t({
            message: `${min} min left`,
            comment: 'The time a transfer still needs, in minutes.',
        })
    }
    const h = formatNumber(Math.floor(total / 60))
    const min = formatNumber(total % 60)
    return t({
        message: `${h} h ${min} min left`,
        comment: 'The time a transfer still needs, in hours and minutes.',
    })
}

/** "Finishing · 3 min": all data has been read, and the file isn't done. */
export function finishingWords(since: number, now = Date.now()): string {
    const seconds = Math.max(0, Math.floor((now - since) / 1000))
    const time = formatDuration(seconds * 1000)
    return t({
        message: `Finishing · ${time}`,
        comment:
            'A file whose data is all transferred, but that is still being checked or stored, and for how long.',
    })
}

export function finishingExplained(): string {
    return t`All of the data has been read, but the file isn't finished. It may still be uploading, being checked against the original, or being stored by the destination. This can take a long time for large files. Stopping now can lose what was transferred.`
}

/** How many files of these transfers are finishing. A stop can lose them. */
export function finishingCount(live: LiveNumbers, ids: readonly string[]): number {
    return ids.reduce(
        (n, id) => n + (live[id]?.transferring.filter((f) => f.finishingSince).length ?? 0),
        0
    )
}

/** What a stop asks about them, or says among its other notes. */
export function finishingWarning(count: number): string {
    return plural(count, {
        one: '# file has all its data transferred, but isn’t finished. Stopping now can lose it, and it would have to be transferred again.',
        other: '# files have all their data transferred, but aren’t finished. Stopping now can lose them, and they would have to be transferred again.',
    })
}

/** Whether rclone's name of a file in progress is of the file at `source`. */
function isAt(source: string, name: string): boolean {
    // Of several folders, a name can start with its folder's whole source.
    return source === name || source.endsWith(`/${name}`) || source.endsWith(`:${name}`)
}

/**
 * The pending items with the numbers of the ones in progress. rclone names a file in progress by
 * its path below what it copies from, which on this computer is the whole path. A transfer that
 * is a single folder shows the transfer's own numbers.
 */
export function withLive(
    items: readonly Transfers.PendingItem[],
    groups: readonly Pick<QueueGroup, 'transfer' | 'total'>[],
    live: LiveNumbers
): QueueItem[] {
    const alone = new Set(groups.filter((g) => g.total === 1).map((g) => g.transfer))
    return items.map((pending) => {
        const item = pending as QueueItem
        const job = item.state === 'running' ? live[item.transfer] : undefined
        if (!job) return item
        const file = item.folder
            ? undefined
            : (job.transferring.find((f) => isAt(item.source, f.name)) ??
              job.transferring.find((f) => f.name === item.name))
        if (file) {
            const { size, bytes, speed, finishingSince } = file
            return { ...item, size, bytes, speed, finishingSince }
        }
        if (!alone.has(item.transfer) || job.totalBytes <= 0 || job.sizesKnown === false) {
            return item
        }
        const { totalBytes: size, bytes, speed, finishingSince } = job
        return { ...item, size, bytes, speed, finishingSince }
    })
}
