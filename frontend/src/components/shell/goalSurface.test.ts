import type { AgentTab } from '~/stores/tab.types'
import { describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { goalSurfaceOf } from './goalSurface'

describe('goalSurfaceOf', () => {
  const root: AgentTab = { type: TabType.AGENT, id: 'root', workspaceId: 'ws', workerId: 'worker', title: 'Planner' }
  const current = { objective: 'Ship it', status: 'active' } as const
  const state = { current, progress: {}, actions: [], onAction: undefined }

  it('describes the root agent, for a side chat about the goal', () => {
    const onAction = vi.fn()
    expect(goalSurfaceOf('root', root, { ...state, actions: ['clear'], onAction })).toEqual({
      agentId: 'root',
      agentTitle: 'Planner',
      workerId: 'worker',
      current,
      progress: {},
      actions: ['clear'],
      onAction,
    })
  })

  it('has no handler for a host that gives none, which makes the goal read-only', () => {
    expect(goalSurfaceOf('root', root, state)).not.toHaveProperty('onAction')
  })

  it('is absent without a goal, except when the agent can set one', () => {
    const empty = { ...state, current: undefined }
    expect(goalSurfaceOf('root', root, { ...empty, actions: ['clear'] })).toBeUndefined()
    const settable = goalSurfaceOf('root', root, { ...empty, actions: ['set'] })
    expect(settable).toMatchObject({ agentId: 'root', actions: ['set'] })
    expect(settable).not.toHaveProperty('current')
  })

  it('shows the goal of a root whose tab is gone', () => {
    expect(goalSurfaceOf('root', undefined, state)).toMatchObject({ agentId: 'root', agentTitle: undefined, workerId: undefined, current })
  })
})
