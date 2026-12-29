import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

const css = readFileSync('src/styles.css', 'utf8')

/** The colours of every block that defines the theme: dark, light and automatic. */
const themes = [...css.matchAll(/\{([^{}]*--working:[^{}]*)\}/g)].map(
  (block) => new Map([...block[1]!.matchAll(/--([\w-]+):\s*(#[0-9a-f]+);/g)].map((m) => [m[1]!, m[2]!]))
)

function luminance(hex: string): number {
  const full = hex.length === 4 ? hex.replace(/[0-9a-f]/g, '$&$&') : hex
  const [r, g, b] = [1, 3, 5].map((i) => {
    const c = parseInt(full.slice(i, i + 2), 16) / 255

    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  }) as [number, number, number]

  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

function contrast(a: string, b: string): number {
  const [low, high] = [luminance(a), luminance(b)].sort((x, y) => x - y) as [number, number]

  return (high + 0.05) / (low + 0.05)
}

describe('the colour of finished sessions', () => {
  it('is defined in every theme block', () => {
    expect(themes).toHaveLength(3)
  })

  it.each([0, 1, 2])('is its own and readable in theme block %i', (i) => {
    const theme = themes[i]!
    const finished = theme.get('finished')!
    expect([theme.get('working'), theme.get('idle')]).not.toContain(finished)
    // The automatic light block repeats only colours, over the same ones.
    for (const surface of ['bg', 'panel', 'raised']) {
      expect(contrast(finished, theme.get(surface)!)).toBeGreaterThanOrEqual(4.5)
    }
  })
})

describe('the logo that leads home', () => {
  const rules = (selector: string): string =>
    [...css.matchAll(new RegExp(`(?:^|\\n)\\s*${selector.replace('.', '\\.')} \\{([^{}]*)\\}`, 'g'))].map((m) => m[1]!).join('')

  it('looks like the logo, not like a link', () => {
    // The logo takes the text colour; as a link it would take the link colour.
    expect(rules('header .home')).toMatch(/\bcolor: inherit;/)
    expect(rules('header .home')).toMatch(/text-decoration: none;/)
  })

  it('is no wider than the logo where the grid stacks the header', () => {
    expect(rules('header .home')).toMatch(/place-self: end start;/)
  })
})

describe('a button that is not available', () => {
  it('looks the same whether disabled or only marked so', () => {
    expect(css).toMatch(/button:disabled,\nbutton\[aria-disabled='true'\] \{/)
  })
})
