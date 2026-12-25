// A <fieldset> can't be a flex row everywhere, and these are toolbars of toggles.
// biome-ignore-all lint/a11y/useSemanticElements: see above.

/**
 * The past transfers: a filter by action and by how they ended, a search, and a compact list of
 * their files or of the transfers themselves, sorted by the core. It is as wide as what holds
 * it, from a sidebar of 280 px to the History window.
 */
import {
    Button,
    cn,
    Dropdown,
    DropdownItem,
    DropdownMenu,
    DropdownSection,
    DropdownTrigger,
    Input,
    Skeleton,
} from '@heroui/react'
import { plural, t } from '@lingui/core/macro'
import { Trans } from '@lingui/react/macro'
import {
    AngleDownSmall as AngleDownSmallIcon,
    Check as CheckIcon,
    Filter as FilterIcon,
    Search as SearchIcon,
    SortDownUp as SortIcon,
} from '@zappicon/react'
import {
    type ReactNode,
    type Ref,
    useEffect,
    useImperativeHandle,
    useLayoutEffect,
    useMemo,
    useRef,
    useState,
} from 'react'
import type * as Core from '../../../lib/core/types'
import { formatErrorMessage, onErrorDialog } from '../../../lib/errors'
import { formatNumber } from '../../../lib/format'
import { usePref, usePrefsLoaded } from '../../../lib/prefs'
import { clipboard, openWindow, platform } from '../../../lib/shell'
import {
    ACTION_GROUPS,
    actionsOf,
    countOf,
    folderOf,
    type HistoryAction,
    type HistoryState,
    type HistoryView,
    hasDurations,
    NEWEST_FIRST,
    plainPath,
    sameActions,
    sortOf,
    useHistory,
} from '../../../lib/transfers/history'
import { readShown, saveShown } from '../../pages/History/shown'
import { IconTile } from '../look/IconTile'
import { toastSuccess } from '../toast'
import { columnLabel, nextSort, type Sort, type SortKey, WIDE_AT } from './columns'
import type { Command } from './menu'
import { type Action, endedWord, type HistoryItem } from './rows'
import TransferTable from './TransferTable'

const SEARCH_PAUSE = 250

/** The single actions of the menu. Cleanups are under "Renames & other". */
const SINGLE: readonly HistoryAction[] = [
    'copied',
    'moved',
    'synced',
    'downloaded',
    'deleted',
    'renamed',
]

export type DonePaneHandle = { refresh: () => Promise<void> }

