import type { GetGitInfoResponse } from '~/generated/proto/leapmux/v1/git_pb'
import { createEffect, createRoot, createSignal, getOwner, runWithOwner } from 'solid-js'
import { beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { deferred, flush } from '~/test-support/async'

const getGitInfo = vi.fn<(workerId: string, req: { workerId: string, path: string }) => Promise<GetGitInfoResponse>>()

vi.mock('~/api/workerRpc', () => ({
  workerGit: {
    getGitInfo: (workerId: string, req: { workerId: string, path: string }) =>
      getGitInfo(workerId, req),
  },
}))

const { useGitPathInfo } = await import('./useGitPathInfo')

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
  getGitInfo.mockReset()
})

describe('useGitPathInfo', () => {
  it('does not probe when workerId or path is empty', async () => {
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const [workerId] = createSignal('')
      const [path] = createSignal('/repo')
      const info = useGitPathInfo(workerId, path)
      await flush()
      expect(getGitInfo).not.toHaveBeenCalled()
      expect(info.loading()).toBe(false)
      expect(info.info().isGitRepo).toBe(false)
      expect(info.showGitOptions()).toBe(false)
    })
  })

  it('populates every identity signal from the probe response', async () => {
    getGitInfo.mockResolvedValueOnce(gitResp({
      isGitRepo: true,
      isRepoRoot: true,
      isWorktreeRoot: false,
      repoRoot: '/repo',
      repoDirName: 'repo',
      currentBranch: 'feature-x',
    }))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const [workerId, setWorkerId] = createSignal('')
      const [path] = createSignal('/repo')
      const info = useGitPathInfo(workerId, path)
      setWorkerId('A')
      await flush()
      expect(getGitInfo).toHaveBeenCalledTimes(1)
      expect(getGitInfo.mock.calls[0]).toEqual([
        'A',
        { path: '/repo' },
      ])
      expect(info.info().isGitRepo).toBe(true)
      expect(info.info().isRepoRoot).toBe(true)
      expect(info.info().isWorktreeRoot).toBe(false)
      expect(info.info().repoRoot).toBe('/repo')
      expect(info.info().repoDirName).toBe('repo')
      expect(info.info().currentBranch).toBe('feature-x')
      expect(info.showGitOptions()).toBe(true)
      expect(info.loading()).toBe(false)
    })
  })

  it('makes showGitOptions track isGitRepo && (isRepoRoot || isWorktreeRoot)', async () => {
    getGitInfo.mockResolvedValueOnce(gitResp({
      isGitRepo: true,
      isRepoRoot: false,
      isWorktreeRoot: false,
    }))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const [workerId, setWorkerId] = createSignal('')
      const [path] = createSignal('/repo/subdir')
      const info = useGitPathInfo(workerId, path)
      setWorkerId('A')
      await flush()
      // Inside a repo but not at the root -- GitOptions hides itself,
      // since it can't safely treat the path as a repo to mutate.
      expect(info.info().isGitRepo).toBe(true)
      expect(info.showGitOptions()).toBe(false)
    })
  })

  it('reports showGitOptions as true at a worktree root', async () => {
    getGitInfo.mockResolvedValueOnce(gitResp({
      isGitRepo: true,
      isRepoRoot: false,
      isWorktreeRoot: true,
    }))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const [workerId, setWorkerId] = createSignal('')
      const [path] = createSignal('/repo/wt')
      const info = useGitPathInfo(workerId, path)
      setWorkerId('A')
      await flush()
      expect(info.showGitOptions()).toBe(true)
    })
  })

  it('loading flips true during the probe and back to false on resolve', async () => {
    const d = deferred<GetGitInfoResponse>()
    getGitInfo.mockImplementationOnce(() => d.promise)
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const [workerId, setWorkerId] = createSignal('')
      const [path] = createSignal('/repo')
      const info = useGitPathInfo(workerId, path)
      setWorkerId('A')
      await flush()
      expect(info.loading()).toBe(true)
      d.resolve(gitResp())
      await flush()
      expect(info.loading()).toBe(false)
    })
  })

  it('re-probes when path changes (e.g. remap to repo root) without flashing showGitOptions off', async () => {
    getGitInfo
      .mockResolvedValueOnce(gitResp({ isWorktreeRoot: true, isRepoRoot: false, repoRoot: '/repo' }))
      .mockResolvedValueOnce(gitResp({ isWorktreeRoot: false, isRepoRoot: true, repoRoot: '/repo' }))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const [workerId, setWorkerId] = createSignal('')
      const [path, setPath] = createSignal('/repo/wt')
      const info = useGitPathInfo(workerId, path)
      setWorkerId('A')
      await flush()
      expect(info.showGitOptions()).toBe(true)
      expect(info.info().isWorktreeRoot).toBe(true)

      // Caller remaps to the repo root. The hook intentionally
      // skips setLoading(true) when showGitOptions is already
      // true, so consumers don't see the GitOptions panel flicker
      // out during the re-probe.
      setPath('/repo')
      await flush()
      expect(getGitInfo).toHaveBeenCalledTimes(2)
      expect(info.info().isWorktreeRoot).toBe(false)
      expect(info.info().isRepoRoot).toBe(true)
      expect(info.showGitOptions()).toBe(true)
    })
  })

  it('resets identity to falsy values when workerId becomes empty after a successful probe', async () => {
    getGitInfo.mockResolvedValueOnce(gitResp({ isRepoRoot: true }))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const [workerId, setWorkerId] = createSignal('')
      const [path] = createSignal('/repo')
      const info = useGitPathInfo(workerId, path)
      setWorkerId('A')
      await flush()
      expect(info.info().isGitRepo).toBe(true)

      // Worker disconnects / dialog reuses the hook for a new flow.
      setWorkerId('')
      await flush()
      expect(info.info().isGitRepo).toBe(false)
      expect(info.info().repoRoot).toBe('')
      expect(info.info().currentBranch).toBe('')
      expect(info.showGitOptions()).toBe(false)
    })
  })

  it('on RPC failure: logs but does not throw, and clears identity', async () => {
    getGitInfo.mockResolvedValueOnce(gitResp({ isGitRepo: true, isRepoRoot: true }))
    getGitInfo.mockRejectedValueOnce(new Error('boom'))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const [workerId, setWorkerId] = createSignal('')
      const [path, setPath] = createSignal('/repo')
      const info = useGitPathInfo(workerId, path)
      setWorkerId('A')
      await flush()
      expect(info.info().isGitRepo).toBe(true)

      // Re-trigger via path change — the production-only refresh
      // pathway (the hook never exposed a manual refresh API).
      setPath('/repo-2')
      await flush()
      expect(info.info().isGitRepo).toBe(false)
      expect(info.loading()).toBe(false)
    })
  })

  it('publishes worktree root metadata without altering the queried path', async () => {
    getGitInfo.mockResolvedValueOnce(gitResp({
      isRepoRoot: false,
      isWorktreeRoot: true,
      repoRoot: '/repo',
      mainWorktreeRoot: '/repo',
      currentBranch: 'feature',
    }))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const [workerId] = createSignal('A')
      const [path] = createSignal('/wt')
      const info = useGitPathInfo(workerId, path)
      await flush()
      expect(getGitInfo).toHaveBeenCalledTimes(1)
      expect(path()).toBe('/wt')
      expect(info.info().isWorktreeRoot).toBe(true)
      expect(info.info().repoRoot).toBe('/repo')
      expect(info.info().currentBranch).toBe('feature')
      expect(info.showGitOptions()).toBe(true)
    })
  })

  it('discards a worktree probe that resolves after the owner is disposed', async () => {
    const probe = deferred<GetGitInfoResponse>()
    getGitInfo.mockReturnValueOnce(probe.promise)
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const info = useGitPathInfo(() => 'A', () => '/wt')
      await flush()
      expect(getGitInfo).toHaveBeenCalledTimes(1)
      dispose()
      probe.resolve(gitResp({
        isRepoRoot: false,
        isWorktreeRoot: true,
        repoRoot: '/repo',
        currentBranch: 'stale',
      }))
      await flush()
      expect(info.info().currentBranch).toBe('')
    })
  })

  it('identical-payload re-probe does not refire downstream accessors (change-detection guard)', async () => {
    // The applySuccess guard skips setInfo when every field equals the
    // previous record. Without it, a re-probe (e.g. path-toggle) that
    // lands on the same payload would replace the signal value by
    // identity and refire every dependent createEffect — wasted
    // renders for parent dialogs whose layouts depend on the accessor.
    const sameResp = gitResp({
      isWorktreeRoot: false,
      isRepoRoot: true,
      repoRoot: '/repo',
      currentBranch: 'main',
    })
    getGitInfo
      .mockResolvedValueOnce(sameResp)
      .mockResolvedValueOnce(sameResp)
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const owner = getOwner()
      const [workerId] = createSignal('A')
      const [path, setPath] = createSignal('/repo')
      const info = useGitPathInfo(workerId, path)
      await flush()

      let observed = 0
      runWithOwner(owner, () => createEffect(() => {
        void info.info().currentBranch
        observed++
      }))
      // First effect-run is the initial subscription; baseline.
      expect(observed).toBe(1)

      // Re-probe by changing the path the production reactive
      // pathway uses to retrigger.
      setPath('/repo-2')
      await flush()
      // Second probe returned an identical payload — the guard skips
      // setInfo, so the effect must NOT re-run.
      expect(observed).toBe(1)
    })
  })

  it('changed-payload re-probe DOES refire downstream accessors (guard is not over-eager)', async () => {
    // Companion to the no-op test: when any field differs, setInfo
    // still runs and downstream effects see the new value. Catches
    // a regression where the equality check is too loose.
    getGitInfo
      .mockResolvedValueOnce(gitResp({ isRepoRoot: true, repoRoot: '/repo', currentBranch: 'main' }))
      .mockResolvedValueOnce(gitResp({ isRepoRoot: true, repoRoot: '/repo', currentBranch: 'feature' }))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const owner = getOwner()
      const [workerId] = createSignal('A')
      const [path, setPath] = createSignal('/repo')
      const info = useGitPathInfo(workerId, path)
      await flush()

      const seen: string[] = []
      runWithOwner(owner, () => createEffect(() => {
        seen.push(info.info().currentBranch)
      }))
      expect(seen).toEqual(['main'])

      setPath('/repo-2')
      await flush()
      expect(seen).toEqual(['main', 'feature'])
    })
  })

  it('error-path setInfo is guarded against no-op writes when info() is already EMPTY_INFO', async () => {
    // Regression guard for the onError change-detection: when a probe
    // rejects while info() already equals EMPTY_INFO, setInfo(EMPTY_INFO)
    // must NOT fire (the replace-by-identity would re-notify every
    // downstream consumer for a value that didn't change). The first
    // failure clears info() to EMPTY_INFO and lets the effect baseline;
    // the second consecutive failure must leave the subscriber's count
    // untouched.
    getGitInfo
      .mockRejectedValueOnce(new Error('probe-1 failed'))
      .mockRejectedValueOnce(new Error('probe-2 failed'))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const owner = getOwner()
      const [workerId] = createSignal('A')
      const [path, setPath] = createSignal('/repo')
      const info = useGitPathInfo(workerId, path)
      await flush()
      // After the first failure, info() is EMPTY_INFO.
      expect(info.info().isGitRepo).toBe(false)

      let observed = 0
      runWithOwner(owner, () => createEffect(() => {
        void info.info().currentBranch
        observed++
      }))
      expect(observed).toBe(1)

      // Trigger another probe — also rejects, also lands on
      // EMPTY_INFO. With the guard, downstream effects do NOT re-run.
      setPath('/repo-2')
      await flush()
      expect(observed).toBe(1)
    })
  })

  it('discards stale responses when a newer probe is started before the previous resolves', async () => {
    const slow = deferred<GetGitInfoResponse>()
    const fast = deferred<GetGitInfoResponse>()
    getGitInfo.mockImplementationOnce(() => slow.promise)
    getGitInfo.mockImplementationOnce(() => fast.promise)
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const [workerId, setWorkerId] = createSignal('')
      const [path, setPath] = createSignal('/repo')
      const info = useGitPathInfo(workerId, path)
      setWorkerId('A')
      await flush()
      // First probe in flight for /repo.
      setPath('/other')
      await flush()
      // Second probe in flight for /other. Resolve the SECOND first
      // (fast path returns first), then the stale slow one.
      fast.resolve(gitResp({ currentBranch: 'other-branch' }))
      await flush()
      expect(info.info().currentBranch).toBe('other-branch')
      slow.resolve(gitResp({ currentBranch: 'stale-branch' }))
      await flush()
      // The stale response must NOT overwrite the fresh one.
      expect(info.info().currentBranch).toBe('other-branch')
    })
  })

  describe('seed option', () => {
    it('pre-fills the snapshot so showGitOptions() returns true before the probe lands', async () => {
      const pending = deferred<GetGitInfoResponse>()
      getGitInfo.mockReturnValueOnce(pending.promise)
      await createRoot(async (dispose) => {
        onTestFinished(dispose)
        const [workerId] = createSignal('A')
        const [path] = createSignal('/repo')
        const info = useGitPathInfo(workerId, path, {
          seed: {
            isGitRepo: true,
            isRepoRoot: true,
            repoRoot: '/repo',
            repoDirName: 'repo',
          },
        })
        // No flushing yet: every read must work off the seed.
        expect(info.info().isGitRepo).toBe(true)
        expect(info.info().isRepoRoot).toBe(true)
        expect(info.info().repoRoot).toBe('/repo')
        expect(info.info().repoDirName).toBe('repo')
        expect(info.showGitOptions()).toBe(true)
        // The probe is in flight but loading must stay false because
        // showGitOptions is already true (skipLoadingFlash kicks in).
        await flush()
        expect(info.loading()).toBe(false)
        pending.resolve(gitResp({ currentBranch: 'main' }))
        await flush()
        // The probe lands and fills in the volatile fields.
        expect(info.info().currentBranch).toBe('main')
      })
    })

    it('lets the probe correct seeded fields that turned out to be wrong', async () => {
      // Caller guesses isRepoRoot=true but the probe reveals a worktree.
      getGitInfo.mockResolvedValueOnce(gitResp({
        isGitRepo: true,
        isRepoRoot: false,
        isWorktreeRoot: true,
        repoRoot: '/parent',
        repoDirName: 'parent',
        currentBranch: 'feature',
      }))
      await createRoot(async (dispose) => {
        onTestFinished(dispose)
        const [workerId] = createSignal('A')
        const [path] = createSignal('/wt')
        const info = useGitPathInfo(workerId, path, {
          seed: {
            isGitRepo: true,
            isRepoRoot: true,
            repoRoot: '/wt',
            repoDirName: 'wt',
          },
        })
        await flush()
        // Probe corrects the seed.
        expect(info.info().isRepoRoot).toBe(false)
        expect(info.info().isWorktreeRoot).toBe(true)
        expect(info.info().repoRoot).toBe('/parent')
        expect(info.info().repoDirName).toBe('parent')
      })
    })

    it('keeps showGitOptions stable across probe-driven info() updates that do not flip the boolean', async () => {
      // Regression guard: showGitOptions is a createMemo so downstream
      // `on()` consumers (e.g. GitOptions' listGitBranches effect)
      // don't refire on every info() update. Without the memo, a seed
      // + probe-lands with same showGitOptions=true would refire
      // tracking consumers and cause duplicate downstream RPCs.
      getGitInfo.mockResolvedValueOnce(gitResp({
        isGitRepo: true,
        isRepoRoot: true,
        currentBranch: 'feature', // volatile field changes vs. seed
      }))
      await createRoot(async (dispose) => {
        onTestFinished(dispose)
        const [workerId] = createSignal('A')
        const [path] = createSignal('/repo')
        const info = useGitPathInfo(workerId, path, {
          seed: {
            isGitRepo: true,
            isRepoRoot: true,
            repoRoot: '/repo',
            repoDirName: 'repo',
          },
        })
        const observed: boolean[] = []
        createEffect(() => {
          observed.push(info.showGitOptions())
        })
        // Initial subscription captures the seed value.
        await flush()
        // Probe lands; volatile fields change but showGitOptions
        // stays true, so the effect must NOT refire.
        await flush()
        expect(observed).toEqual([true])
      })
    })

    it('flips showGitOptions and refires consumers when the probe corrects isRepoRoot=true to a non-repo', async () => {
      // Symmetry check: when showGitOptions actually changes, the memo
      // does fire downstream effects.
      getGitInfo.mockResolvedValueOnce(gitResp({
        isGitRepo: false,
        isRepoRoot: false,
        isWorktreeRoot: false,
      }))
      await createRoot(async (dispose) => {
        onTestFinished(dispose)
        const [workerId] = createSignal('A')
        const [path] = createSignal('/not-a-repo')
        const info = useGitPathInfo(workerId, path, {
          seed: {
            isGitRepo: true,
            isRepoRoot: true,
            repoRoot: '/not-a-repo',
            repoDirName: 'not-a-repo',
          },
        })
        const observed: boolean[] = []
        createEffect(() => {
          observed.push(info.showGitOptions())
        })
        await flush()
        await flush()
        expect(observed).toEqual([true, false])
      })
    })

    it('skips the empty-branch setInfo when a seed is structurally equal to EMPTY_INFO', async () => {
      // Regression guard: the empty-wid/path branch used to compare info()
      // to EMPTY_INFO by reference, so a seed object that happened to
      // match EMPTY_INFO field-for-field still tripped a setInfo(EMPTY_INFO)
      // and re-emitted every downstream accessor for no value. The
      // shallow-equal check suppresses the redundant write.
      await createRoot(async (dispose) => {
        onTestFinished(dispose)
        const [workerId] = createSignal('')
        const [path] = createSignal('/repo')
        const info = useGitPathInfo(workerId, path, {
          seed: { isGitRepo: false },
        })
        const observed: boolean[] = []
        createEffect(() => {
          observed.push(info.info().isGitRepo)
        })
        await flush()
        // Mount-time subscription captures the seed value once.
        // The empty-wid branch must not refire it.
        expect(observed).toEqual([false])
        expect(getGitInfo).not.toHaveBeenCalled()
      })
    })

    it('keeps the seed while the worker id has not arrived yet', async () => {
      // A pre-filled dialog mounts with `workerId() === ''`:
      // `createWorkerDialogContext` resolves the id from `listWorkers`, and it
      // must stay empty until then so submit cannot arm against a worker that
      // is not online. This branch runs in that window, and discarding the
      // seed there left showGitOptions() false -- so `skipLoadingFlash` did
      // not fire and the dialog painted the spinner it was seeded to avoid.
      await createRoot(async (dispose) => {
        onTestFinished(dispose)
        const [workerId] = createSignal('')
        const [path] = createSignal('/repo')
        const info = useGitPathInfo(workerId, path, {
          seed: { isGitRepo: true, isRepoRoot: true, currentBranch: 'main' },
        })
        await flush()
        expect(getGitInfo).not.toHaveBeenCalled()
        expect(info.showGitOptions()).toBe(true)
        expect(info.info().currentBranch).toBe('main')
      })
    })

    it('shows no spinner when the worker id lands on a seeded snapshot', async () => {
      // `skipLoadingFlash` reads showGitOptions(), so keeping the seed is what
      // makes the probe silent. This is the user-visible half of the test
      // above.
      const probe = deferred<GetGitInfoResponse>()
      getGitInfo.mockReturnValueOnce(probe.promise)
      await createRoot(async (dispose) => {
        onTestFinished(dispose)
        const [workerId, setWorkerId] = createSignal('')
        const [path] = createSignal('/repo')
        const info = useGitPathInfo(workerId, path, {
          seed: { isGitRepo: true, isRepoRoot: true, currentBranch: 'main' },
        })
        await flush()
        setWorkerId('A')
        await flush()
        expect(getGitInfo).toHaveBeenCalledTimes(1)
        expect(info.loading()).toBe(false)
        expect(info.showGitOptions()).toBe(true)
        probe.resolve(gitResp({ currentBranch: 'feature-x' }))
        await flush()
        expect(info.info().currentBranch).toBe('feature-x')
      })
    })

    it('drops the seed once a probe answered and the worker id is cleared', async () => {
      // The other half of the rule: after a real answer the seed is
      // superseded, so clearing the worker must clear the snapshot rather than
      // resurrecting the repository the dialog no longer targets.
      getGitInfo.mockResolvedValueOnce(gitResp({ currentBranch: 'feature-x' }))
      await createRoot(async (dispose) => {
        onTestFinished(dispose)
        const [workerId, setWorkerId] = createSignal('')
        const [path] = createSignal('/repo')
        const info = useGitPathInfo(workerId, path, {
          seed: { isGitRepo: true, isRepoRoot: true, currentBranch: 'main' },
        })
        setWorkerId('A')
        await flush()
        expect(info.info().currentBranch).toBe('feature-x')

        setWorkerId('')
        await flush()
        expect(info.info().isGitRepo).toBe(false)
        expect(info.info().currentBranch).toBe('')
        expect(info.showGitOptions()).toBe(false)
      })
    })

    it('drops the seed once a probe FAILED and the worker id is cleared', async () => {
      getGitInfo.mockRejectedValueOnce(new Error('boom'))
      await createRoot(async (dispose) => {
        onTestFinished(dispose)
        const [workerId, setWorkerId] = createSignal('')
        const [path] = createSignal('/repo')
        const info = useGitPathInfo(workerId, path, {
          seed: { isGitRepo: true, isRepoRoot: true, currentBranch: 'main' },
        })
        setWorkerId('A')
        await flush()
        expect(info.showGitOptions()).toBe(false)

        setWorkerId('')
        await flush()
        expect(info.info().isGitRepo).toBe(false)
      })
    })
  })
})

