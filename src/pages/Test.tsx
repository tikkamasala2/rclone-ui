import { Button } from '@heroui/react'
import { Events } from '@wailsio/runtime'
import { type CSSProperties, useEffect, useMemo, useState } from 'react'
import { useAppInfo } from '../../lib/app'
import { invalidates } from '../../lib/live'
import { type CoreStatus, core } from '../../lib/shell'
import { Panel } from '../components/look/Panel'
import FileList, { ROW_GRID } from '../components/navigator/FileList'
import type { Sort } from '../components/transfers/columns'
import type { Command } from '../components/transfers/menu'
import {
    type Action,
    type HistoryItem,
    type ItemState,
    itemKey,
    type QueueGroup,
    type QueueItem,
} from '../components/transfers/rows'
import TransferTable from '../components/transfers/TransferTable'

type Sample = 'queue' | 'done' | 'core'

const WIDTHS = [280, 420, 1200]

/** Sample data for the transfer list, and the core's state. */
function Test() {
    const [sample, setSample] = useState<Sample>('queue')
    const [width, setWidth] = useState(420)
    const [files, setFiles] = useState(true)

    return (
        <main className="flex flex-col h-screen gap-2 p-2 pt-8">
            <div className="flex flex-wrap items-center gap-2 text-small">
                {(['queue', 'done', 'core'] as const).map((s) => (
                    <Button
                        key={s}
                        size="sm"
                        color={s === sample ? 'primary' : 'default'}
                        data-sample={s}
                        onPress={() => setSample(s)}
                    >
                        {s}
                    </Button>
                ))}
                {WIDTHS.map((w) => (
                    <Button
                        key={w}
                        size="sm"
                        color={w === width ? 'primary' : 'default'}
                        data-width={w}
                        onPress={() => setWidth(w)}
                    >
                        {w}
                    </Button>
                ))}
                <Button size="sm" data-files={true} onPress={() => setFiles((f) => !f)}>
                    file list
                </Button>
            </div>
            {sample === 'core' ? (
                <CoreState />
            ) : (
                <div className="flex justify-center flex-1 min-h-0 gap-4">
                    {files && <FileListSample />}
                    <Panel className="flex flex-col overflow-hidden shrink-0">
                        <div style={{ width }} className="h-full" data-sample-list={true}>
                            {sample === 'queue' ? <QueueSample /> : <DoneSample />}
                        </div>
                    </Panel>
                </div>
            )}
        </main>
    )
}

const FILE_COLUMNS = '2.25rem minmax(140px, 1fr) 6rem 8.5rem 0.75rem'
const NARROW_COLUMNS = '2.25rem minmax(140px, 1fr) 5.5rem 0.75rem'

/** The Commander's file list, to compare the transfer list with. */
function FileListSample() {
    const items = useMemo(
        () =>
            Array.from({ length: 30 }, (_, i) => {
                const name = nameAt(i)
                return {
                    key: `f${i}`,
                    name,
                    fullPath: `/Users/me/Pictures/${name}`,
                    isDir: name === 'trip',
                    size: 8e7 + i * 1e5,
                    modTime: new Date(Date.now() - i * 8.64e7).toISOString(),
                    isSelected: i === 2,
                    isFavorited: false,
                }
            }),
        []
    )
    const selected = useMemo(() => new Set(['f2']), [])
    return (
        <Panel className="flex flex-col flex-1 max-w-xl min-w-0 overflow-hidden @container">
            <div
                className="flex flex-col flex-1 min-h-0"
                style={
                    {
                        '--file-columns': FILE_COLUMNS,
                        '--file-columns-compact': NARROW_COLUMNS,
                        '--rows-min': '0px',
                        '--rows-min-compact': '0px',
                    } as CSSProperties
                }
            >
                <div
                    className={`grid items-center h-8 px-1.5 border-b border-divider text-xs font-medium text-default-500 ${ROW_GRID}`}
                >
                    <span />
                    <span className="pl-2.5">Name</span>
                    <span className="pr-3 text-right">Size</span>
                    <span className="@max-lg:hidden">Last Modified</span>
                </div>
                <div className="flex-1 min-h-0">
                    <FileList
                        items={items}
                        isLoading={false}
                        error={null}
                        selectedKeys={selected}
                        onToggleSelect={() => undefined}
                        onNavigate={() => undefined}
                        allowMultiple={true}
                        listHeight={window.innerHeight - 110}
                    />
                </div>
            </div>
        </Panel>
    )
}

