import { describe, expect, it } from 'vitest'
import { barCommands, commandLabel, groupMenu, historyMenu, hoverCommands, itemMenu } from './menu'
import {
    type HistoryItem,
    type ItemState,
    pauseLimit,
    type QueueGroup,
    type QueueItem,
} from './rows'

const item = (state: ItemState, over: Partial<QueueItem> = {}): QueueItem => ({
    transfer: 'a',
    item: state,
    seq: 1,
    action: 'copied',
    name: 'x',
    source: '/x',
    destination: 'r:x',
    folder: false,
    size: 1,
    state,
    movable: true,
    ...over,
})

const group = (over: Partial<QueueGroup> = {}): QueueGroup => ({
    transfer: 'a',
    seq: 1,
    operation: 'copy',
    action: 'copied',
    destination: 'r:x',
    waiting: 1,
    held: 0,
    running: 0,
    done: 0,
    total: 1,
    queuePosition: 0,
    wholeHeld: false,
    pausable: true,
    runningFolder: false,
    restored: false,
    ...over,
})

const done = (state: HistoryItem['state'], transfer = 'a') =>
    ({ key: state, transfer, state }) as HistoryItem

const all = (sections: string[][]) => sections.flat()
const ORDER = ['startNext', 'up', 'down', 'bottom']
const LOOK = ['show', 'copyPath', 'details']

describe('item menu', () => {
    it('orders, starts, pauses and removes a waiting item', () => {
        expect(all(itemMenu([item('waiting')]))).toEqual([
            ...ORDER,
            'startNow',
            'pause',
            ...LOOK,
            'remove',
        ])
    })

    it('resumes a paused one', () => {
        const commands = all(itemMenu([item('held')]))
        expect(commands).toContain('resume')
        expect(commands).not.toContain('pause')
    })

    it.each(['listing', 'running', 'done', 'failed', 'skipped'] as const)(
        'only looks at a %s one',
        (state) => {
            expect(all(itemMenu([item(state)]))).toEqual(LOOK)
        }
    )

    it('only looks at one that rclone orders', () => {
        expect(all(itemMenu([item('waiting', { movable: false })]))).toEqual(LOOK)
    })

    it('offers Pause and Resume for a mixed selection, without paths', () => {
        const commands = all(itemMenu([item('waiting'), item('held')]))
        expect(commands).toEqual([...ORDER, 'startNow', 'pause', 'resume', 'details', 'remove'])
    })

    it('keeps removing when the selection has a running item too, and drops ordering', () => {
        const commands = all(itemMenu([item('waiting'), item('running')]))
        expect(commands).toEqual(['pause', 'details', 'remove'])
    })

    it('has no details for items of two transfers', () => {
        const commands = all(itemMenu([item('waiting'), item('held', { transfer: 'b' })]))
        expect(commands).not.toContain('details')
    })

    it('shows two buttons on hover, and only for a pending row', () => {
        expect(hoverCommands(item('waiting'))).toEqual(['startNext', 'pause'])
        expect(hoverCommands(item('held'))).toEqual(['startNext', 'resume'])
        expect(hoverCommands(item('running'))).toEqual([])
        expect(hoverCommands(item('waiting', { movable: false }))).toEqual([])
    })

    it('has Start next, Pause, Resume and Remove in the selection bar', () => {
        expect(barCommands([item('waiting'), item('held')])).toEqual([
            'startNext',
            'pause',
            'resume',
            'remove',
        ])
        expect(barCommands([item('running')])).toEqual([])
    })
})

describe('transfer menu', () => {
    it('orders and removes a waiting transfer', () => {
        expect(all(groupMenu(group({ queuePosition: 2 })))).toEqual([
            ...ORDER,
            'startNow',
            'pause',
            'details',
            'remove',
        ])
    })

    it('pauses or stops a running one', () => {
        expect(all(groupMenu(group()))).toEqual(['pause', 'details', 'stop'])
        expect(all(groupMenu(group({ wholeHeld: true })))).toContain('resume')
    })

    it('only stops a running transfer with nothing to pause', () => {
        expect(all(groupMenu(group({ pausable: false })))).toEqual(['details', 'stop'])
        const folder = group({ pausable: false, runningFolder: true })
        expect(all(groupMenu(folder))).toEqual(['details', 'stop'])
        expect(pauseLimit(folder)).toContain('once it has started')
        expect(pauseLimit(group({ action: 'synced', pausable: false }))).toContain('between files')
        expect(pauseLimit(group())).toBeNull()
    })
})

describe('done menu', () => {
    it('retries a failed row only', () => {
        expect(all(historyMenu([done('failed')]))).toEqual([...LOOK, 'retry'])
        expect(all(historyMenu([done('completed')]))).toEqual(LOOK)
    })

    it('copies the paths of several rows', () => {
        expect(all(historyMenu([done('failed'), done('completed', 'b')]))).toEqual(['copyPath'])
    })
})

it('names every command', () => {
    for (const command of [...ORDER, ...LOOK, 'startNow', 'pause', 'resume', 'retry', 'stop'])
        expect(commandLabel(command as never)).not.toBe('')
})
