/** The tree of a panel: its rows, and the listings of the folders that are expanded in place. */
import { t } from '@lingui/core/macro'
import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { onLive, onResync } from '../../../lib/live'
import { currentHost, type Host } from '../../../lib/paths'
import { useReconnectOffer } from '../../../lib/reconnect'
import { toastWarning } from '../toast'
import { namesOf } from './drops'
import { ExpansionStore, type FolderListing, type Listings } from './expansion'
import { useFileDates } from './fileDates'
import { useFolderSizes } from './folderSizes'
import { useHiddenFiles } from './hiddenFiles'
import { listingError, onFolderChanged, toEntries } from './listing'
import { listingKey, listingOf } from './listingKey'
import { entryOrder } from './order'
import { type Children, type EntryRow, flatten, type RowStatus } from './tree'
import type { Entry, RemoteString, Sort } from './types'
import { panelFolder } from './utils'

export interface ExpansionNavigation {
    selectedRemote: RemoteString
    cwd: string
    /** The folder's rows as listed, not filtered. */
    items: Entry[]
    /** The rows as sorted, and filtered while a term is typed. */
    visibleItems: Entry[]
    searchTerm: string
    sortDescriptor: Sort
    shownFolder: string | null
    listedAll: boolean
    /** Goes up each time the folder is asked for again by hand. */
    refreshed: number
    isRemote: boolean
}

/** The names of a path's folder and the path's own name, as one comparable string. */
function placeKey(path: string, host: Host, drop = 0): string | null {
    const place = namesOf(path, host)
    if (!place || place.names.length < drop) return null
    return `${place.at}\u0001${place.names.slice(0, place.names.length - drop).join('\u0000')}`
}

/** The open folders that a whole listing of `folder` no longer holds. */
function vanished(
    open: ReadonlySet<string>,
    folder: string,
    folders: readonly { path: string; name: string }[],
    hidden: boolean,
    host: Host = currentHost()
): string[] {
    const parent = placeKey(folder, host)
    const held = new Set(folders.map((f) => placeKey(f.path, host)))
    return [...open].filter((path) => {
        if (placeKey(path, host, 1) !== parent) return false
        const name = namesOf(path, host)?.names.at(-1) ?? ''
        // A hidden folder is left out of the panel's rows, and is still there.
        if (!hidden && name.startsWith('.')) return false
        return !held.has(placeKey(path, host))
    })
}

function statusOf(listing: FolderListing, rows: number): RowStatus | null {
    switch (listing.phase) {
        case 'waiting':
            return { kind: 'waiting' }
        case 'running':
            return { kind: 'loading' }
        case 'failed':
            return { kind: 'error', message: listingError(listing.error, listing.notFound) }
        default:
            if (listing.capped) return { kind: 'capped', count: listing.rows.length }
            return rows === 0 ? { kind: 'empty' } : null
    }
}

