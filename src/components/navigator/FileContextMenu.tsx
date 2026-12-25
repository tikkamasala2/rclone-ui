import {
    cn,
    Dropdown,
    DropdownItem,
    DropdownMenu,
    DropdownSection,
    DropdownTrigger,
} from '@heroui/react'
import { t } from '@lingui/core/macro'
import { type ComponentType, type HTMLAttributes, type Ref, useEffect } from 'react'
import { createPortal } from 'react-dom'

export type MenuAction = {
    key: string
    label: string
    icon: ComponentType<{ className?: string }>
    danger?: boolean
    onPress: () => void
}

export type OpenMenu = {
    x: number
    y: number
    /** What the menu acts on, when it isn't plain from where it was opened. */
    title?: string
    sections: MenuAction[][]
}

/** A menu at a point of the window. */
export default function FileContextMenu({
    menu,
    onClose,
}: {
    menu: OpenMenu | null
    onClose: () => void
}) {
    useEffect(() => {
        if (!menu) return
        // A right click outside the menu closes it, instead of opening the webview's own menu.
        const close = (e: MouseEvent) => {
            e.preventDefault()
            onClose()
        }
        document.addEventListener('contextmenu', close)
        return () => document.removeEventListener('contextmenu', close)
    }, [menu, onClose])

    if (!menu) return null
    const sections = menu.sections.filter((section) => section.length > 0)
    const name = menu.title ?? t`File actions`

    return (
        <Dropdown
            key={`${menu.x},${menu.y}`}
            isOpen={true}
            onOpenChange={(open) => {
                if (!open) onClose()
            }}
            placement="bottom-start"
            offset={2}
        >
            {/* HeroUI places the menu by its trigger, so the trigger is a point at the click. */}
            <DropdownTrigger>
                <Anchor x={menu.x} y={menu.y} />
            </DropdownTrigger>
            <DropdownMenu aria-label={name} autoFocus="first">
                {sections.map((section, index) => (
                    <DropdownSection
                        key={section[0].key}
                        aria-label={index === 0 ? name : t`More actions`}
                        title={index === 0 ? menu.title : undefined}
                        showDivider={index < sections.length - 1}
                        className="mb-0"
                    >
                        {section.map(({ key, label, icon: Icon, danger, onPress }) => (
                            <DropdownItem
                                key={key}
                                textValue={label}
                                color={danger ? 'danger' : 'default'}
                                className={cn(danger && 'text-danger')}
                                startContent={<Icon className="size-4 shrink-0" />}
                                onPress={() => {
                                    onClose()
                                    onPress()
                                }}
                            >
                                {label}
                            </DropdownItem>
                        ))}
                    </DropdownSection>
                ))}
            </DropdownMenu>
        </Dropdown>
    )
}

function Anchor({
    x,
    y,
    ...props
}: HTMLAttributes<HTMLSpanElement> & { x: number; y: number; ref?: Ref<HTMLSpanElement> }) {
    return createPortal(
        <span
            {...props}
            aria-hidden={true}
            className="fixed size-px pointer-events-none"
            style={{ left: x, top: y }}
        />,
        document.body
    )
}
