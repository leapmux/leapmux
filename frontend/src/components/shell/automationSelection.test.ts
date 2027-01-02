import type { WorkspaceTitle } from '~/lib/workspaceTitle'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { createAutomationSelection } from './automationSelection'

describe('createAutomationSelection', () => {
  function setup() {
    return createRoot((dispose) => {
      const [empty, setEmpty] = createSignal(true)
      const [title, setTitle] = createSignal<WorkspaceTitle>({ kind: 'loading' })
      const open = vi.fn()
      const select = createAutomationSelection({
        titleOf: title,
        automationOf: ({ id }) => id === 'job' && title().kind === 'known' ? { automationId: 'weekly', workerId: 'worker' } : undefined,
      }, empty, open)
      const ready = () => setTitle({ kind: 'known', changeId: '1', title: 'Weekly' })
      return { select, ready, setEmpty, open, dispose }
    })
  }

  it('waits for the owner once and leaves a closed tab closed', () => {
    const s = setup()
    try {
      s.select('job')
      expect(s.open).not.toHaveBeenCalled()
      s.ready()
      expect(s.open).toHaveBeenCalledExactlyOnceWith({ automationId: 'weekly', workerId: 'worker', workspaceId: 'job', name: 'Weekly' })
      s.setEmpty(false)
      s.setEmpty(true)
      expect(s.open).toHaveBeenCalledOnce()
      s.select('job')
      expect(s.open).toHaveBeenCalledTimes(2)
    }
    finally {
      s.dispose()
    }
  })

  it('leaves a newer selection or draft alone when the Worker answers', () => {
    const s = setup()
    try {
      s.select('job')
      s.setEmpty(false)
      s.ready()
      s.setEmpty(true)
      s.select('ordinary')
      expect(s.open).not.toHaveBeenCalled()
    }
    finally {
      s.dispose()
    }
  })
})
