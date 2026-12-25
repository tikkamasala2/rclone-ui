import { Button, Checkbox, cn, Tooltip } from '@heroui/react'
import { plural, t } from '@lingui/core/macro'
import { Trans } from '@lingui/react/macro'
import {
    AngleDownSmall as AngleDownSmallIcon,
    AngleUpSmall as AngleUpSmallIcon,
    ChartPieSimple as ChartPieSimpleIcon,
    Check as CheckIcon,
    DownloadBracket as DownloadBracketIcon,
    FolderArrowDown as FolderArrowDownIcon,
    Folder as FolderIcon,
    FolderPlus as FolderPlusIcon,
    HardDrive as HardDriveIcon,
    Pen as PenIcon,
    ArrowRotateRight as RefreshIcon,
    Search as SearchIcon,
    Share as ShareIcon,
    Star as StarIcon,
    Trash as TrashIcon,
    XmarkCircle as XmarkCircleIcon,
} from '@zappicon/react'
import {
    type CSSProperties,
    forwardRef,
    type DragEvent as ReactDragEvent,
    type KeyboardEvent as ReactKeyboardEvent,
    type MouseEvent as ReactMouseEvent,
    type ReactNode,
    type PointerEvent as ReactPointerEvent,
    startTransition,
    useCallback,
    useEffect,
    useImperativeHandle,
    useLayoutEffect,
    useMemo,
    useRef,
    useState,
} from 'react'
import { reportError } from '../../../lib/errors'
import { formatBytes } from '../../../lib/format'
import { baseName, configNameOf } from '../../../lib/paths'
import { hasFeature, useFsInfo, useRemoteHealth } from '../../../lib/remotes'
import { macosMajor, platform } from '../../../lib/shell'
import { IconTile } from '../look/IconTile'
import { SURFACE } from '../look/Panel'
import { StatusDot } from '../look/Status'
import { ToneProgress } from '../look/ToneProgress'
import { TIP } from '../look/tip'
import { isInside, landsOnItself } from './drops'
import FileContextMenu, { type MenuAction, type OpenMenu } from './FileContextMenu'
import FileList, { type EmptyListing, ROW_GRID, ROWS_MIN_WIDTH } from './FileList'
import { useToggleFavorite } from './favorites'
import { NOTCH } from './notch'
import PanelToolbar, {
    BackButton,
    RefreshButton,
    SearchField,
    type ToolbarButtons,
} from './PanelToolbar'
import PathBreadcrumb from './PathBreadcrumb'
import PreviewDrawer from './preview/PreviewDrawer'
import RemoteSidebar from './RemoteSidebar'
import TreeList, { type TreeMemory } from './TreeList'
import { type EntryRow, marks, type Renamed, relativeName, rowDrop } from './tree'
import type { AllowedKey, Entry, FilePanelHandle, SelectItem, Sort } from './types'
import useCreateFolder from './useCreateFolder'
import useExpansion from './useExpansion'
import useFileNavigation, { type PanelStatus } from './useFileNavigation'
import { dragStateRef, panelFolder } from './utils'

export type { FilePanelHandle } from './types'

export interface PanelRestore {
    sort: Sort
    selection: SelectItem[]
    scrollTop: number
}

/** What a panel can do with several items at once. */
export interface SelectionActions {
    onDelete: (items: SelectItem[]) => void
    onCopy?: (items: SelectItem[]) => void
    onBatchRename?: (items: SelectItem[]) => void
}

export interface PanelKeys {
    back?: string
    refresh?: string
    search?: string
}

const MIN_NAME_WIDTH = 96
const MAX_NAME_WIDTH = 1200
const clampNameWidth = (width: number) => Math.min(MAX_NAME_WIDTH, Math.max(MIN_NAME_WIDTH, width))
const measuredWidth = (cell: HTMLDivElement | null) =>
    cell?.getBoundingClientRect().width ?? MIN_NAME_WIDTH

const FIXED_REM = 2.25 + 6 + 8.5 + 0.75

function useNameColumnResize() {
    const [nameWidth, setNameWidth] = useState<number | null>(null)
    const nameCellRef = useRef<HTMLDivElement>(null)

    const onPointerDown = useCallback((event: ReactPointerEvent<HTMLDivElement>) => {
        if (event.button !== 0) return
        event.preventDefault()
        const startX = event.clientX
        const startWidth = measuredWidth(nameCellRef.current)
        event.currentTarget.setPointerCapture?.(event.pointerId)
        const move = (e: PointerEvent) =>
            setNameWidth(clampNameWidth(startWidth + e.clientX - startX))
        const stop = () => {
            window.removeEventListener('pointermove', move)
            window.removeEventListener('pointerup', stop)
            window.removeEventListener('pointercancel', stop)
        }
        window.addEventListener('pointermove', move)
        window.addEventListener('pointerup', stop)
        window.addEventListener('pointercancel', stop)
    }, [])

    const onKeyDown = useCallback((event: ReactKeyboardEvent<HTMLDivElement>) => {
        const step = event.key === 'ArrowRight' ? 16 : event.key === 'ArrowLeft' ? -16 : 0
        if (step === 0) return
        event.preventDefault()
        setNameWidth(clampNameWidth(measuredWidth(nameCellRef.current) + step))
    }, [])

    const reset = useCallback(() => setNameWidth(null), [])

    const name = nameWidth === null ? `minmax(${MIN_NAME_WIDTH}px, 1fr)` : `${nameWidth}px`
    return {
        nameCellRef,
        columnTemplate: `2.25rem ${name} 6rem 8.5rem 0.75rem`,
        compactTemplate: `2.25rem ${name} 5.5rem 0.75rem`,
        rowMinWidth: `calc(${nameWidth ?? MIN_NAME_WIDTH}px + ${FIXED_REM}rem)`,
        compactMinWidth: `calc(${nameWidth ?? MIN_NAME_WIDTH}px + ${2.25 + 5.5 + 0.75}rem)`,
        nameWidth,
        handleProps: { onPointerDown, onDoubleClick: reset, onKeyDown },
    }
}

type DropState = 'none' | 'accept' | 'refuse'

const COLUMNS = [
    {
        column: 'name',
        label: t({ message: 'Name', comment: 'The name of a file.' }),
        className: 'pl-2.5',
    },
    {
        column: 'size',
        label: t({ message: 'Size', comment: 'The size of a file.' }),
        className: 'justify-end pr-3',
    },
    { column: 'modTime', label: t`Last Modified`, className: '@max-lg:hidden' },
] as const

