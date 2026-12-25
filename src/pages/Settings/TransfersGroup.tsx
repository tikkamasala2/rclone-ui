import { Select, SelectItem } from '@heroui/react'
import { t } from '@lingui/core/macro'
import { useId } from 'react'
import { onErrorDialog } from '../../../lib/errors'
import { formatNumber } from '../../../lib/format'
import { usePref, usePrefsLoaded } from '../../../lib/prefs'
import { type Patch, saveSettings, useSettings } from '../../../lib/settings'
import { SettingRow, SettingsGroup, SwitchRow } from './SettingsGroup'
import { SECTIONS } from './sections'

const AT_ONCE = [1, 2, 3, 4, 5, 8, 10]
const FILES = [1, 2, 4, 8, 16, 32, 64]

export default function TransfersGroup() {
    const { settings } = useSettings()

    return (
        <SettingsGroup id="transfers" {...SECTIONS.transfers}>
            <CountRow
                title={t`Transfers running at once`}
                description={t`The others wait their turn, and the transfer list lets you reorder them. Deletes, renames and cleanups never wait. Lowering this stops none that run.`}
                value={settings?.transfers.maxActive}
                choices={AT_ONCE}
                zero={t`Unlimited`}
                patch={(maxActive) => ({ maxActive })}
            />
            <CountRow
                title={t`Files at once per transfer`}
                description={t`For new transfers. A number set in an operation’s own options wins.`}
                value={settings?.transfers.filesAtOnce}
                choices={FILES}
                zero={t({
                    message: 'Default (8)',
                    comment: 'The app’s own number of files that a transfer handles at once.',
                })}
                patch={(filesAtOnce) => ({ filesAtOnce })}
            />
            <SwitchRow
                title={t`Queue the files in folders one by one`}
                description={t`For new copies. Each file can then be paused, removed and reordered. Turning this off uses fewer requests and less memory, and a folder is then one item.`}
                isSelected={settings?.transfers.queueFiles ?? true}
                isDisabled={settings === undefined}
                onValueChange={(queueFiles) => saveSettings({ queueFiles })}
            />
            <PlacementRow />
        </SettingsGroup>
    )
}

function PlacementRow() {
    const titleId = useId()
    const loaded = usePrefsLoaded()
    const [placement, setPlacement] = usePref('transfersPlacement')
    return (
        <SettingRow
            title={t`Transfer list in Commander`}
            titleId={titleId}
            description={t`A narrow window always shows it at the bottom.`}
        >
            <Select
                aria-labelledby={titleId}
                size="sm"
                className="w-40"
                isDisabled={!loaded}
                selectedKeys={[placement]}
                disallowEmptySelection={true}
                onSelectionChange={(keys) => {
                    const picked = [...keys][0]
                    if (picked !== 'right' && picked !== 'bottom') return
                    setPlacement(picked).catch(onErrorDialog(t`Couldn't save the setting`))
                }}
                data-focus-visible="false"
            >
                <SelectItem key="right">{t`On the right`}</SelectItem>
                <SelectItem key="bottom">{t`At the bottom`}</SelectItem>
            </Select>
        </SettingRow>
    )
}

function CountRow({
    title,
    description,
    value,
    choices,
    zero,
    patch,
}: {
    title: string
    description: string
    value: number | undefined
    choices: number[]
    zero: string
    patch: (value: number) => Patch
}) {
    const titleId = useId()
    const saved = value ?? 0
    // A saved number that isn't offered is listed too, so the row can show it.
    const offered =
        saved === 0 || choices.includes(saved) ? choices : [...choices, saved].sort((a, b) => a - b)

    return (
        <SettingRow title={title} titleId={titleId} description={description}>
            <Select
                aria-labelledby={titleId}
                size="sm"
                className="w-40"
                isDisabled={value === undefined}
                selectedKeys={[String(saved)]}
                disallowEmptySelection={true}
                onSelectionChange={(keys) => {
                    const picked = [...keys][0]
                    if (picked !== undefined && Number(picked) !== saved) {
                        saveSettings(patch(Number(picked)))
                    }
                }}
                data-focus-visible="false"
            >
                {[0, ...offered].map((n) => (
                    <SelectItem key={String(n)}>{n === 0 ? zero : formatNumber(n)}</SelectItem>
                ))}
            </Select>
        </SettingRow>
    )
}
