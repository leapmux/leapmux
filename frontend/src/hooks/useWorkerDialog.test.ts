import type { GetGitInfoResponse } from '~/generated/proto/leapmux/v1/git_pb'
import { createRoot } from 'solid-js'
import { beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { workerClient } from '~/api/clients'
import { GitMode } from '~/hooks/useGitModeState'
import { settle } from '~/test-support/async'

const getGitInfo = vi.fn<(workerId: string, req: { workerId: string, path: string }) => Promise<GetGitInfoResponse>>()

vi.mock('~/api/clients', () => ({
  workerClient: {
    listWorkers: vi.fn().mockResolvedValue({ workers: [] }),
  },
}))

vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    fetchWorkerInfo: vi.fn(),
    workerInfo: () => null,
    getHomeDir: () => '/home/u',
    getOs: () => 'linux',
  },
}))

vi.mock('~/api/workerRpc', () => ({
  workerGit: {
    getGitInfo: (workerId: string, req: { workerId: string, path: string }) =>
      getGitInfo(workerId, req),
  },
}))

const { useWorkerDialog } = await import('~/hooks/useWorkerDialog')

function gitResp(overrides: Partial<GetGitInfoResponse> = {}): GetGitInfoResponse {
  return {
    $typeName: 'leapmux.v1.GetGitInfoResponse',
    isGitRepo: true,
    isWorktree: false,
    repoRoot: '/repo',
    mainWorktreeRoot: overrides.repoRoot ?? '/repo',
    repoDirName: 'repo',
    isRepoRoot: true,
    isWorktreeRoot: false,
    currentBranch: 'main',
    attachedBranch: overrides.currentBranch ?? 'main',
    originUrl: '',
    ...overrides,
  } as GetGitInfoResponse
}

beforeEach(() => {
  vi.clearAllMocks()
  getGitInfo.mockReset()
  // A default that models the RPC contract, because mockReset leaves none and a
  // bare vi.fn resolves to undefined -- which getGitInfo never does.
  //
  // The generic on the mock is a compile-time claim only, so nothing catches
  // that at the call site: the probe resolved undefined, applySuccess read a
  // field off it, and createGuardedFetch logged "applySuccess threw". That log
  // exists to make a real caller bug visible, so firing it on a fixture gap
  // trains a reader to scroll past the one line that matters -- and it left
  // three cases asserting behaviour under an input production cannot produce.
  //
  // Every probe is covered, not just the first: a test that only spells out one
  // response still probes again whenever the dialog re-runs (a remap switching
  // the path to the canonical repoRoot is exactly that). Cases that care about a
  // specific payload keep overriding with mockResolvedValueOnce.
  getGitInfo.mockResolvedValue(gitResp())
})