const ACTIONS: Action[] = [
    'copied',
    'moved',
    'synced',
    'downloaded',
    'deleted',
    'renamed',
    'cleaned',
]

const NAMES = [
    'IMG_01.mov',
    'IMG_02.jpg',
    'trip',
    'A very long file name that cannot possibly fit in one column of a sidebar (final, really).pdf',
    'backup.tar.gz',
    'notes.md',
    'Ünïcodé — 写真.png',
]

const nameAt = (i: number) => NAMES[i % NAMES.length]

const group = (
    over: Partial<QueueGroup> & Pick<QueueGroup, 'transfer' | 'seq' | 'action'>
): QueueGroup => ({
    operation: 'copy',
    destination: 'gdrive:Photos',
    waiting: 0,
    held: 0,
    running: 0,
    done: 0,
    total: 0,
    queuePosition: 0,
    wholeHeld: false,
    pausable: true,
    runningFolder: false,
    restored: false,
    ...over,
})

function sampleQueue(): { items: QueueItem[]; groups: QueueGroup[] } {
    const groups = [
        group({ transfer: 'a', seq: 41, action: 'copied', done: 8, total: 35, held: 1 }),
        group({ transfer: 'b', seq: 42, action: 'synced', operation: 'sync', total: 3 }),
        group({
            transfer: 'c',
            seq: 43,
            action: 'moved',
            operation: 'move',
            destination: 'dropbox:A folder with a very long name/and another one inside it',
            queuePosition: 1,
            total: 4962,
        }),
    ]
    const counts = [35, 3, 4962]
    const states: ItemState[] = [
        'running',
        'running',
        'running',
        'listing',
        'held',
        'failed',
        'skipped',
        'done',
    ]
    const items = groups.flatMap((g, n) =>
        Array.from({ length: counts[n] }, (_, i): QueueItem => {
            const state: ItemState = n === 2 ? 'waiting' : (states[i] ?? 'waiting')
            const name = nameAt(i)
            const size = name === 'trip' ? 1.2e9 : i === 3 ? -1 : 8e7 + i * 1e5
            return {
                transfer: g.transfer,
                item: String(i),
                seq: g.seq,
                action: g.action,
                name,
                source: `/Users/me/Pictures/${name}`,
                destination: g.destination,
                folder: name === 'trip',
                size,
                state,
                movable: g.action !== 'synced',
                bytes: state === 'running' && i !== 2 ? size * (0.62 - i / 2) : undefined,
                speed: state === 'running' && i !== 2 ? 4e6 - i * 2e6 : undefined,
            }
        })
    )
    return { items, groups }
}

const said = (command: Command, what: string) => console.log('[test]', command, what)

function QueueSample() {
    const [{ items, groups }, setQueue] = useState(sampleQueue)
    const change = (keys: Set<string>, command: Command) =>
        setQueue((q) => ({
            groups: q.groups,
            items: q.items.flatMap((item) => {
                if (!keys.has(itemKey(item))) return [item]
                if (command === 'remove') return []
                if (command === 'pause') return [{ ...item, state: 'held' as const }]
                if (command === 'resume') return [{ ...item, state: 'waiting' as const }]
                return [item]
            }),
        }))
    return (
        <TransferTable
            view="queue"
            label="Queue sample"
            items={items}
            groups={groups}
            total={items.length}
            onItemCommand={(command, chosen) => {
                said(command, chosen.map(itemKey).join(' '))
                change(new Set(chosen.map(itemKey)), command)
            }}
            onGroupCommand={(command, g) => said(command, g.transfer)}
        />
    )
}

