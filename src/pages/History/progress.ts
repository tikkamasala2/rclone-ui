/** How far an open transfer is: the figure, the line below it and the bar always say the same. */
import { t } from '@lingui/core/macro'
import type { Bus, Transfers } from '../../../lib/core/types'
import { formatBytes, formatNumber } from '../../../lib/format'
import { finishingWords } from '../../components/transfers/summary'
import { bytesOf, countOf } from './describe'

type Live = Bus.TransferProgress

function itemsOf(live: Live): string | undefined {
    const items = live.items ?? 0
    if (items < 2) return undefined
    const done = formatNumber(live.itemsDone ?? 0)
    const all = formatNumber(items)
    return t({
        message: `${done} of ${all} items done`,
        comment:
            'How far a transfer is whose size isn’t known, in the files and folders that it does one by one: "3 of 4 items done".',
    })
}

/** `share` goes from 0 to 1, for a bar. It is missing while the total isn't known. */
export function progressFigure(
    state: `${Transfers.State}`,
    live: Live | null | undefined
): { value: string; sub?: string; share?: number } {
    if (state === 'queued') {
        return { value: t({ message: 'Queued', context: 'state of a transfer' }) }
    }
    if (!live) return { value: '—' }
    const { bytes, totalBytes } = live
    if (live.finishingSince) {
        const sub = totalBytes > 0 ? bytesOf(bytes, totalBytes) : formatBytes(bytes)
        return { value: finishingWords(live.finishingSince), sub }
    }
    if (live.listing > 0) return { value: countOf(live), sub: formatBytes(bytes) }
    if (totalBytes > 0) {
        const share = live.pct / 100
        return {
            value: formatNumber(share, { style: 'percent' }),
            sub: bytesOf(bytes, totalBytes),
            share,
        }
    }
    return { value: bytes > 0 ? formatBytes(bytes) : '—', sub: itemsOf(live) }
}