export default function DonePane({
    onDetails,
    onRetry,
    onShow,
    onSearch,
    empty,
    storageKey,
    ref,
    className,
}: {
    onDetails: (transfer: string) => void
    onRetry: (transfer: string) => void
    /** Shows a folder here. By default the Commander's window is opened at it. */
    onShow?: (folder: string) => void
    /** Told what is searched for, so that the page can filter its own rows alike. */
    onSearch?: (search: string) => void
    /** Shown instead of everything while nothing has ever ended. */
    empty?: ReactNode
    /** Where the view, the state and the search are kept while the window is open. */
    storageKey?: string
    ref?: Ref<DonePaneHandle>
    className?: string
}) {
    const rootRef = useRef<HTMLDivElement>(null)
    const [width, setWidth] = useState(0)
    useLayoutEffect(() => {
        const root = rootRef.current
        if (!root) return
        setWidth(root.getBoundingClientRect().width)
        const observer = new ResizeObserver((entries) => {
            for (const entry of entries) setWidth(entry.contentRect.width)
        })
        observer.observe(root)
        return () => observer.disconnect()
    }, [])
    const wide = width >= WIDE_AT

    const [initial] = useState(() => readShown(storageFor(storageKey)))
    const [view, setView] = useState<HistoryView>(initial.view)
    const [state, setState] = useState<HistoryState>(initial.state)
    const [search, setSearch] = useState(initial.search)
    const [searched, setSearched] = useState(initial.search.trim())
    useEffect(() => {
        const timer = setTimeout(() => setSearched(search.trim()), SEARCH_PAUSE)
        return () => clearTimeout(timer)
    }, [search])
    useEffect(
        () => saveShown({ view, state, search }, storageFor(storageKey)),
        [view, state, search, storageKey]
    )
    const told = useRef(onSearch)
    useLayoutEffect(() => {
        told.current = onSearch
    })
    useEffect(() => told.current?.(searched), [searched])

    const prefsLoaded = usePrefsLoaded()
    const [storedActions, setStoredActions] = usePref('doneActions')
    const [storedSort, setStoredSort] = usePref('doneSort')
    const actions = actionsOf(storedActions)
    const chosenSort = sortOf(storedSort)
    const durations = hasDurations(view, actions)
    // The files of a transfer have no time taken to sort by.
    const sort = chosenSort.key === 'duration' && !durations ? NEWEST_FIRST : chosenSort

    const history = useHistory(
        prefsLoaded ? { view, actions, state, search: searched, sort } : null
    )
    const { store, ask, total, counts, failed, error, loading } = history
    useImperativeHandle(ref, () => ({ refresh: () => store.refresh() }), [store])

    const failedToSave = onErrorDialog(t`Couldn't save the setting`)
    const show = (next: readonly HistoryAction[]) => {
        setStoredActions([...next]).catch(failedToSave)
    }
    const changeSort = (next: Sort) => {
        setStoredSort(next).catch(failedToSave)
        if (next.key === 'duration' && !hasDurations(view, actions)) setView('operations')
    }
    const clear = () => {
        setState('')
        setSearch('')
        setSearched('')
    }

    const command = (asked: Command, items: HistoryItem[]) => {
        const [first] = items
        switch (asked) {
            case 'details':
                onDetails(first.transfer)
                break
            case 'retry':
                onRetry(first.transfer)
                break
            case 'copyPath':
                clipboard
                    .setText(items.map((i) => i.destination || i.source).join('\n'))
                    .then(() =>
                        toastSuccess(
                            plural(items.length, { one: 'Path copied', other: '# paths copied' })
                        )
                    )
                    .catch(onErrorDialog(t`Couldn't copy the path`))
                break
            case 'show':
                if (onShow) onShow(folderShown(first))
                else
                    openWindow(`/commander?path=${encodeURIComponent(folderShown(first))}`).catch(
                        onErrorDialog(t`Couldn't open the window`)
                    )
                break
        }
    }

    const items = useMemo(() => history.items.map(shownItem), [history.items])
    const filtered = !!ask && (ask.state !== '' || ask.search !== '')
    const settled = ask !== null
    const everything = settled ? countOf(counts, []) : 0

    let body: ReactNode
    if (!settled) {
        body = <RowsSkeleton />
    } else if (error && items.length === 0) {
        body = (
            <Problem error={error} retrying={loading} onRetry={store.refresh} className="flex-1" />
        )
    } else if (items.length === 0 && filtered) {
        body = (
            <div className="flex flex-col items-center justify-center flex-1 min-h-0 gap-3 px-6 text-center">
                <IconTile icon={SearchIcon} tone="graphite" size="lg" />
                <p className="text-sm font-semibold">
                    <Trans>No transfers match</Trans>
                </p>
                <Button size="sm" variant="flat" onPress={clear} data-focus-visible="false">
                    <Trans>Clear filters</Trans>
                </Button>
            </div>
        )
    } else {
        const files = formatNumber(1000)
        const kept = formatNumber(500)
        body = (
            <TransferTable
                // Another filter starts at the top.
                key={`${ask.view} ${ask.actions.join()} ${ask.state} ${ask.search}`}
                view="done"
                label={t`Past transfers`}
                items={items}
                sort={ask.sort}
                durations={hasDurations(ask.view, ask.actions)}
                onSort={changeSort}
                onItemCommand={command}
                onEndReached={store.more}
                endNote={
                    items.length >= total ? (
                        <span
                            title={t`Rclone UI keeps the last ${kept} transfers and up to ${files} files of each.`}
                        >
                            {wide ? (
                                <Trans>
                                    Rclone UI keeps the last {kept} transfers and up to {files}{' '}
                                    files of each.
                                </Trans>
                            ) : (
                                <Trans>Keeps the last {kept} transfers.</Trans>
                            )}
                        </span>
                    ) : undefined
                }
                className="flex-1"
            />
        )
    }

    const nothing = empty && settled && !error && !filtered && everything === 0 && !search

    return (
        <div ref={rootRef} className={cn('flex flex-col min-w-0 min-h-0', className)}>
            {nothing ? (
                empty
            ) : (
                <>
                    <div
                        className={cn(
                            'flex flex-wrap items-center gap-x-2 gap-y-1.5 shrink-0 pb-1.5',
                            wide ? 'px-4' : 'px-1.5'
                        )}
                    >
                        <ActionFilter
                            actions={actions}
                            counts={counts}
                            failed={failed}
                            settled={settled}
                            wide={wide}
                            onChange={show}
                        />
                        <div className={cn('flex items-center gap-2', wide ? 'grow' : 'w-full')}>
                            {wide && (
                                <Segmented
                                    label={t({
                                        message: 'Status',
                                        comment: 'The tabs that show the transfers in one state.',
                                    })}
                                    value={state}
                                    options={stateOptions()}
                                    onChange={setState}
                                />
                            )}
                            {wide && <ViewSwitch view={view} onChange={setView} />}
                            <Input
                                aria-label={t`Search transfers`}
                                placeholder={wide ? t`Search by number, path or error` : t`Search`}
                                value={search}
                                onValueChange={setSearch}
                                isClearable={true}
                                onClear={() => setSearch('')}
                                size="sm"
                                startContent={
                                    <SearchIcon className="size-3.5 shrink-0 text-default-400" />
                                }
                                className={cn(
                                    'flex-1 min-w-0',
                                    wide && 'ml-auto min-w-40 max-w-72'
                                )}
                                autoCapitalize="off"
                                autoComplete="off"
                                autoCorrect="off"
                                spellCheck="false"
                            />
                            {!wide && (
                                <>
                                    <StateMenu state={state} onChange={setState} />
                                    <SortMenu sort={sort} onChange={changeSort} />
                                </>
                            )}
                        </div>
                        {!wide && <ViewSwitch view={view} onChange={setView} stretch={true} />}
                    </div>
                    {!!error && items.length > 0 && (
                        <Problem error={error} retrying={loading} onRetry={store.refresh} />
                    )}
                    {body}
                </>
            )}
        </div>
    )
}

