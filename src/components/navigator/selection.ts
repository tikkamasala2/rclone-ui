import { t } from '@lingui/core/macro'
import { baseName, currentHost, type Host } from '../../../lib/paths'
import { isInside } from './drops'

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

export function selectAllOf(
    selection: Selection,
    items: readonly Item[],
    host: Host = currentHost()
): { next: Selection; holder: string | undefined } {
    const next = new Map(selection)
    let holder: string | undefined
    const ordered = [...items.filter((item) => item.isDir), ...items.filter((item) => !item.isDir)]
    for (const item of ordered) {
        if (next.has(item.key)) continue
        const before = folderHolding(selection, item.key, host)
        if (before) {
            holder ??= before
            continue
        }
        if (folderHolding(next, item.key, host)) continue
        addTo(next, item, host)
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
