import { Button } from '@heroui/react'
import { t } from '@lingui/core/macro'
import { Trans } from '@lingui/react/macro'
import {
    AngleDownSmall as AngleDownSmallIcon,
    AngleUpSmall as AngleUpSmallIcon,
    ArrowsRotate as ArrowsRotateIcon,
    ArrowUpRightSquare as ArrowUpRightSquareIcon,
    Stop as StopIcon,
} from '@zappicon/react'
import { type ReactNode, useCallback, useRef, useState } from 'react'
import type * as Core from '../../lib/core/types'
import { formatErrorMessage, onErrorDialog } from '../../lib/errors'
import { useSettings } from '../../lib/settings'
import { message, openWindow } from '../../lib/shell'
import { moveTransfer, startTransferNow, stopTransfer } from '../../lib/transfers'
import { movesOf, type QueueMoveTo, waitingOf } from '../../lib/transfers/queue'
import FileContextMenu, { type MenuAction, type OpenMenu } from './navigator/FileContextMenu'

type Transfer = Core.Transfers.Transfer

/** Where the queue is turned on: without a limit, every transfer runs at once. */
function openQueueSetting() {
    openWindow('/settings?section=transfers').catch(onErrorDialog(t`Couldn't open the window`))
}

async function act(action: () => Promise<void>) {
    try {
        await action()
    } catch (error) {
        await message(formatErrorMessage(error, t`Unknown error occurred`), {
            title: t`Couldn't change the transfer`,
            kind: 'error',
        })
    }
}

export function startNow(id: string) {
    return act(() => startTransferNow(id))
}

const MOVES: Record<QueueMoveTo, () => Pick<MenuAction, 'label' | 'icon'>> = {
    top: () => ({ label: t`Move to top`, icon: AngleUpSmallIcon }),
    up: () => ({ label: t`Move up`, icon: AngleUpSmallIcon }),
    down: () => ({ label: t`Move down`, icon: AngleDownSmallIcon }),
    bottom: () => ({ label: t`Move to bottom`, icon: AngleDownSmallIcon }),
}

/**
 * The menu of a transfer that runs or waits. `transfers` are all of those. `open` shows the menu
 * at a point of the window, and `menu` draws it.
 */
export function useTransferMenu(
    transfers: Transfer[],
    onDetails: (id: string) => void
): { open: (id: string, x: number, y: number) => void; menu: ReactNode } {
    const [shown, setShown] = useState<OpenMenu | null>(null)
    const { settings } = useSettings()
    const unlimited = settings?.transfers.maxActive === 0
    // `open` stays the same, so that the rows that take it don't draw again.
    const latest = useRef({ transfers, onDetails, unlimited })
    latest.current = { transfers, onDetails, unlimited }

    const open = useCallback((id: string, x: number, y: number) => {
        const { transfers, onDetails, unlimited } = latest.current
        const transfer = transfers.find((item) => item.id === id)
        if (!transfer || (transfer.state !== 'queued' && transfer.state !== 'running')) return
        const position = transfer.queuePosition ?? 0
        const turn: MenuAction[] =
            position > 0
                ? [
                      {
                          key: 'now',
                          label: t`Start now`,
                          icon: ArrowsRotateIcon,
                          onPress: () => startNow(id),
                      },
                  ]
                : []
        const moves = movesOf(position, waitingOf(transfers).length).map((to) => ({
            key: to,
            ...MOVES[to](),
            onPress: () => act(() => moveTransfer(id, to)),
        }))
        const rest: MenuAction[] = [
            {
                key: 'details',
                label: t`Show details`,
                icon: ArrowUpRightSquareIcon,
                onPress: () => onDetails(id),
            },
        ]
        if (unlimited) {
            rest.push({
                key: 'queue',
                label: t`Set up a queue…`,
                icon: AngleDownSmallIcon,
                onPress: openQueueSetting,
            })
        }
        const stop: MenuAction = {
            key: 'stop',
            label: t`Stop`,
            icon: StopIcon,
            danger: true,
            onPress: () => act(() => stopTransfer(id)),
        }
        const seq = transfer.seq
        setShown({ x, y, title: `#${seq}`, sections: [turn, moves, rest, [stop]] })
    }, [])

    const close = useCallback(() => setShown(null), [])
    return { open, menu: <FileContextMenu menu={shown} onClose={close} /> }
}

/** Says how to get a queue, while there is none and more than one transfer to order. */
export function QueueHint({ transfers }: { transfers: Transfer[] }) {
    const { settings } = useSettings()
    const running = transfers.filter(({ state }) => state === 'running').length
    if (settings?.transfers.maxActive !== 0 || running < 2) return null
    return (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 px-1 text-xs text-default-500">
            <p className="flex-1 min-w-48 text-pretty">
                <Trans>
                    All transfers run at once. To choose which go first, limit how many run at once.
                </Trans>
            </p>
            <Button size="sm" variant="flat" onPress={openQueueSetting} data-focus-visible="false">
                <Trans>Open Settings</Trans>
            </Button>
        </div>
    )
}

/** A waiting transfer's place in words. */
export function placeWords(position: number): string {
    return position === 1 ? t`Next in line` : t`Number ${position} in line`
}
