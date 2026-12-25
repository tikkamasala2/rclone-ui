import { describe, expect, it } from 'vitest'
import {
    type Action,
    endedWord,
    groupProgress,
    groupTitle,
    type HistoryItem,
    historyLines,
    type ItemState,
    itemWord,
    operationWord,
    type QueueGroup,
    type QueueItem,
    queueLines,
} from './rows'

const COULDNT = /^Couldn't /
const TRANSFERRED = /transferr/i

const ACTIONS: Action[] = [
    'copied',
    'moved',
    'synced',
    'downloaded',
    'deleted',
    'renamed',
    'cleaned',
]

const item = (over: Partial<QueueItem> = {}): QueueItem => ({
    transfer: 'a',
    item: '0',
    seq: 41,
    action: 'copied',
    name: 'x',
    source: '/x',
    destination: 'r:x',
    folder: false,
    size: 100,
    state: 'waiting',
    movable: true,
    ...over,
})

const group = (transfer: string, total: number): QueueGroup => ({
    transfer,
    seq: 41,
    operation: 'copy',
    action: 'copied',
    destination: 'r:x',
    waiting: total,
    held: 0,
    running: 0,
    done: 0,
    total,
    queuePosition: 0,
    wholeHeld: false,
    pausable: true,
    runningFolder: false,
    restored: false,
})

describe('words', () => {
    it('has a verb for every action and end', () => {
        expect(ACTIONS.map((a) => endedWord(a, 'completed'))).toEqual([
            'Copied',
            'Moved',
            'Synced',
            'Downloaded',
            'Deleted',
            'Renamed',
            'Cleaned up',
        ])
        for (const action of ACTIONS) {
            expect(endedWord(action, 'failed')).toMatch(COULDNT)
            expect(endedWord(action, 'stopped')).toBe('Stopped')
            expect(endedWord(action, 'interrupted')).toBe('Interrupted')
            expect(operationWord(action)).not.toBe('')
        }
    })

    it('never calls a deletion a transfer', () => {
        const states = ['completed', 'failed', 'stopped', 'interrupted'] as const
        for (const state of states) expect(endedWord('deleted', state)).not.toMatch(TRANSFERRED)
    })

    it('has words for every state of a queued item', () => {
        const words: Record<ItemState, string> = {
            waiting: 'Waiting',
            held: 'Paused',
            listing: 'Listing',
            running: 'Active',
            done: 'Copied',
            failed: "Couldn't copy",
            skipped: 'Removed',
        }
        for (const [state, word] of Object.entries(words)) {
            expect(itemWord(item({ state: state as ItemState }))).toBe(word)
        }
    })

    it('shows a running item’s percentage when its size is known', () => {
        expect(itemWord(item({ state: 'running', bytes: 62 }))).toBe('62%')
        expect(itemWord(item({ state: 'running', bytes: 62, size: -1 }))).toBe('Active')
    })

    it('titles a transfer, and counts what is done and paused', () => {
        const held = { ...group('a', 35), done: 8, held: 1 }
        expect(groupTitle(held)).toBe('#41 Copy')
        expect(groupProgress(held, false)).toBe('8/35')
        expect(groupProgress(held, true)).toBe('8/35 · 1 paused')
    })
})

describe('lines', () => {
    const keys = (lines: { key: string }[]) => lines.map((l) => l.key)

    it('has no header for one transfer with one item', () => {
        expect(keys(queueLines([item()], [group('a', 1)], new Set(), true))).toEqual(['a/0'])
    })

    it('puts each transfer’s items under its header, in the order of the groups', () => {
        const items = [item({ transfer: 'b' }), item(), item({ item: '1' })]
        const groups = [group('a', 2), group('b', 1)]
        expect(keys(queueLines(items, groups, new Set(), true))).toEqual([
            'g:a',
            'a/0',
            'a/1',
            'g:b',
            'b/0',
        ])
        expect(keys(queueLines(items, groups, new Set(['a']), true))).toEqual(['g:a', 'g:b', 'b/0'])
    })

    it('shows no header past the loaded pages', () => {
        const groups = [group('a', 2), group('b', 1)]
        expect(keys(queueLines([item()], groups, new Set(), false))).toEqual(['g:a', 'a/0'])
    })

    it('puts a day over its rows only when sorted by the finish time', () => {
        const now = new Date(2026, 5, 10, 12).getTime()
        const at = (key: string, endedAt: number) => ({ key, endedAt }) as HistoryItem
        const items = [at('1', now), at('2', now - 1000), at('3', now - 86_400_000)]
        expect(
            historyLines(items, true, now).map((l) => (l.kind === 'date' ? l.label : l.key))
        ).toEqual(['Today', '1', '2', 'Yesterday', '3'])
        expect(keys(historyLines(items, false, now))).toEqual(['1', '2', '3'])
    })
})
