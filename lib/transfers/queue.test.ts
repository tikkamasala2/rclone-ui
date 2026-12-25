import { describe, expect, it } from 'vitest'
import { inRunningOrder, movesOf, waitingOf } from './queue'

const at = (id: string, createdAt: number, queuePosition?: number) => ({
    id,
    createdAt,
    queuePosition,
})

describe('the waiting order', () => {
    const list = [at('late', 4, 1), at('old', 1), at('early', 2, 2), at('new', 3)]

    it('puts the running ones first, newest first, then the waiting ones by their turn', () => {
        expect([...list].sort(inRunningOrder).map((t) => t.id)).toEqual([
            'new',
            'old',
            'late',
            'early',
        ])
        expect(waitingOf(list).map((t) => t.id)).toEqual(['late', 'early'])
    })

    it('offers only the moves that change something', () => {
        expect(movesOf(0, 3)).toEqual([])
        expect(movesOf(1, 1)).toEqual([])
        expect(movesOf(1, 3)).toEqual(['down', 'bottom'])
        expect(movesOf(2, 3)).toEqual(['top', 'up', 'down', 'bottom'])
        expect(movesOf(3, 3)).toEqual(['top', 'up'])
    })
})
