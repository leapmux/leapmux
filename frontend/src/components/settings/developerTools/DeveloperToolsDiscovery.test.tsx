import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { IDBFactory } from 'fake-indexeddb'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { resetBrowserStorageForTests, setStorageAccountForTests, storageAccountId } from '~/lib/browserStorage'
import { currentWorkerTrustScope, setWorkerTrustScopeReader } from '~/lib/workerTrustScope'
import { deferred } from '~/test-support/async'
import { setupHost } from '~/test-support/developerTools'
import { DeveloperToolsControl } from './DeveloperToolsControl'

const { list, inspectDesktop, inspectWorker, info, preview, desktop } = vi.hoisted(() => ({
  list: vi.fn(),
  inspectDesktop: vi.fn(),
  inspectWorker: vi.fn(),
  info: vi.fn(),
  preview: vi.fn(),
  desktop: vi.fn(() => false),
}))
vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({ workerTrustScope: currentWorkerTrustScope }),
}))
vi.mock('~/lib/listAllWorkers', () => ({ listAllWorkers: list }))
vi.mock('~/api/platformBridge', () => ({
  desktopSetup: { inspectSetup: inspectDesktop },
  isTauriApp: desktop,
}))
vi.mock('~/api/workerRpc', () => ({
  workerSystem: { inspectSetup: inspectWorker, getWorkerSystemInfo: info, previewSetup: preview },
}))

let detach: () => void
beforeEach(() => {
  vi.resetAllMocks()
  vi.stubGlobal('indexedDB', new IDBFactory())
  resetBrowserStorageForTests()
  setStorageAccountForTests('discovery-fixture')
  const scope = {
    generation: 1,
    userId: 'fixture',
    storageAccount: storageAccountId(),
    signal: new AbortController().signal,
  }
  detach = setWorkerTrustScopeReader(() => scope)
})
afterEach(() => {
  cleanup()
  detach()
  resetBrowserStorageForTests()
  vi.unstubAllGlobals()
})

describe('DeveloperToolsControl discovery', () => {
  it('allows a ready Worker to enter review while another inspection remains pending', async () => {
    desktop.mockReturnValue(true)
    inspectDesktop.mockResolvedValue({
      ...setupHost('local'),
      workerId: '',
    })
    const blocked = deferred<ReturnType<typeof setupHost>>()
    list.mockResolvedValue([
      { id: 'ready', online: true },
      { id: 'blocked', online: true },
    ])
    inspectWorker.mockImplementation(id => id === 'blocked'
      ? blocked.promise
      : setupHost(id))
    info.mockResolvedValue({ name: 'Staging' })
    preview.mockResolvedValue({
      destinationId: 'ready',
      recoveryScopeId: 'scope-ready',
      reviewDigest: 'digest',
      notes: [],
      changes: [],
    })
    render(() => <DeveloperToolsControl />)
    const ready = await screen.findByRole('checkbox', { name: /Staging · developer@ready/ })
    await waitFor(() => expect(ready).toBeEnabled())
    expect(screen.getByTestId('setup-destination-blocked')).toBeDisabled()
    fireEvent.click(screen.getByTestId('setup-destination-desktop'))
    fireEvent.click(ready)
    fireEvent.click(screen.getByRole('button', { name: 'Review setup' }))
    fireEvent.click(screen.getByRole('button', { name: 'Review changes' }))
    expect(await screen.findByRole('heading', { name: 'Review changes' })).toHaveFocus()
    expect(preview.mock.calls.map(([id]) => id)).toEqual(['ready'])
    blocked.resolve(setupHost('blocked'))
  })

  it('keeps the Worker-list warning out of the picker and preserves the Desktop install action', async () => {
    desktop.mockReturnValue(true)
    list.mockRejectedValue(new Error('The Hub is unavailable'))
    inspectDesktop.mockResolvedValue({
      ...setupHost('local'),
      workerId: '',
    })
    render(() => <DeveloperToolsControl />)
    expect(await screen.findByText(/Worker list unavailable/)).toHaveTextContent('The Hub is unavailable')
    expect(screen.queryByRole('checkbox', { name: /Worker list unavailable/ })).toBeNull()
    fireEvent.click(screen.getByText(/^Agent Skills ·/))
    expect(screen.getByRole('button', { name: 'Install Agent Skills' })).toBeEnabled()
  })
})