describe('useWorkerDialog', () => {
  it('keeps an explicit choice made after the picker opened without a path', async () => {
    getGitInfo.mockResolvedValueOnce(gitResp({ isWorktreeRoot: true, repoRoot: '/main' }))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      let exact = false
      const { worker } = useWorkerDialog({
        worker: {
          singleWorkerId: 'w1',
          get exact() { return exact },
        },
      })
      exact = true
      worker.setWorkingDir('/selected')
      await settle()
      expect(getGitInfo).toHaveBeenCalled()
      expect(worker.workingDir()).toBe('/selected')
    })
  })

  it('threads singleWorkerId through to worker and skips listWorkers', async () => {
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const { worker } = useWorkerDialog({
        worker: { singleWorkerId: 'w-fixed', defaultWorkingDir: '/repo' },
      })
      expect(worker.workerId()).toBe('w-fixed')
      expect(worker.workingDir()).toBe('/repo')
      await settle()
      expect(workerClient.listWorkers).not.toHaveBeenCalled()
    })
  })

  it('shares one error sink across submit failures and listWorkers failures', async () => {
    vi.mocked(workerClient.listWorkers).mockRejectedValueOnce(new Error('fleet listing down'))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const { submit } = useWorkerDialog({
        submit: {
          formatError: () => 'submit failed',
        },
      })
      // Fleet listing fails on mount; the worker context's onError is
      // wired to submit.setError, so the error surfaces in the submit
      // sink.
      await settle()
      expect(submit.error()).toBe('fleet listing down')
      // A separate submit failure overwrites the error via formatError.
      await submit.run(async () => {
        throw new Error('boom')
      })
      expect(submit.error()).toBe('submit failed')
    })
  })

  it('forwards pathInfo.seed so showGitOptions is true before the probe lands', async () => {
    // Probe never resolves — we're proving the seed is enough to render.
    getGitInfo.mockReturnValueOnce(new Promise(() => {}))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const { pathInfo } = useWorkerDialog({
        worker: { singleWorkerId: 'w1', defaultWorkingDir: '/repo' },
        pathInfo: {
          seed: {
            isGitRepo: true,
            isRepoRoot: true,
            repoRoot: '/repo',
            repoDirName: 'repo',
          },
        },
      })
      // Seed values readable before any microtask drains.
      expect(pathInfo.info().isGitRepo).toBe(true)
      expect(pathInfo.info().isRepoRoot).toBe(true)
      expect(pathInfo.showGitOptions()).toBe(true)
      await settle()
      // Probe still in flight, but the seed kept loading at false.
      expect(pathInfo.loading()).toBe(false)
    })
  })

  it('does not seed by default — pathInfo starts empty without pathInfo.seed', async () => {
    getGitInfo.mockReturnValueOnce(new Promise(() => {}))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const { pathInfo } = useWorkerDialog({
        worker: { singleWorkerId: 'w1', defaultWorkingDir: '/repo' },
      })
      expect(pathInfo.info().isGitRepo).toBe(false)
      expect(pathInfo.showGitOptions()).toBe(false)
    })
  })

  it('does not auto-remap a worktree root to the main repo root', async () => {
    getGitInfo.mockResolvedValueOnce(gitResp({
      isGitRepo: true,
      isRepoRoot: false,
      isWorktreeRoot: true,
      repoRoot: '/parent',
      mainWorktreeRoot: '/parent',
      repoDirName: 'parent',
    }))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const { worker, pathInfo } = useWorkerDialog({
        worker: { singleWorkerId: 'w1', defaultWorkingDir: '/wt' },
      })
      await settle()
      expect(worker.workingDir()).toBe('/wt')
      expect(pathInfo.info().isWorktreeRoot).toBe(true)
      expect(pathInfo.info().repoRoot).toBe('/parent')
      expect(pathInfo.showGitOptions()).toBe(true)
    })
  })

  it('exposes worker, gitMode, pathInfo and submit as separate siblings (no flat spread)', async () => {
    // Regression guard for the post-simplify shape. Each sub-hook owns
    // its own surface — flattening them back into a single `state` would
    // re-introduce the "which hook owns this field?" ambiguity the
    // refactor removed.
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const dialog = useWorkerDialog({
        worker: { singleWorkerId: 'w-shape', defaultWorkingDir: '/repo' },
      })
      // Sibling namespaces — every field lives under exactly one.
      expect(typeof dialog.worker.workerId).toBe('function')
      expect(typeof dialog.worker.workingDir).toBe('function')
      expect(typeof dialog.gitMode.gitMode).toBe('function')
      expect(typeof dialog.gitMode.toGitSetup).toBe('function')
      expect(typeof dialog.gitMode.currentIntent).toBe('function')
      expect(typeof dialog.pathInfo.info).toBe('function')
      expect(typeof dialog.submit.run).toBe('function')
      // Git-mode fields are NOT spread onto `worker` anymore.
      expect((dialog.worker as unknown as Record<string, unknown>).gitMode).toBeUndefined()
      expect((dialog.worker as unknown as Record<string, unknown>).toGitSetup).toBeUndefined()
      expect((dialog.worker as unknown as Record<string, unknown>).currentIntent).toBeUndefined()
      await settle()
    })
  })

  it('forwards gitMode.initialIntent to useGitModeState so the initial intent paints on first render', async () => {
    // ChangeBranchDialog opens on SwitchBranch (not the Current default).
    // The initialIntent must thread through useWorkerDialog → useGitModeState
    // so `gitMode.currentIntent()` returns the seeded variant
    // synchronously — without it, GitOptions would briefly show Current
    // before the first emit replaces it.
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const { gitMode } = useWorkerDialog({
        worker: { singleWorkerId: 'w1' },
        gitMode: {
          initialIntent: {
            mode: GitMode.SwitchBranch,
            checkoutBranch: 'release',
            checkoutBranchError: null,
          },
        },
      })
      expect(gitMode.gitMode()).toBe(GitMode.SwitchBranch)
      expect(gitMode.currentIntent()).toEqual({
        mode: GitMode.SwitchBranch,
        checkoutBranch: 'release',
        checkoutBranchError: null,
      })
      // toGitSetup routes through the seeded intent.
      expect(gitMode.toGitSetup()).toEqual({
        mode: { case: 'checkoutBranch', value: 'release' },
      })
      await settle()
    })
  })

  it('omitting gitMode option defaults to GitMode.Current (unseeded behaviour preserved)', async () => {
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const { gitMode } = useWorkerDialog({
        worker: { singleWorkerId: 'w1' },
      })
      expect(gitMode.gitMode()).toBe(GitMode.Current)
      expect(gitMode.currentIntent()).toEqual({ mode: GitMode.Current })
      await settle()
    })
  })

  it('leaves the working dir pinned to the caller-provided worktree path', async () => {
    getGitInfo.mockResolvedValueOnce(gitResp({
      isGitRepo: true,
      isRepoRoot: false,
      isWorktreeRoot: true,
      repoRoot: '/parent',
      repoDirName: 'parent',
    }))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const { worker } = useWorkerDialog({
        worker: { singleWorkerId: 'w1', defaultWorkingDir: '/wt' },
      })
      await settle()
      expect(worker.workingDir()).toBe('/wt')
    })
  })
})
