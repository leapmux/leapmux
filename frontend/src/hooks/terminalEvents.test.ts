import type { TerminalNotification, TerminalStatusChange } from '~/generated/proto/leapmux/v1/terminal_pb'
import type { TerminalTab } from '~/stores/tab.types'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { createTabMetadataStore } from '~/stores/tabMetadata.store'
import { applyTerminalStatusChange, handleTerminalBell, handleTerminalNotification, markTerminalExited } from './terminalEvents'

const notifyOs = vi.fn()
vi.mock('~/lib/osNotification', () => ({
  notifyOs: (...args: unknown[]) => notifyOs(...args),
}))

const QUAKE_ID = 'quake-1'

/**
 * A quake terminal has NO tab, so every field the placed-terminal branch
 * reads is absent for it: no tile, no workspace, and no key any selection
 * carries. That is the whole point of the detached predicate, so the fakes here
 * answer nothing rather than pretending otherwise.
 */
function deps(over: {
  isDetachedOnScreen?: (id: string) => boolean
  detachedOwnerOf?: (id: string) => string | undefined
  revealTabById?: (id: string) => void
} = {}) {
  const metadata = createTabMetadataStore()
  const selection = {
    activeKeyForTile: () => null,
    activeKeyForWorkspace: () => null,
  } as unknown as TabSelectionStore
  return {
    metadata,
    selection,
    visibleKeyForTile: () => null,
    getActiveWorkspaceId: () => 'ws-1',
    view: {
      getTerminalTab: () => undefined,
    },
    ...(over.isDetachedOnScreen !== undefined
      ? { isDetachedOnScreen: over.isDetachedOnScreen }
      : {}),
    ...(over.revealTabById !== undefined
      ? { revealTabById: over.revealTabById }
      : {}),
    ...(over.detachedOwnerOf !== undefined
      ? { detachedOwnerOf: over.detachedOwnerOf }
      : {}),
  }
}

const NOTIFICATION = { title: 'build', body: 'done' } as TerminalNotification

beforeEach(() => {
  notifyOs.mockReset()
})

describe('handleTerminalNotification', () => {
  it('notifies for a selected terminal in a hidden tile', () => {
    const d = deps()
    d.selection.activeKeyForTile = () => '2:t'
    handleTerminalNotification('t', NOTIFICATION, {
      ...d,
      view: { getTerminalTab: () => ({ tileId: 'hidden', workspaceId: 'ws-1' }) },
    })
    expect(notifyOs).toHaveBeenCalledOnce()
  })
})

describe('handleTerminalNotification for a quake terminal', () => {
  it('raises no OS notification while its panel is open and its directory is focused', () => {
    const d = deps({
      isDetachedOnScreen: id => id === QUAKE_ID,
    })

    handleTerminalNotification(QUAKE_ID, NOTIFICATION, d)

    expect(notifyOs).not.toHaveBeenCalled()
    expect(d.metadata.get(QUAKE_ID)?.attentionEvent).toBeUndefined()
  })

  it('raises an OS notification while its panel is closed without writing local attentionEvent', () => {
    const d = deps({
      isDetachedOnScreen: () => false,
    })

    handleTerminalNotification(QUAKE_ID, NOTIFICATION, d)

    expect(notifyOs).toHaveBeenCalledWith({ title: 'build', body: 'done', tag: QUAKE_ID })
    expect(d.metadata.get(QUAKE_ID)?.attentionEvent).toBeUndefined()
  })

  it('reveals the tab that stands for it on a click on its desktop notification', () => {
    const revealTabById = vi.fn()
    const d = deps({
      isDetachedOnScreen: () => false,
      detachedOwnerOf: id => (id === QUAKE_ID
        ? 'agent-1'
        : undefined),
      revealTabById,
    })

    handleTerminalNotification(QUAKE_ID, NOTIFICATION, d)

    const [shown] = notifyOs.mock.calls.at(-1)!
    expect(revealTabById).not.toHaveBeenCalled()
    shown.open()
    expect(revealTabById).toHaveBeenCalledExactlyOnceWith('agent-1')
  })

  it('reveals the tab that stands for it at the click, not the one at the notification', () => {
    const revealTabById = vi.fn()
    let owner: string | undefined = 'agent-1'
    const d = deps({
      isDetachedOnScreen: () => false,
      detachedOwnerOf: id => (id === QUAKE_ID
        ? owner
        : undefined),
      revealTabById,
    })

    handleTerminalNotification(QUAKE_ID, NOTIFICATION, d)
    owner = 'agent-2'

    notifyOs.mock.calls.at(-1)![0].open()
    expect(revealTabById).toHaveBeenCalledExactlyOnceWith('agent-2')
  })

  it('records an activity badge on the owning tab for an off-screen quake terminal notification and bell', () => {
    const d = deps({
      isDetachedOnScreen: () => false,
      detachedOwnerOf: id => (id === QUAKE_ID
        ? 'agent-1'
        : undefined),
    })

    handleTerminalNotification(QUAKE_ID, NOTIFICATION, d)
    expect(d.metadata.get('agent-1')?.attentionEvent?.kind).toBe('activity')
    expect(d.metadata.get(QUAKE_ID)?.attentionEvent).toBeUndefined()

    const d2 = deps({
      isDetachedOnScreen: () => false,
      detachedOwnerOf: id => (id === QUAKE_ID
        ? 'agent-2'
        : undefined),
    })
    handleTerminalBell(QUAKE_ID, d2)
    expect(d2.metadata.get('agent-2')?.attentionEvent?.kind).toBe('activity')
    expect(d2.metadata.get(QUAKE_ID)?.attentionEvent).toBeUndefined()
  })

  it('reveals a placed terminal\'s own tab on a click on its desktop notification', () => {
    const revealTabById = vi.fn()
    const d = deps({
      isDetachedOnScreen: () => false,
      detachedOwnerOf: () => undefined,
      revealTabById,
    })

    handleTerminalNotification('t-placed', NOTIFICATION, d)

    notifyOs.mock.calls.at(-1)![0].open()
    expect(revealTabById).toHaveBeenCalledExactlyOnceWith('t-placed')
  })

  it('raises one when the caller supplies no detached predicate', () => {
    const d = deps()

    handleTerminalNotification(QUAKE_ID, NOTIFICATION, d)

    expect(notifyOs).toHaveBeenCalledOnce()
  })
})

