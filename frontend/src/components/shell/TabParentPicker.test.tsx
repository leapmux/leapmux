import type { Tab } from '~/stores/tab.types'
import { createRoot } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createTabParentDraft } from './TabParentPicker'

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
})