function sortLabel(column: string, sorted: Sort['direction'] | null): string {
    switch (sorted) {
        case 'ascending':
            return t({
                message: `${column}, sorted ascending. Activate to sort descending.`,
                comment: 'A column header for a screen reader. {column} is its name, such as Size.',
            })
        case 'descending':
            return t({
                message: `${column}, sorted descending. Activate to sort ascending.`,
                comment: 'A column header for a screen reader. {column} is its name, such as Size.',
            })
        default:
            return t({
                message: `${column}. Activate to sort ascending.`,
                comment: 'A column header for a screen reader. {column} is its name, such as Size.',
            })
    }
}

const FilePanel = forwardRef<
    FilePanelHandle,
    {
        sidebarPosition?: 'left' | 'right'
        initialRemote?: string | 'UI_LOCAL_FS'
        initialPath?: string
        startAtFirstRemote?: boolean
        restore?: PanelRestore
        onSortChange?: (sort: Sort) => void
        onScrollTopChange?: (scrollTop: number) => void
        selectionMode?: 'checkbox' | 'both'
        allowFiles?: boolean
        allowMultiple?: boolean
        onSelectionChange?: (selected: SelectItem[]) => void
        onNavigate?: (remote: string, path: string) => void
        onDrop?: (items: SelectItem[], destination: string) => void
        onDownload?: (item: Entry) => void
        onShare?: (item: Entry) => void
        /** Its promise, where it gives one, settles when the rename is over, with the new name. */
        onRename?: (item: Entry) => unknown
        onDelete?: (item: Entry) => void
        /** Turns on the context menu, shift and ⌘ click, and deleting the selection. */
        selectionActions?: SelectionActions
        onMount?: () => void
        onDiskUsage?: () => void
        allowedKeys?: AllowedKey[]
        renderToolbar?: (buttons: ToolbarButtons) => ReactNode[][]
        toolbarVisible?: boolean
        isActive?: boolean
        isFocused?: boolean
        keys?: PanelKeys
        className?: string
    }
