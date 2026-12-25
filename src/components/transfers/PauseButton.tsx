import { Button, Tooltip } from '@heroui/react'
import { t } from '@lingui/core/macro'
import { Pause as PauseIcon, Play as PlayIcon } from '@zappicon/react'
import { resumeAllTransfers, setTransfersPaused, useQueueState } from '../../../lib/transfers'
import { TIP } from '../look/tip'
import { changeQueue } from './act'
import { offersResumeAll, resumeAllWords } from './summary'

/** Pauses the whole queue, or resumes it. `compact` leaves only the icon. */
export default function PauseButton({ compact }: { compact?: boolean }) {
    const { queue } = useQueueState()
    const paused = !!queue?.paused
    // The full button names it, in the place of a Pause that would have nothing to pause. The
    // icon alone couldn't say what it releases, so it stays the queue's pause.
    if (!compact && offersResumeAll(queue)) {
        return (
            <Button
                size="sm"
                variant="flat"
                radius="md"
                onPress={() => changeQueue(resumeAllTransfers)}
                startContent={<PlayIcon className="size-4 shrink-0" variant="filled" />}
                data-focus-visible="false"
            >
                {resumeAllWords(queue?.heldByUser ?? 0)}
            </Button>
        )
    }
    const label = paused ? t`Resume transfers` : t`Pause transfers`
    const tip = paused
        ? t`Start what is waiting.`
        : t`Files already in progress finish. Nothing new starts, also not from watchers and schedules.`
    const Icon = paused ? PlayIcon : PauseIcon
    return (
        <Tooltip
            content={<span className="block max-w-56 text-pretty">{tip}</span>}
            {...TIP}
            closeDelay={0}
        >
            <Button
                isIconOnly={compact}
                size="sm"
                variant={paused ? 'flat' : 'light'}
                color={paused ? 'warning' : 'default'}
                radius="md"
                aria-label={label}
                isDisabled={!queue}
                onPress={() => changeQueue(() => setTransfersPaused(!paused))}
                startContent={
                    compact ? undefined : <Icon className="size-4 shrink-0" variant="filled" />
                }
                className={paused ? undefined : 'text-default-700'}
                data-focus-visible="false"
            >
                {compact ? (
                    <Icon className="size-4" variant="filled" />
                ) : paused ? (
                    t({ message: 'Resume', context: 'button that resumes all transfers' })
                ) : (
                    t({ message: 'Pause', context: 'button that pauses all transfers' })
                )}
            </Button>
        </Tooltip>
    )
}
