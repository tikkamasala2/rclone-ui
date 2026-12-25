import { Button, cn, Tooltip } from '@heroui/react'
import { plural, t } from '@lingui/core/macro'
import { Trans } from '@lingui/react/macro'
import {
    AngleDownSmall as AngleDownSmallIcon,
    AngleLeftSmall as AngleLeftSmallIcon,
    AngleRightSmall as AngleRightSmallIcon,
    AngleUpSmall as AngleUpSmallIcon,
    ArrowUpRightSquare as ArrowUpRightSquareIcon,
    Pen as PenIcon,
    Repeat as RepeatIcon,
} from '@zappicon/react'
import { AnimatePresence, motion, useReducedMotion } from 'framer-motion'
import { type ComponentType, type ReactNode, useCallback } from 'react'
import { formatNumber } from '../../../lib/format'
import { usePref, usePrefsLoaded } from '../../../lib/prefs'
import { ask } from '../../../lib/shell'
import {
    openHistory,
    useActiveTransfers,
    useLiveNumbers,
    useQueueState,
    useTracked,
} from '../../../lib/transfers'
import { splitFiles } from '../../../lib/transfers/details'
import { isDeletion } from '../../../lib/transfers/history'
import { SURFACE } from '../../components/look/Panel'
import { StatusDot } from '../../components/look/Status'
import { ToneProgress } from '../../components/look/ToneProgress'
import { TIP } from '../../components/look/tip'
import { PlacesMenu } from '../../components/navigator'
import StopAllButton from '../../components/StopAllButton'
import PauseButton from '../../components/transfers/PauseButton'
import {
    finishingExplained,
    finishingWords,
    queueWords,
    shareDone,
    speedWords,
    timeLeft,
    totalsOf,
} from '../../components/transfers/summary'

// The tooltip says why the button is disabled, and the wrapping div keeps it working while the
// button is disabled.
function BarAction({
    label,
    icon: Icon,
    count,
    disabledReason,
    onPress,
}: {
    label: string
    icon: ComponentType<{ className?: string }>
    count?: number
    disabledReason?: string
    onPress: () => void
}) {
    return (
        <Tooltip content={disabledReason ?? label} {...TIP} closeDelay={0}>
            <div onClick={(e) => e.stopPropagation()}>
                <Button
                    size="sm"
                    variant="light"
                    radius="md"
                    aria-label={label}
                    isDisabled={!!disabledReason}
                    onPress={onPress}
                    startContent={<Icon className="size-4 shrink-0" />}
                    className="gap-1.5 px-2 min-w-0 text-[13px] text-default-700 data-[disabled=true]:opacity-45"
                >
                    <span className="hidden lg:inline">{label}</span>
                    {count !== undefined && count > 0 && !disabledReason && (
                        <span className="px-1.5 rounded-full bg-primary/15 text-primary text-[11px] font-semibold tabular-nums">
                            {formatNumber(count)}
                        </span>
                    )}
                </Button>
            </div>
        </Tooltip>
    )
}

const ACTIVITY_TIP = 'commanderActivityTip'

function useActivityTipSeen(): [boolean, () => void] {
    const loaded = usePrefsLoaded()
    const [acknowledged, setAcknowledged] = usePref('acknowledgements')
    const due = loaded && !acknowledged.includes(ACTIVITY_TIP)
    const markSeen = useCallback(() => {
        if (acknowledged.includes(ACTIVITY_TIP)) return
        setAcknowledged([...acknowledged, ACTIVITY_TIP]).catch((error: unknown) =>
            console.warn('could not save the activity tip as seen', error)
        )
    }, [acknowledged, setAcknowledged])
    return [due, markSeen]
}

export function useActivityTip(isExpanded: boolean, setExpanded: (open: boolean) => void) {
    const [due, markSeen] = useActivityTipSeen()
    return useCallback(() => {
        if (!due || isExpanded) return
        markSeen()
        ask(t`Follow and reorder it in Commander's transfer list.`, {
            title: t`Transfer started`,
            kind: 'info',
            okLabel: t`Show transfers`,
            cancelLabel: t`Not now`,
        }).then((show) => {
            if (show) setExpanded(true)
        })
    }, [due, isExpanded, markSeen, setExpanded])
}

