/** The rows of folders that expand in place, and where each of them is. */
import { currentHost, type Host } from '../../../lib/paths'
import type { Entry } from './types'
import { placeOf } from './utils'

/**
 * The folder that opening a folder row shows, from the row's full path. A row's place is never
 * made from the panel's folder and the row's name: a nested row isn't in the panel's folder.
 */
export function folderCwd(entry: Pick<Entry, 'fullPath'>, host: Host = currentHost()): string {
    return placeOf(entry.fullPath, host).cwd
}
