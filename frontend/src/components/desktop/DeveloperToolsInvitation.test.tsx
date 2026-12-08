import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SetDeveloperToolsResponseSchema,
  SetupCapability,
  SetupCapabilityState,
  SetupNoteKind,
} from '~/generated/proto/leapmux/v1/setup_pb'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { setWorkerTrustScopeReader } from '~/lib/workerTrustScope'
import { setupHost } from '~/test-support/developerTools'
import { DeveloperToolsInvitation } from './DeveloperToolsInvitation'

const mocks = vi.hoisted(() => ({
  claimSetupSuggestion: vi.fn(),
  getDeveloperTools: vi.fn(),
  setDeveloperTools: vi.fn(),
  openDeveloperTools: vi.fn(),
}))

vi.mock('~/api/platformBridge', () => ({
  platformBridge: {
    claimSetupSuggestion: (...args: unknown[]) => mocks.claimSetupSuggestion(...args),
  },
  desktopSetup: {
    getDeveloperTools: (...args: unknown[]) => mocks.getDeveloperTools(...args),
    setDeveloperTools: (...args: unknown[]) => mocks.setDeveloperTools(...args),
  },
}))

vi.mock('~/components/shell/UserMenuState', () => ({
  openDeveloperTools: (...args: unknown[]) => mocks.openDeveloperTools(...args),
}))

describe('DeveloperToolsInvitation', () => {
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
    mocks.getDeveloperTools.mockReset().mockResolvedValue({
      status: setupHost('local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    mocks.setDeveloperTools.mockReset().mockResolvedValue(create(SetDeveloperToolsResponseSchema, {
      status: setupHost('local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.ON, notes: [] },
      }),
    }))
    mocks.openDeveloperTools.mockReset()
  })

  afterEach(() => {
    cleanup()
    clearScopeReader?.()
    clearScopeReader = undefined
  })

  it('applies both capabilities in one click, shows Details, and reverts only initially-OFF capabilities on Undo', async () => {
    // Terminal was already ON, Agents was OFF.
    mocks.getDeveloperTools.mockResolvedValueOnce({
      status: setupHost('local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    render(() => <DeveloperToolsInvitation ready={true} />)
    const setUpBtn = await screen.findByRole('button', { name: 'Set up' })
    fireEvent.click(setUpBtn)

    await screen.findByText(/Developer tools set up/)
    expect(mocks.setDeveloperTools).toHaveBeenCalledWith(
      { terminal: true, agents: true },
      expect.objectContaining({
        signal: expect.any(AbortSignal),
      }),
    )

    fireEvent.click(screen.getByRole('button', { name: 'Details' }))
    expect(mocks.openDeveloperTools).toHaveBeenCalledExactlyOnceWith('desktop')

    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    await waitFor(() => expect(screen.queryByRole('complementary', { name: 'Developer tools invitation' })).not.toBeInTheDocument())
    expect(mocks.setDeveloperTools).toHaveBeenLastCalledWith(
      { agents: false },
      expect.objectContaining({
        signal: expect.any(AbortSignal),
      }),
    )
  })

  it('shows note count when notes remain after setup', async () => {
    mocks.setDeveloperTools.mockResolvedValueOnce(create(SetDeveloperToolsResponseSchema, {
      status: setupHost('local', {
        terminal: {
          capability: SetupCapability.TERMINAL,
          state: SetupCapabilityState.ON,
          notes: [
            {
              id: 'note-1',
              capability: SetupCapability.TERMINAL,
              kind: SetupNoteKind.PROFILE_MANUAL,
              title: 'Manual profile',
              message: 'Add line manually',
            },
          ],
        },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.ON, notes: [] },
      }),
    }))
    render(() => <DeveloperToolsInvitation ready={true} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Set up' }))
    await screen.findByText('Set up with 1 note.')
  })

  it('preserves initial OFF snapshot across Retry after failure and keeps banner open on Undo error', async () => {
    mocks.setDeveloperTools
      .mockRejectedValueOnce(new Error('disk busy'))
      .mockResolvedValueOnce(create(SetDeveloperToolsResponseSchema, {
        status: setupHost('local', {
          terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
          agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.ON, notes: [] },
        }),
      }))
      .mockRejectedValueOnce(new Error('undo failed'))
      .mockResolvedValueOnce(create(SetDeveloperToolsResponseSchema, {
        status: setupHost('local', {
          terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
          agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
        }),
      }))

    render(() => <DeveloperToolsInvitation ready={true} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Set up' }))
    await screen.findByText('disk busy')

    // Retry succeeds without re-reading getDeveloperTools.
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await screen.findByText(/Developer tools set up/)
    expect(mocks.getDeveloperTools).toHaveBeenCalledOnce()

    // Undo fails -> stays visible with inline error + Retry.
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    await screen.findByText('undo failed')
    expect(screen.getByRole('complementary', { name: 'Developer tools invitation' })).toBeInTheDocument()

    // Retry Undo succeeds and dismisses.
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(screen.queryByRole('complementary', { name: 'Developer tools invitation' })).not.toBeInTheDocument())
    expect(mocks.setDeveloperTools).toHaveBeenLastCalledWith(
      { terminal: false, agents: false },
      expect.objectContaining({
        signal: expect.any(AbortSignal),
      }),
    )
  })

  it('dismisses on Not now and hides on trust-scope abort', async () => {
    const { unmount } = render(() => <DeveloperToolsInvitation ready={true} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Not now' }))
    expect(screen.queryByRole('complementary', { name: 'Developer tools invitation' })).not.toBeInTheDocument()
    unmount()

    render(() => <DeveloperToolsInvitation ready={true} />)
    await screen.findByRole('button', { name: 'Set up' })
    scopeController.abort()
    await waitFor(() => expect(screen.queryByRole('complementary', { name: 'Developer tools invitation' })).not.toBeInTheDocument())
  })

  it('aborts an in-flight setDeveloperTools call on trust-scope abort without rendering an error banner', async () => {
    let capturedSignal: AbortSignal | undefined
    let rejectPending!: (reason?: unknown) => void
    mocks.setDeveloperTools.mockImplementation((_req: unknown, opts?: { signal?: AbortSignal }) => {
      capturedSignal = opts?.signal
      return new Promise((_resolve, reject) => {
        rejectPending = reject
      })
    })

    render(() => <DeveloperToolsInvitation ready={true} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Set up' }))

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
    mocks.getDeveloperTools.mockResolvedValueOnce({
      status: setupHost('local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.UNAVAILABLE, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })

    render(() => <DeveloperToolsInvitation ready={true} />)
    const setUpBtn = await screen.findByRole('button', { name: 'Set up' })
    expect(mocks.claimSetupSuggestion).toHaveBeenCalledWith(expect.objectContaining({
      signal: expect.any(AbortSignal),
    }))

    fireEvent.click(setUpBtn)
    await screen.findByText(/Developer tools set up/)
    expect(mocks.setDeveloperTools).toHaveBeenCalledWith(
      { agents: true },
      expect.objectContaining({
        signal: expect.any(AbortSignal),
      }),
    )
  })
})
