/// <reference types="vitest/globals" />
import type { GitBranchEntry } from '~/generated/proto/leapmux/v1/git_pb'
import type { GitInfoFields, GitPathInfo } from '~/hooks/useGitPathInfo'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal, untrack } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
import { GitMode } from '~/hooks/useGitModeState'
import { generateSlug } from '~/lib/wordSlugs'
import { deferred, settle } from '~/test-support/async'
import { checkoutCases } from '~/test-support/gitCheckoutChoices'
import { menuOptions, menuOptionValues, menuTrigger, pickMenuValue } from '~/test-support/menu'
import { isGitModeInvalid } from './dialogValidation'
import { GitOptions, indexBranches } from './GitOptions'

function entry(name: string, isRemote = false): GitBranchEntry {
  return {
    $typeName: 'leapmux.v1.GitBranchEntry',
    name,
    isRemote,
    ...(isRemote
      ? {
          checkoutBranch: name.slice(name.indexOf('/') + 1),
        }
      : {}),
  }
}

describe('indexBranches', () => {
  it.each([
    'origin/feature/foo',
    'origin/foo',
    'origin//x',
    'origin/',
    'group/origin/topic',
  ])('reserves only local names with remote %s', (remote) => {
    const index = indexBranches([
      entry('feature/auth'),
      entry('feature/auth'),
      entry(remote, true),
      entry(remote, true),
    ])
    expect([...index.localNames]).toEqual(['feature/auth'])
    expect(index.localNames.has(remote)).toBe(false)
    expect(index.localNames.has('auth')).toBe(false)
  })

  it('returns empty sets and empty arrays for empty input', () => {
    const idx = indexBranches([])
    expect(idx.local).toEqual([])
    expect(idx.remote).toEqual([])
    expect(idx.localNames).toEqual(new Set())
  })

  it('preserves input order within each partition', () => {
    // The branch menu retains input order. Check both lists so a Set or Map refactor cannot reorder the UI.
    const idx = indexBranches([
      entry('z'),
      entry('a'),
      entry('m'),
      entry('origin/z', true),
      entry('origin/a', true),
    ])
    expect(idx.local.map(b => b.name)).toEqual(['z', 'a', 'm'])
    expect(idx.remote.map(b => b.name)).toEqual(['origin/z', 'origin/a'])
  })

  it('reports localNames as the set of local branch names only', () => {
    const idx = indexBranches([
      entry('main'),
      entry('feature/foo'),
      entry('origin/main', true),
      entry('origin/main', true),
    ])
    expect([...idx.localNames].toSorted()).toEqual(['feature/foo', 'main'])
  })
})

// gitMode supplies the initial selection only. Later changes leave through onGitModeChange.
// Dialog callers do not change gitMode independently. These cases verify that later prop changes cannot override the internal selection.
// ChangeBranchDialog tests cover clicks, but cannot observe that initial-only prop read.

vi.mock('~/lib/wordSlugs', () => ({
  generateSlug: vi.fn(() => 'seeded-branch-name'),
}))

vi.mock('~/api/workerRpc', () => ({
  workerGit: {
    getGitWorkingTreeState: vi.fn(),
    listGitBranches: vi.fn(),
    listGitWorktrees: vi.fn(),
  },
}))

function makeGitInfo(overrides: Partial<GitInfoFields> = {}): GitPathInfo {
  const info: GitInfoFields = {
    isGitRepo: true,
    isRepoRoot: true,
    isWorktreeRoot: false,
    repoRoot: '/repo',
    repoDirName: 'repo',
    currentBranch: 'main',
    attachedBranch: overrides.currentBranch ?? 'main',
    errorHint: '',
    ...overrides,
  }
  return {
    loading: () => false,
    info: () => info,
    showGitOptions: () => true,
    refresh: () => Promise.resolve(),
  }
}

type WorkingTreeResponse = Awaited<ReturnType<typeof workerGit.getGitWorkingTreeState>>

function workingTreeResponse(isDirty: boolean): WorkingTreeResponse {
  return { $typeName: 'leapmux.v1.GetGitWorkingTreeStateResponse', isDirty }
}

function prepareGitMocks(): void {
  vi.clearAllMocks()
  vi.mocked(workerGit.getGitWorkingTreeState).mockResolvedValue({
    $typeName: 'leapmux.v1.GetGitWorkingTreeStateResponse',
    isDirty: false,
  })
  vi.mocked(workerGit.listGitBranches).mockResolvedValue({
    $typeName: 'leapmux.v1.ListGitBranchesResponse',
    branches: [],
    currentBranch: 'main',
    attachedBranch: 'main',
  })
  vi.mocked(workerGit.listGitWorktrees).mockResolvedValue({
    $typeName: 'leapmux.v1.ListGitWorktreesResponse',
    worktrees: [],
  })
}

function renderGitOptions(overrides: Partial<Parameters<typeof GitOptions>[0]> = {}) {
  return render(() => (
    <GitOptions
      workerId="w1"
      selectedPath="/repo"
      gitInfo={makeGitInfo()}
      gitMode={() => GitMode.Current}
      onGitModeChange={vi.fn()}
      {...overrides}
    />
  ))
}

function ensureModeMenuMounted() {
  const menu = screen.getByTestId('git-mode-menu')
  if (menu.querySelector('[role="menuitemradio"]'))
    return
  fireEvent.click(screen.getByTestId('git-mode-trigger'))
}

function modeOption(label: string) {
  ensureModeMenuMounted()
  return screen.getByRole('menuitemradio', { name: label, hidden: true })
}

function selectMode(label: string) {
  fireEvent.click(screen.getByTestId('git-mode-trigger'))
  fireEvent.click(screen.getByRole('menuitemradio', { name: label, hidden: true }))
}