function storageFor(key: string | undefined) {
    if (typeof sessionStorage === 'undefined') return undefined
    if (!key) return sessionStorage
    return {
        getItem: (name: string) => sessionStorage.getItem(`${name}:${key}`),
        setItem: (name: string, value: string) => sessionStorage.setItem(`${name}:${key}`, value),
    }
}

/** The row as the table takes it, with its paths as the user would write them. */
function shownItem(item: Core.Transfers.HistoryItem): HistoryItem {
    return {
        ...(item as HistoryItem),
        source: plainPath(item.source),
        destination: plainPath(item.destination),
    }
}

/** The folder to show in the Commander: the one that a file or a deleted folder was in. */
function folderShown(item: HistoryItem): string {
    const isFile = item.key !== item.transfer
    if (!item.destination) return folderOf(item.source)
    // A whole transfer's destination is the folder that it copied into.
    return isFile || item.action === 'renamed' ? folderOf(item.destination) : item.destination
}

function stateOptions(): { key: HistoryState; label: string }[] {
    return [
        {
            key: '',
            label: t({ message: 'All', context: 'History tab', comment: 'Every transfer.' }),
        },
        {
            key: 'completed',
            label: t({
                message: 'Finished',
                context: 'History tab',
                comment: 'The transfers that finished.',
            }),
        },
        {
            key: 'failed',
            label: t({
                message: 'Failed',
                context: 'History tab',
                comment: 'The transfers that failed.',
            }),
        },
        {
            key: 'stopped',
            label: t({
                message: 'Stopped',
                context: 'History tab',
                comment: 'The transfers that were stopped or interrupted.',
            }),
        },
    ]
}

const CHIP =
    'flex items-center h-6 gap-1 px-2 text-xs font-medium rounded-full outline-hidden whitespace-nowrap shrink-0 focus-visible:ring-2 focus-visible:ring-primary'

/** So that the four fit one line of a 280 px sidebar. */
const NARROW_CHIP = 'px-1 text-[11px]'

const chipLook = (on: boolean) =>
    on ? 'bg-foreground text-background' : 'text-default-600 bg-default-100 hover:bg-default-200'

