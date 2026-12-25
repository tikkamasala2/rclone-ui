/** What the open transfers still have to do, and what the user can change about it. */
import { Button, closeToast, cn } from '@heroui/react'
import { plural, t } from '@lingui/core/macro'
import { Plural, Trans } from '@lingui/react/macro'
import { Pause as PauseIcon } from '@zappicon/react'
import { useEffect, useMemo, useState } from 'react'
import { formatErrorMessage, onErrorDialog } from '../../../lib/errors'
import { ask, clipboard } from '../../../lib/shell'
import {
    holdItems,
    type ItemRef,
    prioritizeItems,
    resumeAllTransfers,
    resumeRestoredTransfers,
    setTransfersPaused,
    skipItems,
    startItemsNow,
    stopTransfer,
    unskipItems,
    useLiveNumbers,
    usePending,
    usePendingRefs,
    useQueueState,
} from '../../../lib/transfers'
import { folderOf, plainPath } from '../../../lib/transfers/history'
import { toastSuccess, toastWarning } from '../toast'
import { changeQueue } from './act'
import { type Chosen, type Command, endsATransfer, goneWords } from './menu'
import { pauseLimit, type QueueGroup, type QueueItem } from './rows'
import {
    finishingCount,
    finishingWarning,
    offersResumeAll,
    resumeAllWords,
    withLive,
} from './summary'
import TransferTable from './TransferTable'

function call(command: Command, refs: ItemRef[]) {
    switch (command) {
        case 'startNext':
            return prioritizeItems(refs, 'top')
        case 'up':
        case 'down':
        case 'bottom':
            return prioritizeItems(refs, command)
        case 'startNow':
            return startItemsNow(refs)
        case 'pause':
        case 'resume':
        case 'resumeHeld':
            return holdItems(refs, command === 'pause')
        case 'remove':
            return skipItems(refs)
        default:
            return
    }
}

/** Why a change came too late, or could never work. `group` is the one item's or transfer's. */
function tooLate(command: Command, refs: ItemRef[], gone: number, group?: QueueGroup) {
    if (command === 'pause' && group) {
        if (group.action === 'deleted') return t`Deletes can't be paused.`
        const why = refs.some((r) => r.item === '') && pauseLimit(group)
        if (why) return why
    }
    return goneWords(gone)
}

/** Does what a menu entry or button asks, for items or whole transfers. */
async function change(
    command: Command,
    refs: ItemRef[],
    groups: readonly QueueGroup[],
    undoable = false
) {
    const group = groups.find((g) => g.transfer === refs[0]?.transfer)
    let changed = 0
    await changeQueue(async () => {
        const result = await call(command, refs)
        if (!result) return
        changed = result.changed
        if (result.unsaved) {
            toastWarning(t`Done, but not saved. It could be lost if Rclone UI closes.`)
        }
        if (result.gone > 0) toastWarning(tooLate(command, refs, result.gone, group))
        else if (command === 'pause' && group?.runningFolder && refs[0]?.item === '') {
            // The rest is paused.
            const why = pauseLimit(group)
            if (why) toastWarning(why)
        }
        if (command === 'remove' && undoable && result.changed > 0) {
            offerUndo(refs, result.changed)
        }
    })
    return changed
}

/** A toast whose button puts the removed items back where they were. */
function offerUndo(refs: ItemRef[], removed: number) {
    let used = false
    const undo = () => {
        if (used) return
        used = true
        closeToast(key)
        changeQueue(async () => {
            const { changed } = await unskipItems(refs)
            const lost = removed - changed
            if (lost > 0) {
                toastWarning(
                    plural(lost, {
                        one: "# item couldn't be put back: it's too late.",
                        other: "# items couldn't be put back: it's too late.",
                    })
                )
            }
        })
    }
    const key = toastSuccess(
        plural(removed, {
            one: '# item removed from the queue',
            other: '# items removed from the queue',
        }),
        undefined,
        <Button size="sm" variant="flat" className="shrink-0" onPress={undo}>
            <Trans>Undo</Trans>
        </Button>
    )
}

