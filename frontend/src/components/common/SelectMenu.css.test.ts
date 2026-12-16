import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { touchScrollContain } from '~/styles/popover.css'
import { extractStyleCallBlock } from '~/test-support/styleSource'
import { menuList } from './DropdownMenu.css'

// jsdom/happy-dom do not execute WebKit touch scrolling or flex overflow shrinkage under
// an iOS visual viewport. Pin the CSS rules that keep SelectMenu / DropdownMenuList
// touch-scrollable and shrinkable inside a keyboard-constrained popover.

const dropdownCssSource = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'DropdownMenu.css.ts'),
  'utf8',
)

describe('SelectMenu styles', () => {
  it('contains vertical touch scrolling and shrinks cleanly when the host popover clamps', () => {
    const block = extractStyleCallBlock(dropdownCssSource, 'menuList')
    expect(block).toMatch(/flex:\s*'1 1 auto'/)
    expect(block).toMatch(/minHeight:\s*0/)
    expect(block).toMatch(/overflowY:\s*'auto'/)
    expect(block).toMatch(/overflowX:\s*'hidden'/)
    expect(block).toMatch(/touchAction:\s*'pan-y'/)
    expect(menuList.split(' ')).toContain(touchScrollContain)
  })

  it('keeps the sticky header row pinned while the list shrinks', () => {
    const block = extractStyleCallBlock(dropdownCssSource, 'menuHeader')
    expect(block).toMatch(/flexShrink:\s*0/)
  })

  it('raises the search input font size to 16px on narrow screens to prevent iOS Safari auto-zoom', () => {
    const block = extractStyleCallBlock(dropdownCssSource, 'menuSearchInput')
    expect(block).toMatch(/breakpoints\.sm\s*-\s*1/)
    expect(block).toMatch(/fontSize:\s*'16px'/)
  })
})
