/**
 * The transfer list: a Queue tab with what is pending, and a Done tab with what has ended. The
 * Commander shows it beside or below its panels, and the History window over its whole width.
 */
import {
    Button,
    cn,
    Dropdown,
    DropdownItem,
    DropdownMenu,
    DropdownSection,
    DropdownTrigger,
} from '@heroui/react'
import { t } from '@lingui/core/macro'
import {
    ArrowUpRightSquare as ArrowUpRightSquareIcon,
    Check as CheckIcon,
    MoreHorizontalCircle as MoreIcon,
    Xmark as XmarkIcon,
} from '@zappicon/react'
import { type ReactNode, type Ref, useId, useState } from 'react'
import { onErrorDialog } from '../../../lib/errors'
import { formatNumber } from '../../../lib/format'
import { useSettings } from '../../../lib/settings'
import { openWindow, platform, saveText } from '../../../lib/shell'
import {
    exportPending,
    openHistory,
    useActiveTransfers,
    useLiveNumbers,
    useQueueState,
} from '../../../lib/transfers'
import DonePane, { type DonePaneHandle } from './DonePane'
import PauseButton from './PauseButton'
import QueuePane from './QueuePane'
import { finishingWords, queueWords, speedWords, timeLeft, totalsOf } from './summary'

export type TransfersTab = 'queue' | 'done'

export type Placement = 'right' | 'bottom'

const TAB_KEY = 'transfersTab'

function storedTab(): TransfersTab | null {
    const tab = globalThis.sessionStorage?.getItem(TAB_KEY)
    return tab === 'queue' || tab === 'done' ? tab : null
}

/** Makes a panel that opens show `tab`. */
export function showTransfersTab(tab: TransfersTab) {
    globalThis.sessionStorage?.setItem(TAB_KEY, tab)
}

export default function TransfersPanel({
    onShow,
    onDetails,
    onRetry,
    initialTab = 'queue',
    placement,
    onPlace,
    onClose,
    actions,
    empty,
    doneRef,
    wide,
    underBar,
    className,
}: {
    onShow: (folder: string) => void
    onDetails: (transfer: string) => void
    onRetry: (transfer: string) => void
    initialTab?: TransfersTab
    /** Where the Commander shows it, with `onPlace` to change that. */
    placement?: Placement
    onPlace?: (placement: Placement) => void
    onClose?: () => void
    /** More buttons of the header. */
    actions?: ReactNode
    /** Shown in the Done tab while nothing has ever ended. */
    empty?: ReactNode
    doneRef?: Ref<DonePaneHandle>
    wide?: boolean
    /** Below the Commander's bar, which has the summary, the pause and the button that closes. */
    underBar?: boolean
    className?: string
}) {
    const [tab, setTab] = useState<TransfersTab>(() => storedTab() ?? initialTab)
    const show = (next: TransfersTab) => {
        globalThis.sessionStorage?.setItem(TAB_KEY, next)
        setTab(next)
    }
    const { queue } = useQueueState()
    const live = useLiveNumbers()
    const { transfers: active } = useActiveTransfers()
    const { speed, eta, finishingSince } = totalsOf(live, active)
    const summary = [
        queueWords(queue),
        // rclone's average stays for a while when nothing runs.
        speed > 0 && queue?.running ? speedWords(speed) : '',
        eta > 0 ? timeLeft(eta) : '',
        finishingSince ? finishingWords(finishingSince) : '',
    ]
        .filter(Boolean)
        .join(' · ')
    const pending = (queue?.waiting ?? 0) + (queue?.held ?? 0)
    const id = useId()
    const tabs: { key: TransfersTab; label: string; count?: number }[] = [
        {
            key: 'queue',
            label: t({ message: 'Queue', comment: 'Tab: what is still to be transferred.' }),
            count: pending,
        },
        {
            key: 'done',
            label: t({
                message: 'Done',
                context: 'tab',
                comment: 'Tab: the transfers that have ended.',
            }),
        },
    ]
    const inset = wide ? 'px-4' : 'px-1.5'

    return (
        <section
            aria-label={t`Transfers`}
            data-transfers={true}
            className={cn('flex flex-col min-w-0 min-h-0 no-window-drag', className)}
        >
            <div className={cn('flex items-center h-10 gap-1 shrink-0', inset)}>
                <div role="tablist" className="flex p-0.5 gap-0.5 rounded-lg bg-default-100">
                    {tabs.map((option) => (
                        <button
                            key={option.key}
                            type="button"
                            role="tab"
                            id={`${id}-${option.key}`}
                            aria-selected={tab === option.key}
                            aria-controls={`${id}-panel`}
                            onClick={() => show(option.key)}
                            className={cn(
                                'flex items-center h-6 gap-1.5 px-2.5 text-xs font-medium rounded-md outline-hidden focus-visible:ring-2 focus-visible:ring-primary',
                                tab === option.key
                                    ? 'bg-content1 text-foreground shadow-small dark:bg-default-200'
                                    : 'text-default-500 hover:text-foreground'
                            )}
                        >
                            {option.label}
                            {!!option.count && (
                                <span className="tabular-nums text-primary font-semibold">
                                    {formatNumber(option.count)}
                                </span>
                            )}
                        </button>
                    ))}
                </div>
                <div className="flex items-center gap-0.5 ml-auto shrink-0">
                    {actions}
                    {!underBar && <PauseButton compact={true} />}
                    <MoreMenu
                        placement={placement}
                        onPlace={onPlace}
                        exportable={pending + (queue?.running ?? 0) > 0}
                    />
                    {onClose && !underBar && (
                        <Button
                            isIconOnly={true}
                            size="sm"
                            variant="light"
                            radius="md"
                            aria-label={t`Hide transfers`}
                            title={t`Hide transfers`}
                            onPress={onClose}
                            className="text-default-600"
                            data-focus-visible="false"
                        >
                            <XmarkIcon className="size-4" />
                        </Button>
                    )}
                </div>
            </div>
            <div
                role="tabpanel"
                id={`${id}-panel`}
                aria-labelledby={`${id}-${tab}`}
                className="flex flex-col flex-1 min-h-0"
            >
                {tab === 'queue' ? (
                    <>
                        {summary && !underBar && (
                            <p
                                data-look="summary"
                                className={cn(
                                    'px-4 pb-1.5 text-xs truncate shrink-0 text-default-500 tabular-nums'
                                )}
                                title={summary}
                            >
                                {summary}
                            </p>
                        )}
                        <QueuePane
                            onShow={onShow}
                            onDetails={onDetails}
                            className="flex-1 border-t border-divider"
                        />
                    </>
                ) : (
                    <DonePane
                        ref={doneRef}
                        storageKey={onClose ? 'commander' : undefined}
                        onDetails={onDetails}
                        onRetry={onRetry}
                        onShow={onShow}
                        empty={empty}
                        className="flex-1"
                    />
                )}
            </div>
        </section>
    )
}

