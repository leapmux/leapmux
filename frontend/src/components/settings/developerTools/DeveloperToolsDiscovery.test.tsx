import type { ApplySetupRequest } from '~/generated/proto/leapmux/v1/setup_pb'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { IDBFactory } from 'fake-indexeddb'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SetupOptionSchema, SetupReceiptSchema, SetupResourceSchema, SetupRunState, SetupState } from '~/generated/proto/leapmux/v1/setup_pb'
import { resetBrowserStorageForTests, setStorageAccountForTests, storageAccountId } from '~/lib/browserStorage'
import { currentWorkerTrustScope, setWorkerTrustScopeReader } from '~/lib/workerTrustScope'
import { deferred } from '~/test-support/async'
import { setupHost } from '~/test-support/developerTools'
import { DestinationPicker } from './DestinationPicker'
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
    inspectWorker.mockImplementation(id => (id === 'blocked'
      ? blocked.promise
      : setupHost(id)))
    info.mockResolvedValue({ name: 'Staging' })
    preview.mockResolvedValue({
      destinationId: 'ready',
      recoveryScopeId: 'scope-ready',
      reviewDigest: 'digest',
      notes: [],
      changes: [],
    })
    render(() => <DeveloperToolsControl />)
    // Open multi-select from the machine dropdown so we can inspect ready + blocked states.
    const trigger = await screen.findByRole('button', { name: /This computer/ })
    fireEvent.click(trigger)
    fireEvent.click(screen.getByRole('menuitem', { name: 'Select multiple machines…' }))

    const ready = await screen.findByRole('checkbox', { name: /Staging · developer@ready/ })
    await waitFor(() => expect(ready).toBeEnabled())
    expect(screen.getByTestId('setup-destination-blocked')).toBeDisabled()
    fireEvent.click(screen.getByTestId('setup-destination-desktop'))
    fireEvent.click(ready)
    // Toggle Nushell directly to trigger sticky Review & Apply… bar.
    fireEvent.click(screen.getByRole('checkbox', { name: /^Nushell/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Review & Apply…' }))
    const dialogHeading = await screen.findByRole('heading', { name: 'Review changes' })
    await waitFor(() => expect(dialogHeading).toHaveFocus())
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
      inventory.options.push(
        create(SetupOptionSchema, {
          key: {
            option: { case: 'skillTarget', value: 'agents' },
          },
          applicable: true,
          selectedByDefault: true,
        }),
        create(SetupOptionSchema, {
          key: {
            option: { case: 'skillName', value: 'leapmux' },
          },
          applicable: true,
          selectedByDefault: true,
        }),
      )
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
    fireEvent.click(screen.getByTestId('setup-destination-ready'))
    // Multi-select drawer stays latched open after checking the first Worker.
    expect(screen.getByTestId('setup-destination-blocked')).toBeVisible()
    const skillsSection = within(screen.getByRole('region', { name: 'Agent Skills' }))
    expect(skillsSection.getByText('Not installed')).toBeVisible()

    // Select skill directly and apply via SetupActionDialog.
    fireEvent.click(skillsSection.getByRole('checkbox', { name: /^leapmux/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Review & Apply…' }))
    const applyButton = await screen.findByRole('button', { name: 'Apply changes' })
    await waitFor(() => expect(applyButton).toBeEnabled())
    fireEvent.click(applyButton)
    const resultsDialog = await screen.findByRole('dialog', { name: 'Setup results' })
    const doneButton = within(resultsDialog).getByRole('button', { name: 'Done' })
    await waitFor(() => expect(doneButton).toBeEnabled())
    fireEvent.click(doneButton)

    expect(screen.getByText(/Inspecting Staging/)).toBeVisible()
    expect(screen.getByTestId('setup-destination-ready')).toBeChecked()
    nextList.resolve(workers)
    await waitFor(() => expect(inspectWorker).toHaveBeenCalledTimes(4))
    expect(screen.queryByRole('button', { name: 'Resolve conflict…' })).toBeNull()

    nextReady.resolve(readyInventory(SetupState.MODIFIED, 'edited-after-install'))
    const skillRegion = await screen.findByRole('region', { name: 'leapmux' })
    const withinSkill = within(skillRegion)
    expect(withinSkill.getByText('Local edit')).toBeVisible()
    fireEvent.click(withinSkill.getByRole('button', { name: 'Details' }))
    const repair = withinSkill.getByRole('button', { name: 'Resolve conflict…' })
    repair.focus()
    expect(screen.getByTestId('setup-destination-ready')).toBeChecked()
    expect(screen.getByTestId('setup-destination-blocked')).toBeDisabled()

    nextBlocked.resolve(setupHost('blocked'))
    await waitFor(() => expect(screen.getByTestId('setup-destination-blocked')).toBeEnabled())
    expect(withinSkill.getByRole('button', { name: 'Resolve conflict…' })).toBe(repair)
    expect(repair).toHaveFocus()
    expect(withinSkill.getByRole('button', { name: 'Hide details' })).toHaveAttribute('aria-expanded', 'true')
  })

  it('keeps the Worker-list warning out of the picker and preserves the Desktop install action', async () => {
    desktop.mockReturnValue(true)
    list.mockRejectedValue(new Error('The Hub is unavailable'))
    const local = {
      ...setupHost('local'),
      workerId: '',
    }
    local.options.push(create(SetupOptionSchema, {
      key: {
        option: { case: 'skillName', value: 'leapmux' },
      },
      applicable: true,
      selectedByDefault: true,
    }))
    inspectDesktop.mockResolvedValue(local)
    render(() => <DeveloperToolsControl />)
    expect(await screen.findByText(/Worker list unavailable/)).toHaveTextContent('The Hub is unavailable')
    expect(screen.queryByRole('checkbox', { name: /Worker list unavailable/ })).toBeNull()
    expect(screen.getByRole('checkbox', { name: /^leapmux/ })).toBeEnabled()
  })

  it('does not latch multi-select open when listAllWorkers resolves before inspectDesktop', async () => {
    desktop.mockReturnValue(true)
    const desktopPending = deferred<ReturnType<typeof setupHost>>()
    inspectDesktop.mockReturnValue(desktopPending.promise)
    list.mockResolvedValue([
      { id: 'remote', online: true },
    ])
    inspectWorker.mockResolvedValue(setupHost('remote'))
    info.mockResolvedValue({ name: 'Remote' })
    render(() => <DeveloperToolsControl />)
    await waitFor(() => expect(inspectWorker).toHaveBeenCalledTimes(1))
    // While Desktop is still pending, multi-select drawer must NOT open.
    expect(screen.queryByTestId('setup-destination-remote')).toBeNull()
    desktopPending.resolve({
      ...setupHost('local'),
      workerId: '',
    })
    await waitFor(() => expect(screen.getByRole('button', { name: /This computer/ })).toBeVisible())
    // Still compact single-machine bar after Desktop resolves atomically via batch().
    expect(screen.queryByTestId('setup-destination-remote')).toBeNull()
  })

  it('prunes a vanished selected Worker on refresh, latching multi-select when 2+ remain and auto-selecting when 1 remains', async () => {
    const first = [
      { id: 'w1', online: true },
      { id: 'w2', online: true },
      { id: 'w3', online: true },
    ]
    const second = [
      { id: 'w2', online: true },
      { id: 'w3', online: true },
    ]
    const third = [
      { id: 'w2', online: true },
    ]
    list.mockResolvedValueOnce(first).mockResolvedValueOnce(second).mockResolvedValueOnce(third)
    inspectWorker.mockImplementation(id => Promise.resolve(setupHost(id)))
    info.mockImplementation(id => Promise.resolve({ name: `Name-${id}` }))
    render(() => <DeveloperToolsControl />)

    await waitFor(() => expect(screen.getByTestId('setup-destination-w1')).toBeEnabled())
    fireEvent.click(screen.getByTestId('setup-destination-w1'))
    fireEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(screen.queryByTestId('setup-destination-w1')).toBeNull()

    // Refresh where w1 disappeared and 2 Workers remain: prunes w1, latches multi-select open.
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(screen.getByTestId('setup-destination-w2')).toBeEnabled())
    expect(screen.queryByTestId('setup-destination-w1')).toBeNull()
    expect(screen.getByText('Select machines')).toBeVisible()

    // Select w3, then refresh where w3 disappears leaving only w2: auto-selects w2 cleanly.
    fireEvent.click(screen.getByTestId('setup-destination-w3'))
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(screen.queryByTestId('setup-destination-w3')).toBeNull())
    expect(await screen.findByText(/Name-w2/)).toBeVisible()
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Select' })).toBeNull())
    expect(screen.getByRole('region', { name: 'Shell completion' })).toBeVisible()
  })

  it('supports DestinationPicker single-machine, dropdown, Done collapse, History alert dot, lone-machine Select fallback, and disabled propagation', () => {
    const onChange = vi.fn()
    const onRefresh = vi.fn()
    const onHistory = vi.fn()
    const d1 = {
      route: 'desktop',
      label: 'This computer',
      online: true,
      inventory: {
        ...setupHost('local'),
        workerId: '',
      },
    }
    const d2 = {
      route: 'w1',
      label: 'Worker 1',
      online: true,
      workerId: 'w1',
      inventory: setupHost('w1'),
    }

    // 1-machine with empty selection (e.g. transient listingError) exposes Select fallback button.
    const loneRender = render(() => (
      <DestinationPicker
        choices={[d1]}
        selected={[]}
        hasHistoryAlert
        onChange={onChange}
        onRefresh={onRefresh}
        onHistory={onHistory}
      />
    ))
    expect(screen.getByTestId('history-warning-dot')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Select' }))
    expect(onChange).toHaveBeenCalledWith(['desktop'])
    loneRender.unmount()

    // 1-machine selected renders compact bar with no checkboxes.
    const singleRender = render(() => (
      <DestinationPicker
        choices={[d1]}
        selected={['desktop']}
        onChange={onChange}
        onRefresh={onRefresh}
        onHistory={onHistory}
      />
    ))
    expect(screen.queryByRole('checkbox')).toBeNull()
    singleRender.unmount()

    // Multi-machine disabled forwards disabled to all controls including dropdown, checkboxes, Done, Refresh, History.
    const multiRender = render(() => (
      <DestinationPicker
        choices={[d1, d2]}
        selected={['desktop', 'w1']}
        disabled
        onChange={onChange}
        onRefresh={onRefresh}
        onHistory={onHistory}
      />
    ))
    expect(screen.getByRole('button', { name: /2 machines selected/ })).toBeDisabled()
    expect(screen.getByRole('checkbox', { name: 'Select all available' })).toBeDisabled()
    expect(screen.getByTestId('setup-destination-desktop')).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Done' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Refresh' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'History' })).toBeDisabled()
    multiRender.unmount()

    // Multi-machine dropdown single pick selects that machine cleanly.
    const dropdownRender = render(() => (
      <DestinationPicker
        choices={[d1, d2]}
        selected={['desktop']}
        onChange={onChange}
        onRefresh={onRefresh}
        onHistory={onHistory}
      />
    ))
    fireEvent.click(screen.getByRole('button', { name: /This computer/ }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: /Worker 1/ }))
    expect(onChange).toHaveBeenCalledWith(['w1'])
    dropdownRender.unmount()

    // Opening multi-select from compact mode marks Select all available indeterminate
    // and keeps each checkbox's accessible name starting with the machine label.
    onChange.mockClear()
    render(() => (
      <DestinationPicker
        choices={[d1, d2]}
        selected={['desktop']}
        onChange={onChange}
        onRefresh={onRefresh}
        onHistory={onHistory}
      />
    ))
    fireEvent.click(screen.getByRole('button', { name: /This computer/ }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Select multiple machines…' }))
    const bulk = screen.getByRole('checkbox', { name: 'Select all available' }) as HTMLInputElement
    expect(bulk.checked).toBe(false)
    expect(bulk.indeterminate).toBe(true)
    expect(screen.getByRole('checkbox', { name: /^This computer/ })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: /^Worker 1/ })).not.toBeChecked()
    fireEvent.click(bulk)
    expect(onChange).toHaveBeenCalledWith(['desktop', 'w1'])
  })
})
