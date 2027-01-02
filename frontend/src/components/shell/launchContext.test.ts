import type { Tab } from '~/stores/tab.types'
import { beforeEach, describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { rememberLastWorkerDirectory } from '~/lib/workerLaunchDirectory'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { lastingLaunchLocation, resolveLaunchContext, shownLaunchLocation, tabLaunchLocation } from './launchContext'

const NOWHERE = { workerId: '', workingDir: '' }
const ACTIVE = { workerId: 'laptop', workingDir: '/repo-worktrees/feature' }

describe('tabLaunchLocation', () => {
  it.each([
    { name: 'an agent in a worktree', tab: ACTIVE, want: ACTIVE },
    {
      name: 'a file that an agent opened',
      tab: { ...ACTIVE, filePath: '/repo-worktrees/feature/src/a.ts' },
      want: ACTIVE,
    },
    {
      name: 'a file without a working directory',
      tab: { workerId: 'laptop', workingDir: '', filePath: '/repo/src/a.ts' },
      want: { workerId: 'laptop', workingDir: '/repo/src' },
    },
    {
      name: 'a tab without a folder',
      tab: { workerId: 'laptop' },
      want: { workerId: 'laptop', workingDir: '' },
    },
    { name: 'a tab without a machine', tab: {}, want: NOWHERE },
  ])('reads $name', ({ tab, want }) => {
    expect(tabLaunchLocation(tab)).toEqual(want)
  })
})

describe('lastingLaunchLocation', () => {
  const NO_REPOSITORY = { isWorktree: false, repoRoot: undefined }
  const scratch = [{ workerId: 'laptop', workingDir: '/home/kim/scratch/s-1' }]
  const start = (tab: Partial<Tab>, git: { isWorktree: boolean, repoRoot: string | undefined } = NO_REPOSITORY) =>
    lastingLaunchLocation({ type: TabType.AGENT, id: 'tab', workspaceId: 'ws', workerId: 'laptop', ...tab } as Tab, { git, homeDir: '/home/kim' }, scratch).workingDir

  beforeEach(() => setStorageAccountForTests('user-1'))

  it('keeps an ordinary folder, and a folder below the main checkout', () => {
    expect(start({ workingDir: '/notes' })).toBe('/notes')
    expect(start({ workingDir: '/repo/web' }, { isWorktree: false, repoRoot: '/repo' })).toBe('/repo/web')
  })

  it('takes the main checkout for a linked worktree, because the worktree can go away', () => {
    expect(start({ workingDir: '/repo-worktrees/feature/web' }, { isWorktree: true, repoRoot: '/repo' })).toBe('/repo')
    expect(start({ filePath: '/repo-worktrees/feature/a.ts' }, { isWorktree: true, repoRoot: '/repo' }), 'a file').toBe('/repo')
    expect(start({ workingDir: '/repo-worktrees/feature' }, { isWorktree: true, repoRoot: undefined }), 'not known yet').toBe('/repo-worktrees/feature')
  })

  it('takes the folder that the launcher suggests in the place of a scratch folder', () => {
    expect(start({ workingDir: '/home/kim/scratch/s-1' })).toBe('/home/kim')
    rememberLastWorkerDirectory('laptop', '/repo')
    expect(start({ workingDir: '/home/kim/scratch/s-1/deep' })).toBe('/repo')
    expect(start({ filePath: '/home/kim/scratch/s-1/plan.md' }), 'a file of the agent').toBe('/repo')
  })

  it('knows a scratch folder only at its machine, and by the complete name', () => {
    expect(start({ workerId: 'server', workingDir: '/home/kim/scratch/s-1' })).toBe('/home/kim/scratch/s-1')
    expect(start({ workingDir: '/home/kim/scratch/s-10' })).toBe('/home/kim/scratch/s-10')
  })
})

describe('shownLaunchLocation', () => {
  function openDraft(mode: 'agent' | 'terminal' | 'browser' | 'file') {
    const drafts = createDraftTabStore()
    const draft = drafts.openDraft({
      workspaceId: 'ws',
      tileId: 'tile',
      ...ACTIVE,
      mode,
    })
    return { drafts, draft }
  }

  it('gives nothing for an empty tile', () => {
    expect(shownLaunchLocation(undefined)).toEqual(NOWHERE)
  })

  it('gives the location of the tab', () => {
    const tab = {
      type: TabType.AGENT,
      id: 'agent',
      workspaceId: 'ws',
      ...ACTIVE,
    } satisfies Tab
    expect(shownLaunchLocation({ kind: 'crdt', tab })).toEqual(ACTIVE)
  })

  it.each(['agent', 'terminal'] as const)('gives the folder that the user picked in the %s launcher', (mode) => {
    const { drafts, draft } = openDraft(mode)
    drafts.editForm(draft.id, mode, { workerId: 'server', workingDir: '/srv/app', directoryChoice: 'selected' })
    expect(shownLaunchLocation({ kind: 'draft', draft })).toEqual({ workerId: 'server', workingDir: '/srv/app' })
  })

  it('gives the host of the browser launcher', () => {
    const { drafts, draft } = openDraft('browser')
    drafts.editForm(draft.id, 'browser', { workerId: 'server', workingDir: '' })
    expect(shownLaunchLocation({ kind: 'draft', draft })).toEqual({ workerId: 'server', workingDir: '' })
  })

  it('gives the location of the seed for a file launcher, which has no folder field', () => {
    expect(shownLaunchLocation({ kind: 'draft', draft: openDraft('file').draft })).toEqual(ACTIVE)
  })

  it('gives the folder of the seed for a Computer launcher only while it stays on that machine', () => {
    const drafts = createDraftTabStore()
    const draft = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile', mode: 'computer', workerId: 'laptop', workingDir: '/home/me/app' })
    expect(shownLaunchLocation({ kind: 'draft', draft })).toEqual({ workerId: 'laptop', workingDir: '/home/me/app' })
    drafts.edit(draft.id, { workerId: 'server' })
    expect(shownLaunchLocation({ kind: 'draft', draft })).toEqual({ workerId: 'server', workingDir: '' })
  })

  it('keeps a retained Scratch folder to the agent that uses it', () => {
    const { drafts, draft } = openDraft('agent')
    drafts.editForm(draft.id, 'agent', { workingDir: '/scratch/1', directoryChoice: 'retained' })
    expect(shownLaunchLocation({ kind: 'draft', draft })).toEqual({ workerId: 'laptop', workingDir: '' })
  })
})

describe('resolveLaunchContext', () => {
  it('follows the active tab, as a suggestion, when nothing gives a location', () => {
    expect(resolveLaunchContext({}, ACTIVE)).toEqual({ ...ACTIVE, exact: false })
    // The menu of a workspace without a repository states its empty target with empty strings.
    expect(resolveLaunchContext(NOWHERE, ACTIVE)).toEqual({ ...ACTIVE, exact: false })
  })

  it('leaves the folder to the launcher when there is no context', () => {
    expect(resolveLaunchContext({}, NOWHERE)).toEqual({ ...NOWHERE, exact: false })
    expect(resolveLaunchContext({}, { workerId: 'laptop', workingDir: '' })).toEqual({ workerId: 'laptop', workingDir: '', exact: false })
  })

  it('gives no path without its machine', () => {
    expect(resolveLaunchContext({}, { workerId: '', workingDir: '/repo' })).toEqual({ ...NOWHERE, exact: false })
  })

  it('takes the location of a menu object over the active tab', () => {
    const checkout = { workerId: 'server', workingDir: '/srv/app ' }
    expect(resolveLaunchContext(checkout, ACTIVE)).toEqual({ ...checkout, exact: true })
  })

  it.each(['laptop', 'server'])('gives the machine "%s" of a menu without the folder of the active tab', (workerId) => {
    expect(resolveLaunchContext({ workerId }, ACTIVE)).toEqual({ workerId, workingDir: '', exact: true })
    expect(resolveLaunchContext({ workerId, workingDir: '' }, ACTIVE)).toEqual({ workerId, workingDir: '', exact: true })
  })

  it('reads a folder without a machine on the machine of the active tab', () => {
    expect(resolveLaunchContext({ workingDir: '/other' }, ACTIVE)).toEqual({ workerId: 'laptop', workingDir: '/other', exact: true })
  })
})
