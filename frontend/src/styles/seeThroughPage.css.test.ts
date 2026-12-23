// @vitest-environment jsdom
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { afterEach, describe, expect, it } from 'vitest'
import { bootSplashDocumentCss } from '~/lib/bootSplashTheme'
import { SEE_THROUGH_ATTRIBUTE } from '~/lib/seeThroughWindow'

/**
 * The rule that opens the page background, against the boot stylesheet that
 * paints it. The runner emits no stylesheet (see
 * `~/components/terminal/TerminalView.css.test.ts`), so the test reads the
 * selector out of the source and lets jsdom resolve the cascade.
 */
const source = readFileSync(join(dirname(fileURLToPath(import.meta.url)), 'global.css.ts'), 'utf8')

function seeThroughRule(): string {
  const match = new RegExp(`globalStyle\\('([^']*\\[${SEE_THROUGH_ATTRIBUTE}\\][^']*)', \\{\\s*background: '([^']+)',\\s*\\}\\)`).exec(source)
  if (!match)
    throw new Error(`No global rule sets a background for [${SEE_THROUGH_ATTRIBUTE}].`)
  return `${match[1]}{background:${match[2]}}`
}

const root = document.documentElement

afterEach(() => {
  document.head.replaceChildren()
  root.removeAttribute('data-theme')
  root.removeAttribute(SEE_THROUGH_ATTRIBUTE)
})

describe('the see-through page', () => {
  // The bundler and the server decide the order of the two stylesheets, so the
  // rule must win on specificity alone.
  it.each([
    ['light', 'before'],
    ['light', 'after'],
    ['dark', 'before'],
    ['dark', 'after'],
  ] as const)('opens both page backgrounds in %s mode with its rule %s the boot stylesheet', (mode, order) => {
    const sheets = [
      seeThroughRule(),
      bootSplashDocumentCss(),
    ]
    for (const css of order === 'before'
      ? sheets
      : sheets.toReversed())
      document.head.appendChild(document.createElement('style')).textContent = css
    root.setAttribute('data-theme', mode)
    const backgrounds = () => [root, document.body].map(element => getComputedStyle(element).backgroundColor)
    const closed = backgrounds()
    for (const background of closed)
      expect(background).toMatch(/^rgb\(/)

    root.setAttribute(SEE_THROUGH_ATTRIBUTE, '')
    expect(backgrounds()).toEqual(['rgba(0, 0, 0, 0)', 'rgba(0, 0, 0, 0)'])

    root.removeAttribute(SEE_THROUGH_ATTRIBUTE)
    expect(backgrounds()).toEqual(closed)
  })
})