describe('GitOptions activeMode ownership', () => {
  beforeEach(prepareGitMocks)

  it('reads no working tree in current mode or use worktree mode', async () => {
    renderGitOptions()
    await settle()
    expect(workerGit.getGitWorkingTreeState).not.toHaveBeenCalled()
    selectMode('Use Existing Worktree')
    await settle()
    expect(workerGit.getGitWorkingTreeState).not.toHaveBeenCalled()
  })

  it('checks the working tree after selecting a warning mode', async () => {
    vi.mocked(workerGit.getGitWorkingTreeState).mockResolvedValue({
      $typeName: 'leapmux.v1.GetGitWorkingTreeStateResponse',
      isDirty: true,
    })
    renderGitOptions()
    selectMode('Switch to Branch')
    await waitFor(() => expect(screen.getByText(/They stay in the working copy when you switch the branch/)).toBeVisible())
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledExactlyOnceWith('w1', { path: '/repo' }, {
      signal: expect.any(AbortSignal),
    })
  })

  it('checks the working tree when mounted in switch branch mode', async () => {
    vi.mocked(workerGit.getGitWorkingTreeState).mockResolvedValue({
      $typeName: 'leapmux.v1.GetGitWorkingTreeStateResponse',
      isDirty: true,
    })
    renderGitOptions({
      gitMode: () => GitMode.SwitchBranch,
    })
    await waitFor(() => expect(screen.getByText(/They stay in the working copy when you switch the branch/)).toBeVisible())
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledExactlyOnceWith('w1', { path: '/repo' }, {
      signal: expect.any(AbortSignal),
    })
  })

  it('drops a working-tree answer that arrives after a folder change', async () => {
    const old = deferred<WorkingTreeResponse>()
    vi.mocked(workerGit.getGitWorkingTreeState).mockReturnValueOnce(old.promise)
    const [path, setPath] = createSignal('/repo-a')
    renderGitOptions({
      get selectedPath() {
        return path()
      },
    })
    selectMode('Switch to Branch')
    await waitFor(() => expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1))
    setPath('/repo-b')
    old.resolve(workingTreeResponse(true))
    await settle()
    selectMode('Switch to Branch')
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(2)
    expect(workerGit.getGitWorkingTreeState).toHaveBeenLastCalledWith('w1', { path: '/repo-b' }, {
      signal: expect.any(AbortSignal),
    })
    expect(screen.queryByText(/They stay in the working copy when you switch the branch/)).not.toBeInTheDocument()
  })

  it('refetches working tree state when refreshing a warning mode', async () => {
    const [refresh, setRefresh] = createSignal(0)
    renderGitOptions({
      gitMode: () => GitMode.SwitchBranch,
      get refreshKey() {
        return refresh()
      },
    })
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
    vi.mocked(workerGit.getGitWorkingTreeState).mockResolvedValue({
      $typeName: 'leapmux.v1.GetGitWorkingTreeStateResponse',
      isDirty: true,
    })
    setRefresh(1)
    await waitFor(() => expect(screen.getByText(/They stay in the working copy when you switch the branch/)).toBeVisible())
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(2)
  })

  it.each([
    [GitMode.SwitchBranch, 'They stay in the working copy when you switch the branch'],
    [GitMode.CreateBranch, 'Creating a new branch will include them'],
    [GitMode.CreateWorktree, 'will not be transferred to the new worktree'],
  ] as const)('shows an unavailable status in %s without an automatic retry', async (mode, dirtyCopy) => {
    vi.mocked(workerGit.getGitWorkingTreeState).mockRejectedValue(new Error('offline'))
    const onGitModeChange = vi.fn()
    renderGitOptions({
      gitMode: () => mode,
      onGitModeChange,
    })
    await waitFor(() => expect(screen.getByText('Working-tree status is unavailable.')).toBeVisible())
    expect(screen.getByRole('button', { name: 'Retry' })).toBeEnabled()
    expect(screen.queryByText(new RegExp(dirtyCopy))).not.toBeInTheDocument()
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
    expect(onGitModeChange).toHaveBeenLastCalledWith(expect.objectContaining({ mode }))
    selectMode('Use Current State')
    await settle()
    expect(screen.queryByText('Working-tree status is unavailable.')).not.toBeInTheDocument()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
  })

  it.each([false, true])('retries unavailable status and displays the recovered dirty value %s', async (isDirty) => {
    vi.mocked(workerGit.getGitWorkingTreeState).mockRejectedValueOnce(new Error('offline'))
    renderGitOptions({
      gitMode: () => GitMode.SwitchBranch,
    })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Retry' })).toBeVisible())
    const retry = deferred<WorkingTreeResponse>()
    vi.mocked(workerGit.getGitWorkingTreeState).mockReturnValueOnce(retry.promise)
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(screen.getByRole('button', { name: 'Retry' })).toBeDisabled()
    retry.resolve(workingTreeResponse(isDirty))
    await waitFor(() => expect(screen.queryByText('Working-tree status is unavailable.')).not.toBeInTheDocument())
    expect(Boolean(screen.queryByText(/They stay in the working copy when you switch the branch/))).toBe(isDirty)
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(2)
  })

  it('replaces a known dirty warning with unavailable status when refresh fails', async () => {
    vi.mocked(workerGit.getGitWorkingTreeState).mockResolvedValueOnce(workingTreeResponse(true))
    const [refresh, setRefresh] = createSignal(0)
    renderGitOptions({
      gitMode: () => GitMode.SwitchBranch,
      get refreshKey() { return refresh() },
    })
    await waitFor(() => expect(screen.getByText(/They stay in the working copy when you switch the branch/)).toBeVisible())
    vi.mocked(workerGit.getGitWorkingTreeState).mockRejectedValueOnce(new Error('index unavailable'))
    setRefresh(1)
    await waitFor(() => expect(screen.getByText('Working-tree status is unavailable.')).toBeVisible())
    expect(screen.queryByText(/They stay in the working copy when you switch the branch/)).not.toBeInTheDocument()
  })

  it('ignores a stale failure after a newer successful refresh', async () => {
    const old = deferred<WorkingTreeResponse>()
    vi.mocked(workerGit.getGitWorkingTreeState).mockReturnValueOnce(old.promise)
    const [refresh, setRefresh] = createSignal(0)
    renderGitOptions({
      gitMode: () => GitMode.SwitchBranch,
      get refreshKey() { return refresh() },
    })
    await settle()
    vi.mocked(workerGit.getGitWorkingTreeState).mockResolvedValueOnce(workingTreeResponse(true))
    setRefresh(1)
    await waitFor(() => expect(screen.getByText(/They stay in the working copy when you switch the branch/)).toBeVisible())
    old.reject(new Error('stale failure'))
    await settle()
    expect(screen.queryByText('Working-tree status is unavailable.')).not.toBeInTheDocument()
    expect(screen.getByText(/They stay in the working copy when you switch the branch/)).toBeVisible()
  })

  it('checks again on refresh after a working tree request fails', async () => {
    vi.mocked(workerGit.getGitWorkingTreeState).mockRejectedValueOnce(new Error('offline'))
    const [refresh, setRefresh] = createSignal(0)
    renderGitOptions({
      gitMode: () => GitMode.SwitchBranch,
      get refreshKey() {
        return refresh()
      },
    })
    await settle()
    expect(screen.queryByText(/They stay in the working copy when you switch the branch/)).not.toBeInTheDocument()
    vi.mocked(workerGit.getGitWorkingTreeState).mockResolvedValue({
      $typeName: 'leapmux.v1.GetGitWorkingTreeStateResponse',
      isDirty: true,
    })
    setRefresh(1)
    await waitFor(() => expect(screen.getByText(/They stay in the working copy when you switch the branch/)).toBeVisible())
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(2)
  })

  it.each(['path', 'worker'] as const)('refetches a restricted warning mode after a %s reset with preloaded branches', async (target) => {
    vi.mocked(workerGit.getGitWorkingTreeState).mockImplementation(async (workerId, { path }) => ({
      $typeName: 'leapmux.v1.GetGitWorkingTreeStateResponse',
      isDirty: workerId === 'w2' || path === '/repo-b',
    }))
    const [path, setPath] = createSignal('/repo-a')
    const [workerId, setWorkerId] = createSignal('w1')
    renderGitOptions({
      get workerId() {
        return workerId()
      },
      get selectedPath() {
        return path()
      },
      gitMode: () => GitMode.SwitchBranch,
      modes: [GitMode.SwitchBranch, GitMode.CreateBranch, GitMode.CreateWorktree],
      preloadedBranches: () => [
        entry('main'),
      ],
    })
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
    expect(screen.queryByText(/They stay in the working copy when you switch the branch/)).not.toBeInTheDocument()

    if (target === 'path')
      setPath('/repo-b')
    else
      setWorkerId('w2')
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(2)
    expect(workerGit.getGitWorkingTreeState).toHaveBeenLastCalledWith(untrack(workerId), {
      path: untrack(path),
    }, {
      signal: expect.any(AbortSignal),
    })
    expect(modeOption('Switch to Branch')).toBeChecked()
    expect(screen.getByText(/They stay in the working copy when you switch the branch/)).toBeVisible()
    expect(workerGit.listGitBranches).not.toHaveBeenCalled()
  })

  it.each(['path', 'worker'] as const)('replaces a pending restricted observation after a %s reset', async (target) => {
    const old = deferred<WorkingTreeResponse>()
    const latest = deferred<WorkingTreeResponse>()
    vi.mocked(workerGit.getGitWorkingTreeState).mockImplementation((workerId, { path }) =>
      workerId === 'w1' && path === '/repo-a'
        ? old.promise
        : latest.promise)
    const [path, setPath] = createSignal('/repo-a')
    const [workerId, setWorkerId] = createSignal('w1')
    renderGitOptions({
      get workerId() {
        return workerId()
      },
      get selectedPath() {
        return path()
      },
      gitMode: () => GitMode.SwitchBranch,
      modes: [GitMode.SwitchBranch, GitMode.CreateBranch, GitMode.CreateWorktree],
      preloadedBranches: () => [
        entry('main'),
      ],
    })
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
    if (target === 'path')
      setPath('/repo-b')
    else
      setWorkerId('w2')
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(2)
    expect(screen.queryByText(/They stay in the working copy when you switch the branch/)).not.toBeInTheDocument()
    latest.resolve(workingTreeResponse(true))
    await settle()
    expect(screen.getByText(/They stay in the working copy when you switch the branch/)).toBeVisible()
    old.resolve(workingTreeResponse(false))
    await settle()
    expect(screen.getByText(/They stay in the working copy when you switch the branch/)).toBeVisible()
  })

  it.each(['path', 'worker'] as const)('keeps a %s reset free of status reads until a warning mode is selected', async (target) => {
    const old = deferred<WorkingTreeResponse>()
    vi.mocked(workerGit.getGitWorkingTreeState).mockReturnValueOnce(old.promise)
    const [path, setPath] = createSignal('/repo-a')
    const [workerId, setWorkerId] = createSignal('w1')
    renderGitOptions({
      get workerId() {
        return workerId()
      },
      get selectedPath() {
        return path()
      },
      gitMode: () => GitMode.SwitchBranch,
    })
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
    if (target === 'path')
      setPath('/repo-b')
    else
      setWorkerId('w2')
    await settle()
    expect(modeOption('Use Current State')).toBeChecked()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
    selectMode('Use Existing Worktree')
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
    selectMode('Switch to Branch')
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(2)
    expect(workerGit.getGitWorkingTreeState).toHaveBeenLastCalledWith(untrack(workerId), {
      path: untrack(path),
    }, {
      signal: expect.any(AbortSignal),
    })
    old.resolve(workingTreeResponse(true))
    await settle()
    expect(screen.queryByText(/They stay in the working copy when you switch the branch/)).not.toBeInTheDocument()
  })

  it('waits for valid targets and readiness before refetching a restricted warning mode', async () => {
    const [path, setPath] = createSignal('/repo')
    const [workerId, setWorkerId] = createSignal('w1')
    const [ready, setReady] = createSignal(false)
    renderGitOptions({
      get workerId() {
        return workerId()
      },
      get selectedPath() {
        return path()
      },
      gitInfo: {
        ...makeGitInfo(),
        showGitOptions: ready,
      },
      gitMode: () => GitMode.SwitchBranch,
      modes: [GitMode.SwitchBranch, GitMode.CreateBranch, GitMode.CreateWorktree],
      preloadedBranches: () => [
        entry('main'),
      ],
    })
    setPath('/repo-b')
    await settle()
    expect(workerGit.getGitWorkingTreeState).not.toHaveBeenCalled()
    setReady(true)
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
    setPath('')
    setWorkerId('')
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
    setPath('/repo-c')
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
    setWorkerId('w2')
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(2)
    expect(workerGit.getGitWorkingTreeState).toHaveBeenLastCalledWith('w2', { path: '/repo-c' }, {
      signal: expect.any(AbortSignal),
    })
  })

  it('shares a pending status observation across warning modes and caches its result', async () => {
    const pending = deferred<WorkingTreeResponse>()
    vi.mocked(workerGit.getGitWorkingTreeState).mockReturnValueOnce(pending.promise)
    renderGitOptions()
    for (const label of [
      'Switch to Branch',
      'Create New Branch',
      'Create New Worktree',
      'Use Current State',
      'Switch to Branch',
    ]) {
      selectMode(label)
    }
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
    pending.resolve(workingTreeResponse(true))
    await settle()
    expect(screen.getByText(/They stay in the working copy when you switch the branch/)).toBeVisible()
    selectMode('Create New Worktree')
    await settle()
    expect(screen.getByText(/will not be transferred to the new worktree/)).toBeVisible()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
  })

  it('replaces a pending observation on refresh and ignores the older response', async () => {
    const old = deferred<WorkingTreeResponse>()
    const latest = deferred<WorkingTreeResponse>()
    let calls = 0
    vi.mocked(workerGit.getGitWorkingTreeState).mockImplementation(() => ++calls === 1
      ? old.promise
      : latest.promise)
    const [refresh, setRefresh] = createSignal(0)
    renderGitOptions({
      gitMode: () => GitMode.SwitchBranch,
      get refreshKey() {
        return refresh()
      },
    })
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
    setRefresh(1)
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(2)
    latest.resolve(workingTreeResponse(true))
    await settle()
    expect(screen.getByText(/They stay in the working copy when you switch the branch/)).toBeVisible()
    old.resolve(workingTreeResponse(false))
    await settle()
    expect(screen.getByText(/They stay in the working copy when you switch the branch/)).toBeVisible()
  })

  it('retries a failed observation only after selecting another warning mode', async () => {
    vi.mocked(workerGit.getGitWorkingTreeState).mockRejectedValueOnce(new Error('offline'))
    renderGitOptions({
      gitMode: () => GitMode.SwitchBranch,
    })
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
    selectMode('Create New Branch')
    await settle()
    expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(2)
    expect(screen.queryByText(/Creating a new branch will include them/)).not.toBeInTheDocument()
  })

  it.each(['path', 'worker', 'refresh', 'unmount'] as const)('aborts the pending client observation on %s', async (action) => {
    const pending = deferred<WorkingTreeResponse>()
    const rejectedOnAbort = vi.fn()
    vi.mocked(workerGit.getGitWorkingTreeState).mockImplementationOnce((_workerId, _request, options) => {
      const signal = options?.signal
      signal?.addEventListener('abort', () => {
        rejectedOnAbort()
        pending.reject(signal.reason)
      }, { once: true })
      return pending.promise
    })
    const [path, setPath] = createSignal('/repo-a')
    const [workerId, setWorkerId] = createSignal('w1')
    const [refresh, setRefresh] = createSignal(0)
    const view = renderGitOptions({
      get workerId() {
        return workerId()
      },
      get selectedPath() {
        return path()
      },
      get refreshKey() {
        return refresh()
      },
      gitMode: () => GitMode.SwitchBranch,
    })
    await settle()
    const firstSignal = vi.mocked(workerGit.getGitWorkingTreeState).mock.calls[0]?.[2]?.signal
    expect(firstSignal).toBeInstanceOf(AbortSignal)
    expect(firstSignal?.aborted).toBe(false)
    if (action === 'path')
      setPath('/repo-b')
    else if (action === 'worker')
      setWorkerId('w2')
    else if (action === 'refresh')
      setRefresh(1)
    else
      view.unmount()
    await settle()
    expect(firstSignal?.aborted).toBe(true)
    expect(rejectedOnAbort).toHaveBeenCalledTimes(1)
    if (action === 'path' || action === 'worker') {
      expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(1)
      selectMode('Switch to Branch')
      await settle()
    }
    if (action !== 'unmount') {
      expect(workerGit.getGitWorkingTreeState).toHaveBeenCalledTimes(2)
      const latestSignal = vi.mocked(workerGit.getGitWorkingTreeState).mock.calls[1]?.[2]?.signal
      expect(latestSignal).toBeInstanceOf(AbortSignal)
      expect(latestSignal).not.toBe(firstSignal)
      expect(latestSignal?.aborted).toBe(false)
    }
  })

  it('seeds the radio from `props.gitMode()` at mount and ignores subsequent external mutations', async () => {
    // Read gitMode once with untrack to initialize activeMode. Later prop updates must not replace the internal mode.
    const [mode, setMode] = createSignal<GitMode>(GitMode.SwitchBranch)
    const onGitModeChange = vi.fn()

    renderGitOptions({
      gitMode: mode,
      onGitModeChange,
    })

    await waitFor(() => expect(modeOption('Switch to Branch')).toBeChecked())

    setMode(GitMode.CreateBranch)
    // SolidJS flushes within a single microtask; two hops is enough
    // headroom to catch any reactive echo before asserting the radio
    // stayed put.
    await Promise.resolve()
    await Promise.resolve()

    expect(modeOption('Switch to Branch')).toBeChecked()
    expect(modeOption('Create New Branch')).not.toBeChecked()
  })

  it('radio clicks update the internal active mode AND emit an intent (uni-directional)', async () => {
    // The radio calls setRawMode. activeMode recomputes, and the emit effect
    // builds the intent with intentFor and calls onGitModeChange. Assert the
    // radio selection and emitted intent so the parent's mode stays synchronized.
    const [mode] = createSignal<GitMode>(GitMode.SwitchBranch)
    const onGitModeChange = vi.fn()

    renderGitOptions({
      gitMode: mode,
      onGitModeChange,
    })

    await waitFor(() => expect(modeOption('Switch to Branch')).toBeChecked())
    onGitModeChange.mockClear()

    selectMode('Create New Branch')

    await waitFor(() => expect(modeOption('Create New Branch')).toBeChecked())
    expect(modeOption('Switch to Branch')).not.toBeChecked()

    // The emit runs through a reactive effect. Wait for the assertion before
    // checking its calls.
    await waitFor(() => {
      const intents = onGitModeChange.mock.calls.map(c => (c[0] as { mode: GitMode }).mode)
      expect(intents).toContain(GitMode.CreateBranch)
    })
  })

  it('emits an initial intent on mount derived from the seed mode', async () => {
    // The createEffect runs synchronously after mount and emits the
    // intent built from `intentFor(activeMode())`, so a dialog opened
    // with a non-default seed sees the parent gitMode track the seed
    // immediately — no "first user action required" lag.
    const [mode] = createSignal<GitMode>(GitMode.CreateWorktree)
    const onGitModeChange = vi.fn()

    renderGitOptions({
      gitMode: mode,
      onGitModeChange,
      modes: [GitMode.SwitchBranch, GitMode.CreateBranch, GitMode.CreateWorktree],
    })

    await waitFor(() => expect(onGitModeChange).toHaveBeenCalled())
    const firstIntent = onGitModeChange.mock.calls[0]?.[0] as { mode: GitMode }
    expect(firstIntent.mode).toBe(GitMode.CreateWorktree)
  })

  it('falls back to DEFAULT_GIT_MODES when modes prop is the empty array', async () => {
    // `props.modes ?? DEFAULT_GIT_MODES` only triggers on null/undefined,
    // so an empty-array prop used to make defaultMode() return undefined
    // and the activeMode signal hold a non-GitMode value. The guard
    // treats an empty array as "no modes specified" and falls back to
    // DEFAULT_GIT_MODES, so the radio still has a coherent initial state.
    const [mode] = createSignal<GitMode>(GitMode.SwitchBranch)
    const onGitModeChange = vi.fn()

    renderGitOptions({
      gitMode: mode,
      onGitModeChange,
      modes: [],
    })

    // DEFAULT_GIT_MODES includes Current as the first/default mode, so
    // the seed intent emitted on mount must NOT be undefined.
    await waitFor(() => expect(onGitModeChange).toHaveBeenCalled())
    const firstIntent = onGitModeChange.mock.calls[0]?.[0] as { mode: GitMode | undefined }
    expect(firstIntent.mode).toBeDefined()
    // And the radio is rendered (proves the fallback list reached the
    // render loop). Use a generic label that DEFAULT_GIT_MODES always
    // includes.
    expect(modeOption('Use Current State')).toBeInTheDocument()
  })

  it('clamps a seed mode that is not in the enabled set', async () => {
    // A seed outside `props.modes` leaves EVERY radio unchecked -- each row is
    // `enabledModes().has` -- while the emit effect still reports that mode, so
    // the dialog submits an intent it never showed. The remembered
    // per-repository mode makes that reachable: a mode stored from a dialog
    // that offers all five can arrive at one that offers three.
    const [mode] = createSignal<GitMode>(GitMode.UseWorktree)
    const onGitModeChange = vi.fn()

    renderGitOptions({
      gitMode: mode,
      onGitModeChange,
      modes: [GitMode.SwitchBranch, GitMode.CreateBranch, GitMode.CreateWorktree],
    })

    // The first enabled mode, because Current is not enabled either.
    await waitFor(() => expect(modeOption('Switch to Branch')).toBeChecked())
    await waitFor(() => expect(onGitModeChange).toHaveBeenCalled())
    const firstIntent = onGitModeChange.mock.calls[0]?.[0] as { mode: GitMode }
    expect(firstIntent.mode).toBe(GitMode.SwitchBranch)
  })

  it('clamps to Current when the enabled set includes it', async () => {
    const [mode] = createSignal<GitMode>(GitMode.UseWorktree)
    const onGitModeChange = vi.fn()

    renderGitOptions({
      gitMode: mode,
      onGitModeChange,
      modes: [GitMode.Current, GitMode.SwitchBranch],
    })

    await waitFor(() => expect(modeOption('Use Current State')).toBeChecked())
    expect(modeOption('Switch to Branch')).not.toBeChecked()
  })

  it('passes a seed that IS in the enabled set through unchanged', async () => {
    // The guard rail on the clamp above: a legitimate seed must not be
    // rewritten to the default.
    const [mode] = createSignal<GitMode>(GitMode.CreateWorktree)
    const onGitModeChange = vi.fn()

    renderGitOptions({
      gitMode: mode,
      onGitModeChange,
      modes: [GitMode.SwitchBranch, GitMode.CreateBranch, GitMode.CreateWorktree],
    })

    await waitFor(() => expect(modeOption('Create New Worktree')).toBeChecked())
  })

  // The active mode is DERIVED from the enabled set, not repaired when the set
  // changes. A narrowing that still CONTAINS the user's pick must therefore
  // keep it -- the old reset effect wiped it, along with the cached branch
  // list, the worktrees and all three selections.
  it('keeps a still-valid pick when the enabled set narrows', async () => {
    const [mode] = createSignal<GitMode>(GitMode.Current)
    const [modes, setModes] = createSignal<GitMode[]>([
      GitMode.Current,
      GitMode.SwitchBranch,
      GitMode.CreateBranch,
    ])

    renderGitOptions({
      gitMode: mode,
      get modes() {
        return modes()
      },
    })

    await waitFor(() => expect(modeOption('Use Current State')).toBeChecked())
    // CreateBranch, not SwitchBranch: the narrowed set's DEFAULT is
    // SwitchBranch, so picking that would pass either way.
    selectMode('Create New Branch')
    await waitFor(() => expect(modeOption('Create New Branch')).toBeChecked())

    setModes([GitMode.SwitchBranch, GitMode.CreateBranch])

    await waitFor(() => expect(modeOption('Create New Branch')).toBeChecked())
    expect(modeOption('Switch to Branch')).not.toBeChecked()
  })

  // The other half: a narrowing that EXCLUDES the pick re-derives to the
  // default rather than leaving every radio unchecked while the hidden mode
  // keeps emitting.
  it('re-derives to the default when the enabled set drops the pick', async () => {
    const [mode] = createSignal<GitMode>(GitMode.Current)
    const [modes, setModes] = createSignal<GitMode[]>([GitMode.Current, GitMode.SwitchBranch])

    renderGitOptions({
      gitMode: mode,
      get modes() {
        return modes()
      },
    })

    await waitFor(() => expect(modeOption('Use Current State')).toBeChecked())

    setModes([GitMode.SwitchBranch, GitMode.CreateBranch])

    await waitFor(() => expect(modeOption('Switch to Branch')).toBeChecked())
  })

  it('honours a seed inside DEFAULT_GIT_MODES when modes is the empty array', async () => {
    // The second guard rail: an empty `modes` falls back to the default set,
    // so the clamp must judge the seed against THAT set and not refuse it.
    const [mode] = createSignal<GitMode>(GitMode.UseWorktree)
    const onGitModeChange = vi.fn()

    renderGitOptions({
      gitMode: mode,
      onGitModeChange,
      modes: [],
    })

    await waitFor(() => expect(modeOption('Use Existing Worktree')).toBeChecked())
  })

  it('resets the mode to the default when the selected path changes', async () => {
    // A repository change invalidates the checkout branch, base branch, and worktree path. It also replaces their source lists.
    // Reset the mode also, so it cannot retain selections from the previous repository.
    const [mode] = createSignal<GitMode>(GitMode.Current)
    const [path, setPath] = createSignal('/repo')
    const onGitModeChange = vi.fn()

    renderGitOptions({
      get selectedPath() {
        return path()
      },
      gitMode: mode,
      onGitModeChange,
    })

    selectMode('Create New Branch')
    await waitFor(() => expect(modeOption('Create New Branch')).toBeChecked())
    onGitModeChange.mockClear()

    setPath('/other-repo')

    await waitFor(() => expect(modeOption('Use Current State')).toBeChecked())
    expect(modeOption('Create New Branch')).not.toBeChecked()
    // The parent is told, not left believing the old mode still applies.
    await waitFor(() => {
      const intents = onGitModeChange.mock.calls.map(c => (c[0] as { mode: GitMode }).mode)
      expect(intents).toContain(GitMode.Current)
    })
  })

  it('drops a branch list that arrives after a folder change', async () => {
    const old = deferred<Awaited<ReturnType<typeof workerGit.listGitBranches>>>()
    vi.mocked(workerGit.listGitBranches).mockReturnValueOnce(old.promise)
    const [path, setPath] = createSignal('/repo-a')
    renderGitOptions({
      get selectedPath() {
        return path()
      },
    })
    selectMode('Switch to Branch')
    await waitFor(() => expect(workerGit.listGitBranches).toHaveBeenCalledTimes(1))
    setPath('/repo-b')
    old.resolve({
      $typeName: 'leapmux.v1.ListGitBranchesResponse',
      branches: [
        entry('old-branch'),
      ],
      currentBranch: 'main',
      attachedBranch: 'main',
    })
    await Promise.resolve()
    await Promise.resolve()
    selectMode('Switch to Branch')
    await waitFor(() => expect(workerGit.listGitBranches).toHaveBeenCalledTimes(2))
    expect(workerGit.listGitBranches).toHaveBeenLastCalledWith('w1', { path: '/repo-b' })
    expect(screen.queryByText('old-branch')).not.toBeInTheDocument()
  })

  it('keeps the mode when the selected path is set to the same value', async () => {
    // The reset is keyed on the path CHANGING. A re-render that hands back
    // an identical path (a parent re-computing the same string) must not
    // throw away a mode the user just picked.
    const [mode] = createSignal<GitMode>(GitMode.Current)
    const [path, setPath] = createSignal('/repo')
    const onGitModeChange = vi.fn()

    renderGitOptions({
      get selectedPath() {
        return path()
      },
      gitMode: mode,
      onGitModeChange,
    })

    selectMode('Create New Branch')
    await waitFor(() => expect(modeOption('Create New Branch')).toBeChecked())

    setPath('/repo')
    await Promise.resolve()
    await Promise.resolve()

    expect(modeOption('Create New Branch')).toBeChecked()
  })
})

