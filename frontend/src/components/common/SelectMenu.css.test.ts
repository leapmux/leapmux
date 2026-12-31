import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { touchScrollContain } from '~/styles/popover.css'
import { clippedText, fullWidthFieldTrigger } from '~/styles/shared.css'
import { extractBalancedBlock, extractStyleCallBlock } from '~/test-support/styleSource'
import { menuHeaderTitle, menuList } from './DropdownMenu.css'
import { fieldTrigger } from './SelectMenu.css'

// jsdom/happy-dom do not execute WebKit touch scrolling or flex overflow shrinkage under
// an iOS visual viewport. Pin the CSS rules that keep SelectMenu / DropdownMenuList
// touch-scrollable, truncated, and shrinkable inside a keyboard-constrained popover.

const here = dirname(fileURLToPath(import.meta.url))
const dropdownCssSource = readFileSync(join(here, 'DropdownMenu.css.ts'), 'utf8')
const selectCssSource = readFileSync(join(here, 'SelectMenu.css.ts'), 'utf8')
const globalCssSource = readFileSync(join(here, '../../styles/global.css.ts'), 'utf8')
const launcherModelPickerCssSource = readFileSync(join(here, '../shell/LauncherModelPicker.css.ts'), 'utf8')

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

  it('lets a hint fill the space between a protected label and the trailing detail', () => {
    const tag = extractStyleCallBlock(dropdownCssSource, 'itemTag')
    expect(tag).not.toContain('maxWidth')
    expect(tag).toMatch(/minWidth:\s*0/)
    expect(tag).toMatch(/flexShrink:\s*1/)
    for (const part of ['taggedLabel', 'itemRight'])
      expect(extractStyleCallBlock(dropdownCssSource, part)).toMatch(/flexShrink:\s*0/)
  })

  it('raises the search input font size to 16px on narrow screens to prevent iOS Safari auto-zoom', () => {
    const block = extractStyleCallBlock(dropdownCssSource, 'menuSearchInput')
    expect(block).toMatch(/['"]?fontSize['"]?:\s*'var\(--text-chrome\)'/)
    expect(block).toMatch(/breakpoints\.sm\s*-\s*1/)
    expect(block).toMatch(/fontSize:\s*'16px'/)
  })

  it('uses --text-chrome for dropdown and select menu items, empty state, and show-more button (and --text-6 on coarse pointers)', () => {
    const emptyBlock = extractStyleCallBlock(dropdownCssSource, 'menuEmpty')
    expect(emptyBlock).toMatch(/fontSize:\s*'var\(--text-chrome\)'/)

    const showMoreBlock = extractStyleCallBlock(launcherModelPickerCssSource, 'showMoreBtn')
    expect(showMoreBlock).toMatch(/fontSize:\s*'var\(--text-chrome\)'/)

    const marker = 'globalStyle(\'[role^="menuitem"]\','
    const start = globalCssSource.indexOf(marker)
    expect(start).toBeGreaterThan(-1)
    const menuItemBlock = extractBalancedBlock(globalCssSource, globalCssSource.indexOf('(', start), '(', ')')
    expect(menuItemBlock).toBeDefined()
    expect(menuItemBlock).toMatch(/'fontSize':\s*'var\(--text-chrome\)'/)
    expect(menuItemBlock).toMatch(/'borderRadius':\s*'var\(--radius-pill\)'/)
    expect(menuItemBlock).toMatch(/'\(pointer: coarse\)'[\s\S]*?fontSize:\s*'var\(--text-6\)'/)
  })
})