export default function useExpansion(
    nav: ExpansionNavigation,
    { isActive }: { isActive: boolean }
) {
    const [store] = useState(() => new ExpansionStore())
    const state = useSyncExternalStore(store.subscribe, store.snapshot)
    const [fileDates] = useFileDates()
    const [hidden] = useHiddenFiles()
    const [folderSizes] = useFolderSizes()
    const { selectedRemote, cwd, items, visibleItems, searchTerm, sortDescriptor } = nav
    const { shownFolder, listedAll, isRemote, refreshed } = nav
    const location = panelFolder(selectedRemote, cwd)
    const current = isActive && location !== null && shownFolder === location

    // A filtered list is shown flat, and the tree under it keeps the folder's own rows.
    const root = useMemo(
        () => (searchTerm ? [...items].sort(entryOrder(sortDescriptor)) : visibleItems),
        [searchTerm, items, visibleItems, sortDescriptor]
    )

    // Each folder's rows are sorted once, so that one folder's batch doesn't sort the others.
    const sorted = useRef(
        new WeakMap<
            FolderListing['rows'],
            { by: string; sizes: FolderListing['sizes']; entries: Entry[] }
        >()
    )
    const childrenOf = useCallback(
        (listings: Listings, path: string): Children | undefined => {
            const listing = listings.get(path)
            if (!listing) return undefined
            const by = JSON.stringify([selectedRemote, sortDescriptor, hidden])
            let made = sorted.current.get(listing.rows)
            if (made?.by !== by || made.sizes !== listing.sizes) {
                const { rows, sizes } = listing
                const entries = toEntries(rows, selectedRemote as string, { hidden, sizes })
                made = { by, sizes, entries: entries.sort(entryOrder(sortDescriptor)) }
                sorted.current.set(listing.rows, made)
            }
            return { entries: made.entries, status: statusOf(listing, made.entries.length) }
        },
        [selectedRemote, sortDescriptor, hidden]
    )

    const rows = useMemo(
        () =>
            flatten({
                root: shownFolder === null ? [] : root,
                folder: shownFolder ?? '',
                isOpen: (path) => state.open.has(path),
                childrenOf: (path) => childrenOf(state.listings, path),
            }),
        [root, shownFolder, state, childrenOf]
    )

    // Another folder stops the listings, and another remote forgets what was expanded. This runs
    // before the effect that lists.
    const shownRemote = useRef(selectedRemote)
    // biome-ignore lint/correctness/useExhaustiveDependencies: the folder changing is what stops them
    useEffect(() => {
        store.stopAll()
        if (shownRemote.current !== selectedRemote) {
            shownRemote.current = selectedRemote
            store.clear()
        }
    }, [store, selectedRemote, cwd, isActive])
    useEffect(() => () => store.stopAll(), [store])
    useEffect(() => {
        if (refreshed > 0) store.refresh()
    }, [store, refreshed])

    useEffect(() => {
        const reachable: string[] = []
        if (current) {
            for (const row of rows) {
                if (row.kind === 'entry' && row.expanded) reachable.push(row.entry.fullPath)
            }
        }
        const local = selectedRemote === 'UI_LOCAL_FS'
        store.sync(reachable, fileDates, local && folderSizes ? { hidden } : null)
    }, [store, rows, current, fileDates, selectedRemote, folderSizes, hidden])

    useEffect(() => {
        if (!current || location === null) return
        const gone: string[] = []
        if (listedAll) {
            const folders = items.filter((item) => item.isDir)
            const paths = folders.map((item) => ({ path: item.fullPath, name: item.name }))
            gone.push(...vanished(state.open, location, paths, hidden))
        }
        for (const [path, listing] of state.listings) {
            if (listing.phase !== 'done' || listing.capped) continue
            const folders = listing.rows.filter((row) => row.isDir || row.isBucket)
            gone.push(...vanished(state.open, path, folders, true))
        }
        if (gone.length > 0) store.forget(gone)
    }, [store, state, current, location, listedAll, items, hidden])

    useEffect(() => {
        if (!isActive) return
        const offChanged = onFolderChanged((changed) => {
            for (const path of store.paths()) {
                const { remote, dir } = listingOf(path)
                if (changed(listingKey(remote, dir))) store.reask(path)
            }
        })
        const reaskAll = () => {
            for (const path of store.paths()) store.reask(path)
        }
        const offRemotes = isRemote ? onLive('remotes.changed', reaskAll) : null
        const offResync = onResync(reaskAll)
        return () => {
            offChanged()
            offRemotes?.()
            offResync()
        }
    }, [store, isActive, isRemote])

    let expired: [string, string] | undefined
    for (const [path, listing] of state.listings) {
        if (!listing.reconnect) continue
        expired = [path, listing.reconnect]
        break
    }
    const expiredPath = expired?.[0]
    const retryExpired = useCallback(() => {
        if (expiredPath) store.retry(expiredPath)
    }, [store, expiredPath])
    useReconnectOffer(expired?.[1], retryExpired)

    /** Expands or collapses a folder's row. */
    const toggle = useCallback(
        (row: EntryRow) => {
            if (!row.expandable) return
            if (row.expanded) {
                store.collapse(row.entry.fullPath)
                return
            }
            if (!store.expand(row.entry.fullPath, items.length)) {
                toastWarning(t`Collapse a folder first.`)
            }
        },
        [store, items.length]
    )

    const retry = useCallback((folder: string) => store.retry(folder), [store])

    return { rows, toggle, retry }
}
