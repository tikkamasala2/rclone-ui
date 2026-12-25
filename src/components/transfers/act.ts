import { t } from '@lingui/core/macro'
import { formatErrorMessage } from '../../../lib/errors'
import { message } from '../../../lib/shell'

/** Runs a change to the queue, and says why when it fails. */
export async function changeQueue(change: () => Promise<unknown>): Promise<void> {
    try {
        await change()
    } catch (error) {
        await message(formatErrorMessage(error, t`Unknown error occurred`), {
            title: t`Couldn't change the transfer`,
            kind: 'error',
        })
    }
}
