import { expect, test } from 'vitest'
import { POSIX, WINDOWS } from '../../../lib/paths'
import { addTo, type Selection, selectAllOf, selectRange } from './selection'
import {
    type Children,
    expandable,
    extendTarget,
    flatten,
    folderCwd,
    marks,
    relativeName,
    renamedRow,
    rowDrop,
    type TreeRow,
    treeKey,
    typeAhead,
} from './tree'
import type { Entry } from './types'

test('a folder row is opened at its own full path, however deep it is', () => {
    const at = (fullPath: string, host = POSIX) => folderCwd({ fullPath }, host)
    // Listed at `r:a`, but nested two levels down.
    expect(at('r:a/b/c')).toBe('a/b/c')
    expect(at('/x/y/z')).toBe('/x/y/z')
    expect(at('C:\\x\\y\\z', WINDOWS)).toBe('C:\\x\\y\\z')
    expect(at('gdrive,shared_with_me:a/b')).toBe('a/b')
    expect(at('sftp:/var/log')).toBe('/var/log')
    expect(at('s3:bucket')).toBe('bucket')
})

const SEPARATORS = /[/:]/

const file = (path: string): Entry => ({
    key: path,
    name: path.split(SEPARATORS).filter(Boolean).pop() ?? '',
    isDir: false,
    fullPath: path,
})
const folder = (path: string): Entry => ({ ...file(path), isDir: true })

// `r:a` holds `x.txt` and `sub`, which holds its own `x.txt` and `deep`.
const root = [folder('r:a/sub'), folder('r:a/zz'), file('r:a/x.txt')]
const below: Record<string, Children> = {
    'r:a/sub': { entries: [folder('r:a/sub/deep'), file('r:a/sub/x.txt')], status: null },
    'r:a/sub/deep': { entries: [], status: { kind: 'empty' } },
}
const rowsOf = (...open: string[]) =>
    flatten({
        root,
        folder: 'r:a',
        isOpen: (path) => open.includes(path),
        childrenOf: (path) => below[path],
        host: POSIX,
    })
const keys = (rows: TreeRow[]) => rows.map((row) => row.key)
const entries = (rows: TreeRow[]) =>
    rows.flatMap((row) => (row.kind === 'entry' ? [row.entry] : []))

test('an open folder has its rows below it, and a status when it has something to say', () => {
    expect(keys(rowsOf())).toEqual(['r:a/sub', 'r:a/zz', 'r:a/x.txt'])
    const rows = rowsOf('r:a/sub', 'r:a/sub/deep')
    expect(keys(rows)).toEqual([
        'r:a/sub',
        'r:a/sub/deep',
        '\0status:r:a/sub/deep',
        'r:a/sub/x.txt',
        'r:a/zz',
        'r:a/x.txt',
    ])
    expect(rows.map((row) => row.depth)).toEqual([0, 1, 2, 1, 0, 0])
    expect(rows[3]).toMatchObject({
        parentKey: 'r:a/sub',
        posinset: 2,
        setsize: 2,
        expandable: false,
    })
    expect(rows[4]).toMatchObject({ posinset: 2, setsize: 3, expandable: true, expanded: false })
    // A folder whose listing hasn't been asked for yet waits.
    expect(rowsOf('r:a/zz')[2]).toMatchObject({ kind: 'status', status: { kind: 'waiting' } })
    // What is below a collapsed folder is not in the tree.
    expect(keys(rowsOf('r:a/sub/deep'))).toEqual(keys(rowsOf()))
})

test('two files of one name in different folders are different rows', () => {
    const rows = entries(rowsOf('r:a/sub'))
    const named = rows.filter((entry) => entry.name === 'x.txt')
    expect(named.map((entry) => entry.fullPath)).toEqual(['r:a/sub/x.txt', 'r:a/x.txt'])
    const byKey = new Map(rows.map((entry) => [entry.key, entry]))
    expect(byKey.get('r:a/sub/x.txt')?.fullPath).toBe('r:a/sub/x.txt')
    expect(relativeName({ fullPath: 'r:a/sub/x.txt' }, 1, POSIX)).toBe('sub/x.txt')
    expect(relativeName({ fullPath: 'r:a/x.txt' }, 0, POSIX)).toBe('x.txt')
    expect(relativeName({ fullPath: 'r:Sub/X.txt' }, 1, POSIX)).toBe('Sub/X.txt')
    expect(relativeName({ fullPath: 'C:\\t\\A\\Sub\\x' }, 2, WINDOWS)).toBe('A/Sub/x')
})