>(function FilePanel(
    {
        sidebarPosition = 'left',
        initialRemote,
        initialPath,
        startAtFirstRemote,
        restore,
        onSortChange,
        onScrollTopChange,
        selectionMode = 'checkbox',
        allowFiles = true,
        allowMultiple = true,
        onSelectionChange,
        onNavigate,
        onDrop,
        onDownload,
        onShare,
        onRename,
        onDelete,
        selectionActions,
        onMount,
        onDiskUsage,
        allowedKeys = ['REMOTES', 'LOCAL_FS', 'LOCAL_FS_EXTRA'],
        renderToolbar,
        toolbarVisible = true,
        isActive = true,
        isFocused,
        keys,
        className,
    },
    ref
) {
    const [previewItem, setPreviewItem] = useState<Entry | null>(null)
    const columns = useNameColumnResize()

    const [restored] = useState(restore)
    // The tree's rows while it shows, for a shift click and "select all".
    const rowsRef = useRef<readonly Entry[] | null>(null)
    const nav = useFileNavigation({
        initialRemote,
        initialPath,
        startAtFirstRemote,
        initialSort: restored?.sort,
        initialSelection: restored?.selection,
        allowedKeys,
        allowFiles,
        allowMultiple,
        isActive,
        rowsRef,
    })

    const tree = useExpansion(nav, { isActive })

    const fsInfo = useFsInfo(nav.isRemote ? configNameOf(nav.selectedRemote as string) : null)
    const canShare = hasFeature(fsInfo.data, 'PublicLink')

    const isFavorites = nav.selectedRemote === 'UI_FAVORITES'

    const { canCreateFolder, createFolder } = useCreateFolder(nav.selectedRemote, nav.cwd)

    const inHeader = !renderToolbar
    const showControls = toolbarVisible && !isFavorites

    const newFolderButton = useMemo(
        () =>
            canCreateFolder ? (
                <Tooltip
                    key="new-folder-tooltip"
                    content={t`Create a new folder here`}
                    {...TIP}
                    closeDelay={0}
                >
                    {inHeader ? (
                        <Button
                            isIconOnly={true}
                            size="sm"
                            variant="light"
                            radius="md"
                            aria-label={t`New folder`}
                            className="shrink-0 text-default-600"
                            onPress={createFolder}
                        >
                            <FolderPlusIcon className="size-[18px]" />
                        </Button>
                    ) : (
                        <Button
                            color="primary"
                            size="sm"
                            radius="full"
                            startContent={<FolderPlusIcon className="size-4" />}
                            className="gap-1 pl-2.5 pr-3 font-semibold tracking-wide min-w-fit text-[11px]"
                            onPress={createFolder}
                        >
                            {t({
                                message: 'NEW',
                                comment: 'Button: creates a new folder. Short, in capitals.',
                            })}
                        </Button>
                    )}
                </Tooltip>
            ) : null,
        [canCreateFolder, createFolder, inHeader]
    )

    const listRef = useRef<HTMLDivElement>(null)
    const searchRef = useRef<HTMLInputElement>(null)
    const [listHeight, setListHeight] = useState(400)

    useEffect(() => {
        if (!isActive || !listRef.current) return

        const measureInitial = () => {
            if (listRef.current) {
                const height = listRef.current.getBoundingClientRect().height
                if (height > 0) {
                    startTransition(() => setListHeight(height))
                }
            }
        }
        measureInitial()
        const timeoutId = setTimeout(measureInitial, 100)

        const obs = new ResizeObserver((entries) => {
            for (const entry of entries) {
                startTransition(() => setListHeight(entry.contentRect.height))
            }
        })
        obs.observe(listRef.current)

        return () => {
            clearTimeout(timeoutId)
            obs.disconnect()
        }
    }, [isActive])

    useEffect(() => {
        if (onSelectionChange) {
            onSelectionChange(nav.getSelection())
        }
    }, [onSelectionChange, nav.getSelection])

    useEffect(() => {
        onSortChange?.(nav.sortDescriptor)
    }, [nav.sortDescriptor, onSortChange])

    useEffect(() => {
        if (onNavigate && nav.selectedRemote) {
            onNavigate(nav.selectedRemote, nav.cwd)
        }
    }, [nav.selectedRemote, nav.cwd, onNavigate])

    const deleteSelection = useCallback(() => {
        if (isFavorites || nav.selectedPaths.size === 0) return
        selectionActions?.onDelete(nav.getSelection())
    }, [isFavorites, nav.selectedPaths, nav.getSelection, selectionActions])

    useImperativeHandle(
        ref,
        () => ({
            refresh: nav.refresh,
            getSelection: nav.getSelection,
            clearSelection: nav.clearSelection,
            deselect: nav.deselect,
            selectAll: nav.selectAll,
            getCurrentPath: () => ({
                remote: nav.selectedRemote,
                path: nav.cwd,
            }),
            navigateUp: () => {
                if (!nav.isUpDisabled && !nav.isLoading) nav.navigateUp()
            },
            focusSearch: () => searchRef.current?.focus(),
            openPath: nav.navigateTo,
            deleteSelection,
            createFolder,
        }),
        [nav, deleteSelection, createFolder]
    )

    const toggleFavorite = useToggleFavorite()
    const handleToggleFavorite = useCallback(
        (entry: Entry, isFavorited: boolean) => {
            toggleFavorite(entry.fullPath, !isFavorited).catch((error: unknown) =>
                reportError(error, {
                    title: t`Favorites`,
                    fallback: t`Could not save`,
                })
            )
        },
        [toggleFavorite]
    )

    const destination = panelFolder(nav.selectedRemote, nav.cwd)

    const [dropState, setDropState] = useState<DropState>('none')
    // The folder row that a drag is over, which takes the drop in place of the panel's folder.
    const [rowTarget, setRowTarget] = useState<{
        key: string
        name: string
        refused: boolean
    } | null>(null)
    useEffect(() => {
        if (dropState === 'none') return
        const clear = () => {
            setDropState('none')
            setRowTarget(null)
        }
        window.addEventListener('dragend', clear)
        window.addEventListener('drop', clear)
        return () => {
            window.removeEventListener('dragend', clear)
            window.removeEventListener('drop', clear)
        }
    }, [dropState])

    const dropInto = useCallback(
        (event: ReactDragEvent, destination: string | null) => {
            setDropState('none')
            setRowTarget(null)
            if (!onDrop || destination === null) return
            event.preventDefault()

            let items: SelectItem[] | null = null

            const data = event.dataTransfer.getData('application/json')
            if (data) {
                try {
                    const parsed = JSON.parse(data) as (string | SelectItem)[]
                    items = parsed.map((p) =>
                        typeof p === 'string'
                            ? { path: p, type: p.endsWith('/') ? 'folder' : 'file' }
                            : p
                    )
                } catch {}
            }

            if (!items && dragStateRef.current) {
                items = dragStateRef.current
            }

            if (!items || items.length === 0 || landsOnItself(items, destination)) return

            onDrop(items, destination)
            dragStateRef.current = null
        },
        [onDrop]
    )
    const handleDrop = useCallback(
        (event: ReactDragEvent) => dropInto(event, destination),
        [dropInto, destination]
    )

    const refusal = useRef({ items: null as SelectItem[] | null, destination: '', refused: false })
    const handleDragOver = useCallback(
        (event: ReactDragEvent) => {
            if (!onDrop || destination === null) return
            event.preventDefault()
            setRowTarget(null)
            const items = dragStateRef.current
            const last = refusal.current
            if (items !== last.items || destination !== last.destination) {
                const refused = !!items && landsOnItself(items, destination)
                refusal.current = { items, destination, refused }
            }
            event.dataTransfer.dropEffect = refusal.current.refused ? 'none' : 'copy'
            if (items || event.dataTransfer.types.includes('application/json')) {
                setDropState(refusal.current.refused ? 'refuse' : 'accept')
            }
        },
        [onDrop, destination]
    )
    const handleDragLeave = useCallback((event: ReactDragEvent) => {
        if (event.currentTarget.contains(event.relatedTarget as Node | null)) return
        setDropState('none')
        setRowTarget(null)
    }, [])

    const handleRowDragOver = (row: EntryRow, event: ReactDragEvent) => {
        const items = dragStateRef.current
        const over = rowDrop(row, items)
        // Any other row leaves the drag to the panel.
        if (!over || !(items || event.dataTransfer.types.includes('application/json'))) return
        event.preventDefault()
        event.stopPropagation()
        event.dataTransfer.dropEffect = over.refused ? 'none' : 'copy'
        setDropState(over.refused ? 'refuse' : 'accept')
        setRowTarget({ key: row.key, name: row.entry.name, refused: over.refused })
    }
    const handleRowDragLeave = (row: EntryRow, event: ReactDragEvent) => {
        if (event.currentTarget.contains(event.relatedTarget as Node | null)) return
        setRowTarget((target) => (target?.key === row.key ? null : target))
    }
    const handleRowDrop = (row: EntryRow, event: ReactDragEvent) => {
        const over = rowDrop(row, dragStateRef.current)
        if (!over) return
        event.stopPropagation()
        dropInto(event, over.destination)
    }

    const handlePreviewClick = useCallback((entry: Entry) => {
        if (!entry.isDir) setPreviewItem(entry)
    }, [])

    // The tree takes the list's place, except where the list is flat or has something to say.
    const showTree =
        !isFavorites &&
        nav.searchTerm === '' &&
        !nav.isLoading &&
        !nav.isSearching &&
        !nav.error &&
        tree.rows.length > 0
    const treeEntries = useMemo(() => {
        const rows = new Map<string, EntryRow>()
        for (const row of tree.rows) if (row.kind === 'entry') rows.set(row.key, row)
        const depths = new Map(Array.from(rows.values(), (row) => [row.entry, row.depth]))
        return { rows, depths, entries: Array.from(rows.values(), (row) => row.entry) }
    }, [tree.rows])
    useLayoutEffect(() => {
        rowsRef.current = showTree ? treeEntries.entries : null
    }, [showTree, treeEntries])
    const rowMarks = useMemo(() => marks(tree.rows, nav.selection), [tree.rows, nav.selection])

    const rowAt = (target: EventTarget): Entry | undefined => {
        const element = target as Element
        const row =
            element.closest('[data-row-key]') ??
            element.closest('li, [role="row"]')?.querySelector('[data-row-key]')
        const key = row?.getAttribute('data-row-key')
        if (showTree) return treeEntries.rows.get(key ?? '')?.entry
        return nav.visibleItems.find((item) => item.key === key)
    }

    // A renamed row is another row, so the tree is told where the focus belongs.
    const [renamed, setRenamed] = useState<Renamed | null>(null)
    const renameRow = useMemo(() => {
        if (!onRename) return undefined
        return async (entry: Entry) => {
            const row = treeEntries.rows.get(entry.key)
            const name = await onRename(entry)
            if (!row) return
            setRenamed({
                parentKey: row.parentKey,
                key: row.key,
                name: typeof name === 'string' ? name : entry.name,
            })
        }
    }, [onRename, treeEntries])

    // A nested row's name alone doesn't say which it is, so the question names its path.
    const deleteRow = useMemo(() => {
        if (!onDelete) return undefined
        return (entry: Entry) => {
            const depth = treeEntries.depths.get(entry)
            onDelete(depth ? { ...entry, displayName: relativeName(entry, depth) } : entry)
        }
    }, [onDelete, treeEntries])

    // Per folder, the row a shift click runs from, and what the last shift click from it added.
    const ranges = useRef(new Map<string, { anchor: string; added: string[] }>())
    const rangeFolder = JSON.stringify([nav.selectedRemote, nav.cwd])
    const anchorAt = (key: string) => {
        ranges.current.set(rangeFolder, { anchor: key, added: [] })
    }
    const extendTo = (from: Entry, to: Entry) => {
        const { anchor, added } = ranges.current.get(rangeFolder) ?? {
            anchor: from.key,
            added: [],
        }
        ranges.current.set(rangeFolder, {
            anchor,
            added: nav.selectBetween(anchor, to.key, added),
        })
    }

    const treeMemory = useRef<TreeMemory>({
        folder: null,
        top: restored?.scrollTop ?? 0,
        focused: false,
    })
    useEffect(() => {
        const memory = treeMemory.current
        if (memory.folder === null || nav.shownFolder === null) return
        if (memory.folder === nav.shownFolder) return
        memory.folder = nav.shownFolder
        memory.top = 0
    }, [nav.shownFolder])

    const toggleRow = (row: EntryRow) => {
        // With one pick, a pick that is hidden would leave every row disabled.
        if (row.expanded && !allowMultiple) {
            const path = row.entry.fullPath
            nav.deselect([...nav.selectedPaths].filter((key) => isInside(key, path)))
        }
        tree.toggle(row)
    }

    // A modified click selects, and must not reach the list, which would open the row. These run
    // in the capture phase, before the rows' own handlers.
    const modifiedClick = (e: ReactMouseEvent) => {
        if (!selectionActions || (e.target as Element).closest('button')) return null
        const entry = rowAt(e.target)
        if (!entry) return null
        const mac = platform() === 'macos'
        return {
            entry,
            extends: e.shiftKey,
            toggles: mac ? e.metaKey : e.ctrlKey,
            // ctrl click is macOS's right click.
            menus: mac && e.ctrlKey,
        }
    }
    const handleRowPointer = (e: ReactMouseEvent) => {
        const click = modifiedClick(e)
        if (click && (click.toggles || click.extends || click.menus)) e.stopPropagation()
    }
    const handleRowClick = (e: ReactMouseEvent) => {
        const click = modifiedClick(e)
        if (!click) return
        const { entry, toggles, menus } = click
        if (click.extends || toggles || menus) {
            e.preventDefault()
            e.stopPropagation()
        }
        if (click.extends) {
            extendTo(entry, entry)
            return
        }
        if (menus) return
        if (toggles) nav.handleToggleSelect(entry)
        anchorAt(entry.key)
    }

    const [menu, setMenu] = useState<OpenMenu | null>(null)
    const closeMenu = useCallback(() => {
        setMenu(null)
        // After the menu has put the focus back on its trigger, which is no control.
        setTimeout(() => {
            if (document.activeElement !== document.body) return
            listRef.current
                ?.querySelector<HTMLElement>('[data-tree-row][tabindex="0"]')
                ?.focus({ preventScroll: true })
        }, 0)
    }, [])

    const panelActions = (): MenuAction[] => {
        const actions: MenuAction[] = []
        if (canCreateFolder) {
            actions.push({
                key: 'new-folder',
                label: t`New folder`,
                icon: FolderPlusIcon,
                onPress: createFolder,
            })
        }
        if (nav.selectedRemote) {
            actions.push({
                key: 'refresh',
                label: t({ message: 'Refresh', comment: 'Button: lists the folder again.' }),
                icon: RefreshIcon,
                onPress: nav.refresh,
            })
        }
        return actions
    }

    const clearAction: MenuAction = {
        key: 'clear',
        label: t`Clear selection`,
        icon: XmarkCircleIcon,
        onPress: nav.clearSelection,
    }

    const selectionMenu = (actions: SelectionActions): Pick<OpenMenu, 'title' | 'sections'> => {
        const items = nav.getSelection()
        const count = items.length
        const own: MenuAction[] = []
        const { onCopy, onBatchRename, onDelete: deleteAll } = actions
        if (onCopy) {
            own.push({
                key: 'copy',
                label: t`Copy or move to folder…`,
                icon: DownloadBracketIcon,
                onPress: () => onCopy(items),
            })
        }
        if (!isFavorites) {
            if (onBatchRename) {
                own.push({
                    key: 'batch-rename',
                    label: t`Batch rename…`,
                    icon: PenIcon,
                    onPress: () => onBatchRename(items),
                })
            }
            own.push({
                key: 'delete',
                label: plural(count, { one: 'Delete # item…', other: 'Delete # items…' }),
                icon: TrashIcon,
                danger: true,
                onPress: () => deleteAll(items),
            })
        }
        return {
            title: plural(count, { one: '# selected', other: '# selected' }),
            sections: [own, [clearAction], panelActions()],
        }
    }

    const entryMenu = (entry: Entry): Pick<OpenMenu, 'title' | 'sections'> => {
        const own: MenuAction[] = [
            {
                key: 'open',
                label: t({ message: 'Open', comment: 'Button: opens the file or folder.' }),
                icon: entry.isDir ? FolderIcon : SearchIcon,
                onPress: () =>
                    entry.isDir ? nav.handleNavigate(entry) : handlePreviewClick(entry),
            },
        ]
        if (!isFavorites && onDownload) {
            own.push({
                key: 'download',
                label: t({ message: 'Download', comment: 'Button: saves to this computer.' }),
                icon: DownloadBracketIcon,
                onPress: () => onDownload(entry),
            })
        }
        if (canShare && onShare) {
            own.push({
                key: 'share',
                label: t({ message: 'Share', comment: 'Button: copies a public link.' }),
                icon: ShareIcon,
                onPress: () => onShare(entry),
            })
        }
        if (entry.isDir) {
            const favorited = nav.favoritedKeys[entry.key] ?? false
            own.push({
                key: 'favorite',
                label: favorited ? t`Remove from favorites` : t`Add to favorites`,
                icon: StarIcon,
                onPress: () => handleToggleFavorite(entry, favorited),
            })
        }
        own.push({
            key: 'select',
            label: nav.selectedPaths.has(entry.key)
                ? t({ message: 'Unselect', comment: 'Button: unselects the file or folder.' })
                : t({ message: 'Select', comment: 'Button: selects the file or folder.' }),
            icon: CheckIcon,
            onPress: () => {
                anchorAt(entry.key)
                nav.handleToggleSelect(entry)
            },
        })
        const changes: MenuAction[] = []
        if (!isFavorites && onRename) {
            changes.push({
                key: 'rename',
                label: t({
                    message: 'Rename',
                    comment: 'Title of the dialog that renames a file.',
                }),
                icon: PenIcon,
                onPress: () => (showTree ? renameRow : onRename)?.(entry),
            })
        }
        if (!isFavorites && deleteRow) {
            changes.push({
                key: 'delete',
                label: t({ message: 'Delete', comment: 'Button: deletes the file or folder.' }),
                icon: TrashIcon,
                danger: true,
                onPress: () => deleteRow(entry),
            })
        }
        return { sections: [own, changes, panelActions()] }
    }

    const emptyMenu = (): Pick<OpenMenu, 'title' | 'sections'> => {
        const picks: MenuAction[] = []
        if (allowMultiple && nav.visibleItems.length > 0) {
            picks.push({
                key: 'select-all',
                label: t`Select all items`,
                icon: CheckIcon,
                onPress: () => nav.selectAll('all'),
            })
        }
        if (nav.selectedPaths.size > 0) picks.push(clearAction)
        return { sections: [panelActions(), picks] }
    }

    const handleContextMenu = (e: ReactMouseEvent) => {
        if (!selectionActions) return
        e.preventDefault()
        e.stopPropagation()
        const entry = rowAt(e.target)
        const content = entry
            ? nav.selectedPaths.has(entry.key) && nav.selectedPaths.size > 1
                ? selectionMenu(selectionActions)
                : entryMenu(entry)
            : emptyMenu()
        if (content.sections.every((section) => section.length === 0)) return
        // The menu key gives no point, so the menu opens under what has the focus.
        const box = (e.target as Element).getBoundingClientRect()
        const pointed = e.clientX !== 0 || e.clientY !== 0
        setMenu({
            ...content,
            x: pointed ? e.clientX : box.left + 32,
            y: pointed ? e.clientY : box.top + 16,
        })
    }

    // In the tree, a row that a selected folder above includes isn't counted.
    const listed = showTree
        ? Array.from(treeEntries.rows.values())
              .filter((row) => !rowMarks.included.has(row.key))
              .map((row) => row.entry)
        : nav.visibleItems
    const selectable = allowFiles ? listed : listed.filter((item) => item.isDir)
    const selectableCount = selectable.length
    const selectedVisibleCount = selectable.filter((item) => nav.selectedPaths.has(item.key)).length
    const allSelected = selectableCount > 0 && selectedVisibleCount === selectableCount
    const someSelected = selectedVisibleCount > 0 && !allSelected

    const term = nav.searchTerm.trim()
    const empty: EmptyListing = nav.selectedRemote
        ? isFavorites
            ? {
                  icon: StarIcon,
                  tone: 'orange',
                  title: t`No favorites yet`,
                  description: t`Hover a folder and press the star button to add it here.`,
              }
            : term
              ? {
                    icon: SearchIcon,
                    tone: 'graphite',
                    title: t`No matches`,
                    description: nav.searchInSubfolders
                        ? t`Nothing named “${term}” in this folder or its sub-folders.`
                        : t`Nothing here is named “${term}”. Search in sub-folders to look deeper.`,
                }
              : {
                    icon: FolderIcon,
                    tone: 'blue',
                    title: t`This folder is empty`,
                    description: onDrop
                        ? t`Drag files here from the other panel, or create a folder.`
                        : undefined,
                    action: canCreateFolder ? (
                        <Button
                            size="sm"
                            variant="flat"
                            startContent={<FolderPlusIcon className="size-4" />}
                            onPress={createFolder}
                        >
                            <Trans>New folder</Trans>
                        </Button>
                    ) : undefined,
                }
        : {
              icon: FolderIcon,
              tone: 'blue',
              title: t`Choose a place`,
              description: t`Pick a remote, a disk or a folder in the sidebar.`,
          }

    const folderName =
        nav.selectedRemote === 'UI_LOCAL_FS'
            ? baseName(nav.cwd) || nav.cwd
            : baseName(nav.cwd) || configNameOf(nav.selectedRemote ?? '')

    const notched = sidebarPosition === 'left' && macosMajor() >= 26

    const sidebar = (
        <RemoteSidebar
            position={sidebarPosition}
            selectedRemote={nav.selectedRemote}
            cwd={nav.cwd}
            onRemoteSelect={nav.selectRemote}
            allowedKeys={allowedKeys}
            remotes={nav.remotes}
        />
    )

    return (
        <div
            className={cn('relative flex flex-row w-full h-full gap-2 p-2', className)}
            onDrop={handleDrop}
            onDragOver={handleDragOver}
            onDragLeave={handleDragLeave}
        >
            {sidebarPosition === 'left' && sidebar}

            <section
                aria-label={sidebarPosition === 'left' ? t`Left panel` : t`Right panel`}
                data-focused={isFocused !== false}
                style={
                    {
                        '--file-columns': columns.columnTemplate,
                        '--file-columns-compact': columns.compactTemplate,
                        '--rows-min': columns.rowMinWidth,
                        '--rows-min-compact': columns.compactMinWidth,
                        clipPath: notched ? NOTCH.clip : undefined,
                    } as CSSProperties
                }
                className={cn(
                    'group/panel @container relative flex flex-col flex-1 min-w-0 h-full overflow-hidden',
                    SURFACE,
                    'transition-[box-shadow] duration-150',
                    isFocused &&
                        'shadow-[0_0_0_1px_rgb(0_111_238/0.45),0_1px_2px_rgb(0_0_0/0.04),0_8px_24px_-6px_rgb(0_111_238/0.18)] dark:shadow-[0_0_0_1px_rgb(56_189_248/0.4),0_8px_24px_-6px_rgb(0_0_0/0.6)]',
                    notched && 'rounded-tl-none'
                )}
            >
                <header
                    className={cn(
                        'flex items-center gap-1 px-2 border-b h-11 shrink-0 border-divider',
                        notched && 'pl-3'
                    )}
                >
                    {inHeader && showControls && (
                        <>
                            <BackButton
                                onBack={nav.navigateUp}
                                isDisabled={nav.isUpDisabled || nav.isLoading}
                                placement="header"
                                keys={keys?.back}
                            />
                            <RefreshButton
                                onRefresh={nav.refresh}
                                isDisabled={nav.isLoading || nav.isRefreshing}
                                isSpinning={nav.isLoading || nav.isRefreshing}
                                placement="header"
                                keys={keys?.refresh}
                            />
                        </>
                    )}
                    <PathBreadcrumb
                        remote={nav.selectedRemote}
                        path={nav.cwd}
                        pathInput={nav.pathInput}
                        onNavigate={nav.navigateTo}
                        onPathInputChange={nav.setPathInput}
                        isReadOnly={isFavorites}
                        className="flex-1"
                    />
                    {inHeader && showControls && (
                        <>
                            <SearchField
                                searchTerm={nav.searchTerm}
                                onSearchChange={nav.setSearchTerm}
                                searchInSubfolders={nav.searchInSubfolders}
                                onSearchInSubfoldersChange={nav.setSearchInSubfolders}
                                placement="header"
                                inputRef={searchRef}
                            />
                            {newFolderButton}
                        </>
                    )}
                </header>

                <div className="relative flex flex-col flex-1 w-full min-h-0 overflow-hidden">
                    <div className="flex flex-col flex-1 min-h-0 overflow-x-auto overflow-y-hidden">
                        <div
                            className={cn(
                                'sticky top-0 z-10 grid items-stretch h-8 px-1.5 border-b shrink-0 border-divider box-content',
                                ROW_GRID,
                                ROWS_MIN_WIDTH
                            )}
                        >
                            <div className="flex items-center justify-end">
                                {allowMultiple && (
                                    <Checkbox
                                        size="sm"
                                        isSelected={allSelected}
                                        isIndeterminate={someSelected}
                                        isDisabled={selectableCount === 0}
                                        onValueChange={() =>
                                            allSelected
                                                ? nav.clearSelection()
                                                : nav.selectAll('all')
                                        }
                                        aria-label={t`Select all items`}
                                        classNames={{ wrapper: 'me-0' }}
                                    />
                                )}
                            </div>
                            {COLUMNS.map(({ column, label, className: cell }) => {
                                const isSorted = nav.sortDescriptor.column === column
                                return (
                                    <div
                                        key={column}
                                        ref={column === 'name' ? columns.nameCellRef : undefined}
                                        className={cn(
                                            'relative',
                                            column === 'modTime' && '@max-lg:hidden'
                                        )}
                                    >
                                        <button
                                            type="button"
                                            className={cn(
                                                'flex items-center w-full h-full gap-1 text-xs font-medium text-left outline-hidden',
                                                'transition-colors duration-100 hover:text-foreground focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary rounded-md',
                                                isSorted ? 'text-foreground' : 'text-default-500',
                                                cell
                                            )}
                                            aria-pressed={isSorted}
                                            aria-label={sortLabel(
                                                label,
                                                isSorted ? nav.sortDescriptor.direction : null
                                            )}
                                            onClick={() => nav.handleSort(column)}
                                        >
                                            <span>{label}</span>
                                            {isSorted &&
                                                (nav.sortDescriptor.direction === 'ascending' ? (
                                                    <AngleUpSmallIcon
                                                        className="size-3.5 text-primary"
                                                        aria-hidden="true"
                                                    />
                                                ) : (
                                                    <AngleDownSmallIcon
                                                        className="size-3.5 text-primary"
                                                        aria-hidden="true"
                                                    />
                                                ))}
                                        </button>
                                        {column === 'name' && (
                                            // biome-ignore lint/a11y/useSemanticElements: a splitter that takes focus and pointer drags, which an <hr> isn't for.
                                            <div
                                                role="separator"
                                                aria-orientation="vertical"
                                                aria-label={t`Resize Name column`}
                                                aria-valuemin={MIN_NAME_WIDTH}
                                                aria-valuemax={MAX_NAME_WIDTH}
                                                aria-valuenow={columns.nameWidth ?? MIN_NAME_WIDTH}
                                                aria-valuetext={
                                                    columns.nameWidth === null
                                                        ? t`Fills the panel`
                                                        : plural(columns.nameWidth, {
                                                              one: '# pixel',
                                                              other: '# pixels',
                                                          })
                                                }
                                                tabIndex={0}
                                                data-column-resize="name"
                                                className={cn(
                                                    'absolute inset-y-0 z-10 w-2 -right-1 cursor-col-resize touch-none rounded-full outline-hidden',
                                                    'after:absolute after:inset-y-2 after:left-1/2 after:w-px after:bg-divider',
                                                    'hover:after:inset-y-1 hover:after:w-0.5 hover:after:bg-primary active:after:bg-primary focus-visible:after:bg-primary focus-visible:after:w-0.5'
                                                )}
                                                {...columns.handleProps}
                                            />
                                        )}
                                    </div>
                                )
                            })}
                            <div />
                        </div>

                        <div
                            ref={listRef}
                            className={cn(
                                'relative flex-1 w-full overflow-hidden',
                                selectionActions && 'select-none',
                                ROWS_MIN_WIDTH
                            )}
                            onContextMenu={handleContextMenu}
                            onPointerDownCapture={handleRowPointer}
                            onClickCapture={handleRowClick}
                        >
                            {showTree ? (
                                <TreeList
                                    rows={tree.rows}
                                    folder={nav.shownFolder ?? ''}
                                    sortId={`${nav.sortDescriptor.column} ${nav.sortDescriptor.direction}`}
                                    memory={treeMemory}
                                    included={rowMarks.included}
                                    partly={rowMarks.partly}
                                    selectedKeys={nav.selectedPaths}
                                    favoritedKeys={nav.favoritedKeys}
                                    allowMultiple={allowMultiple}
                                    foldersOnly={!allowFiles}
                                    draggable={selectionMode === 'both'}
                                    onScrollTopChange={onScrollTopChange}
                                    onExtend={extendTo}
                                    onFocusMove={(entry) => anchorAt(entry.key)}
                                    onToggle={toggleRow}
                                    onOpen={(row) =>
                                        row.entry.isDir
                                            ? nav.handleNavigate(row.entry)
                                            : handlePreviewClick(row.entry)
                                    }
                                    onToggleSelect={nav.handleToggleSelect}
                                    onRetry={tree.retry}
                                    onToggleFavorite={handleToggleFavorite}
                                    onDownload={onDownload}
                                    onShare={canShare ? onShare : undefined}
                                    onRename={renameRow}
                                    renamed={renamed}
                                    onRenamedFollowed={() => setRenamed(null)}
                                    onDelete={deleteRow}
                                    dropTarget={rowTarget}
                                    onDragOver={onDrop ? handleRowDragOver : undefined}
                                    onDragLeave={onDrop ? handleRowDragLeave : undefined}
                                    onDrop={onDrop ? handleRowDrop : undefined}
                                />
                            ) : (
                                <FileList
                                    items={nav.virtualizedItems}
                                    isLoading={nav.isLoading || nav.isSearching}
                                    error={nav.recursiveSearchActive ? nav.searchError : nav.error}
                                    onRetry={nav.refresh}
                                    empty={empty}
                                    selectedKeys={nav.selectedPaths}
                                    onToggleSelect={nav.handleToggleSelect}
                                    onNavigate={nav.handleNavigate}
                                    allowMultiple={allowMultiple}
                                    foldersOnly={!allowFiles}
                                    onPreviewClick={handlePreviewClick}
                                    onDownload={isFavorites ? undefined : onDownload}
                                    onShare={canShare ? onShare : undefined}
                                    onRename={isFavorites ? undefined : onRename}
                                    onDelete={isFavorites ? undefined : deleteRow}
                                    draggable={selectionMode === 'both' && !isFavorites}
                                    showFullPath={isFavorites}
                                    onToggleFavorite={handleToggleFavorite}
                                    listHeight={listHeight}
                                    folder={`${nav.selectedRemote}\n${nav.cwd}`}
                                    restoreScrollTop={
                                        treeMemory.current.folder === null
                                            ? restored?.scrollTop
                                            : undefined
                                    }
                                    onScrollTopChange={onScrollTopChange}
                                />
                            )}
                        </div>
                    </div>

                    {!inHeader && (
                        <PanelToolbar
                            onBack={nav.navigateUp}
                            onRefresh={nav.refresh}
                            isBackDisabled={nav.isUpDisabled}
                            isLoading={nav.isLoading}
                            isRefreshing={nav.isRefreshing}
                            searchTerm={nav.searchTerm}
                            onSearchChange={nav.setSearchTerm}
                            searchInSubfolders={nav.searchInSubfolders}
                            onSearchInSubfoldersChange={nav.setSearchInSubfolders}
                            renderToolbar={renderToolbar}
                            visible={showControls}
                            newFolderButton={newFolderButton}
                        />
                    )}
                </div>

                <PanelStatusBar
                    items={nav.visibleItems}
                    rows={showTree ? treeEntries.entries : nav.visibleItems}
                    selectedPaths={nav.selectedPaths}
                    status={nav.status}
                    isFavorites={isFavorites}
                    isSearch={!!term}
                    remote={nav.isRemote ? configNameOf(nav.selectedRemote as string) : null}
                    onMount={onMount}
                    onDiskUsage={onDiskUsage}
                    onDeleteSelection={
                        selectionActions && !isFavorites ? deleteSelection : undefined
                    }
                />

                {dropState !== 'none' && (
                    <DropHint
                        state={rowTarget?.refused ? 'refuse' : dropState}
                        folder={rowTarget?.name ?? folderName}
                        onRow={!!rowTarget}
                    />
                )}
            </section>

            {notched && (
                <svg
                    aria-hidden={true}
                    style={NOTCH.corner}
                    className="absolute overflow-visible pointer-events-none size-px"
                >
                    <path
                        d={NOTCH.ring}
                        fill="none"
                        strokeWidth={1}
                        className={cn(
                            'transition-[stroke] duration-150',
                            isFocused
                                ? 'stroke-[rgb(0_111_238/0.45)] dark:stroke-[rgb(56_189_248/0.4)]'
                                : 'stroke-black/6 dark:stroke-white/7'
                        )}
                    />
                </svg>
            )}

            {sidebarPosition === 'right' && sidebar}

            <FileContextMenu menu={menu} onClose={closeMenu} />

            <PreviewDrawer item={previewItem} onClose={() => setPreviewItem(null)} />
        </div>
    )
})

