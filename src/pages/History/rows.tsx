import { Button, Chip, cn } from '@heroui/react'
import { t } from '@lingui/core/macro'
import { Trans } from '@lingui/react/macro'
import {
    ArchiveBox as ArchiveBoxIcon,
    ArrowRotateRight as ArrowRotateRightIcon,
    Clock as ClockIcon,
    DiagramTree as DiagramTreeIcon,
    FloppyDisk as FloppyDiskIcon,
    FolderConnection as FolderConnectionIcon,
    LayerGroup as LayerGroupIcon,
    Page as PageIcon,
    PenLine as PenLineIcon,
    SparklesAi as SparklesAiIcon,
} from '@zappicon/react'
import { memo } from 'react'
import type * as Core from '../../../lib/core/types'
import { formatBytes, formatNumber } from '../../../lib/format'
import { percent } from '../../../lib/transfers/rows'
import type { StatusKind } from '../../components/look/Status'
import { ToneProgress } from '../../components/look/ToneProgress'
import { placeWords, startNow } from '../../components/TransferQueue'
import { WINDOWS, type WindowLook } from '../../routes'
import { type NamedOrigin, operationLabel, pathsOf, statusOf } from './describe'

type Transfer = Core.Transfers.Transfer
type Icon = typeof PageIcon

export function ArrowRotateLeftIcon({ className }: { className?: string }) {
    return <ArrowRotateRightIcon className={cn('-scale-x-100', className)} />
}

export function lookOfOperation(operation: string): WindowLook {
    switch (operation) {
        case 'copy':
        case 'move':
        case 'sync':
        case 'bisync':
        case 'delete':
        case 'purge':
        case 'download':
            return WINDOWS[operation]
        case 'delete-folder':
            return { ...WINDOWS.delete, title: operationLabel(operation) }
        case 'cleanup':
            return { title: operationLabel(operation), icon: ArchiveBoxIcon, tone: 'graphite' }
        case 'save':
            return { title: operationLabel(operation), icon: FloppyDiskIcon, tone: 'blue' }
        case 'rename':
            return { title: operationLabel(operation), icon: PenLineIcon, tone: 'graphite' }
        default:
            return { title: operationLabel(operation), icon: PageIcon, tone: 'graphite' }
    }
}

export const ORIGINS: Record<NamedOrigin, { label: string; icon: Icon }> = {
    schedule: {
        label: t({
            message: 'Schedule',
            context: 'where a transfer was started from',
            comment: 'A noun: the schedule that started the transfer.',
        }),
        icon: ClockIcon,
    },
    template: {
        label: t({ message: 'Template', comment: 'A noun: a saved set of paths and options.' }),
        icon: LayerGroupIcon,
    },
    commander: { label: WINDOWS.commander.title, icon: DiagramTreeIcon },
    watcher: {
        label: t({ message: 'Watcher', comment: 'A noun: a watcher runs a transfer on a change.' }),
        icon: FolderConnectionIcon,
    },
    agent: {
        label: t({
            message: 'Agent',
            comment: 'A noun: the AI agent, such as Claude Code, that started the transfer.',
        }),
        icon: SparklesAiIcon,
    },
}

export type Row = Transfer & {
    isActive: boolean
    bytes: number
    totalBytes: number
    speed: number
    progress: number
    status: string
}

export function toRow(transfer: Transfer, live: Core.Bus.TransferProgress | null | undefined): Row {
    const numbers = transfer.state === 'running' ? live : undefined
    const bytes = numbers?.bytes ?? transfer.stats?.bytes ?? 0
    const totalBytes = numbers?.totalBytes ?? transfer.stats?.totalBytes ?? 0
    return {
        ...transfer,
        isActive: transfer.endedAt === null,
        bytes,
        totalBytes,
        speed: numbers?.speed ?? 0,
        progress: transfer.state === 'completed' ? 100 : percent(bytes, totalBytes),
        status: statusOf(transfer, numbers),
    }
}

export const STANDING_KIND: Record<string, StatusKind> = {
    completed: 'success',
    failed: 'danger',
    stopped: 'idle',
    interrupted: 'warning',
}