/** Saves what is pending to a CSV file that the user picks. */
async function exportList() {
    const { text } = await exportPending()
    await saveText(text, {
        filters: [{ DisplayName: 'CSV', Pattern: '*.csv' }],
        defaultPath: `pending-transfers-${new Date().toISOString().slice(0, 10)}.csv`,
    })
}

function MoreMenu({
    placement,
    onPlace,
    exportable,
}: {
    placement?: Placement
    onPlace?: (placement: Placement) => void
    exportable: boolean
}) {
    const { settings } = useSettings()
    const unlimited = settings?.transfers.maxActive === 0
    if (!onPlace && !unlimited && !exportable) return null
    const label = t`Transfer list options`
    const run = (key: string) => {
        if (key === 'right' || key === 'bottom') onPlace?.(key)
        else if (key === 'history') openHistory().catch(onErrorDialog(t`Couldn't open the window`))
        else if (key === 'export') exportList().catch(onErrorDialog(t`Couldn't export the list`))
        else {
            openWindow('/settings?section=transfers').catch(
                onErrorDialog(t`Couldn't open the window`)
            )
        }
    }
    const check = (on: boolean) => (on ? <CheckIcon className="size-4" /> : null)
    return (
        <Dropdown shadow={platform() === 'windows' ? 'none' : undefined}>
            <DropdownTrigger>
                <Button
                    isIconOnly={true}
                    size="sm"
                    variant="light"
                    radius="md"
                    aria-label={label}
                    title={label}
                    className="text-default-600"
                    data-focus-visible="false"
                >
                    <MoreIcon className="size-4" />
                </Button>
            </DropdownTrigger>
            <DropdownMenu aria-label={label} onAction={(key) => run(String(key))}>
                {onPlace ? (
                    <DropdownSection aria-label={label} showDivider={true}>
                        <DropdownItem key="right" endContent={check(placement === 'right')}>
                            {t`Show on the right`}
                        </DropdownItem>
                        <DropdownItem key="bottom" endContent={check(placement === 'bottom')}>
                            {t`Show at the bottom`}
                        </DropdownItem>
                    </DropdownSection>
                ) : null}
                <DropdownSection aria-label={t`More`}>
                    {exportable ? (
                        <DropdownItem key="export">{t`Export list…`}</DropdownItem>
                    ) : null}
                    {unlimited ? (
                        <DropdownItem
                            key="queue"
                            description={t`Now all transfers run at once.`}
                        >{t`Limit transfers at once…`}</DropdownItem>
                    ) : null}
                    {onPlace ? (
                        <DropdownItem
                            key="history"
                            startContent={<ArrowUpRightSquareIcon className="size-4" />}
                        >
                            {t`Open History`}
                        </DropdownItem>
                    ) : null}
                </DropdownSection>
            </DropdownMenu>
        </Dropdown>
    )
}
