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
import { useId, useMemo, useRef, useState } from 'react'
import { formatErrorMessage, onErrorDialog } from '../../../lib/errors'
import type { OperationName } from '../../../lib/operations'
import { openWindow, platform } from '../../../lib/shell'
import { useActiveTransfers, useLiveNumbers } from '../../../lib/transfers'
import { matches } from '../../../lib/transfers/ended'
import { inRunningOrder } from '../../../lib/transfers/queue'
import EmptyState from '../../components/EmptyState'
import { Steps } from '../../components/list/ListWindow'
import { toneButton } from '../../components/look/buttons'
import { IconTile } from '../../components/look/IconTile'
import { WindowHeader } from '../../components/look/WindowHeader'
import StopAllButton from '../../components/StopAllButton'
import { QueueHint, useTransferMenu } from '../../components/TransferQueue'
import DonePane, { type DonePaneHandle } from '../../components/transfers/DonePane'
import { WINDOWS } from '../../routes'
import { operationLabel } from './describe'
import { RunningRow, toRow } from './rows'
import { readShown } from './shown'

const LOOK = WINDOWS.history

export default function HistoryList({
    onSelect,
    onRetry,
}: {
    onSelect: (id: string) => void
    onRetry: (id: string) => void
}) {
    const { transfers: active, query: activeQuery } = useActiveTransfers()
    const progress = useLiveNumbers()
    const [search, setSearch] = useState(() => readShown().search.trim())
    const runningId = useId()

    const runningRows = useMemo(
        () =>
            active
                .filter((transfer) => matches(transfer, search, operationLabel(transfer.operation)))
                .sort(inRunningOrder)
                .map((transfer) => toRow(transfer, progress[transfer.id] ?? transfer.live)),
        [active, search, progress]
    )
    const transferMenu = useTransferMenu(active, onSelect)

    // While the past list is scrolled, the rows above it keep their height, so that a transfer
    // that ends doesn't move it.
    const running = useRef<HTMLElement>(null)
    const [held, setHeld] = useState<number | null>(null)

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

    const count = active.length
    const showRunning = held === null ? runningRows.length > 0 : held > 0

    return (
        <div className="flex flex-col flex-1 min-h-0">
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

            {showRunning && (
                <section
                    ref={running}
                    aria-labelledby={runningId}
                    className="@container flex flex-col max-h-[40%] px-2.5 pb-2 mb-2 overflow-y-auto border-b shrink-0 border-divider"
                    style={held === null ? undefined : { height: held }}
                >
                    <div className="flex items-center justify-between min-h-8 px-2.5 gap-2 shrink-0">
                        <h2 id={runningId} className="text-xs font-semibold text-default-500">
                            <Trans>Running now</Trans>{' '}
                            <span className="font-normal tabular-nums text-default-400">
                                {runningRows.length}
                            </span>
                        </h2>
                        <StopAllButton transfers={active} />
                    </div>
                    <QueueHint transfers={active} />
                    <ul className="flex flex-col">
                        {runningRows.map((row) => (
                            <li key={row.id}>
                                <RunningRow
                                    row={row}
                                    onSelect={onSelect}
                                    onMenu={transferMenu.open}
                                />
                            </li>
                        ))}
                    </ul>
                </section>
            )}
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

            <div
                className="flex flex-col flex-1 min-h-0 pb-2"
                onScrollCapture={(event) => {
                    const { scrollTop } = event.target as Element
                    if (scrollTop === 0) setHeld(null)
                    else if (held === null) {
                        setHeld(running.current?.getBoundingClientRect().height ?? 0)
                    }
                }}
            >
                <DonePane
                    ref={done}
                    className="flex-1"
                    onDetails={onSelect}
                    onRetry={onRetry}
                    onSearch={setSearch}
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
            </div>
            {transferMenu.menu}
        </div>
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
