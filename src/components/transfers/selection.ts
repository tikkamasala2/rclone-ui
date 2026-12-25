/** The list's selection, focus and keys. A transfer's header takes the focus, but isn't selected. */
import { isDeleteKey } from '../navigator/keys'

export type Selection = {
    keys: ReadonlySet<string>
    /** Where a range starts. */
    anchor: string | null
}

export const NOTHING: Selection = { keys: new Set(), anchor: null }

/** The items from the anchor to the target, both included, or the target alone. */
function rangeOf(items: readonly string[], anchor: string | null, target: string): string[] {
    const end = items.indexOf(target)
    if (end < 0) return []
    const from = anchor === null ? -1 : items.indexOf(anchor)
    const start = from < 0 ? end : from
    return items.slice(Math.min(start, end), Math.max(start, end) + 1)
}

export function clicked(
    selection: Selection,
    items: readonly string[],
    key: string,
    modifiers: { toggle?: boolean; range?: boolean } = {}
): Selection {
    if (modifiers.range) {
        const range = rangeOf(items, selection.anchor, key)
        const keys = new Set(modifiers.toggle ? [...selection.keys, ...range] : range)
        const anchored = selection.anchor !== null && items.includes(selection.anchor)
        return { keys, anchor: anchored ? selection.anchor : key }
    }
    if (modifiers.toggle) {
        const keys = new Set(selection.keys)
        if (!keys.delete(key)) keys.add(key)
        return { keys, anchor: key }
    }
    return { keys: new Set([key]), anchor: key }
}

export function allOf(items: readonly string[]): Selection {
    return { keys: new Set(items), anchor: items[0] ?? null }
}

type Keys = Pick<KeyboardEvent, 'key' | 'metaKey' | 'ctrlKey' | 'altKey' | 'shiftKey' | 'repeat'>

export type KeyCommand =
    | { kind: 'move'; to: 'up' | 'down' | 'pageUp' | 'pageDown' | 'start' | 'end'; extend: boolean }
    | { kind: 'toggle' | 'open' | 'menu' | 'all' | 'clear' | 'remove' | 'collapse' | 'expand' }

const MOVES = {
    ArrowUp: 'up',
    ArrowDown: 'down',
    PageUp: 'pageUp',
    PageDown: 'pageDown',
    Home: 'start',
    End: 'end',
} as const

/** What a key pressed on a row asks for, or null to leave it to the window. */
export function keyCommand(e: Keys, mac: boolean): KeyCommand | null {
    if (isDeleteKey(e, mac)) return { kind: 'remove' }
    const command = mac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey
    if (command && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'a') return { kind: 'all' }
    if (e.metaKey || e.ctrlKey || e.altKey) return null
    if (Object.hasOwn(MOVES, e.key)) {
        return { kind: 'move', to: MOVES[e.key as keyof typeof MOVES], extend: e.shiftKey }
    }
    if (e.key === 'ContextMenu' || (e.key === 'F10' && e.shiftKey)) return { kind: 'menu' }
    if (e.shiftKey) return null
    if (e.key === ' ') return { kind: 'toggle' }
    if (e.key === 'Enter') return { kind: 'open' }
    if (e.key === 'Escape') return { kind: 'clear' }
    if (e.key === 'ArrowLeft') return { kind: 'collapse' }
    if (e.key === 'ArrowRight') return { kind: 'expand' }
    return null
}

export function movedIndex(
    index: number,
    count: number,
    to: Extract<KeyCommand, { kind: 'move' }>['to'],
    page: number
): number {
    const step = { up: -1, down: 1, pageUp: -page, pageDown: page, start: -count, end: count }[to]
    return Math.min(count - 1, Math.max(0, index + step))
}