describe('markTerminalExited and applyTerminalStatusChange', () => {
  it('marks EXITED, clears startupMessage, and sets contentReady without stamping local attentionEvent', () => {
    const metadata = createTabMetadataStore()
    metadata.patch('term-1', {
      terminalStatus: TerminalStatus.STARTING,
      startupMessage: 'Starting zsh…',
      contentReady: false,
    })

    markTerminalExited(metadata, 'term-1')

    expect(metadata.get('term-1')).toMatchObject({
      terminalStatus: TerminalStatus.EXITED,
      startupMessage: '',
      contentReady: true,
    })
    expect(metadata.get('term-1')?.attentionEvent).toBeUndefined()
  })

  it('marks STARTUP_FAILED without stamping local attentionEvent', () => {
    const metadata = createTabMetadataStore()
    const repoGitStore = createRepoGitStore()
    const failedEvent = {
      status: TerminalStatus.STARTUP_FAILED,
      startupError: 'boom',
    } as TerminalStatusChange

    const tab = { id: 'term-bg', status: TerminalStatus.STARTING, workerId: 'w1' } as TerminalTab
    applyTerminalStatusChange(metadata, repoGitStore, tab, 'term-bg', failedEvent, () => {}, 'w1')

    expect(metadata.get('term-bg')).toMatchObject({
      terminalStatus: TerminalStatus.STARTUP_FAILED,
      startupError: 'boom',
      startupMessage: '',
    })
    expect(metadata.get('term-bg')?.attentionEvent).toBeUndefined()
  })
})

describe('allowOsNotification filtering', () => {
  it('suppresses OS notifications and detached-Quake badges when allowOsNotification returns false', () => {
    const d = {
      ...deps({ detachedOwnerOf: () => 'owner-tab' }),
      allowOsNotification: (tabId: string) => tabId !== 'owner-tab' && tabId !== 'muted-term',
    }

    handleTerminalBell(QUAKE_ID, d)
    expect(d.metadata.get('owner-tab')?.attentionEvent).toBeUndefined()

    handleTerminalNotification(QUAKE_ID, { title: 'Done', body: 'Build finished' } as TerminalNotification, d)
    expect(d.metadata.get('owner-tab')?.attentionEvent).toBeUndefined()
    expect(notifyOs).not.toHaveBeenCalled()

    handleTerminalNotification('muted-term', { title: 'Muted', body: 'Quiet' } as TerminalNotification, {
      ...deps(),
      allowOsNotification: tabId => tabId !== 'muted-term',
    })
    expect(notifyOs).not.toHaveBeenCalled()

    handleTerminalNotification('normal-term', { title: 'Normal', body: 'Alert' } as TerminalNotification, {
      ...deps(),
      allowOsNotification: () => true,
    })
    expect(notifyOs).toHaveBeenCalledTimes(1)
  })
})