describe('useGitPathInfo attached branch identity', () => {
  it('keeps a bare-backed checkout selected and publishes its branch identity', async () => {
    getGitInfo.mockResolvedValueOnce(gitResp({
      isWorktreeRoot: true,
      isRepoRoot: false,
      repoRoot: '/repo.git',
      mainWorktreeRoot: '',
      currentBranch: 'feature',
      attachedBranch: 'feature',
    }))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const result = useGitPathInfo(() => 'worker', () => '/checkout')
      await flush()
      expect(result.info().repoRoot).toBe('/repo.git')
      expect(result.info().attachedBranch).toBe('feature')
      expect(result.showGitOptions()).toBe(true)
    })
  })

  it('keeps a display seed separate from authoritative attachment', async () => {
    const response = deferred<GetGitInfoResponse>()
    getGitInfo.mockReturnValueOnce(response.promise)
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const result = useGitPathInfo(() => 'worker', () => '/checkout', {
        seed: { currentBranch: 'a1b2c3d' },
      })
      expect(result.info().attachedBranch).toBe('')
      response.resolve(gitResp({ currentBranch: 'a1b2c3d', attachedBranch: '' }))
      await flush()
      expect(result.info().currentBranch).toBe('a1b2c3d')
      expect(result.info().attachedBranch).toBe('')
    })
  })

  it('re-probes the current worker and path when refresh is called', async () => {
    getGitInfo
      .mockResolvedValueOnce(gitResp({
        isGitRepo: false,
        isRepoRoot: false,
        repoRoot: '',
        currentBranch: '',
        attachedBranch: '',
      }))
      .mockResolvedValueOnce(gitResp({
        isGitRepo: true,
        isRepoRoot: true,
        repoRoot: '/repo',
        currentBranch: 'main',
        attachedBranch: 'main',
      }))
    await createRoot(async (dispose) => {
      onTestFinished(dispose)
      const result = useGitPathInfo(() => 'worker', () => '/repo')
      await flush()
      expect(result.showGitOptions()).toBe(false)

      await result.refresh()
      expect(getGitInfo).toHaveBeenCalledTimes(2)
      expect(result.showGitOptions()).toBe(true)
      expect(result.info().currentBranch).toBe('main')
    })
  })
})
