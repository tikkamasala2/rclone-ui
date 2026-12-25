/** How many files a transfer is done with, from its counters: its list keeps only the newest. */
import type { Bus, Transfers } from '../../../lib/core/types'
import { formatNumber } from '../../../lib/format'
import { isDeletion } from '../../../lib/transfers/history'

type Counted = Pick<Transfers.Transfer, 'operation' | 'sources' | 'stats'>

/** `rows` are the listed files, and `capped` is set when older ones were dropped. */
export function filesDone(
    { operation, sources, stats }: Counted,
    live: Bus.TransferProgress | null | undefined,
    rows: { total: number; capped?: boolean }
): { count: number; atLeast: boolean } {
    const exact = (count: number) => ({ count, atLeast: false })
    if (isDeletion(operation)) {
        const deleted = live ? (live.deletes ?? 0) : stats?.deletes
        if (deleted) return exact(deleted)
        return { count: rows.total, atLeast: !!rows.capped }
    }
    // A sync also lists what it deleted.
    const listed = operation === 'sync' || operation === 'bisync' ? 0 : rows.total
    if (live) return exact(Math.max(live.files, listed))
    if (!stats) return { count: rows.total, atLeast: !!rows.capped }
    const { transfers, renames } = stats
    // rclone counts each file that it moves as a rename too, and misses some transfers when
    // several folders have files of the same name.
    if (operation !== 'move') return exact(Math.max(transfers + renames, listed))
    return exact(Math.max(transfers, sources.length > 1 ? renames : 0, listed))
}

export function countWords({ count, atLeast }: { count: number; atLeast: boolean }): string {
    return `${formatNumber(count)}${atLeast ? '+' : ''}`
}
