import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { touchScrollContain } from '~/styles/popover.css'
import { clippedText, fullWidthFieldTrigger } from '~/styles/shared.css'
import { extractStyleCallBlock } from '~/test-support/styleSource'
import { menuHeaderTitle, menuList } from './DropdownMenu.css'
import { fieldTrigger } from './SelectMenu.css'

// jsdom/happy-dom do not execute WebKit touch scrolling or flex overflow shrinkage under
// an iOS visual viewport. Pin the CSS rules that keep SelectMenu / DropdownMenuList
// touch-scrollable, truncated, and shrinkable inside a keyboard-constrained popover.

const here = dirname(fileURLToPath(import.meta.url))
const dropdownCssSource = readFileSync(join(here, 'DropdownMenu.css.ts'), 'utf8')
const selectCssSource = readFileSync(join(here, 'SelectMenu.css.ts'), 'utf8')

describe('SelectMenu styles', () => {
  it('contains vertical touch scrolling and shrinks cleanly when the host popover clamps', () => {
    const block = extractStyleCallBlock(dropdownCssSource, 'menuList')
    expect(block).toMatch(/flex:\s*'1 1 auto'/)
    expect(block).toMatch(/minHeight:\s*0/)
    expect(block).toMatch(/overflow:\s*'auto'/)
    expect(block).toMatch(/touchAction:\s*'pan-y'/)
    expect(menuList.split(' ')).toContain(touchScrollContain)
  })

  it('keeps the sticky header row pinned while the list shrinks and truncates long labels', () => {
    const headerBlock = extractStyleCallBlock(dropdownCssSource, 'menuHeader')
    expect(headerBlock).toMatch(/flexShrink:\s*0/)
    expect(menuHeaderTitle.split(' ')).toContain(clippedText)
    expect(fieldTrigger.split(' ')).toEqual(expect.arrayContaining(fullWidthFieldTrigger.split(' ')))

    const chipBlock = extractStyleCallBlock(selectCssSource, 'chipTrigger')
    expect(chipBlock).toMatch(/['"]?minWidth['"]?:\s*0/)
    expect(chipBlock).toMatch(/['"]?maxWidth['"]?:/)
  })

  it('raises the search input font size to 16px on narrow screens to prevent iOS Safari auto-zoom', () => {
    const block = extractStyleCallBlock(dropdownCssSource, 'menuSearchInput')
    expect(block).toMatch(/breakpoints\.sm\s*-\s*1/)
    expect(block).toMatch(/fontSize:\s*'16px'/)
  })
})
