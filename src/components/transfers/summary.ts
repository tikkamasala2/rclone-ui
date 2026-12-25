/** The queue in words, and its live numbers, for the Commander's bar and the transfer list. */
import { plural, t } from '@lingui/core/macro'
import type { Transfers } from '../../../lib/core/types'
import { formatBytes, formatNumber } from '../../../lib/format'
import type { LiveNumbers } from '../../../lib/transfers'
import type { QueueGroup, QueueItem } from './rows'

/** "8 in progress · 27 waiting · 3 paused", "Paused · 27 waiting", or "" when nothing is. */
export function queueWords(queue: Transfers.QueueState | undefined): string {
    if (!queue) return ''
    const { paused, running, waiting, held } = queue
    const parts: string[] = []
    if (paused) parts.push(t({ message: 'Paused', context: 'state of the whole queue' }))
    if (running > 0) {
        parts.push(plural(running, { one: '# in progress', other: '# in progress' }))
    }
    if (waiting > 0) parts.push(plural(waiting, { one: '# waiting', other: '# waiting' }))
    if (held > 0) parts.push(plural(held, { one: '# paused', other: '# paused' }))
    return parts.join(' · ')
}

export type Totals = {
    bytes: number
    /** 0 while a size is unknown, because a share of it would jump. */
    totalBytes: number
    speed: number
    /** Seconds, 0 when unknown or paused. */
    eta: number
}

/** `open` are the transfers that haven't ended: the last numbers of the others are kept. */
export function totalsOf(live: LiveNumbers, open: readonly { id: string }[]): Totals {
    const ids = new Set(open.map((transfer) => transfer.id))
    const totals = { bytes: 0, totalBytes: 0, speed: 0, eta: 0 }
    let known = true
    let paused = false
    for (const [id, job] of Object.entries(live)) {
        if (!job || !ids.has(id)) continue
        totals.bytes += job.bytes
        totals.totalBytes += job.totalBytes
        totals.speed += job.speed
        totals.eta = Math.max(totals.eta, job.eta ?? 0)
        known &&= job.sizesKnown !== false
        paused ||= job.paused
    }
    if (!known) totals.totalBytes = 0
    if (paused || !known) totals.eta = 0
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

/** Whether rclone's name of a file in progress is of the file at `source`. */
function isAt(source: string, name: string): boolean {
    return source.endsWith(`/${name}`) || source.endsWith(`:${name}`)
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
            return { ...item, size: file.size, bytes: file.bytes, speed: file.speed }
        }
        if (!alone.has(item.transfer) || job.totalBytes <= 0 || job.sizesKnown === false) {
            return item
        }
        return { ...item, size: job.totalBytes, bytes: job.bytes, speed: job.speed }
    })
}
