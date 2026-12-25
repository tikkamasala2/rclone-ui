import { describe, expect, it } from 'vitest'
import { readShown, saveShown } from './shown'

function memory() {
    const values = new Map<string, string>()
    return {
        getItem: (key: string) => values.get(key) ?? null,
        setItem: (key: string, value: string) => {
            values.set(key, value)
        },
    }
}

const START = { view: 'files', state: '', search: '' } as const

describe('readShown', () => {
    it('starts with the files of every end, and no search', () => {
        expect(readShown(memory())).toEqual(START)
        expect(readShown(undefined)).toEqual(START)
    })

    it('finds what was shown as it was left', () => {
        const storage = memory()
        saveShown({ view: 'operations', state: 'failed', search: '#12' }, storage)
        expect(readShown(storage)).toEqual({ view: 'operations', state: 'failed', search: '#12' })
    })

    it('drops what it cannot read', () => {
        const storage = memory()
        for (const stored of ['{"view":"nope","state":"running","search":3}', 'not json', 'null']) {
            storage.setItem('history', stored)
            expect(readShown(storage)).toEqual(START)
        }
    })
})