test('rows with one path get keys of their own, and only the first expands', () => {
    const twice = flatten({
        root: [folder('r:a/d'), folder('r:a/d')],
        folder: 'r:a',
        isOpen: () => true,
        childrenOf: () => ({ entries: [file('r:a/d/f')], status: null }),
        host: POSIX,
    })
    expect(new Set(keys(twice)).size).toBe(twice.length)
    expect(twice.filter((row) => row.kind === 'entry' && row.expanded)).toHaveLength(1)
})

test('a folder whose path is not below its parent does not expand', () => {
    expect(expandable(folder('r:a/b'), 'r:a', POSIX)).toBe(true)
    expect(expandable(folder('r:a//'), 'r:a', POSIX)).toBe(false)
    expect(expandable(folder('r:a'), 'r:a', POSIX)).toBe(false)
    expect(expandable(folder('other:a/b'), 'r:a', POSIX)).toBe(false)
    expect(expandable(file('r:a/b'), 'r:a', POSIX)).toBe(false)
})

test('a range over the rows takes the full paths of the rows it covers', () => {
    const rows = entries(rowsOf('r:a/sub'))
    const { next } = selectRange(new Map(), rows, 'r:a/sub/x.txt', 'r:a/x.txt', [], POSIX)
    expect([...next.keys()]).toEqual(['r:a/zz', 'r:a/sub/x.txt', 'r:a/x.txt'])
})

test('a selected folder and its visible rows give the folder alone', () => {
    const rows = entries(rowsOf('r:a/sub', 'r:a/sub/deep'))
    const { next } = selectRange(new Map(), rows, 'r:a/sub', 'r:a/sub/x.txt', [], POSIX)
    expect([...next.keys()]).toEqual(['r:a/sub'])
    const all = selectAllOf(new Map(), rows, POSIX).next
    expect([...all.keys()]).toEqual(['r:a/sub', 'r:a/zz', 'r:a/x.txt'])
    const picked: Selection = new Map([['r:a/sub/x.txt', 'file']])
    addTo(picked, folder('r:a/sub'), POSIX)
    expect([...picked.keys()]).toEqual(['r:a/sub'])
})

test('rows below a selected folder are included, and folders above a selection partly', () => {
    const rows = rowsOf('r:a/sub', 'r:a/sub/deep')
    const held = marks(rows, new Map([['r:a/sub', 'folder']]), POSIX)
    expect([...held.included]).toEqual([
        ['r:a/sub/deep', 'r:a/sub'],
        ['r:a/sub/x.txt', 'r:a/sub'],
    ])
    expect([...held.partly]).toEqual([])
    const inside: Selection = new Map([['r:a/sub/deep/f', 'file']])
    expect([...marks(rows, inside, POSIX).partly]).toEqual(['r:a/sub', 'r:a/sub/deep'])
    // A collapsed folder says it too.
    expect([...marks(rowsOf(), inside, POSIX).partly]).toEqual(['r:a/sub'])
    // A folder of a longer name is another folder.
    expect([...marks(rowsOf(), new Map([['r:a/subway/f', 'file']]), POSIX).partly]).toEqual([])
    expect([...marks(rowsOf(), new Map([['r:ab', 'file']]), POSIX).partly]).toEqual([])
})

test('50,000 rows flatten and are marked quickly', () => {
    const big = Array.from({ length: 50_000 }, (_, i) =>
        i % 2 ? folder(`r:a/d${i}`) : file(`r:a/f${i}`)
    )
    const selected: Selection = new Map(
        big.map((entry) => [entry.key, entry.isDir ? 'folder' : 'file'])
    )
    const start = performance.now()
    const rows = flatten({
        root: [folder('r:a/open')],
        folder: 'r:a',
        isOpen: (path) => path === 'r:a/open',
        childrenOf: () => ({
            entries: big.map((e) => ({
                ...e,
                key: `${e.key}/in`,
                fullPath: `r:a/open/${e.name}`,
            })),
            status: null,
        }),
        host: POSIX,
    })
    marks(rows, selected, POSIX)
    expect(rows).toHaveLength(50_001)
    expect(performance.now() - start).toBeLessThan(5000)
})

test('typing finds the next name from the focused row on', () => {
    const names = ['alpha', 'b c', 'bfile', 'bz', 'c1', 'c2']
    expect(typeAhead(names, 0, 'b')).toBe(1)
    expect(typeAhead(names, 3, 'b')).toBe(3)
    expect(typeAhead(names, 0, 'bz')).toBe(3)
    expect(typeAhead(names, 0, 'b c')).toBe(1)
    expect(typeAhead(names, 4, 'B')).toBe(1)
    expect(typeAhead(names, 4, 'cc')).toBe(5)
    expect(typeAhead(names, 5, 'ccc')).toBe(4)
    expect(typeAhead(names, 0, 'x')).toBe(-1)
})

