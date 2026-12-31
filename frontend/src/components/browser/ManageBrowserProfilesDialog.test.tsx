import { create } from '@bufbuild/protobuf'
import { cleanup, render, screen, within } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerBrowser } from '~/api/workerRpc'
import { ListBrowserProfilesResponseSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { browserProfilesStore } from '~/stores/browserProfiles.store'
import { ManageBrowserProfilesDialog } from './ManageBrowserProfilesDialog'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('ManageBrowserProfilesDialog', () => {
  it('keeps an in-use profile visible and disables its delete button', async () => {
    vi.spyOn(workerBrowser, 'listBrowserProfiles').mockResolvedValue(create(ListBrowserProfilesResponseSchema, {
      profiles: [
        { id: 'in-use', name: 'Staging', activeTabId: 'browser-1' },
        { id: 'idle', name: 'Documentation' },
      ],
    }))
    await browserProfilesStore.refresh('worker-profiles')
    render(() => <ManageBrowserProfilesDialog workerId="worker-profiles" workerName="Desktop" onClose={vi.fn()} />)
    const active = within(screen.getByRole('region', { name: 'Staging' }))
    const idle = within(screen.getByRole('region', { name: 'Documentation' }))
    expect(active.getByText('In use')).toBeVisible()
    expect(active.getByRole('button', { name: 'Delete' })).toBeDisabled()
    expect(idle.getByRole('button', { name: 'Delete' })).toBeEnabled()
  })
})
