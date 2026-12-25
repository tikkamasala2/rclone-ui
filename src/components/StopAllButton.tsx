import { Button } from '@heroui/react'
import { plural, t } from '@lingui/core/macro'
import { Trans } from '@lingui/react/macro'
import { Stop as StopIcon } from '@zappicon/react'
import { useState } from 'react'
import type * as Core from '../../lib/core/types'
import { formatErrorMessage } from '../../lib/errors'
import { ask, message } from '../../lib/shell'
import {
    includesAutomatic,
    stopAllTransfers,
    stoppable,
    useLiveNumbers,
    useQueueState,
} from '../../lib/transfers'
import { toastSuccess } from './toast'
import { finishingCount, finishingWarning } from './transfers/summary'

// The tray menu asks the same (app/stopall.go).
function question(
    transfers: Core.Transfers.Transfer[],
    waiting: number,
    finishing: number
): string {
    const count = transfers.length
    const notes = [
        plural(count, {
            one: "This stops # running or queued transfer. Work that is already done isn't undone.",
            other: "This stops all # running and queued transfers. Work that is already done isn't undone.",
        }),
    ]
    if (waiting > 0) {
        notes.push(
            plural(waiting, {
                one: "# waiting item won't be started.",
                other: "# waiting items won't be started.",
            })
        )
    }
    if (finishing > 0) notes.push(finishingWarning(finishing))
    if (includesAutomatic(transfers)) {
        notes.push(
            t`This includes runs of watchers or schedules. They stay on, so they can run again.`
        )
    }
    return notes.join('\n\n')
}

/** Stops every transfer of the app, after asking. It draws nothing while there is none to stop. */
export default function StopAllButton({ transfers }: { transfers: Core.Transfers.Transfer[] }) {
    const [stopping, setStopping] = useState(false)
    const { queue } = useQueueState()
    const live = useLiveNumbers()
    const open = stoppable(transfers)
    if (open.length === 0) return null

    const stop = async () => {
        setStopping(true)
        try {
            const confirmed = await ask(
                question(
                    open,
                    (queue?.waiting ?? 0) + (queue?.held ?? 0),
                    finishingCount(
                        live,
                        open.map((transfer) => transfer.id)
                    )
                ),
                {
                    title: t`Stop all transfers?`,
                    kind: 'warning',
                    okLabel: t`Stop All`,
                    destructive: true,
                }
            )
            if (!confirmed) return
            const count = await stopAllTransfers()
            if (count > 0) {
                toastSuccess(
                    plural(count, { one: 'Stopped # transfer', other: 'Stopped # transfers' })
                )
            }
        } catch (error) {
            await message(formatErrorMessage(error, t`Unknown error occurred`), {
                title: t`Could not stop the transfers`,
                kind: 'error',
            })
        } finally {
            setStopping(false)
        }
    }

    return (
        <Button
            size="sm"
            variant="flat"
            color="danger"
            radius="md"
            isLoading={stopping}
            onPress={stop}
            startContent={
                stopping ? undefined : <StopIcon className="size-3.5 shrink-0" variant="filled" />
            }
            data-focus-visible="false"
            data-look="stop-all"
        >
            <Trans>Stop all</Trans>
        </Button>
    )
}