function ActionFilter({
    actions,
    counts,
    failed,
    settled,
    wide,
    onChange,
}: {
    actions: readonly HistoryAction[]
    counts: Partial<Record<string, number>>
    failed: Partial<Record<string, number>>
    settled: boolean
    wide: boolean
    onChange: (actions: readonly HistoryAction[]) => void
}) {
    const groups = [
        { actions: ACTION_GROUPS.transfers, label: t`Transfers` },
        { actions: ACTION_GROUPS.deletions, label: t`Deletions` },
        {
            actions: ACTION_GROUPS.other,
            label: wide
                ? t`Renames & other`
                : t({ message: 'Other', comment: 'A filter: renames and cleanups.' }),
        },
        {
            actions: ACTION_GROUPS.all,
            label: t({ message: 'All', context: 'History tab', comment: 'Every transfer.' }),
        },
    ]
    const grouped = groups.some((group) => sameActions(group.actions, actions))
    const single = !grouped && actions.length === 1 ? actions[0] : undefined
    const name = (action: HistoryAction) => endedWord(action as Action, 'completed')
    const more = t`Show one action`
    return (
        <div
            role="group"
            aria-label={t({ message: 'Show', comment: 'Which past transfers the list shows.' })}
            className={cn('flex flex-wrap items-center min-w-0', wide ? 'gap-1' : 'gap-px')}
        >
            {groups.map((group) => {
                const on = sameActions(group.actions, actions)
                const all = group.actions.length === 0
                const count = countOf(counts, group.actions)
                const failures = !all && countOf(failed, group.actions) > 0
                return (
                    <button
                        key={group.label}
                        type="button"
                        aria-pressed={on}
                        className={cn(CHIP, !wide && NARROW_CHIP, chipLook(on))}
                        onClick={() => onChange(group.actions)}
                    >
                        {group.label}
                        {settled && !all && (
                            <span className="tabular-nums opacity-60">{formatNumber(count)}</span>
                        )}
                        {failures && (
                            <span className="rounded-full size-1.5 bg-danger">
                                <span className="sr-only">
                                    <Trans>has failures</Trans>
                                </span>
                            </span>
                        )}
                    </button>
                )
            })}
            <Dropdown shadow={platform() === 'windows' ? 'none' : undefined}>
                <DropdownTrigger>
                    <button
                        type="button"
                        aria-label={more}
                        title={more}
                        className={cn(
                            CHIP,
                            wide ? 'px-1' : 'px-0.5 text-[11px]',
                            chipLook(!!single)
                        )}
                    >
                        {single && (
                            <span className="pl-1">
                                {name(single)}{' '}
                                <span className="tabular-nums opacity-60">
                                    {formatNumber(countOf(counts, [single]))}
                                </span>
                            </span>
                        )}
                        <AngleDownSmallIcon className="size-3.5" />
                    </button>
                </DropdownTrigger>
                <DropdownMenu
                    aria-label={more}
                    onAction={(key) => onChange([String(key) as HistoryAction])}
                >
                    {SINGLE.map((action) => (
                        <DropdownItem
                            key={action}
                            textValue={name(action)}
                            endContent={
                                <span className="flex items-center gap-1.5 text-xs text-default-500 tabular-nums">
                                    {failed[action] ? (
                                        <span className="rounded-full size-1.5 bg-danger" />
                                    ) : null}
                                    {formatNumber(counts[action] ?? 0)}
                                </span>
                            }
                        >
                            {name(action)}
                        </DropdownItem>
                    ))}
                </DropdownMenu>
            </Dropdown>
        </div>
    )
}

function Segmented<K extends string>({
    label,
    value,
    options,
    onChange,
    stretch,
}: {
    label: string
    value: K
    options: { key: K; label: string }[]
    onChange: (key: K) => void
    stretch?: boolean
}) {
    return (
        <div
            role="group"
            aria-label={label}
            className={cn('flex p-0.5 rounded-lg bg-default-100 shrink-0', stretch && 'w-full')}
        >
            {options.map((option) => (
                <button
                    key={option.key}
                    type="button"
                    aria-pressed={option.key === value}
                    className={cn(
                        'h-6 px-2.5 text-xs font-medium rounded-md outline-hidden whitespace-nowrap focus-visible:ring-2 focus-visible:ring-primary',
                        stretch && 'flex-1',
                        option.key === value
                            ? 'bg-content1 shadow-sm dark:bg-default-300'
                            : 'text-default-500 hover:text-foreground'
                    )}
                    onClick={() => onChange(option.key)}
                >
                    {option.label}
                </button>
            ))}
        </div>
    )
}

function ViewSwitch({
    view,
    onChange,
    stretch,
}: {
    view: HistoryView
    onChange: (view: HistoryView) => void
    stretch?: boolean
}) {
    return (
        <Segmented
            label={t({ message: 'View', comment: 'What a list has a row for.' })}
            value={view}
            options={[
                {
                    key: 'files',
                    label: t({ message: 'Files', comment: 'A view with one row per file.' }),
                },
                {
                    key: 'operations',
                    label: t({
                        message: 'Operations',
                        comment: 'A view with one row per transfer.',
                    }),
                },
            ]}
            onChange={onChange}
            stretch={stretch}
        />
    )
}

const ICON_BUTTON = 'min-w-8 w-8 h-8 text-default-600'

