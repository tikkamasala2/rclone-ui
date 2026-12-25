import { describe, expect, it } from 'vitest'
import { allOf, clicked, keyCommand, movedIndex, NOTHING } from './selection'

const items = ['a', 'b', 'c', 'd', 'e']
const keys = (s: { keys: ReadonlySet<string> }) => [...s.keys].sort()

const key = (name: string, mods: Partial<Record<string, boolean>> = {}) => ({
    key: name,
    metaKey: false,
    ctrlKey: false,
    altKey: false,
    shiftKey: false,
    repeat: false,
    ...mods,
})

describe('selection', () => {
    it('selects one row on a click', () => {
        const one = clicked(clicked(NOTHING, items, 'b'), items, 'd')
        expect(keys(one)).toEqual(['d'])
    })

    it('toggles with ⌘ or Ctrl', () => {
        let s = clicked(NOTHING, items, 'b')
        s = clicked(s, items, 'd', { toggle: true })
        expect(keys(s)).toEqual(['b', 'd'])
        expect(keys(clicked(s, items, 'b', { toggle: true }))).toEqual(['d'])
    })

    it('selects a range from the anchor, which can shrink and turn around', () => {
        let s = clicked(NOTHING, items, 'c')
        s = clicked(s, items, 'e', { range: true })
        expect(keys(s)).toEqual(['c', 'd', 'e'])
        s = clicked(s, items, 'd', { range: true })
        expect(keys(s)).toEqual(['c', 'd'])
        s = clicked(s, items, 'a', { range: true })
        expect(keys(s)).toEqual(['a', 'b', 'c'])
    })

    it('adds a range to the selection with ⌘ and ⇧', () => {
        let s = clicked(NOTHING, items, 'a')
        s = clicked(s, items, 'd', { toggle: true })
        s = clicked(s, items, 'e', { toggle: true, range: true })
        expect(keys(s)).toEqual(['a', 'd', 'e'])
    })

    it('takes the target alone when the anchor has left the list', () => {
        const s = clicked(clicked(NOTHING, items, 'a'), ['c', 'd'], 'd', { range: true })
        expect(keys(s)).toEqual(['d'])
        expect(s.anchor).toBe('d')
    })

    it('selects all', () => {
        expect(keys(allOf(items))).toEqual(items)
    })
})

describe('keys', () => {
    it('removes with Delete, or ⌘⌫ and Ctrl+Backspace, but not a bare Backspace', () => {
        expect(keyCommand(key('Delete'), true)?.kind).toBe('remove')
        expect(keyCommand(key('Backspace', { metaKey: true }), true)?.kind).toBe('remove')
        expect(keyCommand(key('Backspace', { ctrlKey: true }), false)?.kind).toBe('remove')
        expect(keyCommand(key('Backspace'), true)).toBeNull()
    })

    it('moves, extends, toggles, opens and asks for the menu', () => {
        expect(keyCommand(key('ArrowDown'), true)).toEqual({
            kind: 'move',
            to: 'down',
            extend: false,
        })
        expect(keyCommand(key('End', { shiftKey: true }), true)).toEqual({
            kind: 'move',
            to: 'end',
            extend: true,
        })
        expect(keyCommand(key(' '), true)?.kind).toBe('toggle')
        expect(keyCommand(key('Enter'), true)?.kind).toBe('open')
        expect(keyCommand(key('Escape'), true)?.kind).toBe('clear')
        expect(keyCommand(key('F10', { shiftKey: true }), false)?.kind).toBe('menu')
        expect(keyCommand(key('ContextMenu'), false)?.kind).toBe('menu')
        expect(keyCommand(key('ArrowLeft'), true)?.kind).toBe('collapse')
        expect(keyCommand(key('ArrowRight'), true)?.kind).toBe('expand')
    })

    it('selects all with the system’s modifier, and leaves other shortcuts to the window', () => {
        expect(keyCommand(key('a', { metaKey: true }), true)?.kind).toBe('all')
        expect(keyCommand(key('a', { ctrlKey: true }), false)?.kind).toBe('all')
        expect(keyCommand(key('r', { metaKey: true }), true)).toBeNull()
        expect(keyCommand(key('ArrowUp', { metaKey: true }), true)).toBeNull()
        expect(keyCommand(key('x'), true)).toBeNull()
    })

    it('stays within the list', () => {
        expect(movedIndex(0, 5, 'up', 3)).toBe(0)
        expect(movedIndex(0, 5, 'pageDown', 3)).toBe(3)
        expect(movedIndex(3, 5, 'pageDown', 3)).toBe(4)
        expect(movedIndex(3, 5, 'start', 3)).toBe(0)
        expect(movedIndex(1, 5, 'end', 3)).toBe(4)
    })
})