export default FilePanel

function PanelStatusBar({
    items,
    rows,
    selectedPaths,
    status,
    isFavorites,
    isSearch,
    remote,
    onMount,
    onDiskUsage,
    onDeleteSelection,
}: {
    items: readonly Entry[]
    /** The rows that the selected bytes are counted over: with a tree, more than `items`. */
    rows: readonly Entry[]
    selectedPaths: ReadonlySet<string>
    status: PanelStatus | null
    isFavorites: boolean
    isSearch: boolean
    remote: string | null
    onMount?: () => void
    onDiskUsage?: () => void
    onDeleteSelection?: () => void
}) {
    let folders = 0
    let selectedBytes = 0
    for (const item of items) {
        if (item.isDir) folders++
    }
    for (const item of rows) {
        if (selectedPaths.has(item.key) && typeof item.size === 'number' && item.size > 0) {
            selectedBytes += item.size
        }
    }
    const files = items.length - folders
    const summary = isFavorites
        ? plural(items.length, { one: '# favorite', other: '# favorites' })
        : isSearch
          ? plural(items.length, { one: '# match', other: '# matches' })
          : contentsWords(folders, files)

    const selected = selectedPaths.size
    const selectedWords = plural(selected, { one: '# selected', other: '# selected' })
    const selectedSize = selectedBytes > 0 ? formatBytes(selectedBytes) : null
    const quota = useRemoteHealth().data?.[remote ?? '']?.about
    const free = remote ? quota?.free : undefined
    const used = quota?.used
    const total = quota?.total
    const freeText = typeof free === 'number' ? freeWords(free) : null
    const meter =
        freeText !== null && typeof used === 'number' && typeof total === 'number' && total > 0 ? (
            <ToneProgress
                tone={used / total > 0.9 ? 'red' : 'blue'}
                value={used / total}
                label={t`Space used on the remote`}
                className="hidden w-12 h-1 @sm:block"
            />
        ) : null
    const showDiskUsage = t`Show disk usage`

    return (
        <footer className="flex items-center h-8 gap-3 px-3 text-xs border-t shrink-0 border-divider text-default-500 tabular-nums">
            {selected > 0 ? (
                <span className="flex items-center min-w-0 gap-1.5 truncate">
                    {selectedSize ? (
                        <Trans comment='What is selected in a file list: "3 selected · 1.5 MB of 2 folders, 10 files".'>
                            <span className="font-medium text-primary">{selectedWords}</span>
                            <span>· {selectedSize}</span>
                            <span className="hidden @md:inline text-default-400">of {summary}</span>
                        </Trans>
                    ) : (
                        <Trans comment='What is selected in a file list: "3 selected of 2 folders, 10 files".'>
                            <span className="font-medium text-primary">{selectedWords}</span>
                            <span className="hidden @md:inline text-default-400">of {summary}</span>
                        </Trans>
                    )}
                </span>
            ) : (
                <span className="truncate">{summary}</span>
            )}
            {selected > 0 && onDeleteSelection && (
                <Button
                    size="sm"
                    variant="light"
                    color="danger"
                    radius="sm"
                    className={cn(STATUS_BUTTON, 'shrink-0 text-danger')}
                    startContent={<TrashIcon className="size-3.5 shrink-0" />}
                    onPress={onDeleteSelection}
                >
                    {t({ message: 'Delete', comment: 'Button: deletes the file or folder.' })}
                </Button>
            )}
            {status && (
                <output className="flex items-center gap-1.5 truncate">
                    <StatusDot kind={status.kind} />
                    {status.text}
                </output>
            )}
            {(onMount || onDiskUsage || freeText !== null) && (
                <span className="flex items-center gap-1 ml-auto -mr-1.5 shrink-0">
                    {onMount && (
                        <StatusButton
                            label={t`Mount`}
                            tip={t`Mount this folder on this computer`}
                            icon={HardDriveIcon}
                            onPress={onMount}
                        />
                    )}
                    {meter && onDiskUsage ? (
                        <Tooltip content={showDiskUsage} {...TIP}>
                            <Button
                                size="sm"
                                variant="light"
                                radius="sm"
                                aria-label={showDiskUsage}
                                onPress={onDiskUsage}
                                className={cn(STATUS_BUTTON, 'gap-2')}
                            >
                                {meter}
                                {freeText}
                            </Button>
                        </Tooltip>
                    ) : (
                        <>
                            {onDiskUsage && (
                                <StatusButton
                                    label={t`Disk Usage`}
                                    tip={showDiskUsage}
                                    icon={ChartPieSimpleIcon}
                                    onPress={onDiskUsage}
                                />
                            )}
                            {freeText !== null && (
                                <span className="flex items-center gap-2 px-1.5">
                                    {meter}
                                    {freeText}
                                </span>
                            )}
                        </>
                    )}
                </span>
            )}
        </footer>
    )
}

