import { cn } from '@heroui/react'
import { t } from '@lingui/core/macro'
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
import type { StatusKind } from '../../components/look/Status'
import { WINDOWS, type WindowLook } from '../../routes'
import { type NamedOrigin, operationLabel } from './describe'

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

export const STANDING_KIND: Record<string, StatusKind> = {
    completed: 'success',
    failed: 'danger',
    stopped: 'idle',
    interrupted: 'warning',
}