describe('GitOptions branch name field', () => {
  beforeEach(prepareGitMocks)

  // An empty branch field must remain empty and show its validation error.
  // A randomSlug fallback previously restored the generated value and made the empty-input path unreachable.
  // One signal now supplies the literal field value, as the NewWorkspace title field does.
  it('keeps the field empty and shows an error when the default name is cleared', async () => {
    const [mode] = createSignal<GitMode>(GitMode.CreateBranch)
    const onGitModeChange = vi.fn()

    renderGitOptions({
      gitMode: mode,
      onGitModeChange,
      modes: [GitMode.CreateBranch],
    })

    await waitFor(() => expect(modeOption('Create New Branch')).toBeChecked())

    const input = screen.getByPlaceholderText('feature-branch') as HTMLInputElement
    // Seeded with a non-empty random slug.
    expect(input.value).not.toBe('')

    // Clear the field. Its value must remain empty instead of restoring the generated value.
    fireEvent.input(input, {
      target: { value: '' },
    })
    await Promise.resolve()
    await Promise.resolve()
    expect(input.value).toBe('')

    // An empty value must show the validateBranchName error below the field, as the NewWorkspace title field does.
    expect(screen.getByText('Branch name must not be empty')).toBeInTheDocument()
  })

  // Randomize replaces the field value.
  // After a user clears the field, Randomize must supply a new value and clear the empty-name error.
  it('replaces a populated name and restores a cleared name when randomize is clicked', async () => {
    vi.mocked(generateSlug)
      .mockReturnValueOnce('first-branch')
      .mockReturnValueOnce('second-branch')
      .mockReturnValueOnce('third-branch')
    const [mode] = createSignal<GitMode>(GitMode.CreateBranch)
    const onGitModeChange = vi.fn()

    renderGitOptions({
      gitMode: mode,
      onGitModeChange,
      modes: [GitMode.CreateBranch],
    })

    await waitFor(() => expect(modeOption('Create New Branch')).toBeChecked())

    const input = screen.getByPlaceholderText('feature-branch') as HTMLInputElement
    expect(input.value).toBe('first-branch')
    fireEvent.click(screen.getByLabelText('Generate Random Name'))
    expect(input.value).toBe('second-branch')
    fireEvent.input(input, {
      target: { value: '' },
    })
    await Promise.resolve()
    await Promise.resolve()
    expect(input.value).toBe('')

    // Randomize must replace the empty value and clear its error.
    // Tooltip exposes the button description through aria-label.
    fireEvent.click(screen.getByLabelText('Generate Random Name'))
    await Promise.resolve()
    await Promise.resolve()
    expect(input.value).toBe('third-branch')
    expect(screen.queryByText('Branch name must not be empty')).not.toBeInTheDocument()
  })
})

