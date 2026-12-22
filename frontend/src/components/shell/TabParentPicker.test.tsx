import type { Tab } from '~/stores/tab.types'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createRoot } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { fullWidthFieldTrigger } from '~/styles/shared.css'
import { extractStyleCallBlock } from '~/test-support/styleSource'
import { createTabParentDraft, TabParentPicker } from './TabParentPicker'

describe('createTabParentDraft', () => {
  it('allows only ordinary agent and terminal tabs as parent choices', () => {
    const tabs: Tab[] = [
      {
        id: 'agent-1',
        type: TabType.AGENT,
        workspaceId: 'ws-1',
        parentTabId: '',
        title: 'Agent 1',
      },
      {
        id: 'term-1',
        type: TabType.TERMINAL,
        workspaceId: 'ws-1',
        parentTabId: '',
        title: 'Shell 1',
      },
      {
        id: 'sub-1',
        type: TabType.AGENT,
        workspaceId: 'ws-1',
        nativeRootAgentId: 'agent-1',
        title: 'Subagent 1',
      },
      {
        id: 'file-1',
        type: TabType.FILE,
        workspaceId: 'ws-1',
        parentTabId: '',
        filePath: '/repo/a.ts',
      },
      {
        id: 'img-1',
        type: TabType.IMAGE,
        workspaceId: 'ws-1',
        parentTabId: '',
        title: 'Screenshot',
      },
      {
        id: 'art-1',
        type: TabType.ARTIFACT,
        workspaceId: 'ws-1',
        parentTabId: '',
        title: 'Report',
      },
    ]

    createRoot((dispose) => {
      try {
        const draft = createTabParentDraft(() => ({
          tabs: () => tabs,
        }))
        expect(draft.parents().map(t => t.id)).toEqual(['agent-1', 'term-1'])
      }
      finally {
        dispose()
      }
    })
  })

  it('ignores an ineligible defaultParentId without showing a spurious unavailable warning', () => {
    const tabs: Tab[] = [
      {
        id: 'agent-1',
        type: TabType.AGENT,
        workspaceId: 'ws-1',
        parentTabId: '',
        title: 'Agent 1',
      },
      {
        id: 'file-1',
        type: TabType.FILE,
        workspaceId: 'ws-1',
        parentTabId: '',
        filePath: '/repo/a.ts',
      },
    ]

    createRoot((dispose) => {
      try {
        const draft = createTabParentDraft(() => ({
          tabs: () => tabs,
          defaultParentId: 'file-1',
          initialPlacement: 'child',
        }))
        expect(draft.selected()).toBe('')
        expect(draft.issue()).toBe('Choose a parent tab.')
      }
      finally {
        dispose()
      }
    })
  })

  it('uses terminal ptyTitle via tabDisplayLabel in parent picker labels', () => {
    const tabs: Tab[] = [
      {
        id: 'term-1',
        type: TabType.TERMINAL,
        workspaceId: 'ws-1',
        parentTabId: '',
        ptyTitle: 'vim main.go',
      },
    ]

    render(() => {
      const draft = createTabParentDraft(() => ({
        tabs: () => tabs,
        defaultParentId: 'term-1',
        initialPlacement: 'child',
      }))
      return <TabParentPicker draft={draft} />
    })

    expect(screen.getByRole('button', { name: 'Parent tab, vim main.go' })).toBeInTheDocument()
  })

  it('filters parent tabs via SelectMenu, commits the chosen parent, and shows No matching tabs on empty search', () => {
    const tabs: Tab[] = [
      {
        id: 'agent-1',
        type: TabType.AGENT,
        workspaceId: 'ws-1',
        parentTabId: '',
        title: 'Backend Agent',
      },
      {
        id: 'term-2',
        type: TabType.TERMINAL,
        workspaceId: 'ws-1',
        parentTabId: '',
        title: 'Build Shell',
      },
    ]

    let chosenId = ''
    render(() => {
      const draft = createTabParentDraft(() => ({
        tabs: () => tabs,
        initialPlacement: 'child',
        onChoiceChange: (choice) => {
          if (choice.placement === 'child' && choice.status === 'selected')
            chosenId = choice.tabId
        },
      }))
      return <TabParentPicker draft={draft} />
    })

    const trigger = screen.getByRole('button', { name: 'Choose Parent Tab' })
    fireEvent.click(trigger)
    const filter = screen.getByRole('combobox', { name: 'Filter tabs' })

    fireEvent.input(filter, {
      target: { value: 'does-not-exist' },
    })
    expect(screen.getByText('No matching tabs')).toBeInTheDocument()

    fireEvent.input(filter, {
      target: { value: 'Build Shell Terminal' },
    })
    const option = screen.getByRole('menuitemradio', { name: /Build Shell/ })
    fireEvent.click(option)

    expect(chosenId).toBe('term-2')
    expect(screen.getByRole('button', { name: 'Parent tab, Build Shell' })).toBeInTheDocument()
  })

  it('styles the parent picker trigger as a neutral field trigger rather than a primary button', () => {
    render(() => {
      const draft = createTabParentDraft(() => ({
        tabs: () => [],
        initialPlacement: 'child',
      }))
      return <TabParentPicker draft={draft} />
    })
    const trigger = screen.getByRole('button', { name: 'Choose Parent Tab' })
    expect(trigger.className.split(' ')).toEqual(expect.arrayContaining(fullWidthFieldTrigger.split(' ')))

    const pickerDir = dirname(fileURLToPath(import.meta.url))
    const sharedSource = readFileSync(join(pickerDir, '../../styles/shared.css.ts'), 'utf8')
    const triggerStyle = extractStyleCallBlock(sharedSource, 'fullWidthFieldTrigger')
    expect(triggerStyle).toContain('fieldTrigger')
  })
})
