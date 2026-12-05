import type { ApplySetupRequest } from '~/generated/proto/leapmux/v1/setup_pb'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { IDBFactory } from 'fake-indexeddb'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SetupReceiptSchema, SetupResourceSchema, SetupRunState, SetupState } from '~/generated/proto/leapmux/v1/setup_pb'
import { resetBrowserStorageForTests, setStorageAccountForTests, storageAccountId } from '~/lib/browserStorage'
import { currentWorkerTrustScope, setWorkerTrustScopeReader } from '~/lib/workerTrustScope'
import { deferred } from '~/test-support/async'
import { setupHost } from '~/test-support/developerTools'
import { DeveloperToolsControl } from './DeveloperToolsControl'

const { list, inspectDesktop, inspectWorker, info, preview, apply, desktop } = vi.hoisted(() => ({
  list: vi.fn(),
  inspectDesktop: vi.fn(),
  inspectWorker: vi.fn(),
  info: vi.fn(),
  preview: vi.fn(),
  apply: vi.fn(),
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
  workerSystem: {
    inspectSetup: inspectWorker,
    getWorkerSystemInfo: info,
    previewSetup: preview,
    applySetup: apply,
  },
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

  it('shows only the fresh skill after Apply and preserves its focus while another Worker finishes', async () => {
    const workers = [
      { id: 'ready', online: true },
      { id: 'blocked', online: true },
    ]
    const nextList = deferred<typeof workers>()
    const nextReady = deferred<ReturnType<typeof setupHost>>()
    const nextBlocked = deferred<ReturnType<typeof setupHost>>()
    const path = '/fixture/.agents/skills/leapmux/SKILL.md'
    function readyInventory(state: SetupState, revision: string) {
      const inventory = setupHost('ready')
      inventory.resources.push(create(SetupResourceSchema, {
        id: 'skill-file',
        name: 'SKILL.md',
        path,
        state,
        revision,
        key: {
          option: { case: 'skillName', value: 'leapmux' },
        },
        qualifiers: [
          {
            option: { case: 'skillTarget', value: 'agents' },
          },
        ],
      }))
      return inventory
    }
    list.mockResolvedValueOnce(workers).mockReturnValueOnce(nextList.promise)
    inspectWorker.mockImplementation((id) => {
      if (list.mock.calls.length === 1) {
        return id === 'ready'
          ? readyInventory(SetupState.ABSENT, 'absent')
          : setupHost(id)
      }
      return id === 'ready'
        ? nextReady.promise
        : nextBlocked.promise
    })
    info.mockResolvedValue({ name: 'Staging' })
    preview.mockResolvedValue({
      destinationId: 'ready',
      recoveryScopeId: 'scope-ready',
      reviewDigest: 'digest',
      notes: [],
      changes: [
        {
          id: 'skill-file',
          precondition: 'absent',
          actionable: true,
          summary: 'Install the skill',
          paths: [path],
        },
      ],
    })
    apply.mockImplementation((id: string, request: ApplySetupRequest) => ({
      receipt: create(SetupReceiptSchema, {
        destinationId: id,
        recoveryScopeId: 'scope-ready',
        operationId: request.operationId,
        state: SetupRunState.COMPLETE,
      }),
    }))
    render(() => <DeveloperToolsControl />)
    await waitFor(() => expect(screen.getByTestId('setup-destination-ready')).toBeEnabled())
    await waitFor(() => expect(screen.queryByText('Contacting destinations…')).toBeNull())
    fireEvent.click(screen.getByTestId('setup-destination-ready'))
    expect(screen.getByText(/^Agent Skills · 1 not installed$/)).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Review setup' }))
    fireEvent.click(screen.getByRole('button', { name: 'Review changes' }))
    const applyButton = await screen.findByRole('button', { name: 'Apply selected' })
    await waitFor(() => expect(applyButton).toBeEnabled())
    fireEvent.click(applyButton)
    const status = await screen.findByRole('button', { name: 'Current status' })
    await waitFor(() => expect(status).toBeEnabled())
    fireEvent.click(status)

    expect(screen.queryByText(/^Agent Skills · 1 not installed$/)).toBeNull()
    expect(screen.getByText('Inspecting current setup…')).toBeVisible()
    expect(screen.getByTestId('setup-destination-ready')).toBeChecked()
    expect(screen.getByRole('button', { name: 'Review setup' })).toBeDisabled()
    nextList.resolve(workers)
    await waitFor(() => expect(inspectWorker).toHaveBeenCalledTimes(4))
    expect(screen.queryByRole('button', { name: 'Review local file' })).toBeNull()

    nextReady.resolve(readyInventory(SetupState.MODIFIED, 'edited-after-install'))
    const tools = await screen.findByText(/^Agent Skills · 1 local edit$/)
    fireEvent.click(tools)
    const skill = within(screen.getByRole('region', { name: 'leapmux' }))
    const target = skill.getByText('agents · Local edit')
    fireEvent.click(target)
    const repair = skill.getByRole('button', { name: 'Review local file' })
    repair.focus()
    expect(screen.getByTestId('setup-destination-ready')).toBeChecked()
    expect(screen.getByTestId('setup-destination-blocked')).toBeDisabled()

    nextBlocked.resolve(setupHost('blocked'))
    await waitFor(() => expect(screen.queryByText('Contacting destinations…')).toBeNull())
    expect(screen.getByTestId('setup-destination-blocked')).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Review local file' })).toBe(repair)
    expect(repair).toHaveFocus()
    expect(target.closest('details')).toHaveAttribute('open')
    expect(tools.closest('details')).toHaveAttribute('open')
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
