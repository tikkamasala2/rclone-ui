import { t } from '@lingui/core/macro'
import { baseName, currentHost, type Host } from '../../../lib/paths'
import { isInside, namesOf } from './drops'

export type Selection = Map<string, 'file' | 'folder'>

type Item = { key: string; isDir: boolean }

export function folderHolding(
    selection: Selection,
    key: string,
    host: Host = currentHost()
): string | undefined {
    for (const [path, type] of selection) {
        if (type === 'folder' && isInside(key, path, host)) return path
    }
    return undefined
}

export function addTo(selection: Selection, item: Item, host: Host = currentHost()) {
    if (item.isDir) {
        for (const path of [...selection.keys()]) {
            if (isInside(path, item.key, host)) selection.delete(path)
        }
    }
    selection.set(item.key, item.isDir ? 'folder' : 'file')
}

export function removeFrom(selection: Selection, key: string, host: Host = currentHost()) {
    selection.delete(key)
    for (const path of [...selection.keys()]) {
        if (isInside(path, key, host)) selection.delete(path)
    }
}

/** The keys of a path and of each folder above it, from the root down. */
function chainOf(path: string, host: Host): string[] {
    const place = namesOf(path, host)
    if (!place) return []
    let key = `${place.at}\u0001`
    const chain = [key]
    for (const name of place.names) {
        key += `${name}\u0000`
        chain.push(key)
    }
    return chain
}

/**
 * Selects all the items at once, folders first. `holder` names a selected folder that holds one
 * of them, unless that folder is one of the items itself, as an expanded folder's row is beside
 * its own rows. It does what `folderHolding` and `addTo` do for
 * each item, but looks only at the folders above a path, so that 50,000 items don't take minutes.
 */
export function selectAllOf(
    selection: Selection,
    items: readonly Item[],
    host: Host = currentHost()
): { next: Selection; holder: string | undefined } {
    const next = new Map(selection)
    let holder: string | undefined
    const ordered = [...items.filter((item) => item.isDir), ...items.filter((item) => !item.isDir)]

    // The folders selected before, the first of two that name one place.
    const before = new Map<string, { path: string; order: number }>()
    // The folders selected now. One that a later folder takes in stays: what it holds, that does.
    const folders = new Set<string>()
    // What is selected below each folder, for a folder that takes it in.
    const below = new Map<string, string[]>()
    const index = (path: string, chain: string[]) => {
        for (let i = 0; i < chain.length - 1; i++) {
            const inside = below.get(chain[i])
            if (inside) inside.push(path)
            else below.set(chain[i], [path])
        }
    }
    const listed = new Set(items.map((item) => item.key))
    let order = 0
    for (const [path, type] of selection) {
        const chain = chainOf(path, host)
        index(path, chain)
        const own = chain.at(-1)
        if (type === 'folder' && own !== undefined) {
            folders.add(own)
            if (!before.has(own)) before.set(own, { path, order })
        }
        order++
    }

    for (const item of ordered) {
        if (next.has(item.key)) continue
        const chain = chainOf(item.key, host)
        const own = chain.pop()
        let first: { path: string; order: number } | undefined
        for (const above of chain) {
            const found = before.get(above)
            if (found && (!first || found.order < first.order)) first = found
        }
        if (first) {
            if (!listed.has(first.path)) holder ??= first.path
            continue
        }
        if (chain.some((above) => folders.has(above))) continue
        if (item.isDir && own !== undefined) {
            for (const path of below.get(own) ?? []) next.delete(path)
            below.delete(own)
            folders.add(own)
            index(item.key, [...chain, own])
        }
        next.set(item.key, item.isDir ? 'folder' : 'file')
    }
    return { next, holder }
}

export function alreadySelected(folder: string, host: Host = currentHost()) {
    const name = baseName(folder, host) || folder
    return {
        title: t`Already selected`,
        description: t`“${name}” is selected, so its contents are included already. Unselect it to choose items inside it.`,
    }
}

/**
 * Selects the listed items from the anchor to the target, both included. `previous` holds what
 * the last range from the same anchor added, which is taken back first, so that a range can
 * shrink. Without a listed anchor, the target alone is the range, and nothing is taken back:
 * what an anchor elsewhere added stays selected.
 */
export function selectRange(
    selection: Selection,
    items: readonly Item[],
    anchor: string | null,
    target: string,
    previous: readonly string[] = [],
    host: Host = currentHost()
): { next: Selection; added: string[]; holder: string | undefined } {
    const end = items.findIndex((item) => item.key === target)
    if (end < 0) return { next: selection, added: [...previous], holder: undefined }
    const from = items.findIndex((item) => item.key === anchor)
    const start = from < 0 ? end : from
    const range = items.slice(Math.min(start, end), Math.max(start, end) + 1)
    const kept = new Map(selection)
    if (from >= 0) {
        for (const key of previous) kept.delete(key)
    }
    const { next, holder } = selectAllOf(kept, range, host)
    const added = range.map((item) => item.key).filter((key) => next.has(key) && !kept.has(key))
    return { next, added, holder }
}
