// @vitest-environment jsdom
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { base as iconButtonBase } from '~/components/common/IconButton.css'
import { extractStyleCallBlock } from '~/test-support/styleSource'
import { menuTrigger, primaryAction, sidebarActions, sidebarActionsCluster } from './sidebarActions.css'

const source = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'sidebarActions.css.ts'),
  'utf8',
)

const sharedTreeSource = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'sharedTree.css.ts'),
  'utf8',
)

describe('sidebarActions.css', () => {
  it('floats sidebarActions out of flex flow while keeping cluster, sticky, and slot variants explicit', () => {
    const sharedNode = extractStyleCallBlock(sharedTreeSource, 'node')
    expect(sharedNode).toContain(`'position': 'relative'`)

    const floating = extractStyleCallBlock(source, 'sidebarActions')
    expect(floating).toContain(`position: 'absolute'`)
    expect(floating).toContain(`pointerEvents: 'none'`)

    const cluster = extractStyleCallBlock(source, 'sidebarActionsCluster')
    expect(cluster).toContain(`'(pointer: coarse)'`)
    expect(cluster).toContain(`position: 'static'`)
    expect(cluster).toContain(`marginLeft: 'auto'`)
    expect(cluster).toContain(`pointerEvents: 'auto'`)

    const sticky = extractStyleCallBlock(source, 'sidebarActionsSticky')
    expect(sticky).toContain(`position: 'sticky'`)

    const slot = extractStyleCallBlock(source, 'sidebarActionsSlot')
    expect(slot).toContain(`position: 'static'`)
    expect(slot).toContain(`marginLeft: 'auto'`)

    const trigger = extractStyleCallBlock(source, 'menuTrigger')
    expect(trigger).toContain(`pointerEvents: 'none'`)

    const primary = extractStyleCallBlock(source, 'primaryAction')
    expect(primary).toContain(`'opacity': 0`)
    expect(primary).toContain(`'pointerEvents': 'none'`)
    expect(primary).toContain(`'(pointer: coarse)'`)
    expect(primary).toContain(`opacity: 1`)
    expect(primary).toContain(`pointerEvents: 'auto'`)

    expect(source).toMatch(
      /globalStyle\(`\$\{actionSlot\} \$\{menuTrigger\}`[\s\S]{0,160}?position:\s*'absolute'/,
    )
    expect(source).toMatch(
      /globalStyle\(\s*`\$\{sidebarActions\}:has\(\[aria-expanded="true"\]\), \$\{sidebarActions\}:has\(\$\{menuTrigger\}:focus-visible\), \$\{sidebarActions\}:has\(\$\{primaryAction\}:focus-visible\)`[\s\S]{0,120}?backgroundColor:\s*'var\(--card\)'[\s\S]{0,60}?pointerEvents:\s*'auto'/,
    )
    expect(source).toMatch(
      /globalStyle\(`:hover > \$\{sidebarActions\}`[\s\S]{0,120}?pointerEvents:\s*'auto'/,
    )
    expect(source).toMatch(
      /globalStyle\(`:hover > \$\{sidebarActions\} \$\{menuTrigger\}, :hover > \$\{sidebarActions\} \$\{primaryAction\}`[\s\S]{0,120}?pointerEvents:\s*'auto'/,
    )
    expect(sidebarActionsCluster).toContain(sidebarActions)
    expect(primaryAction).not.toBe('')
  })

  it('hides menuTrigger on coarse pointers with higher specificity than IconButton base and never reveals it on active rows', () => {
    expect(source).toMatch(
      /globalStyle\(`\$\{sidebarActions\} \$\{menuTrigger\}`[\s\S]{0,160}?'\(pointer: coarse\)'[\s\S]{0,80}?display:\s*'none'/,
    )
    expect(source).not.toMatch(/\[data-active="true"\] > \$\{sidebarActions\} \$\{menuTrigger\}/)

    const actions = document.createElement('div')
    actions.className = sidebarActions
    const button = document.createElement('button')
    button.className = `${iconButtonBase} ${menuTrigger}`
    actions.appendChild(button)
    document.body.appendChild(actions)

    const baseRule = `.${iconButtonBase} { display: inline-flex; }`
    const hideRule = `.${sidebarActions} .${menuTrigger} { display: none; }`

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
          expect(getComputedStyle(button).display).toBe('none')
        }
        finally {
          for (const tag of tags)
            tag.remove()
        }
      }
    }
    finally {
      actions.remove()
    }
  })
})
