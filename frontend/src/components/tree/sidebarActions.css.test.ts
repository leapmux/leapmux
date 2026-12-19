// @vitest-environment jsdom
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { base as iconButtonBase } from '~/components/common/IconButton.css'
import { extractStyleCallBlock } from '~/test-support/styleSource'
import { menuTrigger, primaryAction, sidebarActions, sidebarActionsCluster, sidebarActionsTop } from './sidebarActions.css'

const source = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'sidebarActions.css.ts'),
  'utf8',
)

const sharedTreeSource = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'sharedTree.css.ts'),
  'utf8',
)

const collapsibleSidebarSource = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), '../shell/CollapsibleSidebar.css.ts'),
  'utf8',
)

const needsAttentionSource = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), '../workspace/needsAttentionSection.css.ts'),
  'utf8',
)

const artifactsLibrarySource = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), '../artifacts/artifactsLibrary.css.ts'),
  'utf8',
)

const goalCardSource = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), '../goal/GoalCard.css.ts'),
  'utf8',
)

describe('sidebarActions.css', () => {
  it('floats sidebarActions out of flex flow while keeping cluster, sticky, and slot variants explicit', () => {
    const sharedNode = extractStyleCallBlock(sharedTreeSource, 'node')
    expect(sharedNode).toContain(`'position': 'relative'`)

    const floating = extractStyleCallBlock(source, 'sidebarActions')
    expect(floating).toContain(`position: 'absolute'`)
    expect(floating).toContain(`right: sidebarActionRight`)
    expect(floating).toContain(`pointerEvents: 'none'`)

    const top = extractStyleCallBlock(source, 'sidebarActionsTop')
    expect(top).toContain(`bottom: 'auto'`)
    expect(top).toContain(`height: iconSize.container.md`)
    expect(sidebarActionsTop).toContain(sidebarActions)

    const slotBox = extractStyleCallBlock(source, 'actionSlot')
    expect(slotBox).toContain(`width: iconSize.container.md`)
    expect(slotBox).toContain(`height: iconSize.container.md`)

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
    // The browser checks the computed surface and hit testing both on
    // hover and after the pointer leaves an open menu.
    expect(source).toMatch(
      /\$\{sidebarActions\}:has\(\$\{menuTrigger\}:focus-visible\), \$\{sidebarActions\}:has\(\$\{primaryAction\}:focus-visible\)`,\s*visibleActions,/,
    )
    expect(source).toMatch(
      /globalStyle\(`:hover > \$\{sidebarActions\} \$\{menuTrigger\}, :hover > \$\{sidebarActions\} \$\{primaryAction\}`[\s\S]{0,120}?pointerEvents:\s*'auto'/,
    )
    expect(sidebarActionsCluster).toContain(sidebarActions)
    expect(primaryAction).not.toBe('')
  })

  it('shares one right-edge alignment rail across section headers and every sidebar section row', () => {
    const trigger = extractStyleCallBlock(collapsibleSidebarSource, 'collapsibleTrigger')
    expect(trigger).toContain('sidebarHeaderPaddingRight')
    expect(trigger).toContain('sidebarHeaderChevronSizePx')

    expect(extractStyleCallBlock(sharedTreeSource, 'node')).toContain('sidebarActionRight')
    expect(extractStyleCallBlock(artifactsLibrarySource, 'sectionRow')).toContain('sidebarActionRight')
    expect(extractStyleCallBlock(goalCardSource, 'card')).toContain('sidebarActionRight')

    expect(extractStyleCallBlock(needsAttentionSource, 'list')).toContain('sidebarRowInsetRight')
    const open = extractStyleCallBlock(needsAttentionSource, 'open')
    expect(open).toContain('sidebarActionRight')
    expect(open).toContain(`'margin': 0`)
    expect(extractStyleCallBlock(needsAttentionSource, 'dismissAction')).toContain(`'marginRight': sidebarActionRight`)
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
