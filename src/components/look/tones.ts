// The classes are spelled out per tone, because Tailwind only ships the classes it can read.

export const TONE_NAMES = [
    'blue',
    'indigo',
    'violet',
    'fuchsia',
    'pink',
    'red',
    'orange',
    'lime',
    'green',
    'cyan',
    'sky',
    'graphite',
] as const

export type Tone = (typeof TONE_NAMES)[number]

export const TONE_GRADIENT: Record<Tone, string> = {
    blue: 'from-sky-400 to-blue-600',
    indigo: 'from-indigo-400 to-indigo-600',
    violet: 'from-violet-400 to-violet-600',
    fuchsia: 'from-fuchsia-400 to-fuchsia-600',
    pink: 'from-pink-400 to-rose-600',
    red: 'from-red-400 to-red-600',
    orange: 'from-amber-400 to-orange-500',
    lime: 'from-lime-400 to-lime-600',
    green: 'from-emerald-400 to-emerald-600',
    cyan: 'from-cyan-400 to-cyan-600',
    sky: 'from-cyan-400 to-sky-600',
    graphite: 'from-zinc-500 to-zinc-700',
}

export const TONE_TEXT = Object.fromEntries(
    TONE_NAMES.map((tone) => [tone, tone === 'red' ? 'text-danger' : 'text-default-600'])
) as Record<Tone, string>

export const TONE_RGB = Object.fromEntries(
    TONE_NAMES.map((tone) => [tone, tone === 'red' ? 'var(--look-danger)' : 'var(--look-tone)'])
) as Record<Tone, string>

export const GLOSS =
    'look-gloss shadow-[inset_0_1px_0_rgb(255_255_255/0.3),0_1px_2px_rgb(0_0_0/0.15)]'