const STATUS_BUTTON =
    'h-6 min-w-0 gap-1.5 px-1.5 text-xs font-normal text-default-500 tabular-nums data-[hover=true]:text-foreground'

function StatusButton({
    label,
    tip,
    icon: Icon,
    onPress,
}: {
    label: string
    tip: string
    icon: typeof HardDriveIcon
    onPress: () => void
}) {
    return (
        <Tooltip content={tip} {...TIP}>
            <Button
                size="sm"
                variant="light"
                radius="sm"
                aria-label={label}
                onPress={onPress}
                className={STATUS_BUTTON}
            >
                <Icon className="size-3.5 shrink-0" />
                <span className="hidden @md:inline">{label}</span>
            </Button>
        </Tooltip>
    )
}

function contentsWords(folders: number, files: number): string {
    const folderWords = plural(folders, { one: '# folder', other: '# folders' })
    const fileWords = plural(files, { one: '# file', other: '# files' })
    if (folders > 0 && files > 0) {
        return t({
            message: `${folderWords}, ${fileWords}`,
            comment: 'The folders and the files that a folder holds: "3 folders, 12 files".',
        })
    }
    if (folders > 0) return folderWords
    if (files > 0) return fileWords
    return t`No items`
}

function freeWords(bytes: number): string {
    const size = formatBytes(bytes)
    return t({ message: `${size} free`, comment: 'The space left on a remote: "12.5 GB free".' })
}

