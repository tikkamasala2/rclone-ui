import { describe, expect, it } from 'vitest'
import { distinctFolders, folderHint, groupProgress, type QueueGroup, repeatedNames } from './rows'

describe('folderHint', () => {
    it('names the copied folder of a file in it', () => {
        expect(folderHint({ item: '0/f2.bin', source: '/u/me/folder1/f2.bin' })).toBe('folder1')
        expect(folderHint({ item: '1/sub/f2.bin', source: 'gdrive:folder2/sub/f2.bin' })).toBe(
            'folder2/sub'
        )
        expect(folderHint({ item: '0/a/b/c/x', source: '/s/top/a/b/c/x' })).toBe('top/…/c')
    })
    it("names the parent of a dropped file, and copes with a remote's root", () => {
        expect(folderHint({ item: '3', source: '/u/me/photos/f2.bin' })).toBe('photos')
        expect(folderHint({ item: '0/f2.bin', source: 'gdrive:f2.bin' })).toBe('gdrive')
    })
})

it('distinctFolders takes as many folders as tell rows of one name apart', () => {
    const rows = ['/s/folder1/sub/f', '/s/folder2/sub/f', '/s/folder1/f'].map((source) => ({
        name: 'f',
        source,
    }))
    expect([...distinctFolders(rows).values()]).toEqual(['folder1/sub', 'folder2/sub', 'folder1'])
    expect(distinctFolders([{ name: 'g', source: '/s/g' }]).size).toBe(0)
})

it('repeatedNames finds the names of more than one row', () => {
    expect(repeatedNames([{ name: 'a' }, { name: 'b' }, { name: 'a' }])).toEqual(new Set(['a']))
})

it('marks a total that is still growing', () => {
    const group = { done: 3, total: 45, held: 0, queuePosition: 0, growing: true } as QueueGroup
    expect(groupProgress(group, false)).toBe('3/45+')
})

it("says how many files of a sync wait, as it's one item", () => {
    const group = { done: 0, total: 1, held: 0, queuePosition: 0, filesWaiting: 58 } as QueueGroup
    expect(groupProgress(group, true)).toBe('58 waiting')
    expect(groupProgress({ ...group, filesWaiting: 0 }, true)).toBe('0/1')
})
