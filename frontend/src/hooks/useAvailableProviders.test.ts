import type { ListAvailableProvidersResponse, RefreshProviderOptionCatalogResponse } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  AgentProvider,
  AvailableAgentProviderSchema,
  AvailableOptionGroupSchema,
  AvailableOptionSchema,
  RefreshProviderOptionCatalogResponseSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { deferred, flush } from '~/test-support/async'
import { availableProvidersResponse } from '~/test-support/workerRpcMocks'

const listAvailableProviders = vi.fn<(workerId: string, req: object, opts: { signal?: AbortSignal }) => Promise<ListAvailableProvidersResponse>>()
const refreshProviderOptionCatalog = vi.fn<(workerId: string, req: { provider: AgentProvider }, opts: { signal?: AbortSignal, waitWhileConnected?: boolean, retryUnavailable?: boolean }) => Promise<RefreshProviderOptionCatalogResponse>>()

vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    listAvailableProviders: (workerId: string, req: object, opts: { signal?: AbortSignal }) =>
      listAvailableProviders(workerId, req, opts),
    refreshProviderOptionCatalog: (
      workerId: string,
      req: { provider: AgentProvider },
      opts: { signal?: AbortSignal, waitWhileConnected?: boolean, retryUnavailable?: boolean },
    ) => refreshProviderOptionCatalog(workerId, req, opts),
  },
}))

const { createAvailableProvidersStore, useAvailableProviders } = await import('./useAvailableProviders')

beforeEach(() => {
  listAvailableProviders.mockReset()
  refreshProviderOptionCatalog.mockReset()
})