function StateMenu({
    state,
    onChange,
}: {
    state: HistoryState
    onChange: (state: HistoryState) => void
}) {
    const options = stateOptions()
    const current = options.find((option) => option.key === state) ?? options[0]
    const label = t({
        message: 'Status',
        comment: 'The tabs that show the transfers in one state.',
    })
    return (
        <Dropdown shadow={platform() === 'windows' ? 'none' : undefined}>
            <DropdownTrigger>
                <Button
                    isIconOnly={true}
                    size="sm"
                    variant="flat"
                    color={state ? 'primary' : 'default'}
                    aria-label={`${label}: ${current.label}`}
                    title={`${label}: ${current.label}`}
                    className={state ? 'min-w-8 w-8 h-8' : ICON_BUTTON}
                >
                    <FilterIcon className="size-4" />
                </Button>
            </DropdownTrigger>
            <DropdownMenu
                aria-label={label}
                onAction={(key) => onChange((key === 'all' ? '' : String(key)) as HistoryState)}
            >
                {options.map((option) => (
                    <DropdownItem
                        key={option.key || 'all'}
                        textValue={option.label}
                        endContent={option.key === state ? <CheckIcon className="size-4" /> : null}
                    >
                        {option.label}
                    </DropdownItem>
                ))}
            </DropdownMenu>
        </Dropdown>
    )
}

const SORTS: readonly SortKey[] = ['finished', 'name', 'size', 'duration', 'action', 'destination']

const SORT_COLUMN = {
    finished: 'finished',
    name: 'name',
    size: 'size',
    duration: 'took',
    action: 'action',
    destination: 'destination',
} as const

function SortMenu({ sort, onChange }: { sort: Sort; onChange: (sort: Sort) => void }) {
    const label = t`Sort by`
    const name = columnLabel(SORT_COLUMN[sort.key])
    const check = (on: boolean) => (on ? <CheckIcon className="size-4" /> : null)
    return (
        <Dropdown shadow={platform() === 'windows' ? 'none' : undefined}>
            <DropdownTrigger>
                <Button
                    isIconOnly={true}
                    size="sm"
                    variant="flat"
                    aria-label={`${label}: ${name}`}
                    title={`${label}: ${name}`}
                    className={ICON_BUTTON}
                >
                    <SortIcon className="size-4" />
                </Button>
            </DropdownTrigger>
            <DropdownMenu
                aria-label={label}
                onAction={(key) => {
                    if (key === 'ascending') onChange({ key: sort.key, desc: false })
                    else if (key === 'descending') onChange({ key: sort.key, desc: true })
                    else if (key !== sort.key) onChange(nextSort(sort, key as SortKey))
                }}
            >
                <DropdownSection title={label} showDivider={true}>
                    {SORTS.map((key) => (
                        <DropdownItem
                            key={key}
                            textValue={columnLabel(SORT_COLUMN[key])}
                            endContent={check(key === sort.key)}
                        >
                            {columnLabel(SORT_COLUMN[key])}
                        </DropdownItem>
                    ))}
                </DropdownSection>
                <DropdownSection aria-label={t`Order`}>
                    <DropdownItem key="ascending" endContent={check(!sort.desc)}>
                        <Trans>Ascending</Trans>
                    </DropdownItem>
                    <DropdownItem key="descending" endContent={check(sort.desc)}>
                        <Trans>Descending</Trans>
                    </DropdownItem>
                </DropdownSection>
            </DropdownMenu>
        </Dropdown>
    )
}

function RowsSkeleton() {
    return (
        <div aria-busy={true} aria-label={t`Loading`} className="flex flex-col flex-1 px-4">
            {Array.from({ length: 8 }, (_, i) => (
                <div key={i} className="flex items-center h-9 gap-3">
                    <Skeleton className="rounded-md size-4" />
                    <Skeleton className="w-1/2 h-3 rounded-md" />
                    <Skeleton className="w-12 h-3 ml-auto rounded-md" />
                </div>
            ))}
        </div>
    )
}

function Problem({
    error,
    retrying,
    onRetry,
    className,
}: {
    error: unknown
    retrying: boolean
    onRetry: () => void
    className?: string
}) {
    return (
        <div
            className={cn(
                'flex flex-col items-center justify-center gap-2 px-6 py-3 text-center',
                className
            )}
        >
            <p className="text-sm text-danger wrap-anywhere">{formatErrorMessage(error)}</p>
            <Button
                size="sm"
                variant="flat"
                isLoading={retrying}
                onPress={onRetry}
                data-focus-visible="false"
            >
                <Trans>Retry</Trans>
            </Button>
        </div>
    )
}
