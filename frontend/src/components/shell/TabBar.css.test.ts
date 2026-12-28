import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { closingTabSelectors } from '~/styles/tokens'
import { extractStyleCallBlock } from '~/test-support/styleSource'

const source = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'TabBar.css.ts'),
  'utf8',
)

describe('TabBar.css', () => {
  it('overlays tabClose over tabTrailingResting inside tabTrailingSlot on desktop strip tabs and swaps on hover or focus', () => {
    const slot = extractStyleCallBlock(source, 'tabTrailingSlot')
    expect(slot).toContain(`position: 'relative'`)
    expect(slot).toContain(`width: '16px'`)
    expect(slot).toContain(`height: '16px'`)

    const resting = extractStyleCallBlock(source, 'tabTrailingResting')
    expect(resting).toContain(`pointerEvents: 'none'`)

    expect(source).toMatch(
      /globalStyle\(`\$\{tab\} \$\{tabTrailingSlot\}:has\(\$\{tabTrailingResting\}\) \$\{tabClose\}`[\s\S]{0,180}?position:\s*'absolute'[\s\S]{0,120}?opacity:\s*0/,
    )
    expect(source).toMatch(
      /globalStyle\(`\$\{tab\}:hover \$\{tabTrailingSlot\}:has\(\$\{tabClose\}\) \$\{tabTrailingResting\}`[\s\S]{0,120}?opacity:\s*0/,
    )
    expect(source).toMatch(
      /globalStyle\(`\$\{tab\}:hover \$\{tabTrailingSlot\}:has\(\$\{tabTrailingResting\}\) \$\{tabClose\}`[\s\S]{0,120}?opacity:\s*1[\s\S]{0,80}?pointerEvents:\s*'auto'/,
    )
    expect(source).toMatch(
      /\$\{tab\} \$\{tabTrailingSlot\}:has\(\$\{tabClose\}:focus-visible\) \$\{tabTrailingResting\}`[\s\S]{0,80}?opacity:\s*0/,
    )
  })

  it('dims desktop tabs, mobile chips, and sheet rows when data-closing is true', () => {
    expect(closingTabSelectors['&[data-closing="true"]']).toEqual({ opacity: 0.6 })
    for (const name of ['tab', 'tabChip', 'sheetRow']) {
      const block = extractStyleCallBlock(source, name)
      expect(block).toContain('...closingTabSelectors')
    }
  })

  it('keeps coarse-pointer active tabs, micro tabs, and mobile sheet rows free of overlap or hidden dots', () => {
    expect(source).toMatch(
      /globalStyle\(`\$\{tab\}\[data-selected="true"\] \$\{tabTrailingSlot\}:has\(\$\{tabTrailingResting\}\) \$\{tabClose\}`[\s\S]{0,180}?position:\s*'static'[\s\S]{0,120}?opacity:\s*1/,
    )
    expect(source).toMatch(
      /globalStyle\(`\[data-tile-size="micro"\] \$\{tab\}:hover \$\{tabTrailingSlot\}:has\(\$\{tabClose\}\) \$\{tabTrailingResting\}`[\s\S]{0,120}?opacity:\s*1/,
    )
    expect(source).toMatch(
      /globalStyle\(`\$\{sheetRow\} \$\{tabTrailingSlot\}`[\s\S]{0,120}?width:\s*'auto'/,
    )
  })

  it('gives the pin and the close button of a sheet row one size, so that they form one column', () => {
    expect(source).toMatch(
      /globalStyle\(`\$\{sheetRow\} \$\{tabClose\}, \$\{sheetRow\} \$\{tabPin\}`, \{\s*width: '36px',\s*height: '36px',\s*\}\)/,
    )
  })

  it('keeps horizontal padding symmetric around newTabWrapper and collapsedNewTab across desktop and compact layouts', () => {
    const bar = extractStyleCallBlock(source, 'tabBar')
    expect(bar).toContain(`padding: '0 var(--space-2)'`)

    expect(source).toMatch(
      /globalStyle\(`\$\{newTabWrapper\}, \$\{collapsedNewTab\}`[\s\S]{0,260}?borderLeft:\s*'1px solid var\(--border\)'[\s\S]{0,200}?paddingLeft:\s*'var\(--space-2\)'/,
    )
    expect(source).toMatch(
      /globalStyle\(`\[data-tile-size="compact"\] \$\{collapsedNewTab\}`[\s\S]{0,120}?paddingLeft:\s*'var\(--space-1\)'/,
    )
    expect(source).toMatch(
      /globalStyle\(`\[data-tile-size="minimal"\] \$\{collapsedNewTab\}`[\s\S]{0,120}?paddingLeft:\s*'var\(--space-1\)'/,
    )
  })

  it('keeps pinned tabs visible in compact, minimal, micro, and coarse-pointer layouts and lays out dot alongside pin', () => {
    const pinStyle = extractStyleCallBlock(source, 'tabPin')
    expect(pinStyle).toContain(`color: 'var(--muted-foreground)'`)
    // Without its own width, the pin adds nothing to the smallest width of the tab,
    // and a full strip then draws the notification dot over the tab icon.
    expect(pinStyle).toContain(`width: '12px'`)
    expect(pinStyle).toContain(`flexShrink: 0`)

    const dividerStyle = extractStyleCallBlock(source, 'pinnedDivider')
    expect(dividerStyle).toContain(`pointerEvents: 'none'`)
    expect(dividerStyle).toContain(`backgroundColor: 'var(--border)'`)

    const sheetDividerStyle = extractStyleCallBlock(source, 'sheetPinnedDivider')
    expect(sheetDividerStyle).toContain(`pointerEvents: 'none'`)
    expect(sheetDividerStyle).toContain(`backgroundColor: 'var(--border)'`)

    // Only a strip row: `sheetRow` sets a wider gap for the same slot.
    expect(source).toMatch(
      /globalStyle\(`\$\{tab\} \$\{tabTrailingSlot\}:has\(\$\{tabTrailingResting\}\):has\(\$\{tabPin\}\)`[\s\S]{0,120}?width:\s*'auto'[\s\S]{0,60}?gap:\s*'var\(--space-1\)'/,
    )
    expect(source).toMatch(
      /closeOnlyTrailingSlot = `\$\{tabTrailingSlot\}:not\(:has\(\$\{tabTrailingResting\}, \$\{tabPin\}\)\)`/,
    )
    const rowsThatHideTheSlot = [...source.matchAll(/globalStyle\(`(.+) \$\{closeOnlyTrailingSlot\}`, \{/g)]
      .map(([, row]) => row!.match(/data-tile-size="(\w+)"/)?.[1] ?? 'not selected')
    expect(rowsThatHideTheSlot).toEqual(['not selected', 'compact', 'minimal', 'micro'])
  })
})
