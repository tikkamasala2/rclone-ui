import { expect, test } from 'vitest'
import { POSIX, WINDOWS } from '../../../lib/paths'
import { folderCwd } from './tree'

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