describe('GitOptions attached branch identity', () => {
  beforeEach(prepareGitMocks)

  const menu = 'branch-select-menu'
  const inventory = [
    entry('main'),
    entry('origin/main', true),
    entry('upstream/main', true),
    entry('origin/other', true),
  ]
  const response = (branches = inventory): Awaited<ReturnType<typeof workerGit.listGitBranches>> => ({
    $typeName: 'leapmux.v1.ListGitBranchesResponse',
    branches,
    currentBranch: 'main',
    attachedBranch: 'main',
  })

  function observeMode(mode: GitMode, preloaded?: Partial<Parameters<typeof GitOptions>[0]>) {
    const [refresh, setRefresh] = createSignal(0)
    const onGitModeChange = vi.fn<Parameters<typeof GitOptions>[0]['onGitModeChange']>()
    renderGitOptions({
      gitMode: () => mode,
      gitInfo: makeGitInfo(),
      onGitModeChange,
      get refreshKey() { return refresh() },
      ...preloaded,
    })
    return {
      latest: () => onGitModeChange.mock.lastCall?.[0],
      refresh: () => setRefresh(key => key + 1),
    }
  }

  const createModes = [GitMode.CreateBranch, GitMode.CreateWorktree]
  const expectedBase = (mode: GitMode) => mode === GitMode.CreateBranch
    ? { createBranchBase: 'refs/remotes/origin/other' }
    : { worktreeBaseBranch: 'refs/remotes/origin/other' }

  it.each(createModes.flatMap(mode => [false, true].map(preloaded => ({ mode, preloaded }))))('offers remote counterparts as creation bases with %j', async ({ mode, preloaded }) => {
    vi.mocked(workerGit.listGitBranches).mockResolvedValue(response())
    const { latest } = observeMode(mode, preloaded
      ? {
          preloadedBranches: () => inventory,
        }
      : {})
    await waitFor(() => expect(menuTrigger(menu)).toBeEnabled())
    expect(workerGit.listGitBranches).toHaveBeenCalledTimes(preloaded ? 0 : 1)
    expect(menuTrigger(menu)).toHaveTextContent('main (current)')
    expect(menuOptions(menu)).toEqual([
      'main (current)',
      'origin/main',
      'upstream/main',
      'origin/other',
    ])
    expect(screen.getByText('Local')).toBeInTheDocument()
    expect(screen.getByText('Remote')).toBeInTheDocument()
    pickMenuValue(menu, 'refs/remotes/origin/main')
    expect(menuTrigger(menu)).toHaveAttribute('data-value', 'refs/remotes/origin/main')
    for (const value of [
      'main',
      'origin/main',
      'other',
      'feature-x',
    ]) {
      fireEvent.input(screen.getByLabelText('Branch name'), {
        target: { value },
      })
      expect(latest()).toMatchObject(mode === GitMode.CreateBranch
        ? { createBranchBase: 'refs/remotes/origin/main', createBranch: value }
        : { worktreeBaseBranch: 'refs/remotes/origin/main', worktreeBranch: value })
      expect(isGitModeInvalid(latest())).toBe(value === 'main')
    }
  })

  it('uses the refreshed attachment for the current marker and no-op check', async () => {
    const branches = [
      entry('main'),
      entry('release'),
    ]
    vi.mocked(workerGit.listGitBranches)
      .mockResolvedValueOnce(response(branches))
      .mockResolvedValueOnce({
        ...response(branches),
        currentBranch: 'release',
        attachedBranch: 'release',
      })
    const { latest, refresh } = observeMode(GitMode.SwitchBranch)
    await waitFor(() => expect(menuTrigger(menu)).toBeEnabled())
    pickMenuValue(menu, 'main')
    expect(latest()).toMatchObject({ checkoutBranchError: 'Working directory is already on this branch.' })
    refresh()
    await waitFor(() => expect(menuTrigger(menu)).toBeEnabled())
    expect.soft(latest()).toMatchObject({ checkoutBranch: 'refs/heads/main', checkoutBranchError: null })
    expect(menuOptions(menu)).toEqual(['main', 'release (current)'])
    pickMenuValue(menu, 'release')
    expect(latest()).toMatchObject({ checkoutBranchError: 'Working directory is already on this branch.' })
  })

  it.each([false, true])('omits an unborn automatic base with remote present %s', async (remote) => {
    const branches = remote
      ? [
          entry('origin/main', true),
        ]
      : []
    vi.mocked(workerGit.listGitBranches).mockResolvedValue(response(branches))
    const { latest } = observeMode(GitMode.CreateBranch)
    await settle()
    expect(workerGit.listGitBranches).toHaveBeenCalledOnce()
    expect(latest()).toMatchObject({ createBranchBase: '' })
    if (remote) {
      pickMenuValue(menu, 'refs/remotes/origin/main')
      expect(latest()).toMatchObject({ createBranchBase: 'refs/remotes/origin/main' })
    }
  })

  it.each(checkoutCases.filter(c => !c.deleting))('$why', ({ branches, expected }) => {
    observeMode(GitMode.SwitchBranch, {
      preloadedBranches: () => branches,
    })
    expect(menuOptionValues(menu)).toEqual(expected)
  })

  it.each(createModes)('keeps same-spelling creation bases distinct in mode %s', (mode) => {
    const { latest } = observeMode(mode, {
      preloadedBranches: () => [
        entry('origin/topic'),
        entry('origin/topic', true),
      ],
    })
    for (const ref of ['refs/heads/origin/topic', 'refs/remotes/origin/topic']) {
      pickMenuValue(menu, ref)
      if (ref.startsWith('refs/remotes/'))
        expect(menuTrigger(menu)).toHaveTextContent('origin/topic (remote)')
      expect(menuTrigger(menu)).toHaveAttribute('data-value', ref)
      expect(latest()).toMatchObject(mode === GitMode.CreateBranch
        ? { createBranchBase: ref }
        : { worktreeBaseBranch: ref })
    }
  })

  it('uses the mapped destination and forgets it when the mapping changes', () => {
    const [destination, setDestination] = createSignal('topic')
    const { latest } = observeMode(GitMode.SwitchBranch, {
      preloadedBranches: () => [
        entry('origin/topic'),
        {
          ...entry('group/origin/topic', true),
          checkoutBranch: destination(),
        },
        {
          ...entry('gone/topic', true),
          checkoutBranch: '',
        },
      ],
    })
    expect(menuOptionValues(menu)).toEqual(['origin/topic', 'group/origin/topic'])
    pickMenuValue(menu, 'group/origin/topic')
    expect(latest()).toMatchObject({ checkoutBranch: 'refs/remotes/group/origin/topic:refs/heads/topic' })
    setDestination('other')
    expect(latest()).toMatchObject({ checkoutBranch: '' })
  })

  it('limits switch choices to distinct checkout targets', () => {
    observeMode(GitMode.SwitchBranch, {
      preloadedBranches: () => inventory,
    })
    expect(menuOptions(menu)).toEqual(['main (current)', 'origin/other'])
  })

  it.each(['suffix', 'literal', 'reverse'])('forgets a switch choice on %s replacement even if it returns', (replacement) => {
    const literal = [
      ...inventory,
      entry('origin/other'),
    ]
    const initial = replacement === 'reverse'
      ? literal
      : inventory
    const [branches, setBranches] = createSignal(initial)
    const { latest } = observeMode(GitMode.SwitchBranch, { preloadedBranches: branches })
    pickMenuValue(menu, 'origin/other')
    setBranches(initial.map(branch => ({ ...branch })))
    expect(latest()).toMatchObject({
      checkoutBranch: replacement === 'reverse'
        ? 'refs/heads/origin/other'
        : 'refs/remotes/origin/other:refs/heads/other',
    })
    setBranches(replacement === 'suffix'
      ? [
          ...inventory,
          entry('other'),
        ]
      : replacement === 'literal'
        ? literal
        : inventory)
    expect.soft(menuTrigger(menu)).toHaveAttribute('data-value', '')
    expect.soft(latest()).toMatchObject({ checkoutBranch: '' })
    setBranches(initial)
    expect(menuTrigger(menu)).toHaveAttribute('data-value', '')
    expect(latest()).toMatchObject({ checkoutBranch: '' })
    pickMenuValue(menu, 'origin/other')
    expect(latest()).toMatchObject({
      checkoutBranch: replacement === 'reverse'
        ? 'refs/heads/origin/other'
        : 'refs/remotes/origin/other:refs/heads/other',
    })
  })

  it.each(['unchanged', 'literal', 'failure'])('suspends switch submission during refresh with %s result', async (outcome) => {
    const pending = deferred<ReturnType<typeof response>>()
    vi.mocked(workerGit.listGitBranches).mockResolvedValue(response()).mockResolvedValueOnce(response()).mockReturnValueOnce(pending.promise)
    const { latest, refresh } = observeMode(GitMode.SwitchBranch)
    await waitFor(() => expect(menuTrigger(menu)).toBeEnabled())
    pickMenuValue(menu, 'origin/other')
    expect(isGitModeInvalid(latest())).toBe(false)
    refresh()
    expect(menuTrigger(menu)).toHaveTextContent('Loading branches…')
    expect.soft(latest()).toMatchObject({ checkoutBranch: '', checkoutBranchError: null })
    expect.soft(isGitModeInvalid(latest())).toBe(true)
    if (outcome === 'failure') {
      pending.reject(new Error('list failed'))
    }
    else {
      pending.resolve(response(outcome === 'literal'
        ? [
            ...inventory,
            entry('origin/other'),
          ]
        : inventory.map(b => ({ ...b }))))
    }
    await settle()
    if (outcome === 'failure') {
      expect.soft(menuTrigger(menu)).toBeDisabled()
      expect.soft(menuOptions(menu)).toEqual([])
      expect.soft(latest()).toMatchObject({ checkoutBranch: '' })
      refresh()
      await settle()
    }
    const value = outcome === 'unchanged'
      ? 'origin/other'
      : ''
    expect(menuTrigger(menu)).toHaveAttribute('data-value', value)
    expect(latest()).toMatchObject({
      checkoutBranch: value ? 'refs/remotes/origin/other:refs/heads/other' : '',
    })
    pickMenuValue(menu, 'origin/other')
    expect(isGitModeInvalid(latest())).toBe(false)
  })

  it('keeps a newer remote choice when a superseded branch refresh fails', async () => {
    const slow = deferred<ReturnType<typeof response>>()
    vi.mocked(workerGit.listGitBranches)
      .mockResolvedValueOnce(response())
      .mockReturnValueOnce(slow.promise)
      .mockResolvedValueOnce(response([
        ...inventory,
        entry('fork/other', true),
      ]))
    const { latest, refresh } = observeMode(GitMode.SwitchBranch)
    await waitFor(() => expect(menuTrigger(menu)).toBeEnabled())
    pickMenuValue(menu, 'origin/other')
    refresh()
    expect(menuTrigger(menu)).toBeDisabled()
    refresh()
    await waitFor(() => expect(menuTrigger(menu)).toBeEnabled())
    expect(menuOptions(menu)).toEqual(['main (current)', 'origin/other', 'fork/other'])
    pickMenuValue(menu, 'fork/other')
    slow.reject(new Error('superseded'))
    await settle()
    expect(workerGit.listGitBranches).toHaveBeenCalledTimes(3)
    expect(menuTrigger(menu)).toBeEnabled()
    expect(menuTrigger(menu)).toHaveAttribute('data-value', 'fork/other')
    expect(latest()).toMatchObject({ checkoutBranch: 'refs/remotes/fork/other:refs/heads/other', checkoutBranchError: null })
  })

  it('suspends switch submission during a preloaded refresh', () => {
    const [loading, setLoading] = createSignal(false)
    const { latest } = observeMode(GitMode.SwitchBranch, {
      preloadedBranches: () => inventory,
      preloadedBranchesLoading: loading,
    })
    pickMenuValue(menu, 'origin/other')
    setLoading(true)
    expect(menuTrigger(menu)).toBeDisabled()
    expect.soft(latest()).toMatchObject({ checkoutBranch: '' })
    expect.soft(isGitModeInvalid(latest())).toBe(true)
    setLoading(false)
    expect(latest()).toMatchObject({ checkoutBranch: 'refs/remotes/origin/other:refs/heads/other' })
  })

  it.each(createModes)('keeps the chosen base and collision checks after a list failure in mode %s', async (mode) => {
    vi.mocked(workerGit.listGitBranches).mockResolvedValueOnce(response([
      entry('main'),
      entry('origin/other', true),
    ])).mockRejectedValueOnce(new Error('list failed'))
    const { latest, refresh } = observeMode(mode)
    await waitFor(() => expect(menuTrigger(menu)).toBeEnabled())
    pickMenuValue(menu, 'refs/remotes/origin/other')
    fireEvent.input(screen.getByLabelText('Branch name'), {
      target: { value: 'main' },
    })
    refresh()
    await settle()
    expect(workerGit.listGitBranches).toHaveBeenCalledTimes(2)
    expect(menuTrigger(menu)).toHaveAttribute('data-value', 'refs/remotes/origin/other')
    expect(menuOptions(menu)).toEqual(['main (current)', 'origin/other'])
    expect(latest()).toMatchObject(expectedBase(mode))
    expect(screen.getByText('A branch with this name already exists')).toBeInTheDocument()
    expect(isGitModeInvalid(latest())).toBe(true)
  })

  it.each([
    { preloaded: false, remote: false },
    { preloaded: true, remote: false },
    { preloaded: false, remote: true },
    { preloaded: true, remote: true },
  ])('permits detached same-label attachment with %j', async ({ preloaded, remote }) => {
    const label = 'a1b2c3d'
    const selected = remote
      ? `upstream/${label}`
      : label
    const branches = [
      entry(`upstream/${label}`, true),
    ]
    if (!remote)
      branches.unshift(entry(label))
    vi.mocked(workerGit.listGitBranches).mockResolvedValue({
      $typeName: 'leapmux.v1.ListGitBranchesResponse',
      branches,
      currentBranch: label,
      attachedBranch: '',
    })
    const onGitModeChange = vi.fn()
    renderGitOptions({
      gitMode: () => GitMode.SwitchBranch,
      gitInfo: makeGitInfo({ currentBranch: label, attachedBranch: '' }),
      onGitModeChange,
      ...(preloaded
        ? {
            preloadedBranches: () => branches,
          }
        : {}),
    })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Branch' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Branch' }))
    expect(screen.queryByRole('menuitemradio', { name: `${label} (current)` })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('menuitemradio', { name: selected }))
    await waitFor(() => expect(onGitModeChange).toHaveBeenLastCalledWith(expect.objectContaining({
      mode: GitMode.SwitchBranch,
      checkoutBranch: remote ? 'refs/remotes/upstream/a1b2c3d:refs/heads/a1b2c3d' : 'refs/heads/a1b2c3d',
      checkoutBranchError: null,
    })))
  })

  it.each([GitMode.CreateBranch, GitMode.CreateWorktree])('uses HEAD as the detached default base in mode %s', async (mode) => {
    const label = 'a1b2c3d'
    const branches = [
      entry('main'),
      entry(label),
    ]
    vi.mocked(workerGit.listGitBranches).mockResolvedValue({
      $typeName: 'leapmux.v1.ListGitBranchesResponse',
      branches,
      currentBranch: label,
      attachedBranch: '',
    })
    const onGitModeChange = vi.fn()
    renderGitOptions({
      gitMode: () => mode,
      gitInfo: makeGitInfo({ currentBranch: label, attachedBranch: '' }),
      onGitModeChange,
    })
    await waitFor(() => expect(onGitModeChange).toHaveBeenLastCalledWith(expect.objectContaining(
      mode === GitMode.CreateBranch
        ? { createBranchBase: '' }
        : { worktreeBaseBranch: '' },
    )))
    fireEvent.click(screen.getByRole('button', { name: 'Branch' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: label }))
    await waitFor(() => expect(onGitModeChange).toHaveBeenLastCalledWith(expect.objectContaining(
      mode === GitMode.CreateBranch
        ? { createBranchBase: 'refs/heads/a1b2c3d' }
        : { worktreeBaseBranch: 'refs/heads/a1b2c3d' },
    )))
  })

  it('clears an automatic stale attached base but preserves an explicit selection', async () => {
    const branches = [
      entry('main'),
      entry('other'),
    ]
    const [snapshot, setSnapshot] = createSignal(makeGitInfo({ attachedBranch: 'main' }).info())
    const onGitModeChange = vi.fn()
    renderGitOptions({
      gitMode: () => GitMode.CreateBranch,
      gitInfo: {
        info: snapshot,
        loading: () => false,
        showGitOptions: () => true,
        refresh: () => Promise.resolve(),
      },
      preloadedBranches: () => branches,
      onGitModeChange,
    })
    await waitFor(() => expect(onGitModeChange).toHaveBeenLastCalledWith(expect.objectContaining({ createBranchBase: 'refs/heads/main' })))
    setSnapshot(current => ({
      ...current,
      currentBranch: 'a1b2c3d',
      attachedBranch: '',
    }))
    await waitFor(() => expect(onGitModeChange).toHaveBeenLastCalledWith(expect.objectContaining({ createBranchBase: '' })))
    fireEvent.click(screen.getByRole('button', { name: 'Branch' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'other' }))
    setSnapshot(current => ({
      ...current,
      currentBranch: 'main',
      attachedBranch: 'main',
    }))
    await waitFor(() => expect(onGitModeChange).toHaveBeenLastCalledWith(expect.objectContaining({ createBranchBase: 'refs/heads/other' })))
  })
})

