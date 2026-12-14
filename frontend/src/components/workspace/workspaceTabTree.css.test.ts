// @vitest-environment jsdom
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { sidebarActions } from '../tree/sidebarActions.css'
import { leafActions, leafNode } from './workspaceTabTree.css'

const moduleSource = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'workspaceTabTree.css.ts'),
  'utf8',
)

describe('workspaceTabTree.css.ts', () => {
  it('hides the leaf close action on coarse pointers with higher specificity than sidebarActions', () => {
    expect(moduleSource).toMatch(
      /globalStyle\(`\$\{leafNode\} > \$\{leafActions\}`[\s\S]{0,160}?'\(pointer: coarse\)'[\s\S]{0,80}?display:\s*'none'/,
    )

    const row = document.createElement('div')
    row.className = leafNode
    const actions = document.createElement('div')
    actions.className = `${sidebarActions} ${leafActions}`
    row.appendChild(actions)
    document.body.appendChild(row)

    const baseRule = `.${sidebarActions} { display: flex; }`
    const hideRule = `.${leafNode} > .${leafActions} { display: none; }`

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
          expect(getComputedStyle(actions).display).toBe('none')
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
})
