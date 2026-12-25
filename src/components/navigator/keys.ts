type Keys = Pick<KeyboardEvent, 'key' | 'metaKey' | 'ctrlKey' | 'altKey' | 'shiftKey' | 'repeat'>

/**
 * Delete, or ⌘⌫ (Ctrl+Backspace elsewhere). Not a bare Backspace: the macOS Edit menu's Delete
 * item has that accelerator.
 */
export function isDeleteKey(e: Keys, mac: boolean): boolean {
    if (e.repeat || e.altKey || e.shiftKey) return false
    if (e.key === 'Delete') return !e.metaKey && !e.ctrlKey
    if (e.key !== 'Backspace') return false
    return mac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey
}

const NOT_TEXT = new Set(['checkbox', 'radio', 'button'])

/** Whether a key pressed here edits text, or belongs to a dialog that is open. */
export function keyIsTaken(
    target: EventTarget | null,
    root: Pick<Document, 'querySelector'> = document
): boolean {
    if (root.querySelector('[role="dialog"]')) return true
    const element = target as (HTMLElement & { type?: string }) | null
    if (!element?.tagName) return false
    if (element.isContentEditable || element.tagName === 'TEXTAREA') return true
    if (element.tagName === 'SELECT') return true
    return element.tagName === 'INPUT' && !NOT_TEXT.has(element.type ?? '')
}