function sampleHistory(): HistoryItem[] {
    const states = ['completed', 'failed', 'stopped', 'interrupted'] as const
    const now = Date.now()
    return Array.from({ length: 300 }, (_, i): HistoryItem => {
        const action = ACTIONS[i % ACTIONS.length]
        const state = states[Math.floor(i / ACTIONS.length) % states.length]
        const name = action === 'deleted' && i % 2 ? 'trip' : nameAt(i)
        const whole = action === 'deleted' || action === 'renamed' || action === 'cleaned'
        return {
            key: `h${i}`,
            transfer: `t${Math.floor(i / 5)}`,
            seq: 400 - Math.floor(i / 5),
            action,
            name,
            source: `/Users/me/Pictures/${name}`,
            destination: whole ? '' : 'gdrive:Photos/2026',
            folder: name === 'trip',
            files: name === 'trip' ? 5798 : 1,
            size: whole ? null : 8e7 + i * 1e6,
            durationMs: i % 11 === 0 ? null : 4000 + i * 900,
            state,
            error: state === 'failed' ? 'permission denied' : '',
            endedAt: now - i * 3_600_000 * 2,
            origin: { kind: 'commander' },
            dryRun: i % 17 === 3,
        }
    })
}

function DoneSample() {
    const [items] = useState(sampleHistory)
    const [sort, setSort] = useState<Sort>({ key: 'finished', desc: true })
    const shown = useMemo(() => {
        const by = (i: HistoryItem) =>
            ({
                finished: i.endedAt,
                name: i.name,
                size: i.size ?? -1,
                duration: i.durationMs ?? -1,
                action: i.action,
                destination: i.destination,
            })[sort.key]
        return [...items].sort(
            (a, b) => (by(a) < by(b) ? -1 : by(a) > by(b) ? 1 : 0) * (sort.desc ? -1 : 1)
        )
    }, [items, sort])
    return (
        <TransferTable
            view="done"
            label="Done sample"
            items={shown}
            sort={sort}
            onSort={setSort}
            onItemCommand={(command, chosen) => said(command, chosen.map((i) => i.key).join(' '))}
            endNote="Rclone UI keeps the last 500 transfers and up to 1,000 files of each."
        />
    )
}

function CoreState() {
    const [status, setStatus] = useState<CoreStatus | null>(null)
    const [events, setEvents] = useState<{ name: string; data: unknown }[]>([])
    const infoQuery = useAppInfo()

    useEffect(() => core.onState(setStatus), [])
    useEffect(() => {
        const names = [...Object.keys(invalidates), 'core.resync', 'config.changed']
        const offs = names.map((name) =>
            Events.On(name, (e) =>
                setEvents((prev) => [{ name: e.name, data: e.data }, ...prev].slice(0, 50))
            )
        )
        return () => {
            for (const off of offs) off()
        }
    }, [])

    return (
        <div className="flex flex-col min-h-0 gap-4 p-4 overflow-auto font-mono text-small">
            <section>
                <h2 className="font-bold">Core</h2>
                <pre>{JSON.stringify(status, null, 2)}</pre>
            </section>
            <section>
                <h2 className="font-bold">app.Info</h2>
                <pre>
                    {infoQuery.error
                        ? String(infoQuery.error)
                        : JSON.stringify(infoQuery.data, null, 2)}
                </pre>
            </section>
            <section>
                <h2 className="font-bold">Events</h2>
                <ul>
                    {events.map((e, i) => (
                        <li key={`${e.name}-${i}`}>
                            {e.name} {JSON.stringify(e.data)}
                        </li>
                    ))}
                </ul>
            </section>
        </div>
    )
}

export default Test
