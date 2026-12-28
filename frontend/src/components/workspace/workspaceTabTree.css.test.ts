// @vitest-environment jsdom
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { closingTabSelectors } from '~/styles/tokens'
import { extractStyleCallBlock } from '~/test-support/styleSource'
import { base as iconButtonBase } from '../common/IconButton.css'
import { primaryAction } from '../tree/sidebarActions.css'
import { leafNode } from './workspaceTabTree.css'

const moduleSource = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'workspaceTabTree.css.ts'),
  'utf8',
)

describe('workspaceTabTree.css.ts', () => {
  it('hides the leaf close action on coarse pointers with higher specificity than the icon button', () => {
    expect(moduleSource).toMatch(
      /globalStyle\(`\$\{leafNode\} \$\{primaryAction\}`[\s\S]{0,160}?'\(pointer: coarse\)'[\s\S]{0,80}?display:\s*'none'/,
    )

    const row = document.createElement('div')
    row.className = leafNode
    const close = document.createElement('button')
    close.className = `${iconButtonBase} ${primaryAction}`
    row.appendChild(close)
    document.body.appendChild(row)

    const baseRule = `.${iconButtonBase} { display: inline-flex; }`
    const hideRule = `.${leafNode} .${primaryAction} { display: none; }`

    try {
      for (const texts of [
        [baseRule, hideRule],
        [hideRule, baseRule],
      ]) {
        const tags = texts.map((text) => {
          const style = document.createElement('style')
          style.textContent = text
          document.head.appendChild(style)
          return style
        })
        try {
          expect(getComputedStyle(close).display).toBe('none')
        }
        finally {
          for (const tag of tags)
            tag.remove()
        }
      }
    }
    finally {
      row.remove()
    }
  })

  it('dims leafNode when data-closing is true', () => {
    expect(closingTabSelectors['&[data-closing="true"]']).toEqual({ opacity: 0.6 })
    const block = extractStyleCallBlock(moduleSource, 'leafNode')
    expect(block).toContain('...closingTabSelectors')
  })
})
