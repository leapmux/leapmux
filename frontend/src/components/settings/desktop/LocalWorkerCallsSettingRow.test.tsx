/// <reference types="vitest/globals" />
import type { LocalWorkerStatus } from '~/api/platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { deferred } from '~/test-support/async'
import { LocalWorkerCallsSettingRow } from './LocalWorkerCallsSettingRow'

const bridge = vi.hoisted(() => ({
  available: true,
  status: (): LocalWorkerStatus | null => null,
  getStatus: vi.fn(),
  setRefuseCalls: vi.fn(),
  confirmStop: vi.fn(),
}))

const [status, setStatus] = createSignal<LocalWorkerStatus | null>(null)
bridge.status = status

vi.mock('~/api/platformBridge', () => ({
  getCapabilities: () => ({ localWorker: bridge.available }),
  platformBridge: {
    localWorkerStatus: () => bridge.status(),
    getLocalWorkerStatus: (...a: unknown[]) => bridge.getStatus(...a),
    setLocalWorkerRefuseCalls: (...a: unknown[]) => bridge.setRefuseCalls(...a),
  },
}))

vi.mock('~/lib/localStopConfirm', () => ({
  requestStopLocalWorkerConfirm: (...a: unknown[]) => bridge.confirmStop(...a),
}))

const scope: WorkerTrustScope = {
  userId: 'user-1',
  storageAccount: storageAccountFor(TEST_HUB, 'user-1'),
  generation: 1,
  signal: new AbortController().signal,
}
vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({
    workerTrustScope: () => scope,
  }),
}))

const running: LocalWorkerStatus = {
  enabled: true,
  state: 'connected',
  workerId: 'wrk-1',
  errorMessage: '',
  instanceId: 'run-1',
  resetEpoch: 1,
  refuseWorkerCalls: false,
}

const toggle = () => screen.getByRole('switch', { name: 'Let agents on your other machines use this computer' })

describe('LocalWorkerCallsSettingRow', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    bridge.available = true
    setStatus(null)
    bridge.getStatus.mockImplementation(async () => setStatus(running))
    bridge.setRefuseCalls.mockImplementation(async (_scope: WorkerTrustScope, refuseWorkerCalls: boolean) =>
      setStatus({ ...running, refuseWorkerCalls }))
  })

  it('stays hidden where the local Worker is not available', () => {
    bridge.available = false
    const { container } = render(() => <LocalWorkerCallsSettingRow />)
    expect(container.firstChild).toBeNull()
    expect(bridge.getStatus).not.toHaveBeenCalled()
  })

  it('changes the running local Worker without a confirmation, in both directions', async () => {
    const listing = deferred<void>()
    bridge.getStatus.mockImplementation(async () => {
      await listing.promise
      setStatus(running)
    })
    render(() => <LocalWorkerCallsSettingRow />)
    expect(toggle()).toBeDisabled()
    listing.resolve()
    await waitFor(() => expect(toggle()).toBeEnabled())
    expect(toggle()).toBeChecked()

    fireEvent.click(toggle())
    await waitFor(() => expect(toggle()).toBeEnabled())
    expect(toggle()).not.toBeChecked()
    fireEvent.click(toggle())
    await waitFor(() => expect(toggle()).toBeEnabled())
    expect(toggle()).toBeChecked()
    expect(bridge.setRefuseCalls.mock.calls).toEqual([
      [scope, true],
      [scope, false],
    ])
    expect(bridge.confirmStop).not.toHaveBeenCalled()
  })

  it('shows and changes the stored choice while the local Worker is off', async () => {
    const off: LocalWorkerStatus = {
      ...running,
      enabled: false,
      state: 'disabled',
      workerId: '',
      instanceId: '',
      refuseWorkerCalls: true,
    }
    bridge.getStatus.mockImplementation(async () => setStatus(off))
    render(() => <LocalWorkerCallsSettingRow />)
    await waitFor(() => expect(toggle()).toBeEnabled())
    expect(toggle()).not.toBeChecked()
    fireEvent.click(toggle())
    await waitFor(() => expect(bridge.setRefuseCalls).toHaveBeenCalledExactlyOnceWith(scope, false))
  })

  it('returns to the rule in use and explains a failure', async () => {
    bridge.setRefuseCalls.mockRejectedValueOnce(new Error('could not save the setting: disk full'))
    render(() => <LocalWorkerCallsSettingRow />)
    await waitFor(() => expect(toggle()).toBeEnabled())
    fireEvent.click(toggle())
    expect(await screen.findByRole('alert')).toHaveTextContent('could not save the setting: disk full')
    await waitFor(() => expect(toggle()).toBeChecked())
  })
})
