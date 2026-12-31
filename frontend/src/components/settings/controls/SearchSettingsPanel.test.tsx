import { create } from '@bufbuild/protobuf'
import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import {
  GetSearchIndexStatusResponseSchema,
  ManageSearchIndexResponseSchema,
  SearchDomain,
  SearchIndexAction,
  SearchIndexDomainStatusSchema,
  SearchIndexState,
  SearchIndexStoreStatusSchema,
} from '~/generated/proto/leapmux/v1/search_pb'
import { SearchSettingsPanel } from './SearchSettingsPanel'

describe('SearchSettingsPanel', () => {
  it('displays Worker index status and invokes Save Quotas, Forget, Pause, Rebuild, and Clear Search Data', async () => {
    const docStore = create(SearchIndexStoreStatusSchema, {
      state: SearchIndexState.READY,
      diskBytes: 10n * 1024n * 1024n,
      quotaBytes: 512n * 1024n * 1024n,
      progressPercent: 100,
    })
    const codeStore = create(SearchIndexStoreStatusSchema, {
      state: SearchIndexState.READY,
      diskBytes: 25n * 1024n * 1024n,
      quotaBytes: 1024n * 1024n * 1024n,
      indexedRoots: ['/Users/dev/src/leapmux'],
      progressPercent: 100,
    })
    const initialDomains = [
      create(SearchIndexDomainStatusSchema, { domain: SearchDomain.CHAT, docCount: 1000n }),
      create(SearchIndexDomainStatusSchema, { domain: SearchDomain.ARTIFACT, docCount: 200n }),
      create(SearchIndexDomainStatusSchema, { domain: SearchDomain.CODE, docCount: 500n }),
    ]

    const getStatusFn = vi.fn(async () => create(GetSearchIndexStatusResponseSchema, {
      docStore,
      codeStore,
      domains: initialDomains,
    }))
    const manageIndexFn = vi.fn(async () => create(ManageSearchIndexResponseSchema, {
      docStore,
      codeStore,
      domains: initialDomains,
    }))

    const { getByTestId } = render(() => (
      <SearchSettingsPanel
        workers={[{ id: 'w1', name: 'imac' }]}
        getStatusFn={getStatusFn}
        manageIndexFn={manageIndexFn}
      />
    ))

    await waitFor(() => {
      const card = getByTestId('search-worker-card-w1')
      expect(card).toBeTruthy()
      // DESIGN-9: docStore diskBytes is reported once (10 MB), not doubled across CHAT and ARTIFACT,
      // while docCount sums CHAT (1,000) + ARTIFACT (200) = 1,200.
      expect(card.textContent).toContain('1,200 docs')
      const badge = card.querySelector('.badge.compact')
      expect(badge?.textContent).toBe('Up to date')
      expect(badge?.getAttribute('data-variant')).toBe('success')
    })

    // Save Quotas
    fireEvent.input(getByTestId('search-doc-quota-w1'), { target: { value: '256' } })
    fireEvent.click(getByTestId('search-save-quotas-w1'))
    await waitFor(() => {
      expect(manageIndexFn).toHaveBeenCalledWith('w1', expect.objectContaining({
        action: SearchIndexAction.SET_QUOTAS,
        docQuotaBytes: 256n * 1024n * 1024n,
      }))
    })

    // Forget Root
    fireEvent.click(getByTestId('search-forget-root'))
    await waitFor(() => {
      expect(manageIndexFn).toHaveBeenCalledWith('w1', expect.objectContaining({
        action: SearchIndexAction.FORGET_ROOT,
        rootPath: '/Users/dev/src/leapmux',
      }))
    })

    // Pause Indexing
    fireEvent.click(getByTestId('search-toggle-pause-w1'))
    await waitFor(() => {
      expect(manageIndexFn).toHaveBeenCalledWith('w1', expect.objectContaining({
        action: SearchIndexAction.PAUSE,
      }))
    })

    // Rebuild Index
    fireEvent.click(getByTestId('search-rebuild-w1'))
    await waitFor(() => {
      expect(manageIndexFn).toHaveBeenCalledWith('w1', expect.objectContaining({
        action: SearchIndexAction.REBUILD,
      }))
    })

    // Clear Search Data confirmation dialog: cancel does not invoke CLEAR.
    fireEvent.click(getByTestId('search-clear-w1'))
    const cancelBtn = document.querySelector('dialog[open] button.outline') as HTMLButtonElement | null
    expect(cancelBtn).toBeTruthy()
    fireEvent.click(cancelBtn!)
    expect(manageIndexFn).not.toHaveBeenCalledWith('w1', expect.objectContaining({
      action: SearchIndexAction.CLEAR,
    }))

    // Confirming invokes CLEAR.
    fireEvent.click(getByTestId('search-clear-w1'))
    fireEvent.click(getByTestId('search-clear-confirm'))
    await waitFor(() => {
      expect(manageIndexFn).toHaveBeenCalledWith('w1', expect.objectContaining({
        action: SearchIndexAction.CLEAR,
      }))
    })
  })

  it('surfaces Worker status errors without crashing', async () => {
    const getStatusFn = vi.fn(async () => {
      throw new Error('worker unreachable')
    })
    const manageIndexFn = vi.fn(async () => create(ManageSearchIndexResponseSchema, { domains: [] }))

    const { getByTestId } = render(() => (
      <SearchSettingsPanel
        workers={[{ id: 'w-err', name: 'offline-box' }]}
        getStatusFn={getStatusFn}
        manageIndexFn={manageIndexFn}
      />
    ))

    await waitFor(() => {
      const card = getByTestId('search-worker-card-w-err')
      expect(card.textContent).toContain('worker unreachable')
      const badge = card.querySelector('.badge.compact')
      expect(badge?.textContent).toBe('Unavailable')
      expect(badge?.getAttribute('data-variant')).toBe('danger')
    })
    expect(manageIndexFn).not.toHaveBeenCalled()
  })

  it('shows INDEXING progress percentage and PAUSED state with Resume Indexing action', async () => {
    const indexingStore = create(SearchIndexStoreStatusSchema, {
      state: SearchIndexState.INDEXING,
      diskBytes: 4n * 1024n * 1024n,
      progressPercent: 45,
    })
    const pausedStore = create(SearchIndexStoreStatusSchema, {
      state: SearchIndexState.PAUSED,
      paused: true,
      diskBytes: 4n * 1024n * 1024n,
      progressPercent: 100,
    })
    const chatDomains = [create(SearchIndexDomainStatusSchema, { domain: SearchDomain.CHAT, docCount: 300n })]

    const getStatusFn = vi.fn(async (workerId: string) => create(GetSearchIndexStatusResponseSchema, {
      docStore: workerId === 'w-indexing' ? indexingStore : pausedStore,
      domains: chatDomains,
    }))
    const manageIndexFn = vi.fn(async () => create(ManageSearchIndexResponseSchema, {
      docStore: create(SearchIndexStoreStatusSchema, {
        state: SearchIndexState.READY,
        paused: false,
        diskBytes: 4n * 1024n * 1024n,
        progressPercent: 100,
      }),
      domains: chatDomains,
    }))

    const { getByTestId } = render(() => (
      <SearchSettingsPanel
        workers={[
          { id: 'w-indexing', name: 'builder' },
          { id: 'w-paused', name: 'laptop' },
        ]}
        getStatusFn={getStatusFn}
        manageIndexFn={manageIndexFn}
      />
    ))

    await waitFor(() => {
      const indexingCard = getByTestId('search-worker-card-w-indexing')
      expect(indexingCard.textContent).toContain('Indexing (45%)')
      expect(indexingCard.querySelector('.badge.compact')?.getAttribute('data-variant')).toBe('secondary')
      const pausedCard = getByTestId('search-worker-card-w-paused')
      expect(pausedCard.textContent).toContain('Paused')
      expect(pausedCard.querySelector('.badge.compact')?.getAttribute('data-variant')).toBe('warning')
    })

    const resumeBtn = getByTestId('search-toggle-pause-w-paused')
    expect(resumeBtn.textContent).toBe('Resume Indexing')
    fireEvent.click(resumeBtn)
    await waitFor(() => {
      expect(manageIndexFn).toHaveBeenCalledWith('w-paused', expect.objectContaining({
        action: SearchIndexAction.RESUME,
      }))
    })
    await waitFor(() => {
      expect(getByTestId('search-toggle-pause-w-paused').textContent).toBe('Pause Indexing')
    })
  })

  it('rejects invalid quota inputs without calling SET_QUOTAS and surfaces inline validation feedback', async () => {
    const docStore = create(SearchIndexStoreStatusSchema, {
      state: SearchIndexState.READY,
      quotaBytes: 512n * 1024n * 1024n,
      progressPercent: 100,
    })
    const codeStore = create(SearchIndexStoreStatusSchema, {
      state: SearchIndexState.READY,
      quotaBytes: 1024n * 1024n * 1024n,
      progressPercent: 100,
    })
    const domains = [create(SearchIndexDomainStatusSchema, { domain: SearchDomain.CHAT })]
    const getStatusFn = vi.fn(async () => create(GetSearchIndexStatusResponseSchema, { docStore, codeStore, domains }))
    const manageIndexFn = vi.fn(async () => create(ManageSearchIndexResponseSchema, { docStore, codeStore, domains }))

    const { getByTestId } = render(() => (
      <SearchSettingsPanel
        workers={[{ id: 'w1', name: 'imac' }]}
        getStatusFn={getStatusFn}
        manageIndexFn={manageIndexFn}
      />
    ))

    await waitFor(() => {
      expect(getByTestId('search-doc-quota-w1')).toBeTruthy()
    })

    const docInput = getByTestId('search-doc-quota-w1')
    const codeInput = getByTestId('search-code-quota-w1')
    const saveBtn = getByTestId('search-save-quotas-w1')

    for (const badDoc of ['0', '-10', '20.5', 'abc', '15']) {
      fireEvent.input(docInput, { target: { value: badDoc } })
      fireEvent.input(codeInput, { target: { value: '1024' } })
      fireEvent.click(saveBtn)
      expect(manageIndexFn).not.toHaveBeenCalled()
      expect(getByTestId('search-action-error-w1').textContent).toContain('16')
    }

    fireEvent.input(docInput, { target: { value: '256' } })
    fireEvent.input(codeInput, { target: { value: '24.5' } })
    fireEvent.click(saveBtn)
    expect(manageIndexFn).not.toHaveBeenCalled()
    expect(getByTestId('search-action-error-w1').textContent).toContain('32')
  })

  it('catches ManageSearchIndex RPC errors and shows an inline error banner without hiding the card', async () => {
    const docStore = create(SearchIndexStoreStatusSchema, {
      state: SearchIndexState.READY,
      diskBytes: 2n * 1024n * 1024n,
      progressPercent: 100,
    })
    const domains = [create(SearchIndexDomainStatusSchema, { domain: SearchDomain.CHAT, docCount: 100n })]
    const getStatusFn = vi.fn(async () => create(GetSearchIndexStatusResponseSchema, { docStore, domains }))
    const manageIndexFn = vi.fn(async () => {
      throw new Error('permission denied on Worker')
    })

    const { getByTestId } = render(() => (
      <SearchSettingsPanel
        workers={[{ id: 'w1', name: 'imac' }]}
        getStatusFn={getStatusFn}
        manageIndexFn={manageIndexFn}
      />
    ))

    await waitFor(() => {
      expect(getByTestId('search-rebuild-w1')).toBeTruthy()
    })

    fireEvent.click(getByTestId('search-rebuild-w1'))
    await waitFor(() => {
      expect(getByTestId('search-action-error-w1').textContent).toContain('permission denied on Worker')
    })
    // Card controls remain visible and usable after an action failure.
    expect(getByTestId('search-rebuild-w1')).toBeTruthy()
    expect(getByTestId('search-worker-card-w1').textContent).toContain('Up to date')
  })

  it('tracks busy state independently per Worker so actions on one Worker do not block another (HANDOFF-50)', async () => {
    const docStore = create(SearchIndexStoreStatusSchema, {
      state: SearchIndexState.READY,
      diskBytes: 1024n * 1024n,
      progressPercent: 100,
    })
    const domains = [create(SearchIndexDomainStatusSchema, { domain: SearchDomain.CHAT, docCount: 50n })]
    let resolveW1!: (val: ReturnType<typeof create<typeof ManageSearchIndexResponseSchema>>) => void
    const w1Pending = new Promise<ReturnType<typeof create<typeof ManageSearchIndexResponseSchema>>>((resolve) => {
      resolveW1 = resolve
    })
    const getStatusFn = vi.fn(async () => create(GetSearchIndexStatusResponseSchema, { docStore, domains }))
    const manageIndexFn = vi.fn(async (workerId: string) => {
      if (workerId === 'w1')
        return await w1Pending
      return create(ManageSearchIndexResponseSchema, { docStore, domains })
    })

    const { getByTestId } = render(() => (
      <SearchSettingsPanel
        workers={[
          { id: 'w1', name: 'mac-mini' },
          { id: 'w2', name: 'linux-box' },
        ]}
        getStatusFn={getStatusFn}
        manageIndexFn={manageIndexFn}
      />
    ))

    await waitFor(() => {
      expect(getByTestId('search-rebuild-w1')).toBeTruthy()
      expect(getByTestId('search-toggle-pause-w2')).toBeTruthy()
    })

    // Start slow rebuild on w1; w2 remains clickable while w1 is busy.
    fireEvent.click(getByTestId('search-rebuild-w1'))
    await waitFor(() => {
      expect((getByTestId('search-rebuild-w1') as HTMLButtonElement).disabled).toBe(true)
    })
    expect((getByTestId('search-toggle-pause-w2') as HTMLButtonElement).disabled).toBe(false)

    fireEvent.click(getByTestId('search-toggle-pause-w2'))
    await waitFor(() => {
      expect(manageIndexFn).toHaveBeenCalledWith('w2', expect.objectContaining({
        action: SearchIndexAction.PAUSE,
      }))
    })

    resolveW1(create(ManageSearchIndexResponseSchema, { docStore, domains }))
    await waitFor(() => {
      expect((getByTestId('search-rebuild-w1') as HTMLButtonElement).disabled).toBe(false)
    })
  })
})
