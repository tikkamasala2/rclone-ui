// @vitest-environment node
// The skin's colors must stay readable, and HeroUI must keep giving the classes that skin.css
// selects: after an update of @heroui/theme, a failure here replaces a silent change of the look.
// biome-ignore lint/correctness/noNodejsModules: a test, and Vite gives an imported stylesheet no text.
import { readFileSync } from 'node:fs'
import { button, input, modal, select, tabs } from '@heroui/theme'
import { describe, expect, it } from 'vitest'
import { skin } from './skin.theme'

const css = readFileSync(new URL('./skin.css', import.meta.url), 'utf8')

/** The custom properties of the block that starts with `selector {` and has --look-line. */
function variables(selector: string) {
    const block = css.match(new RegExp(`^${selector} \\{\\n([^}]*--look-line:[^}]*)\\}`, 'm'))?.[1]
    if (!block) throw new Error(`no colors for ${selector}`)
    return Object.fromEntries(
        [...block.matchAll(/(--look-[\w-]+):\s*([^;]+);/g)].map(([, name, value]) => [name, value])
    )
}

type Mode = 'light' | 'dark'
type Scale = Record<number | 'DEFAULT', string>
type Colors = {
    background: string
    primary: Scale
    success: Scale
    warning: Scale
    danger: Scale
    default: Scale
    foreground: Scale
    content1: Scale
    content2: Scale
}

const themes = skin?.themes as unknown as Record<Mode, { colors: Colors }>
const colorsOf = (mode: Mode) => themes[mode].colors

function channels(color: string): number[] {
    return [1, 3, 5].map((i) => Number.parseInt(color.slice(i, i + 2), 16))
}

/** `color` at `alpha` over `ground`, both #rrggbb. */
function over(color: string, alpha: number, ground: string) {
    const under = channels(ground)
    return `#${channels(color)
        .map((v, i) => Math.round(v * alpha + under[i] * (1 - alpha)))
        .map((v) => v.toString(16).padStart(2, '0'))
        .join('')}`
}

/** The alpha of `rgb(0 0 0 / 0.1)`. */
const ALPHA = /\/\s*([\d.]+)\)/
const alphaOf = (value: string) => Number(value.match(ALPHA)?.[1])

function luminance(color: string) {
    const [r, g, b] = channels(color).map((v) => {
        const c = v / 255
        return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
    })
    return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

function contrast(a: string, b: string) {
    const [high, low] = [luminance(a), luminance(b)].sort((x, y) => y - x)
    return (high + 0.05) / (low + 0.05)
}

describe.each<Mode>(['light', 'dark'])('the %s colors', (mode) => {
    const light = mode === 'light'
    const c = colorsOf(mode)
    const vars = variables(light ? ':root' : '\\.dark')
    const ink = light ? '#000000' : '#ffffff'
    const ground = c.background
    const content1 = c.content1.DEFAULT
    const ctl = over(ink, alphaOf(vars['--look-control']), ground)
    const hover = over(ink, alphaOf(vars['--look-hover']), content1)
    const selected = over(c.primary.DEFAULT, light ? 0.12 : 0.18, content1)
    const idle = light ? over(c.default[200], 0.7, content1) : over('#ffffff', 0.1, content1)
    const track = vars['--look-track']
    const accent = vars['--look-accent-fill']
    const dangerFill = vars['--look-danger-fill']

    it.each([
        ['text on the ground', c.foreground.DEFAULT, ground],
        ['text on a panel', c.foreground.DEFAULT, content1],
        ['text on a control', c.foreground.DEFAULT, ctl],
        ['icons', c.default[600], ground],
        ['secondary text on the ground', c.default[500], ground],
        ['secondary text on a panel', c.default[500], content1],
        ['secondary text on a bar', c.default[500], c.content2.DEFAULT],
        ['secondary text on a hovered row', c.default[500], hover],
        ['secondary text on a selected row', c.default[500], selected],
        ['secondary text on a selected row, panel idle', c.default[500], idle],
        ['placeholders on the ground', c.default[400], ground],
        ['placeholders on a panel', c.default[400], content1],
        ['placeholders on default-100', c.default[400], c.default[100]],
        ['primary text on the ground', c.primary.DEFAULT, ground],
        ['primary text on a panel', c.primary.DEFAULT, content1],
        ['primary text on a selected row', c.primary.DEFAULT, selected],
        ['white on the accent fill', '#ffffff', accent],
        ['white on the danger fill', '#ffffff', dangerFill],
        ['danger text on the ground', c.danger.DEFAULT, ground],
        ['danger text on a panel', c.danger.DEFAULT, content1],
        ['danger text on a selected row', c.danger.DEFAULT, selected],
        ['warning text', c.warning.DEFAULT, content1],
        ['success text', c.success.DEFAULT, content1],
        [
            "a set chip's words",
            light ? c.primary[700] : c.primary.DEFAULT,
            over(c.primary.DEFAULT, 0.2, content1),
        ],
    ])('%s reads (4.5)', (_name, text, surface) => {
        expect(contrast(text, surface)).toBeGreaterThanOrEqual(4.5)
    })

    it.each([
        ['the track of a switch that is off', track, content1],
        ['the knob on that track', '#ffffff', track],
        ["a checkbox's line", track, content1],
        ['the accent fill', accent, ground],
        ['the focus outline', c.primary.DEFAULT, ground],
        ['progress on its track', c.primary.DEFAULT, over(ink, light ? 0.08 : 0.1, content1)],
    ])('%s shows (3)', (_name, edge, surface) => {
        expect(contrast(edge, surface)).toBeGreaterThanOrEqual(3)
    })
})

it('gives light and dark the same colors', () => {
    const keys = (value: object, path = ''): string[] =>
        Object.entries(value).flatMap(([key, inner]) =>
            typeof inner === 'object' ? keys(inner, `${path}${key}.`) : [`${path}${key}`]
        )
    expect(keys(colorsOf('dark'))).toEqual(keys(colorsOf('light')))
    expect(Object.keys(variables('\\.dark'))).toEqual(Object.keys(variables(':root')))
})

describe("HeroUI's classes that skin.css selects", () => {
    const has = (classes: string, name: string) => expect(classes.split(' ')).toContain(name)

    it('Button', () => {
        has(button({ size: 'sm' }), 'transform-gpu')
        has(button({ size: 'sm' }), 'h-8')
        has(button({ size: 'md' }), 'h-10')
        has(button({ size: 'lg' }), 'h-12')
        has(button({ isIconOnly: true }), 'px-0')
        has(button({ variant: 'flat', color: 'default' }), 'bg-default/40')
        has(button({ variant: 'solid', color: 'default' }), 'bg-default')
        has(button({ variant: 'solid', color: 'primary' }), 'bg-primary')
        has(button({ variant: 'solid', color: 'danger' }), 'bg-danger')
    })

    it('Input and Select', () => {
        has(input({ size: 'sm' }).inputWrapper(), 'h-8')
        has(input({ size: 'md' }).inputWrapper(), 'h-10')
        has(select({ size: 'sm' }).trigger(), 'h-8')
        has(select({ size: 'md' }).trigger(), 'h-10')
        has(select({}).trigger(), 'shadow-xs')
    })

    it('Tabs', () => {
        has(tabs({ variant: 'solid' }).tabList(), 'bg-default-100')
    })

    // A Drawer is a Modal that adds its own classes, so the full height comes from the Modal.
    it('Drawer', () => {
        has(modal({ size: 'full' }).base(), 'min-h-[100dvh]')
    })
})