function DropHint({
    state,
    folder,
    onRow,
}: {
    state: 'accept' | 'refuse'
    folder: string
    /** The row under the drag has the ring, so the panel has none. */
    onRow?: boolean
}) {
    const accept = state === 'accept'
    return (
        <div
            aria-hidden={true}
            className={cn(
                'absolute inset-0 z-30 flex items-end justify-center pb-14 pointer-events-none ring-inset rounded-2xl',
                !onRow && 'ring-2',
                !onRow && (accept ? 'ring-primary bg-primary/5' : 'ring-danger/60 bg-danger/5')
            )}
        >
            <div className="look-float flex items-center gap-2.5 py-2 pl-2 pr-4 rounded-full shadow-[0_0_0_1px_rgb(0_0_0/0.06),0_12px_32px_-8px_rgb(0_0_0/0.35)] bg-content1 dark:bg-zinc-800 dark:shadow-[0_0_0_1px_rgb(255_255_255/0.1),0_12px_32px_-8px_rgb(0_0_0/0.7)]">
                <IconTile
                    icon={accept ? FolderArrowDownIcon : XmarkCircleIcon}
                    tone={accept ? 'blue' : 'red'}
                    size="md"
                />
                <span className="text-sm leading-tight">
                    {accept ? (
                        <Trans>
                            Drop into <span className="font-semibold">{folder}</span>
                        </Trans>
                    ) : (
                        <Trans>Items can’t be dropped onto themselves</Trans>
                    )}
                </span>
            </div>
        </div>
    )
}
