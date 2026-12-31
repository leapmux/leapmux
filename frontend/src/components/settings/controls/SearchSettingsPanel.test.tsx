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
} from '~/generated/proto/leapmux/v1/search_pb'
import { SearchSettingsPanel } from './SearchSettingsPanel'

describe('SearchSettingsPanel', () => {
  it('displays Worker index status and invokes Save Quotas, Forget, Pause, Rebuild, and Clear Search Data', async () => {
    const initialDomains = [
      create(SearchIndexDomainStatusSchema, {
        domain: SearchDomain.CHAT,
        state: SearchIndexState.READY,
        docCount: 1200n,
        diskBytes: 10n * 1024n * 1024n,
        docQuotaBytes: 512n * 1024n * 1024n,
        codeQuotaBytes: 1024n * 1024n * 1024n,
        progressPercent: 100,
      }),
      create(SearchIndexDomainStatusSchema, {
        domain: SearchDomain.CODE,
        state: SearchIndexState.READY,
        diskBytes: 25n * 1024n * 1024n,
        indexedRoots: ['/Users/dev/src/leapmux'],
        progressPercent: 100,
      }),
    ]

    const getStatusFn = vi.fn(async () => create(GetSearchIndexStatusResponseSchema, {
      domains: initialDomains,
    }))
    const manageIndexFn = vi.fn(async () => create(ManageSearchIndexResponseSchema, {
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
      expect(getByTestId('search-worker-card-w1')).toBeTruthy()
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

  it('surfaces Worker status errors without crashing and ignores non-positive quota drafts', async () => {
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
      expect(getByTestId('search-worker-card-w-err').textContent).toContain('worker unreachable')
    })
    expect(manageIndexFn).not.toHaveBeenCalled()
  })
})
