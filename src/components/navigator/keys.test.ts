import { expect, test } from 'vitest'
import { isDeleteKey, keyIsTaken } from './keys'

const press = (key: string, held: { metaKey?: true; ctrlKey?: true; shiftKey?: true } = {}) => ({
    key,
    metaKey: false,
    ctrlKey: false,
    altKey: false,
    shiftKey: false,
    repeat: false,
    ...held,
})

test('Delete and the modified Backspace delete, a bare Backspace does not', () => {
    expect(isDeleteKey(press('Delete'), true)).toBe(true)
    expect(isDeleteKey(press('Backspace', { metaKey: true }), true)).toBe(true)
    expect(isDeleteKey(press('Backspace', { ctrlKey: true }), false)).toBe(true)
    expect(isDeleteKey(press('Backspace'), true)).toBe(false)
    expect(isDeleteKey(press('Backspace', { ctrlKey: true }), true)).toBe(false)
    expect(isDeleteKey(press('Delete', { shiftKey: true }), true)).toBe(false)
    expect(isDeleteKey({ ...press('Delete'), repeat: true }, true)).toBe(false)
})

test('text fields and dialogs keep the key, checkboxes do not', () => {
    const none = { querySelector: () => null }
    const dialog = { querySelector: () => ({}) as Element }
    const on = (tagName: string, type?: string) => ({ tagName, type }) as unknown as EventTarget
    expect(keyIsTaken(on('INPUT', 'text'), none)).toBe(true)
    expect(keyIsTaken(on('TEXTAREA'), none)).toBe(true)
    expect(keyIsTaken(on('INPUT', 'checkbox'), none)).toBe(false)
    expect(keyIsTaken(on('DIV'), none)).toBe(false)
    expect(keyIsTaken(on('DIV'), dialog)).toBe(true)
})