describe('GitOptions automatic base selection', () => {
  beforeEach(prepareGitMocks)

  it.each(['main', 'a1b2c3d'])('retains the no-op check for an attached branch %s', async (branch) => {
    const branches = [
      entry(branch),
    ]
    const onGitModeChange = vi.fn()
    renderGitOptions({
      gitMode: () => GitMode.SwitchBranch,
      gitInfo: makeGitInfo({ currentBranch: branch, attachedBranch: branch }),
      preloadedBranches: () => branches,
      onGitModeChange,
    })
    fireEvent.click(screen.getByRole('button', { name: 'Branch' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: `${branch} (current)` }))
    await waitFor(() => expect(onGitModeChange).toHaveBeenLastCalledWith(expect.objectContaining({
      checkoutBranchError: 'Working directory is already on this branch.',
    })))
  })

  it('clears an automatic base when a refreshed list proves detachment', async () => {
    const branches = [
      entry('main'),
    ]
    vi.mocked(workerGit.listGitBranches)
      .mockResolvedValueOnce({
        $typeName: 'leapmux.v1.ListGitBranchesResponse',
        branches,
        currentBranch: 'main',
        attachedBranch: 'main',
      })
      .mockResolvedValueOnce({
        $typeName: 'leapmux.v1.ListGitBranchesResponse',
        branches,
        currentBranch: 'a1b2c3d',
        attachedBranch: '',
      })
    const [refresh, setRefresh] = createSignal(0)
    const onGitModeChange = vi.fn()
    render(() => <GitOptions workerId="w1" selectedPath="/repo" gitInfo={makeGitInfo()} gitMode={() => GitMode.CreateBranch} onGitModeChange={onGitModeChange} refreshKey={refresh()} />)
    await waitFor(() => expect(onGitModeChange).toHaveBeenLastCalledWith(expect.objectContaining({ createBranchBase: 'refs/heads/main' })))
    setRefresh(1)
    await waitFor(() => expect(workerGit.listGitBranches).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(onGitModeChange).toHaveBeenLastCalledWith(expect.objectContaining({ createBranchBase: '' })))
  })

  it('renders a DropdownMenu trigger in chip variant and a PillGroup in inline variant', () => {
    const onChipChange = vi.fn()
    const onInlineChange = vi.fn()
    render(() => (
      <>
        <GitOptions
          workerId="w1"
          selectedPath="/repo-a"
          gitInfo={makeGitInfo({ currentBranch: 'main', attachedBranch: 'main' })}
          gitMode={() => GitMode.Current}
          onGitModeChange={onChipChange}
        />
        <GitOptions
          variant="inline"
          workerId="w1"
          selectedPath="/repo-b"
          gitInfo={makeGitInfo({ currentBranch: 'a1b2c3d', attachedBranch: '' })}
          gitMode={() => GitMode.SwitchBranch}
          modes={[GitMode.SwitchBranch, GitMode.CreateBranch, GitMode.CreateWorktree]}
          onGitModeChange={onInlineChange}
        />
      </>
    ))

    // Default chip variant renders a compact DropdownMenu trigger with branch and mode labels.
    const trigger = screen.getByTestId('git-mode-trigger')
    expect(trigger).toHaveTextContent('main')
    expect(trigger).toHaveTextContent('Use Current State')
    expect(trigger).toHaveAttribute('data-customized', 'false')

    selectMode('Create New Branch')
    expect(trigger).toHaveTextContent('Create New Branch')
    expect(trigger).toHaveAttribute('data-customized', 'true')

    // Inline variant renders PillGroup radios and omits the repeated chip branch label.
    expect(screen.getByRole('radiogroup', { name: 'Git options' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Switch to Branch' })).toBeChecked()
    fireEvent.click(screen.getByRole('radio', { name: 'Create New Worktree' }))
    expect(screen.getByRole('radio', { name: 'Create New Worktree' })).toBeChecked()
    expect(screen.queryByText(/Detached HEAD: a1b2c3d/)).toBeNull()
  })

  it('owns mode menuitemradios inside role="menu" and emits unique branch error IDs per instance', () => {
    prepareGitMocks()
    render(() => (
      <>
        <GitOptions
          workerId="w1"
          selectedPath="/repo-1"
          gitInfo={makeGitInfo()}
          gitMode={() => GitMode.CreateBranch}
          onGitModeChange={() => {}}
        />
        <GitOptions
          workerId="w1"
          selectedPath="/repo-2"
          gitInfo={makeGitInfo()}
          gitMode={() => GitMode.CreateBranch}
          onGitModeChange={() => {}}
        />
      </>
    ))
    for (const trigger of screen.getAllByTestId('git-mode-trigger'))
      fireEvent.click(trigger)
    const radios = screen.getAllByRole('menuitemradio', { name: 'Use Current State', hidden: true })
    expect(radios[0]!.closest('[role="menu"]')).not.toBeNull()

    const inputs = screen.getAllByLabelText('Branch name')
    fireEvent.input(inputs[0]!, {
      target: { value: '' },
    })
    fireEvent.input(inputs[1]!, {
      target: { value: '' },
    })
    const id0 = inputs[0]!.getAttribute('aria-describedby')
    const id1 = inputs[1]!.getAttribute('aria-describedby')
    expect(id0).toBeTruthy()
    expect(id1).toBeTruthy()
    expect(id0).not.toBe(id1)
  })

  it('re-rolls the branch name and emits an updated intent when branchResetNonce increments', async () => {
    prepareGitMocks()
    vi.mocked(generateSlug)
      .mockReturnValueOnce('first-branch')
      .mockReturnValueOnce('second-branch')
    const [nonce, setNonce] = createSignal(0)
    const intents: { mode: GitMode, worktreeBranch?: string }[] = []
    render(() => (
      <GitOptions
        workerId="w1"
        selectedPath="/repo"
        gitInfo={makeGitInfo()}
        gitMode={() => GitMode.CreateWorktree}
        onGitModeChange={intent => intents.push(intent as { mode: GitMode, worktreeBranch?: string })}
        branchResetNonce={nonce}
      />
    ))
    const input = screen.getByLabelText('Branch name') as HTMLInputElement
    expect(input.value).toBe('first-branch')

    setNonce(1)
    expect(input.value).toBe('second-branch')
    expect(intents[intents.length - 1]?.worktreeBranch).toBe('second-branch')
  })

  it('renders chip variant with branch + mode label, hides sub-panel in Current, shows it on non-Current, and fires onClose', () => {
    prepareGitMocks()
    const [mode, setMode] = createSignal(GitMode.Current)
    const onClose = vi.fn()
    render(() => (
      <GitOptions
        variant="chip"
        workerId="w1"
        selectedPath="/repo"
        gitInfo={makeGitInfo({ currentBranch: 'feature/chips' })}
        gitMode={mode}
        onGitModeChange={intent => setMode(intent.mode)}
        onClose={onClose}
      />
    ))
    const trigger = screen.getByTestId('git-mode-trigger')
    expect(trigger).toHaveTextContent('feature/chips')
    expect(trigger).toHaveTextContent('Use Current State')
    expect(screen.queryByLabelText('Branch name')).toBeNull()

    fireEvent.click(trigger)
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Create New Branch', hidden: true }))
    expect(trigger).toHaveTextContent('Create New Branch')
    expect(screen.getByLabelText('Branch name')).toBeInTheDocument()

    // Closing the mode popover notifies onClose for focus restoration.
    onClose.mockClear()
    const menu = screen.getByTestId('git-mode-menu')
    menu.showPopover()
    menu.hidePopover()
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('shows Detached HEAD with data-detached="true" in chip variant when HEAD is detached', () => {
    prepareGitMocks()
    render(() => (
      <GitOptions
        variant="chip"
        workerId="w1"
        selectedPath="/repo"
        gitInfo={makeGitInfo({ currentBranch: 'a1b2c3d', attachedBranch: '' })}
        gitMode={() => GitMode.Current}
        onGitModeChange={vi.fn()}
      />
    ))
    const trigger = screen.getByTestId('git-mode-trigger')
    expect(trigger).toHaveTextContent('Detached HEAD: a1b2c3d')
    expect(trigger.querySelector('[data-detached="true"]')).not.toBeNull()
  })

  it('forwards onClose from nested BranchSelect and WorktreeSelect popovers', async () => {
    prepareGitMocks()
    vi.mocked(workerGit.listGitWorktrees).mockResolvedValue({
      $typeName: 'leapmux.v1.ListGitWorktreesResponse',
      worktrees: [
        {
          $typeName: 'leapmux.v1.GitWorktreeEntry',
          path: '/repo-wt',
          branch: 'feat',
          isMain: false,
          locked: false,
          lockReason: '',
        },
      ],
    })
    const onClose = vi.fn()
    render(() => (
      <GitOptions
        variant="chip"
        workerId="w1"
        selectedPath="/repo"
        gitInfo={makeGitInfo()}
        gitMode={() => GitMode.SwitchBranch}
        preloadedBranches={() => [
          entry('main'),
        ]}
        onGitModeChange={vi.fn()}
        onClose={onClose}
      />
    ))
    const branchPanel = document.querySelector<HTMLElement>('[data-testid="branch-select-menu"]')
    expect(branchPanel).not.toBeNull()
    branchPanel!.showPopover()
    branchPanel!.hidePopover()
    expect(onClose).toHaveBeenCalledTimes(1)

    selectMode('Use Existing Worktree')
    await waitFor(() => expect(document.querySelector('[data-testid="worktree-select-menu"]')).not.toBeNull())
    onClose.mockClear()
    const wtPanel = document.querySelector<HTMLElement>('[data-testid="worktree-select-menu"]')
    wtPanel!.showPopover()
    wtPanel!.hidePopover()
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('refreshes the active mode via refreshRef and invalidates cached inactive-mode lists', async () => {
    prepareGitMocks()
    vi.mocked(workerGit.listGitBranches)
      .mockResolvedValueOnce({
        $typeName: 'leapmux.v1.ListGitBranchesResponse',
        branches: [
          entry('main'),
          entry('old-branch'),
        ],
        currentBranch: 'main',
        attachedBranch: 'main',
      })
      .mockResolvedValueOnce({
        $typeName: 'leapmux.v1.ListGitBranchesResponse',
        branches: [
          entry('main'),
          entry('fresh-branch'),
        ],
        currentBranch: 'main',
        attachedBranch: 'main',
      })
    vi.mocked(workerGit.listGitWorktrees)
      .mockResolvedValueOnce({
        $typeName: 'leapmux.v1.ListGitWorktreesResponse',
        worktrees: [
          {
            $typeName: 'leapmux.v1.GitWorktreeEntry',
            path: '/repo-wt-1',
            branch: 'wt-old',
            isMain: false,
            locked: false,
            lockReason: '',
          },
        ],
      })
      .mockResolvedValueOnce({
        $typeName: 'leapmux.v1.ListGitWorktreesResponse',
        worktrees: [
          {
            $typeName: 'leapmux.v1.GitWorktreeEntry',
            path: '/repo-wt-2',
            branch: 'wt-fresh',
            isMain: false,
            locked: false,
            lockReason: '',
          },
        ],
      })

    const [mode, setMode] = createSignal(GitMode.SwitchBranch)
    let refresh: (() => Promise<void>) | undefined
    render(() => (
      <GitOptions
        variant="chip"
        workerId="w1"
        selectedPath="/repo"
        gitInfo={makeGitInfo()}
        gitMode={mode}
        onGitModeChange={intent => setMode(intent.mode)}
        refreshRef={(fn) => { refresh = fn }}
      />
    ))

    await waitFor(() => expect(workerGit.listGitBranches).toHaveBeenCalledTimes(1))
    // Switch to existing-worktree so worktrees get cached, then back to switch-branch.
    selectMode('Use Existing Worktree')
    await waitFor(() => expect(workerGit.listGitWorktrees).toHaveBeenCalledTimes(1))
    selectMode('Switch to Branch')

    // Refresh while in SwitchBranch refreshes branches immediately and invalidates cached worktrees.
    await refresh?.()
    expect(workerGit.listGitBranches).toHaveBeenCalledTimes(2)
    expect(workerGit.listGitWorktrees).toHaveBeenCalledTimes(1)

    // Returning to UseWorktree fetches fresh worktrees instead of serving the stale cache.
    selectMode('Use Existing Worktree')
    await waitFor(() => expect(workerGit.listGitWorktrees).toHaveBeenCalledTimes(2))
  })
})

describe('GitOptions for a host that stores the choice', () => {
  const intents = () => {
    const onGitModeChange = vi.fn()
    return { onGitModeChange, last: () => onGitModeChange.mock.calls.at(-1)![0] as unknown }
  }
  const prefix = (fault?: string, refusal?: string) => ({ suggestion: () => 'automation/watch', fault: () => fault, refusal: () => refusal, example: (name: string) => `Such as ${name}-1` })
  const branches = (...names: GitBranchEntry[]) => vi.mocked(workerGit.listGitBranches).mockResolvedValue({ $typeName: 'leapmux.v1.ListGitBranchesResponse', branches: names, currentBranch: 'main', attachedBranch: 'main' })

  beforeEach(prepareGitMocks)

  it('sends a stored choice as it came, until the user changes something', async () => {
    branches(entry('main'), entry('origin/main', true))
    const { onGitModeChange, last } = intents()
    const onChoice = vi.fn()
    const stored = { mode: GitMode.CreateWorktree as const, worktreeBranch: 'kept', worktreeBranchError: null, worktreeBaseBranch: 'v1.0' }
    renderGitOptions({ onGitModeChange, storedChoice: () => stored, onChoice, branchPrefix: prefix() })
    await settle()
    expect(last()).toEqual(stored)
    expect(screen.getByLabelText('Branch prefix')).toHaveValue('kept')
    expect(menuTrigger('branch-select-menu'), 'a base that the list does not have').toHaveTextContent('v1.0')
    expect(onChoice).not.toHaveBeenCalled()
    fireEvent.input(screen.getByLabelText('Branch prefix'), { target: { value: 'other' } })
    expect(last()).toEqual({ ...stored, worktreeBranch: 'other' })
    expect(onChoice).toHaveBeenLastCalledWith({ ...stored, worktreeBranch: 'other' }, { workerId: 'w1', path: '/repo' })
  })

  it('starts each folder with its stored choice, and otherwise with the default mode', async () => {
    const [path, setPath] = createSignal('/repo')
    const onChoice = vi.fn()
    render(() => (
      <GitOptions
        workerId="w1"
        selectedPath={path()}
        gitInfo={makeGitInfo()}
        gitMode={() => GitMode.Current}
        onGitModeChange={vi.fn()}
        defaultMode={GitMode.CreateWorktree}
        storedChoice={place => place.path === '/repo' ? { mode: GitMode.Current } : undefined}
        onChoice={onChoice}
      />
    ))
    const mode = () => screen.getByTestId('git-mode-trigger')
    expect(mode()).toHaveTextContent('Use Current State')
    expect(mode(), 'another mode than the default').toHaveAttribute('data-customized', 'true')
    setPath('/other')
    await settle()
    expect(mode()).toHaveTextContent('Create New Worktree')
    expect(mode()).toHaveAttribute('data-customized', 'false')
    setPath('/repo')
    await settle()
    expect(mode()).toHaveTextContent('Use Current State')
    expect(onChoice).not.toHaveBeenCalled()
  })

  it('takes a prefix, which follows its suggestion, in the place of a name', async () => {
    branches(entry('main'), entry('automation/watch'))
    const { onGitModeChange, last } = intents()
    renderGitOptions({ onGitModeChange, defaultMode: GitMode.CreateBranch, branchPrefix: prefix() })
    await settle()
    expect(screen.queryByRole('button', { name: 'Generate Random Name' })).toBeNull()
    expect(screen.getByText('Such as automation/watch-1')).toBeVisible()
    // A branch with the name of the prefix is no problem, because each run adds something.
    expect(last()).toMatchObject({ createBranch: 'automation/watch', createBranchError: null, createBranchBase: 'refs/heads/main' })
    expect(generateSlug).not.toHaveBeenCalled()
  })

  it.each([
    ['the only remote branch of the present one', [entry('main'), entry('origin/main', true)], 'refs/remotes/origin/main'],
    ['the local one when two remotes have it', [entry('main'), entry('origin/main', true), entry('fork/main', true)], 'refs/heads/main'],
  ])('starts from %s', async (_name, list, base) => {
    branches(...list)
    const { onGitModeChange, last } = intents()
    renderGitOptions({ onGitModeChange, defaultMode: GitMode.CreateWorktree, branchPrefix: prefix() })
    await settle()
    expect(last()).toMatchObject({ worktreeBaseBranch: base })
  })

  it('shows a fault, which makes the choice invalid, and a refusal, which does not', async () => {
    const { onGitModeChange, last } = intents()
    const view = renderGitOptions({ onGitModeChange, defaultMode: GitMode.CreateWorktree, branchPrefix: prefix('It is wrong.') })
    await settle()
    expect(screen.getByRole('alert')).toHaveTextContent('It is wrong.')
    expect(isGitModeInvalid(last() as never)).toBe(true)
    view.unmount()
    renderGitOptions({ onGitModeChange, defaultMode: GitMode.CreateWorktree, branchPrefix: prefix(undefined, 'The Worker refused it.') })
    await settle()
    expect(screen.getByRole('alert')).toHaveTextContent('The Worker refused it.')
    expect(isGitModeInvalid(last() as never)).toBe(false)
  })

  it('reads no working tree and shows no warning when the host has its own ones', async () => {
    vi.mocked(workerGit.getGitWorkingTreeState).mockResolvedValue(workingTreeResponse(true))
    branches(entry('main'))
    renderGitOptions({ defaultMode: GitMode.SwitchBranch, showWarnings: false })
    await settle()
    pickMenuValue('branch-select-menu', 'main')
    expect(workerGit.getGitWorkingTreeState).not.toHaveBeenCalled()
    expect(screen.queryByText(/uncommitted changes|already on this branch/)).toBeNull()
  })

  it('shows a stored worktree by the branch that it has', async () => {
    vi.mocked(workerGit.listGitWorktrees).mockResolvedValue({ worktrees: [{ path: '/fix', branch: 'fix', isMain: false }, { path: '/b', branch: 'b', isMain: false }] } as never)
    const { onGitModeChange, last } = intents()
    renderGitOptions({ onGitModeChange, storedChoice: () => ({ mode: GitMode.UseWorktree, useWorktreePath: '', useWorktreeBranch: 'fix' }) })
    await settle()
    expect(menuTrigger('worktree-select-menu')).toHaveTextContent('fix — /fix')
    expect(isGitModeInvalid(last() as never)).toBe(false)
    pickMenuValue('worktree-select-menu', '/b')
    expect(last()).toEqual({ mode: GitMode.UseWorktree, useWorktreePath: '/b' })
  })
})
