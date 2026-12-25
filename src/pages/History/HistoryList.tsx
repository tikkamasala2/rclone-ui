import {
    Button,
    cn,
    Dropdown,
    DropdownItem,
    DropdownMenu,
    DropdownTrigger,
    Tooltip,
} from '@heroui/react'
import { plural, t } from '@lingui/core/macro'
import { Trans } from '@lingui/react/macro'
import { ArrowsRotate as ArrowsRotateIcon, Plus as PlusIcon } from '@zappicon/react'
import { useLayoutEffect, useRef, useState } from 'react'
import { formatErrorMessage, onErrorDialog } from '../../../lib/errors'
import type { OperationName } from '../../../lib/operations'
import { openWindow, platform } from '../../../lib/shell'
import { useActiveTransfers } from '../../../lib/transfers'
import EmptyState from '../../components/EmptyState'
import { Steps } from '../../components/list/ListWindow'
import { toneButton } from '../../components/look/buttons'
import { IconTile } from '../../components/look/IconTile'
import { WindowHeader } from '../../components/look/WindowHeader'
import StopAllButton from '../../components/StopAllButton'
import { WIDE_AT } from '../../components/transfers/columns'
import type { DonePaneHandle } from '../../components/transfers/DonePane'
import TransfersPanel from '../../components/transfers/TransfersPanel'
import { WINDOWS } from '../../routes'

const LOOK = WINDOWS.history

export default function HistoryList({
    onSelect,
    onRetry,
}: {
    onSelect: (id: string) => void
    onRetry: (id: string) => void
}) {
    const { transfers: active, query: activeQuery } = useActiveTransfers()
    const done = useRef<DonePaneHandle>(null)
    const [refreshing, setRefreshing] = useState(false)
    const refresh = async () => {
        setRefreshing(true)
        try {
            await Promise.all([done.current?.refresh(), activeQuery.refetch()])
        } finally {
            setRefreshing(false)
        }
    }
    const rootRef = useRef<HTMLDivElement>(null)
    const [wide, setWide] = useState(true)
    useLayoutEffect(() => {
        const root = rootRef.current
        if (!root) return
        const observer = new ResizeObserver(([entry]) => {
            if (entry.contentRect.width > 0) setWide(entry.contentRect.width >= WIDE_AT)
        })
        observer.observe(root)
        return () => observer.disconnect()
    }, [])

    const count = active.length

    return (
        <div ref={rootRef} className="flex flex-col flex-1 min-h-0">
            <div className="px-4 pt-3 pb-2 shrink-0 max-sm:px-2">
                <WindowHeader
                    look={LOOK}
                    description={
                        <span className="tabular-nums max-sm:hidden">
                            {count > 0
                                ? plural(count, {
                                      one: '# running now. See every transfer with its progress and result.',
                                      other: '# running now. See every transfer with its progress and result.',
                                  })
                                : t`See your transfers with their progress and result.`}
                        </span>
                    }
                    actions={
                        <Tooltip content={t`Refresh`} color="foreground">
                            <Button
                                isIconOnly={true}
                                size="sm"
                                variant="flat"
                                aria-label={t`Refresh`}
                                onPress={refresh}
                                data-focus-visible="false"
                            >
                                <ArrowsRotateIcon
                                    className={cn('size-4', refreshing && 'animate-spin')}
                                />
                            </Button>
                        </Tooltip>
                    }
                />
            </div>

            {activeQuery.isError && (
                <div className="flex items-center justify-center gap-3 px-4 pb-2 text-sm">
                    <p className="text-danger">{formatErrorMessage(activeQuery.error)}</p>
                    <Button
                        size="sm"
                        variant="flat"
                        isLoading={activeQuery.isFetching}
                        onPress={() => activeQuery.refetch()}
                        data-focus-visible="false"
                    >
                        <Trans>Retry</Trans>
                    </Button>
                </div>
            )}

            {/* The first tab depends on whether anything is open. */}
            {!activeQuery.isPending && (
                <TransfersPanel
                    className="flex-1 pb-2"
                    wide={wide}
                    initialTab={count > 0 ? 'queue' : 'done'}
                    doneRef={done}
                    onDetails={onSelect}
                    onRetry={onRetry}
                    onShow={showFolder}
                    actions={<StopAllButton transfers={active} />}
                    empty={
                        count === 0 && activeQuery.isSuccess ? (
                            // Centred, and scrolled from its top when it is taller than the window.
                            <div className="flex-1 min-h-0 overflow-y-auto">
                                <EmptyState
                                    icon={LOOK.icon}
                                    tone={LOOK.tone}
                                    title={t`Nothing has moved yet`}
                                    description={t`Every operation you start shows up here. Your history stays after a restart.`}
                                    className="h-auto min-h-full py-8"
                                    actions={<StartTransfer />}
                                >
                                    <Steps steps={STEPS} tone={LOOK.tone} />
                                </EmptyState>
                            </div>
                        ) : undefined
                    }
                />
            )}
        </div>
    )
}

function showFolder(folder: string) {
    openWindow(`/commander?path=${encodeURIComponent(folder)}`).catch(
        onErrorDialog(t`Couldn't open the window`)
    )
}

const STEPS = [
    t`Start a copy, a sync or another operation.`,
    t`Follow its progress here while it runs.`,
    t`Come back to see what moved or failed, and retry.`,
]

const OPERATIONS = [
    'copy',
    'move',
    'sync',
    'bisync',
    'download',
    'delete',
    'purge',
] as const satisfies readonly OperationName[]

function StartTransfer() {
    return (
        <Dropdown shadow={platform() === 'windows' ? 'none' : undefined}>
            <DropdownTrigger>
                <Button
                    color="primary"
                    className={toneButton(LOOK.tone)}
                    startContent={<PlusIcon className="size-4" />}
                >
                    <Trans>Start a transfer</Trans>
                </Button>
            </DropdownTrigger>
            <DropdownMenu
                aria-label={t`Which operation to start`}
                onAction={(key) => {
                    openWindow(`/${String(key)}`).catch(onErrorDialog(t`Couldn't open the window`))
                }}
            >
                {OPERATIONS.map((operation) => {
                    const look = WINDOWS[operation]
                    return (
                        <DropdownItem
                            key={operation}
                            startContent={<IconTile icon={look.icon} tone={look.tone} size="sm" />}
                        >
                            {look.title}
                        </DropdownItem>
                    )
                })}
            </DropdownMenu>
        </Dropdown>
    )
}