/** A stop takes what waits with it, so it asks first when there is any. */
async function stop(group: QueueGroup, finishing: number) {
    const left = group.waiting + group.held
    const notes: string[] = []
    if (left > 0) {
        notes.push(
            plural(left, {
                one: "This stops the transfer. # waiting item won't be started.",
                other: "This stops the transfer. # waiting items won't be started.",
            })
        )
    }
    if (finishing > 0) notes.push(finishingWarning(finishing))
    if (notes.length > 0) {
        const confirmed = await ask(notes.join('\n\n'), {
            title: t`Stop this transfer?`,
            kind: 'warning',
            okLabel: t({ message: 'Stop', context: 'button on a running transfer' }),
            destructive: true,
        })
        if (!confirmed) return
    }
    await changeQueue(() => stopTransfer(group.transfer))
}

export default function QueuePane({
    onShow,
    onDetails,
    className,
}: {
    /** Shows a folder in a file panel. */
    onShow: (folder: string) => void
    onDetails: (transfer: string) => void
    className?: string
}) {
    const { items, groups, total, query } = usePending()
    const { queue } = useQueueState()
    const [selectingAll, setSelectingAll] = useState(false)
    const { all, query: allQuery } = usePendingRefs(selectingAll)
    useEffect(() => {
        if (allQuery.error) toastWarning(formatErrorMessage(allQuery.error))
    }, [allQuery.error])
    const live = useLiveNumbers()

    const queued = groups as QueueGroup[]
    /** Came back after the app was closed, and waits to be resumed. */
    const restored = queued.filter((g) => g.restored)
    const fromLastTime = restored.reduce((n, g) => n + Math.max(g.total - g.done - g.running, 0), 0)
    /** Paused by the user before, and left so by the banner's Resume. */
    const ownHeld = restored.reduce((n, g) => n + (g.ownHeld ?? 0), 0)
    const rows = useMemo(
        () =>
            withLive(items, queued, live).map((item) => ({
                ...item,
                source: plainPath(item.source),
                destination: plainPath(item.destination),
            })),
        [items, queued, live]
    )
    const shownGroups = useMemo(
        () =>
            queued.map((g) => ({
                ...g,
                destination: plainPath(g.destination),
                finishingSince: live[g.transfer]?.finishingSince,
            })),
        [queued, live]
    )

    const onItemCommand = (command: Command, chosen: QueueItem[]) => {
        const [first] = chosen
        if (command === 'details') onDetails(first.transfer)
        else if (command === 'show') onShow(folderOf(first.source))
        else if (command === 'copyPath') {
            clipboard
                .setText(first.source)
                .then(() => toastSuccess(t`Path copied`))
                .catch(onErrorDialog(t`Couldn't copy the path`))
        } else {
            change(
                command,
                chosen.map(({ transfer, item }) => ({ transfer, item })),
                queued,
                !endsATransfer(chosen, queued)
            )
        }
    }
    const onGroupCommand = (command: Command, group: QueueGroup) => {
        if (command === 'details') onDetails(group.transfer)
        else if (command === 'stop') stopAsking(group)
        else if (command === 'resumeHeld') resumeHeld(group)
        else change(command, [{ transfer: group.transfer, item: '' }], queued)
    }

    /** Releases the items that were paused one by one, and says when they will start. */
    const resumeHeld = async (group: QueueGroup) => {
        const count = group.held
        const whole = [{ transfer: group.transfer, item: '' }]
        if ((await change('resumeHeld', whole, queued)) === 0) return
        const later = queue?.paused
            ? t`Nothing starts until you resume all transfers.`
            : group.queuePosition > 0
              ? t`It starts when the transfer's turn comes.`
              : undefined
        toastSuccess(plural(count, { one: '# item resumed', other: '# items resumed' }), later)
    }

    const wholeRestored = () => restored.map((g) => ({ transfer: g.transfer, item: '' }))
    const removeRestored = async () => {
        const confirmed = await ask(
            plural(fromLastTime, {
                one: "# item from last time won't be transferred.",
                other: "# items from last time won't be transferred.",
            }),
            {
                title: t`Remove from the queue?`,
                kind: 'warning',
                okLabel: t`Remove`,
                destructive: true,
            }
        )
        if (confirmed) await change('remove', wholeRestored(), queued)
    }

    const stopAsking = (group: QueueGroup) => stop(group, finishingCount(live, [group.transfer]))

    const more = () => {
        if (query.hasNextPage && !query.isFetching && !query.isError) query.fetchNextPage()
    }

    return (
        <div className={cn('flex flex-col min-w-0 min-h-0', className)}>
            {queue?.paused && (
                <Notice>
                    <PauseIcon className="size-3.5 shrink-0" variant="filled" aria-hidden={true} />
                    <p className="flex-1 min-w-0 text-pretty">
                        <Trans>Paused. New transfers wait.</Trans>
                    </p>
                    <NoticeButton onPress={() => changeQueue(() => setTransfersPaused(false))}>
                        <Trans context="button that resumes all transfers">Resume</Trans>
                    </NoticeButton>
                </Notice>
            )}
            {queue?.unsaved && (
                <Notice>
                    <p className="flex-1 min-w-0 text-pretty">
                        <Trans>
                            Changes to the queue aren't saved yet and could be lost if Rclone UI
                            closes. Trying again.
                        </Trans>
                    </p>
                </Notice>
            )}
            {restored.length > 0 && (
                <Notice>
                    <p className="flex-1 min-w-0 text-pretty">
                        <Plural
                            value={fromLastTime}
                            one="# item from last time."
                            other="# items from last time."
                        />{' '}
                        {ownHeld > 0 && (
                            <>
                                <Plural
                                    value={ownHeld}
                                    one="The # you paused stays paused."
                                    other="The # you paused stay paused."
                                />{' '}
                            </>
                        )}
                        <Trans>A file that was in progress starts over.</Trans>
                    </p>
                    <NoticeButton onPress={() => changeQueue(resumeRestoredTransfers)}>
                        <Trans context="button that resumes the transfers from last time">
                            Resume
                        </Trans>
                    </NoticeButton>
                    <NoticeButton onPress={removeRestored}>
                        <Trans>Remove</Trans>
                    </NoticeButton>
                </Notice>
            )}
            {offersResumeAll(queue) && (queue?.heldByUser ?? 0) > 0 && (
                <Notice>
                    <p className="flex-1 min-w-0 text-pretty">
                        <Trans>Everything is paused.</Trans>
                    </p>
                    <NoticeButton onPress={() => changeQueue(resumeAllTransfers)}>
                        {resumeAllWords(queue?.heldByUser ?? 0)}
                    </NoticeButton>
                </Notice>
            )}
            {queue?.paused &&
                queue.unpausable.map(({ id, seq, folder }) => (
                    <Notice key={id}>
                        <p className="flex-1 min-w-0 text-pretty">
                            {folder ? (
                                <Trans>
                                    Transfer #{seq} keeps going. rclone can't pause this folder once
                                    it has started.
                                </Trans>
                            ) : (
                                <Trans>
                                    Sync #{seq} keeps going. rclone can't pause it between files.
                                </Trans>
                            )}
                        </p>
                        <NoticeButton
                            onPress={() => {
                                const group = queued.find((g) => g.transfer === id)
                                if (group) stopAsking(group)
                            }}
                        >
                            <Trans context="button on a running transfer">Stop</Trans>
                        </NoticeButton>
                    </Notice>
                ))}
            {query.isError && (
                <div className="flex items-center justify-center gap-3 px-3 py-2 text-xs">
                    <p className="text-danger wrap-anywhere">{formatErrorMessage(query.error)}</p>
                    <Button size="sm" variant="flat" onPress={() => query.refetch()}>
                        <Trans>Retry</Trans>
                    </Button>
                </div>
            )}
            {!query.isPending && (
                <TransferTable
                    view="queue"
                    label={t`Pending transfers`}
                    items={rows}
                    groups={shownGroups}
                    total={total}
                    everything={all as { refs: Chosen[]; total: number } | undefined}
                    onSelectingAll={setSelectingAll}
                    onItemCommand={onItemCommand}
                    onGroupCommand={onGroupCommand}
                    onEndReached={more}
                    emptyHint={t`Drag files from one panel onto the other to copy or move them.`}
                    className="flex-1"
                />
            )}
        </div>
    )
}

function Notice({ children }: { children: React.ReactNode }) {
    return (
        <div
            role="status"
            className="flex items-center min-h-9 gap-2 px-3 py-1 text-xs border-b shrink-0 border-divider bg-warning/10 text-warning-700 dark:text-warning-500"
        >
            {children}
        </div>
    )
}

function NoticeButton({ children, onPress }: { children: React.ReactNode; onPress: () => void }) {
    return (
        <Button
            size="sm"
            variant="flat"
            color="warning"
            className="h-6 min-w-0 px-2.5 text-xs font-medium shrink-0"
            onPress={onPress}
            data-focus-visible="false"
        >
            {children}
        </Button>
    )
}