describe('useAvailableProviders', () => {
  it('cancels when the last consumer leaves and revalidates when the worker is selected again', async () => {
    const pending = deferred<ListAvailableProvidersResponse>()
    listAvailableProviders
      .mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
      .mockReturnValueOnce(pending.promise)
      .mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CODEX]))
    await createRoot(async (dispose) => {
      try {
        const store = createAvailableProvidersStore()
        const [enabled, setEnabled] = createSignal(true)
        const [menuOpen, setMenuOpen] = createSignal(true)
        const selection = useAvailableProviders(() => 'A', enabled, store)
        useAvailableProviders(() => 'A', menuOpen, store)
        await flush()
        expect(selection.providers()).toEqual([AgentProvider.CLAUDE_CODE])
        expect(listAvailableProviders).toHaveBeenCalledOnce()

        const refresh = selection.refresh()
        const signal = listAvailableProviders.mock.calls[1]?.[2].signal
        setEnabled(false)
        expect(signal?.aborted).toBe(false)
        setMenuOpen(false)
        expect(signal?.aborted).toBe(true)
        expect(selection.loading()).toBe(false)

        setEnabled(true)
        await flush()
        expect(selection.providers()).toEqual([AgentProvider.CODEX])
        pending.resolve(availableProvidersResponse([]))
        await refresh
        expect(selection.providers()).toEqual([AgentProvider.CODEX])
      }
      finally {
        dispose()
      }
    })
  })

  it('shares one scan per worker and keeps out-of-order replies with their worker', async () => {
    const first = deferred<ListAvailableProvidersResponse>()
    const second = deferred<ListAvailableProvidersResponse>()
    listAvailableProviders.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    await createRoot(async (dispose) => {
      try {
        const store = createAvailableProvidersStore()
        const [workerId, setWorkerId] = createSignal('A')
        const dialog = useAvailableProviders(workerId, () => true, store)
        const menu = useAvailableProviders(() => 'A', () => true, store)
        await flush()
        expect(listAvailableProviders).toHaveBeenCalledTimes(1)

        setWorkerId('B')
        const reply = availableProvidersResponse([AgentProvider.CODEX])
        reply.providers[0]!.supportsAdditionalDirs = true
        reply.providers[0]!.checksAdditionalDirsAtStart = true
        second.resolve(reply)
        await flush()
        expect(dialog.providers()).toEqual([AgentProvider.CODEX])
        expect(menu.providers()).toBeUndefined()

        first.resolve(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
        await flush()
        expect(dialog.providers()).toEqual([AgentProvider.CODEX])
        expect(menu.providers()).toEqual([AgentProvider.CLAUDE_CODE])
        expect(dialog.records()?.[0]).toMatchObject({ provider: AgentProvider.CODEX, supportsAdditionalDirs: true, checksAdditionalDirsAtStart: true })

        setWorkerId('A')
        expect(dialog.providers()).toEqual([AgentProvider.CLAUDE_CODE])
        expect(listAvailableProviders).toHaveBeenCalledTimes(2)

        listAvailableProviders.mockRejectedValueOnce(new Error('offline'))
        await dialog.refresh()
        expect(dialog.providers()).toEqual([AgentProvider.CLAUDE_CODE])
        expect(dialog.loading()).toBe(false)
      }
      finally {
        dispose()
      }
    })
  })

  it('does not fetch while there is no worker', async () => {
    await new Promise<void>((done) => {
      createRoot(async (dispose) => {
        const hook = useAvailableProviders(() => '', () => true)
        await flush()
        expect(listAvailableProviders).not.toHaveBeenCalled()
        expect(hook.loading()).toBe(false)
        expect(hook.providers()).toBeUndefined()
        dispose()
        done()
      })
    })
  })

  it('fetches once a worker arrives and populates the list', async () => {
    listAvailableProviders.mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX]))
    await new Promise<void>((done) => {
      createRoot(async (dispose) => {
        const [workerId, setWorkerId] = createSignal('')
        const hook = useAvailableProviders(workerId, () => true)
        setWorkerId('A')
        await flush()
        expect(listAvailableProviders).toHaveBeenCalledTimes(1)
        expect(listAvailableProviders.mock.calls[0]).toEqual([
          'A',
          {},
          {
            signal: expect.any(AbortSignal),
          },
        ])
        expect(hook.providers()).toEqual([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX])
        expect(hook.loading()).toBe(false)
        dispose()
        done()
      })
    })
  })

  // `[]` is an answer ("this Worker has none"); `undefined` is the absence of
  // one. A caller that conflated them would tell the user a reachable Worker
  // had no providers while the scan was still in flight.
  it('reports an empty list as an answer, not as absence', async () => {
    listAvailableProviders.mockResolvedValueOnce(availableProvidersResponse([]))
    await new Promise<void>((done) => {
      createRoot(async (dispose) => {
        const [workerId, setWorkerId] = createSignal('')
        const hook = useAvailableProviders(workerId, () => true)
        setWorkerId('A')
        await flush()
        expect(hook.providers()).toEqual([])
        dispose()
        done()
      })
    })
  })

  it('keeps the result while closed and scans again when the worker is observed', async () => {
    listAvailableProviders
      .mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
      .mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CODEX]))
    await new Promise<void>((done) => {
      createRoot(async (dispose) => {
        const [open, setOpen] = createSignal(true)
        const hook = useAvailableProviders(() => 'A', open)
        await flush()
        expect(listAvailableProviders).toHaveBeenCalledTimes(1)

        setOpen(false)
        await flush()
        expect(hook.providers()).toEqual([AgentProvider.CLAUDE_CODE])
        expect(listAvailableProviders).toHaveBeenCalledTimes(1)

        setOpen(true)
        expect(hook.providers()).toEqual([AgentProvider.CLAUDE_CODE])
        await flush()
        expect(hook.providers()).toEqual([AgentProvider.CODEX])
        expect(listAvailableProviders).toHaveBeenCalledTimes(2)
        dispose()
        done()
      })
    })
  })

  // The defect the workerId/gate split exists to remove. A gate keyed on a
  // property OF the worker closes on the same tick the worker changes, so a
  // source that folded the two together had no transition left to clear on.
  it('hides the previous result when switching to a worker with fetching disabled', async () => {
    listAvailableProviders.mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
    await new Promise<void>((done) => {
      createRoot(async (dispose) => {
        const [workerId, setWorkerId] = createSignal('A')
        const hook = useAvailableProviders(workerId, () => workerId() === 'A')
        await flush()
        expect(hook.providers()).toEqual([AgentProvider.CLAUDE_CODE])

        setWorkerId('B')
        await flush()
        expect(hook.providers()).toBeUndefined()
        expect(listAvailableProviders).toHaveBeenCalledTimes(1)
        dispose()
        done()
      })
    })
  })

  it('fetches on a worker change without showing the previous worker\'s list', async () => {
    const second = deferred<ListAvailableProvidersResponse>()
    listAvailableProviders
      .mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
      .mockImplementationOnce(() => second.promise)
    await new Promise<void>((done) => {
      createRoot(async (dispose) => {
        const [workerId, setWorkerId] = createSignal('')
        const hook = useAvailableProviders(workerId, () => true)
        setWorkerId('A')
        await flush()
        expect(hook.providers()).toEqual([AgentProvider.CLAUDE_CODE])

        // Worker B may not have A's providers, so the stale list must go
        // before the new answer lands -- otherwise the menu offers a provider
        // this machine cannot run.
        setWorkerId('B')
        await flush()
        expect(hook.providers()).toBeUndefined()
        expect(hook.loading()).toBe(true)

        second.resolve(availableProvidersResponse([AgentProvider.CODEX]))
        await flush()
        expect(listAvailableProviders).toHaveBeenCalledTimes(2)
        expect(hook.providers()).toEqual([AgentProvider.CODEX])
        dispose()
        done()
      })
    })
  })

  // The hook takes the workerId as a plain string accessor, so there is no
  // object for a caller to reallocate. What can still re-evaluate is the gate,
  // and a gate that answers the same value must not re-issue the RPC.
  it('re-evaluating the gate to the same value does not refire the fetch', async () => {
    listAvailableProviders.mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
    await new Promise<void>((done) => {
      createRoot(async (dispose) => {
        const [tick, setTick] = createSignal(0)
        useAvailableProviders(() => 'A', () => tick() >= 0)
        await flush()
        expect(listAvailableProviders).toHaveBeenCalledTimes(1)
        setTick(1)
        await flush()
        expect(listAvailableProviders).toHaveBeenCalledTimes(1)
        dispose()
        done()
      })
    })
  })

  it('lets the same worker retry after its first scan fails', async () => {
    listAvailableProviders
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CODEX]))
    await new Promise<void>((done) => {
      createRoot(async (dispose) => {
        const [workerId, setWorkerId] = createSignal('')
        const hook = useAvailableProviders(workerId, () => true)
        setWorkerId('A')
        await flush()
        expect(hook.providers()).toBeUndefined()
        expect(hook.loading()).toBe(false)

        await hook.refresh()
        await flush()
        expect(listAvailableProviders).toHaveBeenCalledTimes(2)
        expect(hook.providers()).toEqual([AgentProvider.CODEX])
        dispose()
        done()
      })
    })
  })

  it('refresh is a no-op while there is no worker', async () => {
    await new Promise<void>((done) => {
      createRoot(async (dispose) => {
        const hook = useAvailableProviders(() => '', () => true)
        await hook.refresh()
        await flush()
        expect(listAvailableProviders).not.toHaveBeenCalled()
        dispose()
        done()
      })
    })
  })

  // `refresh` is the caller's own retry, so a shut gate must not veto it.
  it('refresh fetches even while the gate is shut', async () => {
    listAvailableProviders.mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CODEX]))
    await new Promise<void>((done) => {
      createRoot(async (dispose) => {
        const hook = useAvailableProviders(() => 'A', () => false)
        await flush()
        expect(listAvailableProviders).not.toHaveBeenCalled()

        await hook.refresh()
        await flush()
        expect(hook.providers()).toEqual([AgentProvider.CODEX])
        dispose()
        done()
      })
    })
  })

  it('loading flips true during the in-flight fetch and false on resolve', async () => {
    const d = deferred<ListAvailableProvidersResponse>()
    listAvailableProviders.mockImplementationOnce(() => d.promise)
    await new Promise<void>((done) => {
      createRoot(async (dispose) => {
        const [workerId, setWorkerId] = createSignal('')
        const hook = useAvailableProviders(workerId, () => true)
        setWorkerId('A')
        await flush()
        expect(hook.loading()).toBe(true)
        d.resolve(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
        await flush()
        expect(hook.loading()).toBe(false)
        dispose()
        done()
      })
    })
  })

  it('refreshes one provider catalog in place, deduplicates concurrent calls, and keeps other providers intact', async () => {
    listAvailableProviders.mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX]))
    const pending = deferred<RefreshProviderOptionCatalogResponse>()
    refreshProviderOptionCatalog.mockReturnValueOnce(pending.promise)

    await createRoot(async (dispose) => {
      try {
        const store = createAvailableProvidersStore()
        const hook = useAvailableProviders(() => 'A', () => true, store)
        await flush()
        expect(hook.providers()).toEqual([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX])

        const first = hook.refreshProviderCatalog(AgentProvider.CODEX)
        const duplicate = hook.refreshProviderCatalog(AgentProvider.CODEX)
        expect(refreshProviderOptionCatalog).toHaveBeenCalledTimes(1)
        expect(refreshProviderOptionCatalog).toHaveBeenCalledWith(
          'A',
          { provider: AgentProvider.CODEX },
          expect.objectContaining({ waitWhileConnected: true, retryUnavailable: false }),
        )
        expect(hook.refreshingProvider(AgentProvider.CODEX)).toBe(true)
        expect(hook.refreshingProvider(AgentProvider.CLAUDE_CODE)).toBe(false)

        const refreshedRecord = create(AvailableAgentProviderSchema, {
          provider: AgentProvider.CODEX,
          optionGroups: [
            create(AvailableOptionGroupSchema, {
              id: 'model',
              label: 'Model',
              defaultValue: 'gpt-5.5',
              mutable: true,
              options: [
                create(AvailableOptionSchema, { id: 'gpt-5.5', name: 'GPT-5.5' }),
              ],
            }),
          ],
        })
        pending.resolve(create(RefreshProviderOptionCatalogResponseSchema, { provider: refreshedRecord }))
        await Promise.all([first, duplicate])

        expect(hook.refreshingProvider(AgentProvider.CODEX)).toBe(false)
        expect(hook.providers()).toEqual([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX])
        const updatedCodex = hook.records()?.find(r => r.provider === AgentProvider.CODEX)
        expect(updatedCodex?.optionGroups[0]?.options.map(o => o.id)).toEqual(['gpt-5.5'])
      }
      finally {
        dispose()
      }
    })
  })

  it('clears refreshing state and preserves existing catalog when a provider refresh fails', async () => {
    listAvailableProviders.mockResolvedValueOnce(availableProvidersResponse([AgentProvider.CLAUDE_CODE]))
    refreshProviderOptionCatalog.mockRejectedValueOnce(new Error('auth expired'))

    await createRoot(async (dispose) => {
      try {
        const store = createAvailableProvidersStore()
        const hook = useAvailableProviders(() => 'A', () => true, store)
        await flush()

        await hook.refreshProviderCatalog(AgentProvider.CLAUDE_CODE)
        expect(hook.refreshingProvider(AgentProvider.CLAUDE_CODE)).toBe(false)
        expect(hook.providers()).toEqual([AgentProvider.CLAUDE_CODE])
      }
      finally {
        dispose()
      }
    })
  })

  it('preserves a newer catalog refresh when an older in-flight scan finishes later or fails', async () => {
    const initial = availableProvidersResponse([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX])
    const staleScan = deferred<ListAvailableProvidersResponse>()
    const failingScan = deferred<ListAvailableProvidersResponse>()
    listAvailableProviders
      .mockResolvedValueOnce(initial)
      .mockReturnValueOnce(staleScan.promise)
      .mockReturnValueOnce(failingScan.promise)

    const refreshedRecord = create(AvailableAgentProviderSchema, {
      provider: AgentProvider.CODEX,
      optionGroups: [
        create(AvailableOptionGroupSchema, {
          id: 'model',
          label: 'Model',
          defaultValue: 'gpt-5.6',
          mutable: true,
          options: [
            create(AvailableOptionSchema, { id: 'gpt-5.6', name: 'GPT-5.6' }),
          ],
        }),
      ],
    })
    refreshProviderOptionCatalog.mockResolvedValue(create(RefreshProviderOptionCatalogResponseSchema, { provider: refreshedRecord }))

    await createRoot(async (dispose) => {
      try {
        const store = createAvailableProvidersStore()
        const hook = useAvailableProviders(() => 'A', () => true, store)
        await flush()

        // Start a full scan, then refresh Codex's catalog while that scan is still in flight.
        const slowScan = hook.refresh()
        await hook.refreshProviderCatalog(AgentProvider.CODEX)
        expect(hook.records()?.find(r => r.provider === AgentProvider.CODEX)?.optionGroups[0]?.defaultValue).toBe('gpt-5.6')

        // Stale scan completes with older Codex catalog: overlay keeps the newer Codex record.
        staleScan.resolve(initial)
        await slowScan
        expect(hook.records()?.find(r => r.provider === AgentProvider.CODEX)?.optionGroups[0]?.defaultValue).toBe('gpt-5.6')

        // Start another scan that fails after a fresh catalog refresh: existing records stay intact.
        const badScan = hook.refresh()
        await hook.refreshProviderCatalog(AgentProvider.CODEX)
        failingScan.reject(new Error('temporary glitch'))
        await badScan
        expect(hook.providers()).toEqual([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX])
        expect(hook.records()?.find(r => r.provider === AgentProvider.CODEX)?.optionGroups[0]?.defaultValue).toBe('gpt-5.6')
      }
      finally {
        dispose()
      }
    })
  })

  it('does not collapse an uninitialized provider list into a single-provider array on catalog refresh', async () => {
    listAvailableProviders.mockRejectedValueOnce(new Error('offline'))
    const refreshedRecord = create(AvailableAgentProviderSchema, {
      provider: AgentProvider.CODEX,
      optionGroups: [
        create(AvailableOptionGroupSchema, {
          id: 'model',
          label: 'Model',
          defaultValue: 'gpt-5.6',
          mutable: true,
          options: [
            create(AvailableOptionSchema, { id: 'gpt-5.6', name: 'GPT-5.6' }),
          ],
        }),
      ],
    })
    refreshProviderOptionCatalog.mockResolvedValueOnce(create(RefreshProviderOptionCatalogResponseSchema, { provider: refreshedRecord }))

    await createRoot(async (dispose) => {
      try {
        const store = createAvailableProvidersStore()
        const hook = useAvailableProviders(() => 'A', () => true, store)
        await flush()
        expect(hook.records()).toBeUndefined()

        await hook.refreshProviderCatalog(AgentProvider.CODEX)
        expect(hook.records()).toBeUndefined()
      }
      finally {
        dispose()
      }
    })
  })
})