export default function TransfersBar({
    trackedIds,
    isExpanded,
    isSidebar,
    onExpandedChange,
    onOpenCompare,
    compareDisabledReason,
    onOpenBatchRename,
    renameDisabledReason,
    renameCount,
    children,
}: {
    trackedIds: string[]
    isExpanded: boolean
    /** The transfer list opens beside the panels, not below this bar. */
    isSidebar: boolean
    onExpandedChange: (expanded: boolean) => void
    onOpenCompare: () => void
    compareDisabledReason?: string
    onOpenBatchRename: () => void
    renameDisabledReason?: string
    renameCount?: number
    /** The transfer list, when it shows below the bar. */
    children: ReactNode
}) {
    const [, markTipSeen] = useActivityTipSeen()
    const reduceMotion = useReducedMotion()

    // The queue is the app's, so the bar tells of every transfer, wherever it was started.
    const { queue } = useQueueState()
    const { transfers: active } = useActiveTransfers()
    const live = useLiveNumbers(active.length > 0)
    const totals = totalsOf(live, active)
    const { totalBytes, speed, eta, finishingSince } = totals
    const words = queueWords(queue)

    const { items: tracked } = useTracked(trackedIds)

    const toggleExpanded = useCallback(() => {
        if (!isExpanded) markTipSeen()
        onExpandedChange(!isExpanded)
    }, [isExpanded, onExpandedChange, markTipSeen])

    const Chevron = isSidebar
        ? isExpanded
            ? AngleRightSmallIcon
            : AngleLeftSmallIcon
        : isExpanded
          ? AngleDownSmallIcon
          : AngleUpSmallIcon
    const toggleLabel = isExpanded ? t`Hide transfers` : t`Show transfers`

    let ended = { done: 0, deleted: 0, failed: 0 }
    for (const { transfer, files } of tracked) {
        if (transfer.state === 'queued' || transfer.state === 'running') continue
        const { transferred, failed } = splitFiles(files)
        const deleted = transferred.filter(
            (file) => file.what === 'deleting' || isDeletion(transfer.operation)
        ).length
        ended = {
            done: ended.done + transferred.length - deleted,
            deleted: ended.deleted + deleted,
            failed: ended.failed + failed.length,
        }
    }

    return (
        <section
            aria-label={t`Page activity`}
            data-look="transfers-bar"
            className={cn('mx-2 mb-2 overflow-hidden shrink-0', SURFACE)}
        >
            <div
                className="flex items-center h-9 gap-2 pl-2 pr-2 cursor-pointer select-none no-window-drag"
                onClick={toggleExpanded}
            >
                <div className="flex items-center gap-0.5 shrink-0">
                    <PlacesMenu />
                    <span aria-hidden={true} className="w-px h-5 mx-1.5 bg-divider" />
                    <BarAction
                        label={t`Batch Rename`}
                        icon={PenIcon}
                        count={renameCount}
                        disabledReason={renameDisabledReason}
                        onPress={onOpenBatchRename}
                    />
                    <BarAction
                        label={t({
                            message: 'Compare',
                            comment: 'Button: compares the folders of the two panels.',
                        })}
                        icon={RepeatIcon}
                        disabledReason={compareDisabledReason}
                        onPress={onOpenCompare}
                    />
                </div>

                <div className="flex items-center justify-end flex-1 min-w-0 gap-3 text-[13px] tabular-nums">
                    {words ? (
                        <>
                            <span className="flex items-center min-w-0 gap-2">
                                <StatusDot kind={queue?.paused ? 'warning' : 'active'} />
                                <span
                                    className="font-medium truncate text-foreground"
                                    title={words}
                                >
                                    {words}
                                </span>
                            </span>
                            {!queue?.paused && totalBytes > 0 && (
                                <ToneProgress
                                    tone="blue"
                                    value={shareDone(totals)}
                                    label={t`Overall transfer progress`}
                                    className="hidden w-24 lg:block xl:w-40 shrink-0"
                                />
                            )}
                            {finishingSince && (
                                <>
                                    <ToneProgress
                                        tone="blue"
                                        label={t`Overall transfer progress`}
                                        className="hidden w-24 lg:block xl:w-40 shrink-0"
                                    />
                                    <span
                                        className="shrink-0 text-default-500"
                                        title={finishingExplained()}
                                    >
                                        {finishingWords(finishingSince)}
                                    </span>
                                </>
                            )}
                            {speed > 0 && !!queue?.running && (
                                <span className="hidden shrink-0 text-default-500 md:inline">
                                    {speedWords(speed)}
                                </span>
                            )}
                            {eta > 0 && (
                                <span className="hidden shrink-0 text-default-500 xl:inline">
                                    {timeLeft(eta)}
                                </span>
                            )}
                        </>
                    ) : ended.done + ended.deleted + ended.failed > 0 ? (
                        <span className="flex items-center gap-2 truncate">
                            <StatusDot kind={ended.failed > 0 ? 'danger' : 'success'} />
                            <span className="truncate">
                                <EndedWords {...ended} />
                            </span>
                        </span>
                    ) : (
                        <span className="flex items-center gap-2 truncate text-default-400">
                            <StatusDot kind="idle" />
                            <Trans>No active transfers</Trans>
                        </span>
                    )}
                </div>

                <div className="flex items-center gap-0.5 shrink-0">
                    <div className="flex items-center gap-1" onClick={(e) => e.stopPropagation()}>
                        <PauseButton />
                        <StopAllButton transfers={active} />
                    </div>
                    <Tooltip content={t`Open History`} {...TIP} closeDelay={0}>
                        <Button
                            isIconOnly={true}
                            size="sm"
                            variant="light"
                            radius="md"
                            aria-label={t`Open History`}
                            onPress={() => openHistory()}
                            onClick={(e) => e.stopPropagation()}
                            className="text-default-600"
                        >
                            <ArrowUpRightSquareIcon className="size-4" />
                        </Button>
                    </Tooltip>
                    <Button
                        isIconOnly={true}
                        size="sm"
                        variant="light"
                        radius="md"
                        aria-label={toggleLabel}
                        title={toggleLabel}
                        aria-expanded={isExpanded}
                        onPress={toggleExpanded}
                        onClick={(e) => e.stopPropagation()}
                        className="text-default-600"
                    >
                        <Chevron className="size-4" />
                    </Button>
                </div>
            </div>

            <AnimatePresence initial={false}>
                {isExpanded && !isSidebar && (
                    <motion.div
                        initial={{ height: 0, opacity: 0 }}
                        animate={{ height: '36vh', opacity: 1 }}
                        exit={{ height: 0, opacity: 0 }}
                        transition={
                            reduceMotion
                                ? { duration: 0 }
                                : { type: 'spring', duration: 0.3, bounce: 0 }
                        }
                        className="overflow-hidden border-t border-divider"
                    >
                        <div className="h-[36vh]">{children}</div>
                    </motion.div>
                )}
            </AnimatePresence>
        </section>
    )
}

function EndedWords({ done, deleted, failed }: { done: number; deleted: number; failed: number }) {
    const words = [
        done > 0 ? plural(done, { one: '# transferred', other: '# transferred' }) : '',
        deleted > 0 ? plural(deleted, { one: '# deleted', other: '# deleted' }) : '',
    ]
        .filter(Boolean)
        .join(' · ')
    return (
        <>
            {words}
            {failed > 0 && (
                <span className="font-medium text-danger">
                    {words && ' · '}
                    {plural(failed, { one: '# failed', other: '# failed' })}
                </span>
            )}
        </>
    )
}
