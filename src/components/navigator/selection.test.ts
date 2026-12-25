import { expect, test } from 'vitest'
import { POSIX, WINDOWS } from '../../../lib/paths'
import { isInside } from './drops'
import {
    addTo,
    alreadySelected,
    folderHolding,
    removeFrom,
    type Selection,
    selectAllOf,
    selectRange,
} from './selection'

const sel = (entries: [string, 'file' | 'folder'][]): Selection => new Map(entries)

test('inside means below a folder, at any depth, on the same remote', () => {
    expect(isInside('gdrive:a/b', 'gdrive:a', POSIX)).toBe(true)
    expect(isInside('gdrive:a/b/c.txt', 'gdrive:a', POSIX)).toBe(true)
    expect(isInside('gdrive:a', 'gdrive:a', POSIX)).toBe(false)
    expect(isInside('gdrive:ab', 'gdrive:a', POSIX)).toBe(false)
    expect(isInside('other:a/b', 'gdrive:a', POSIX)).toBe(false)
    expect(isInside('gdrive:a/b', 'gdrive:', POSIX)).toBe(true)
    expect(isInside('sftp:/a/b', 'sftp:a', POSIX)).toBe(false)
    expect(isInside('/Users/me/x', '/Users/me', POSIX)).toBe(true)
    expect(isInside('/Users/me/x', '/', POSIX)).toBe(true)
    expect(isInside('C:\\Users\\Me\\x', 'c:\\users\\me', WINDOWS)).toBe(true)
})

test('an item inside a selected folder is held by it', () => {
    const selection = sel([
        ['gdrive:a', 'folder'],
        ['gdrive:b.txt', 'file'],
    ])
    expect(folderHolding(selection, 'gdrive:a/x.txt', POSIX)).toBe('gdrive:a')
    expect(folderHolding(selection, 'gdrive:a/deep/x.txt', POSIX)).toBe('gdrive:a')
    expect(folderHolding(selection, 'gdrive:a', POSIX)).toBeUndefined()
    expect(folderHolding(selection, 'gdrive:ab/x', POSIX)).toBeUndefined()
    expect(folderHolding(selection, 'gdrive:b.txt/x', POSIX)).toBeUndefined()
})

test('selecting a folder unticks what is inside it, and so does unticking it', () => {
    const selection = sel([
        ['gdrive:a/x.txt', 'file'],
        ['gdrive:a/sub', 'folder'],
        ['gdrive:b.txt', 'file'],
    ])
    addTo(selection, { key: 'gdrive:a', isDir: true }, POSIX)
    expect([...selection.keys()]).toEqual(['gdrive:b.txt', 'gdrive:a'])
    selection.set('gdrive:a/y.txt', 'file')
    removeFrom(selection, 'gdrive:a', POSIX)
    expect([...selection.keys()]).toEqual(['gdrive:b.txt'])
    addTo(selection, { key: 'gdrive:c.txt', isDir: false }, POSIX)
    expect([...selection.keys()]).toEqual(['gdrive:b.txt', 'gdrive:c.txt'])
})

test('select all skips items inside selected folders, and names the folder', () => {
    const selection = sel([['gdrive:a', 'folder']])
    const { next, holder } = selectAllOf(
        selection,
        [
            { key: 'gdrive:a/x.txt', isDir: false },
            { key: 'gdrive:b/y.txt', isDir: false },
            { key: 'gdrive:b', isDir: true },
            { key: 'gdrive:c.txt', isDir: false },
        ],
        POSIX
    )
    expect(holder).toBe('gdrive:a')
    expect([...next.keys()]).toEqual(['gdrive:a', 'gdrive:b', 'gdrive:c.txt'])
    expect([...selection.keys()]).toEqual(['gdrive:a'])
    expect(selectAllOf(new Map(), [{ key: 'gdrive:z', isDir: false }], POSIX).holder).toBe(
        undefined
    )
})

test('the toast names the selected folder', () => {
    expect(alreadySelected('gdrive:photos/2024', POSIX)).toEqual({
        title: 'Already selected',
        description:
            '“2024” is selected, so its contents are included already. Unselect it to choose items inside it.',
    })
})

const listed = ['a', 'b', 'c', 'd'].map((name) => ({ key: `gdrive:${name}`, isDir: name === 'b' }))

test('a range runs from the anchor to the target, in either direction', () => {
    const down = selectRange(sel([]), listed, 'gdrive:a', 'gdrive:c', [], POSIX)
    expect([...down.next.keys()].sort()).toEqual(['gdrive:a', 'gdrive:b', 'gdrive:c'])
    expect(down.next.get('gdrive:b')).toBe('folder')
    const up = selectRange(sel([]), listed, 'gdrive:d', 'gdrive:c', [], POSIX)
    expect([...up.next.keys()].sort()).toEqual(['gdrive:c', 'gdrive:d'])
})

test('a shorter range takes back what the last one added, and nothing else', () => {
    const before = sel([
        ['gdrive:elsewhere/x', 'file'],
        ['gdrive:b', 'folder'],
    ])
    const long = selectRange(before, listed, 'gdrive:a', 'gdrive:d', [], POSIX)
    const short = selectRange(long.next, listed, 'gdrive:a', 'gdrive:a', long.added, POSIX)
    expect([...short.next.keys()].sort()).toEqual(['gdrive:a', 'gdrive:b', 'gdrive:elsewhere/x'])
})

test('a range with an anchor that is not listed is the target alone', () => {
    const range = selectRange(sel([]), listed, 'gdrive:gone/z', 'gdrive:c', [], POSIX)
    expect([...range.next.keys()]).toEqual(['gdrive:c'])
})

test('a range in another folder keeps what a range picked in the first', () => {
    const first = selectRange(sel([]), listed, 'gdrive:a', 'gdrive:c', [], POSIX)
    const other = ['x', 'y', 'z'].map((name) => ({ key: `gdrive:other/${name}`, isDir: false }))
    // The anchor and what it added are still the first folder's.
    const second = selectRange(first.next, other, 'gdrive:a', 'gdrive:other/y', first.added, POSIX)
    expect([...second.next.keys()].sort()).toEqual([
        'gdrive:a',
        'gdrive:b',
        'gdrive:c',
        'gdrive:other/y',
    ])
})