function DryRun() {
    return (
        <Chip size="sm" variant="flat" color="warning" className="h-5 shrink-0">
            <Trans comment="A transfer that only showed what it would do, without changing files.">
                Dry run
            </Trans>
        </Chip>
    )
}

/** A queued or running transfer, as one row of the height of a file's. */
export const RunningRow = memo(function RunningRow({
    row,
    onSelect,
    onMenu,
}: {
    row: Row
    onSelect: (id: string) => void
    onMenu: (id: string, x: number, y: number) => void
}) {
    const look = lookOfOperation(row.operation)
    const queued = row.state === 'queued'
    const seq = row.seq
    const position = row.queuePosition ?? 0
    const share = queued || row.totalBytes === 0 ? null : row.progress / 100
    const { from, to, arrow, full } = pathsOf(row)
    const paths = to ? `${from} ${arrow} ${to}` : from
    const percentText = share === null ? '' : formatNumber(share, { style: 'percent' })
    // Until the total is known, what the transfer is doing: listing or checking.
    const standing = queued
        ? t({ message: 'Queued', context: 'state of a transfer' })
        : percentText || row.status
    const speed = !queued && row.speed > 0 ? `${formatBytes(row.speed)}/s` : ''
    return (
        // The row's button lies over its contents, and the actions lie over that button.
        <div
            onContextMenu={(e) => {
                e.preventDefault()
                onMenu(row.id, e.clientX, e.clientY)
            }}
            className="relative flex items-center h-9 gap-2.5 pl-2.5 pr-1 rounded-lg hover:bg-default-100 dark:hover:bg-white/6 has-[[data-row]:focus-visible]:ring-2 has-[[data-row]:focus-visible]:ring-inset has-[[data-row]:focus-visible]:ring-primary"
        >
            <button
                type="button"
                data-row={true}
                onClick={() => onSelect(row.id)}
                title={[full, row.status].filter(Boolean).join('\n')}
                className="absolute inset-0 z-[1] outline-none rounded-[inherit]"
            >
                <span className="sr-only">
                    {operationLabel(row.operation)} #{seq} {paths} {standing}
                </span>
            </button>
            <look.icon className="size-4 shrink-0 text-default-500" />
            <span
                aria-hidden={true}
                className="flex items-baseline flex-1 min-w-0 gap-1.5 text-[13px]"
            >
                <span className="font-medium shrink-0 tabular-nums">#{seq}</span>
                <span className="truncate">
                    <span className="@max-xl:hidden">{operationLabel(row.operation)} </span>
                    <span className="text-default-500">{paths}</span>
                </span>
                {row.isDryRun && <DryRun />}
            </span>
            {position > 0 && (
                <span className="text-xs whitespace-nowrap text-default-500 tabular-nums @max-xl:hidden">
                    {placeWords(position)}
                </span>
            )}
            {speed && (
                <span className="text-xs whitespace-nowrap text-default-500 tabular-nums @max-md:hidden">
                    {speed}
                </span>
            )}
            <span
                aria-hidden={true}
                className="text-xs text-right truncate min-w-9 max-w-36 text-default-500 tabular-nums"
            >
                {standing}
            </span>
            {position > 0 && (
                <Button
                    size="sm"
                    variant="flat"
                    onPress={() => startNow(row.id)}
                    aria-label={t`Start #${seq} now`}
                    className="relative z-10 h-6 shrink-0 @max-md:hidden"
                    data-focus-visible="false"
                >
                    <Trans>Start now</Trans>
                </Button>
            )}
            <Button
                isIconOnly={true}
                size="sm"
                variant="light"
                aria-label={t`Actions for #${seq}`}
                onPress={(e) => {
                    const box = e.target.getBoundingClientRect()
                    onMenu(row.id, box.left, box.bottom)
                }}
                className="relative z-10 w-6 h-6 min-w-6 shrink-0 text-default-500"
            >
                <span aria-hidden={true} className="text-lg leading-none">
                    ⋯
                </span>
            </Button>
            {!queued && (
                <ToneProgress
                    tone={look.tone}
                    label={t`Progress of #${seq}`}
                    value={share ?? undefined}
                    className="absolute bottom-0 h-0.5 inset-x-2.5 w-auto"
                />
            )}
        </div>
    )
})
