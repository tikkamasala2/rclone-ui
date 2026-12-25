/** What the list of past transfers shows in this window, kept while the window is open. */
import type { HistoryState, HistoryView } from '../../../lib/transfers/history'

export interface Shown {
    view: HistoryView
    state: HistoryState
    search: string
}

const VIEWS: readonly HistoryView[] = ['files', 'operations']
const STATES: readonly HistoryState[] = ['', 'completed', 'failed', 'stopped']

const KEY = 'history'

type Storage = Pick<globalThis.Storage, 'getItem' | 'setItem'>

const session = (): Storage | undefined =>
    typeof sessionStorage === 'undefined' ? undefined : sessionStorage

export function readShown(storage = session()): Shown {
    let kept: Partial<Shown> = {}
    try {
        kept = JSON.parse(storage?.getItem(KEY) ?? '{}') ?? {}
    } catch {}
    return {
        view: VIEWS.find((view) => view === kept.view) ?? 'files',
        state: STATES.find((state) => state === kept.state) ?? '',
        search: typeof kept.search === 'string' ? kept.search : '',
    }
}

export function saveShown(shown: Shown, storage = session()) {
    try {
        storage?.setItem(KEY, JSON.stringify(shown))
    } catch {}
}
