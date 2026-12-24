import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SetDevtoolsResponseSchema,
  SetupCapability,
  SetupCapabilityState,
  SetupNoteKind,
  SetupNoteSeverity,
} from '~/generated/proto/leapmux/v1/setup_pb'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { setWorkerTrustScopeReader } from '~/lib/workerTrustScope'
import { deferred } from '~/test-support/async'
import { setupHost } from '~/test-support/devtools'
import { DevtoolsInvitation } from './DevtoolsInvitation'

const mocks = vi.hoisted(() => ({
  claimSetupSuggestion: vi.fn(),
  getDevtools: vi.fn(),
  setDevtools: vi.fn(),
  openDevtools: vi.fn(),
}))

vi.mock('~/api/platformBridge', () => ({
  platformBridge: {
    claimSetupSuggestion: (...args: unknown[]) => mocks.claimSetupSuggestion(...args),
  },
  desktopSetup: {
    getDevtools: (...args: unknown[]) => mocks.getDevtools(...args),
    setDevtools: (...args: unknown[]) => mocks.setDevtools(...args),
  },
}))

vi.mock('~/components/shell/UserMenuState', () => ({
  openDevtools: (...args: unknown[]) => mocks.openDevtools(...args),
}))

describe('DevtoolsInvitation', () => {
  let scopeController: AbortController
  let clearScopeReader: (() => void) | undefined

  beforeEach(() => {
    scopeController = new AbortController()
    clearScopeReader = setWorkerTrustScopeReader(() => ({
      userId: 'u-1',
      storageAccount: storageAccountFor(TEST_HUB, 'u-1'),
      generation: 1,
      signal: scopeController.signal,
    }))
    mocks.claimSetupSuggestion.mockReset().mockResolvedValue({ claimed: true })
    mocks.getDevtools.mockReset().mockResolvedValue({
      status: setupHost('local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    mocks.setDevtools.mockReset().mockResolvedValue(create(SetDevtoolsResponseSchema, {
      status: setupHost('local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.ON, notes: [] },
      }),
    }))
    mocks.openDevtools.mockReset()
  })

  afterEach(() => {
    cleanup()
    clearScopeReader?.()
    clearScopeReader = undefined
  })

  it('enables only missing capabilities and dismisses without another write', async () => {
    // Terminal was already ON, Agents was OFF.
    mocks.getDevtools.mockResolvedValueOnce({
      status: setupHost('local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    render(() => <DevtoolsInvitation ready={true} />)
    const setUpBtn = await screen.findByRole('button', { name: 'Set Up' })
    fireEvent.click(setUpBtn)

    await screen.findByText(/Developer tools set up/)
    expect(mocks.setDevtools).toHaveBeenCalledWith(
      { agents: true, expectedDestinationId: 'local' },
      expect.objectContaining({
        signal: expect.any(AbortSignal),
      }),
    )

    fireEvent.click(screen.getByRole('button', { name: 'Details' }))
    expect(mocks.openDevtools).toHaveBeenCalledExactlyOnceWith('desktop')

    expect(screen.queryByRole('button', { name: 'Undo' })).toBeNull()
    expect(screen.queryByText(/Open a new terminal/)).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(mocks.setDevtools).toHaveBeenCalledOnce()
  })

  it('counts real issues after setup', async () => {
    mocks.setDevtools.mockResolvedValueOnce(create(SetDevtoolsResponseSchema, {
      status: setupHost('local', {
        terminal: {
          capability: SetupCapability.TERMINAL,
          state: SetupCapabilityState.ON,
          notes: [
            {
              id: 'note-1',
              capability: SetupCapability.TERMINAL,
              kind: SetupNoteKind.PROFILE_MANUAL,
              severity: SetupNoteSeverity.WARNING,
              title: 'Manual profile',
              message: 'Add line manually',
            },
          ],
        },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.ON, notes: [] },
      }),
    }))
    render(() => <DevtoolsInvitation ready={true} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Set Up' }))
    expect(await screen.findByText('Set up with 1 issue.')).toBeInTheDocument()
  })

  it('shows both restore paths and rechecks the destination on retry', async () => {
    mocks.setDevtools.mockResolvedValueOnce(create(SetDevtoolsResponseSchema, {
      status: setupHost('local'),
      applyError: 'Partly applied',
      warnings: ['Check permissions'],
      restoreFailures: [
        { instruction: 'Copy the original', sourcePath: '/saved', destinationPath: '/original' },
      ],
    }))
    render(() => <DevtoolsInvitation ready={true} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Set Up' }))
    await screen.findByText('/saved')
    expect(screen.getByText('/original')).toBeInTheDocument()
    expect(screen.getByText('Check permissions')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Details' })).toBeInTheDocument()
    mocks.getDevtools.mockResolvedValueOnce({
      status: setupHost('new'),
    })
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await screen.findByText(/verify this machine/)
    expect(mocks.getDevtools).toHaveBeenCalledTimes(2)
    expect(mocks.setDevtools).toHaveBeenCalledOnce()
  })

  it('retries only the capability still off on the same destination', async () => {
    const partialStatus = setupHost('local', {
      terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
      agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
    })
    mocks.setDevtools.mockResolvedValueOnce(create(SetDevtoolsResponseSchema, {
      status: partialStatus,
      applyError: 'Could not set up coding agents.',
    }))
    render(() => <DevtoolsInvitation ready={true} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Set Up' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not set up coding agents.')
    expect(mocks.setDevtools).toHaveBeenCalledExactlyOnceWith(
      { terminal: true, agents: true, expectedDestinationId: 'local' },
      {
        signal: expect.any(AbortSignal),
      },
    )

    const retryInspection = deferred<{ status: typeof partialStatus }>()
    mocks.getDevtools.mockReturnValueOnce(retryInspection.promise)
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(mocks.getDevtools).toHaveBeenCalledTimes(2)
    expect(mocks.setDevtools).toHaveBeenCalledOnce()
    retryInspection.resolve({ status: partialStatus })

    expect(await screen.findByRole('status')).toHaveTextContent(/^Developer tools set up\.$/)
    expect(mocks.setDevtools).toHaveBeenCalledTimes(2)
    expect(mocks.setDevtools).toHaveBeenNthCalledWith(
      2,
      { agents: true, expectedDestinationId: 'local' },
      {
        signal: expect.any(AbortSignal),
      },
    )
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('keeps informational commands out of the success count', async () => {
    mocks.setDevtools.mockResolvedValueOnce(create(SetDevtoolsResponseSchema, {
      status: setupHost('local', {
        terminal: {
          state: SetupCapabilityState.ON,
          notes: [
            { kind: SetupNoteKind.EXTERNAL_CLI, severity: SetupNoteSeverity.INFO },
          ],
        },
      }),
      terminalConfigured: true,
    }))
    render(() => <DevtoolsInvitation ready={true} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Set Up' }))
    await screen.findByText(/Open a new terminal/)
    expect(screen.queryByRole('button', { name: 'Undo' })).toBeNull()
  })

  it('omits private paths from claim failure logs and respects suppression', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      mocks.claimSetupSuggestion.mockRejectedValueOnce(new Error('/private/skills'))
      render(() => <DevtoolsInvitation ready={true} />)
      await waitFor(() => expect(warn).toHaveBeenCalled())
      expect(JSON.stringify(warn.mock.calls)).not.toContain('/private/skills')
      cleanup()
      mocks.claimSetupSuggestion.mockResolvedValueOnce({ claimed: false })
      render(() => <DevtoolsInvitation ready={true} />)
      await waitFor(() => expect(mocks.claimSetupSuggestion).toHaveBeenCalledTimes(2))
      expect(screen.queryByRole('button', { name: 'Set Up' })).toBeNull()
    }
    finally {
      warn.mockRestore()
    }
  })

  it('dismisses on Not now and hides on trust-scope abort', async () => {
    const { unmount } = render(() => <DevtoolsInvitation ready={true} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Not Now' }))
    expect(screen.queryByRole('complementary', { name: 'Developer tools invitation' })).not.toBeInTheDocument()
    unmount()

    render(() => <DevtoolsInvitation ready={true} />)
    await screen.findByRole('button', { name: 'Set Up' })
    scopeController.abort()
    await waitFor(() => expect(screen.queryByRole('complementary', { name: 'Developer tools invitation' })).not.toBeInTheDocument())
  })

  it('aborts an in-flight setDevtools call on trust-scope abort without rendering an error banner', async () => {
    let capturedSignal: AbortSignal | undefined
    let rejectPending!: (reason?: unknown) => void
    mocks.setDevtools.mockImplementation((_req: unknown, opts?: { signal?: AbortSignal }) => {
      capturedSignal = opts?.signal
      return new Promise((_resolve, reject) => {
        rejectPending = reject
      })
    })

    render(() => <DevtoolsInvitation ready={true} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Set Up' }))

    await waitFor(() => expect(capturedSignal).toBeDefined())
    expect(capturedSignal?.aborted).toBe(false)

    scopeController.abort()
    expect(capturedSignal?.aborted).toBe(true)

    rejectPending(new Error('connection closed after abort'))
    await Promise.resolve()
    await Promise.resolve()

    expect(screen.queryByRole('complementary', { name: 'Developer tools invitation' })).not.toBeInTheDocument()
    expect(screen.queryByText(/connection closed after abort/)).not.toBeInTheDocument()
  })

  it('forwards AbortSignal to claimSetupSuggestion and omits unavailable capabilities from Set up', async () => {
    mocks.getDevtools.mockResolvedValueOnce({
      status: setupHost('local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.UNAVAILABLE, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })

    render(() => <DevtoolsInvitation ready={true} />)
    const setUpBtn = await screen.findByRole('button', { name: 'Set Up' })
    expect(mocks.claimSetupSuggestion).toHaveBeenCalledWith(expect.objectContaining({
      signal: expect.any(AbortSignal),
    }))

    fireEvent.click(setUpBtn)
    await screen.findByText(/Developer tools set up/)
    expect(mocks.setDevtools).toHaveBeenCalledWith(
      { agents: true, expectedDestinationId: 'local' },
      expect.objectContaining({
        signal: expect.any(AbortSignal),
      }),
    )
  })

  it('accepts a desktop reply whose local workerId appeared during setup', async () => {
    mocks.getDevtools.mockResolvedValueOnce({
      status: setupHost('local', {
        workerId: '',
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    mocks.setDevtools.mockResolvedValueOnce(create(SetDevtoolsResponseSchema, {
      status: setupHost('local', {
        workerId: 'w-local',
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.ON, notes: [] },
      }),
      warnings: ['Check Fish configuration'],
    }))

    render(() => <DevtoolsInvitation ready={true} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Set Up' }))
    await screen.findByText('Developer tools set up.')
    expect(screen.getByText('Check Fish configuration')).toBeInTheDocument()
  })
})