test('keys with a modifier are the window’s', () => {
    const press = (key: string, more: Partial<KeyboardEvent> = {}, typing = false) =>
        treeKey(
            { key, metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, ...more },
            typing
        )
    for (const key of ['r', 'f', 'a', 'ArrowUp', 'Backspace', 'Delete']) {
        expect(press(key, { metaKey: true })).toBe(null)
        expect(press(key, { ctrlKey: true })).toBe(null)
    }
    expect(press('Delete')).toBe(null)
    expect(press('Escape')).toBe(null)
    expect(press('ContextMenu')).toBe(null)
    expect(press('ArrowDown', { shiftKey: true })).toEqual({
        kind: 'move',
        to: 'down',
        extend: true,
    })
    expect(press(' ')).toEqual({ kind: 'toggle' })
    expect(press(' ', {}, true)).toEqual({ kind: 'type', char: ' ' })
    expect(press('A', { shiftKey: true })).toEqual({ kind: 'type', char: 'A' })
    expect(press('ArrowRight')).toEqual({ kind: 'expand' })
    expect(press('ArrowLeft')).toEqual({ kind: 'collapse' })
    expect(press('Enter')).toEqual({ kind: 'open' })
})

test('a drop on a folder row goes to the row’s own path, and not onto itself', () => {
    const rows = rowsOf('r:a/sub')
    const at = (key: string) => rows.find((row) => row.key === key) as TreeRow
    const file = (path: string) => ({ path, type: 'file' as const })
    const dir = (path: string) => ({ path, type: 'folder' as const })
    const drop = (key: string, ...items: ReturnType<typeof file | typeof dir>[]) =>
        rowDrop(at(key), items, POSIX)
    // A nested row, and items from another panel.
    expect(drop('r:a/sub/deep', file('other:x'))).toEqual({
        destination: 'r:a/sub/deep',
        refused: false,
    })
    // Its own parent, itself, a folder that holds it.
    expect(drop('r:a/sub', file('r:a/sub/x.txt'))?.refused).toBe(true)
    expect(drop('r:a/sub', dir('r:a/sub'))?.refused).toBe(true)
    expect(drop('r:a/sub/deep', dir('r:a/sub'))?.refused).toBe(true)
    // A nested item moves up or across.
    expect(drop('r:a/zz', file('r:a/sub/x.txt'))?.refused).toBe(false)
    // One refused item refuses the drop.
    expect(drop('r:a/sub', file('other:x'), file('r:a/sub/x.txt'))?.refused).toBe(true)
    expect(rowDrop(at('r:a/x.txt'), [file('other:x')], POSIX)).toBe(null)
    expect(rowDrop(at('r:a/sub'), null, POSIX)?.refused).toBe(false)
})

test('a selection that lands on a status row goes to an entry’s row', () => {
    // sub, deep, the empty status, x.txt, zz, x.txt
    const rows = rowsOf('r:a/sub', 'r:a/sub/deep')
    expect(rows[2].kind).toBe('status')
    expect(extendTarget(rows, 1, 3)).toBe(3)
    // Down and up go on past it.
    expect(extendTarget(rows, 1, 2)).toBe(3)
    expect(extendTarget(rows, 3, 2)).toBe(1)
    // Nothing further that way: the last entry short of it.
    const last = rowsOf('r:a/zz').slice(0, 3)
    expect(last[2].kind).toBe('status')
    expect(extendTarget(last, 0, 2)).toBe(1)
    expect(extendTarget(last, 1, 2)).toBe(1)
    expect(extendTarget(last, 2, 2)).toBe(1)
    expect(extendTarget([last[2]], 0, 0)).toBe(-1)
})

test('a renamed row is found by its name beside where it was', () => {
    const rows = rowsOf('r:a/sub')
    const was = { parentKey: 'r:a/sub', key: 'r:a/sub/old.txt', name: 'x.txt' }
    // The nested x.txt, not the panel's own.
    expect(rows[renamedRow(rows, was)].key).toBe('r:a/sub/x.txt')
    expect(rows[renamedRow(rows, { ...was, parentKey: null })].key).toBe('r:a/x.txt')
    expect(renamedRow(rows, { ...was, name: 'old.txt' })).toBe(-1)
})
