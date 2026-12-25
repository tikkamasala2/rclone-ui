import { Button, Tooltip } from '@heroui/react'
import { t } from '@lingui/core/macro'
import { Pause as PauseIcon, Play as PlayIcon } from '@zappicon/react'
import { setTransfersPaused, useQueueState } from '../../../lib/transfers'
import { TIP } from '../look/tip'
import { changeQueue } from './act'

/** Pauses the whole queue, or resumes it. `compact` leaves only the icon. */
export default function PauseButton({ compact }: { compact?: boolean }) {
    const { queue } = useQueueState()
    const paused = !!queue?.paused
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
