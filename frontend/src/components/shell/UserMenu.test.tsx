import type { PreferencesDialog } from '~/components/settings/PreferencesDialog'
import type { MemoryStore } from '~/stores/memory.store'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal, Show, untrack, useContext } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import { memoryTarget, openMemory, provideMemoryShell } from '~/components/memory/memoryShell'
import { provideMemory } from '~/stores/memory.store'
import { deferred } from '~/test-support/async'
import { _resetPreferencesDialogLoaderForTest, UserMenuDialogs } from './UserMenu'

const auth = vi.hoisted(() => ({
  isAuthenticated: (): boolean => true,
  workerTrustScope: () => ({ userId: 'account-a' }),
}))

const mockShowWarnToast = vi.hoisted(() => vi.fn())
const mockOpenPreferences = vi.hoisted(() => vi.fn())
const mockClosePreferences = vi.hoisted(() => vi.fn())
const mockPreferencesCategory = vi.hoisted(() => ({
  current: () => 'terminal' as string | null,
}))

vi.mock('~/context/AuthContext', () => ({
  useAuth: () => auth,
}))
vi.mock('~/components/common/Toast', () => ({
  showWarnToast: mockShowWarnToast,
}))
vi.mock('~/components/settings/PreferencesDialog', () => ({
  PreferencesDialog: (props: { category: string }) => (
    <input aria-label={props.category} value="13" />
  ),
}))
const mockCapturedSelectionComposer = vi.hoisted(() => ({
  current: undefined as ((source?: unknown) => unknown) | undefined,
}))
vi.mock('~/components/memory/MemoryDialog', () => ({
  MemoryDialog: (props: { target: { entryId?: string }, onClose: () => void }) => {
    mockCapturedSelectionComposer.current = useContext(ContextSelectionComposer) as ((source?: unknown) => unknown) | undefined
    return (
      <button type="button" onClick={() => props.onClose()}>{`memory at ${props.target.entryId ?? 'the start'}`}</button>
    )
  },
}))
vi.mock('./UserMenuState', () => ({
  showPreferencesDialog: () => mockPreferencesCategory.current(),
  openPreferences: mockOpenPreferences,
  closePreferences: mockClosePreferences,
}))

describe('UserMenuDialogs', () => {
  beforeEach(() => {
    auth.isAuthenticated = () => true
    auth.workerTrustScope = () => ({ userId: 'account-a' })
    mockPreferencesCategory.current = () => 'terminal'
    mockShowWarnToast.mockClear()
    mockOpenPreferences.mockClear()
    mockClosePreferences.mockClear()
    _resetPreferencesDialogLoaderForTest()
  })

  it('discards the open draft when a different session is adopted', async () => {
    const [scope, setScope] = createSignal({ userId: 'account-a' })
    auth.workerTrustScope = scope
    render(() => <UserMenuDialogs />)
    const previous = await screen.findByRole<HTMLInputElement>('textbox', { name: 'terminal' })
    previous.value = '16.75'

    setScope({ userId: 'account-b' })

    const input = screen.getByRole('textbox', { name: 'terminal' })
    expect(previous.isConnected).toBe(false)
    expect(input).toHaveValue('13')
  })

  it('does not load PreferencesDialog until an authenticated user opens Preferences', async () => {
    const [category, setCategory] = createSignal<string | null>(null)
    mockPreferencesCategory.current = category
    const loader = vi.fn(async () => ({
      PreferencesDialog: (props: { category: string }) => (
        <input aria-label={props.category} value="loaded" />
      ),
    }))
    _resetPreferencesDialogLoaderForTest(loader)

    render(() => <UserMenuDialogs />)
    expect(loader).not.toHaveBeenCalled()

    setCategory('appearance')
    const input = await screen.findByRole('textbox', { name: 'appearance' })
    expect(input).toHaveValue('loaded')
    expect(loader).toHaveBeenCalledOnce()
  })

  it('reports a warning toast, closes Preferences, and retries after a load failure', async () => {
    const [category, setCategory] = createSignal<string | null>('devtools')
    mockPreferencesCategory.current = category
    mockClosePreferences.mockImplementation(() => setCategory(null))

    let attempt = 0
    const loader = vi.fn(async () => {
      attempt++
      if (attempt === 1)
        throw new Error('Chunk load failed')
      return {
        PreferencesDialog: (props: { category: string }) => (
          <input aria-label={props.category} value="recovered" />
        ),
      }
    })
    _resetPreferencesDialogLoaderForTest(loader)

    render(() => <UserMenuDialogs />)

    await waitFor(() => {
      expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to open Preferences: Chunk load failed')
    })
    expect(mockClosePreferences).toHaveBeenCalledOnce()
    expect(untrack(category)).toBeNull()

    setCategory('devtools')
    const input = await screen.findByRole('textbox', { name: 'devtools' })
    expect(input).toHaveValue('recovered')
    expect(loader).toHaveBeenCalledTimes(2)
  })

  it('does not load PreferencesDialog while unauthenticated even when a category is requested', async () => {
    const [authenticated, setAuthenticated] = createSignal(false)
    auth.isAuthenticated = authenticated
    mockPreferencesCategory.current = () => 'devtools'
    const loader = vi.fn(async () => ({
      PreferencesDialog: (props: { category: string }) => (
        <input aria-label={props.category} value="loaded" />
      ),
    }))
    _resetPreferencesDialogLoaderForTest(loader)

    render(() => <UserMenuDialogs />)
    expect(loader).not.toHaveBeenCalled()

    setAuthenticated(true)
    const input = await screen.findByRole('textbox', { name: 'devtools' })
    expect(input).toHaveValue('loaded')
    expect(loader).toHaveBeenCalledOnce()
  })

  it('shares one in-flight load when the category changes before the chunk settles', async () => {
    const [category, setCategory] = createSignal<string | null>('appearance')
    mockPreferencesCategory.current = category
    const pending = deferred<{ PreferencesDialog: typeof PreferencesDialog }>()
    const loader = vi.fn(() => pending.promise)
    _resetPreferencesDialogLoaderForTest(loader)

    render(() => <UserMenuDialogs />)
    expect(loader).toHaveBeenCalledOnce()

    setCategory('devtools')
    expect(loader).toHaveBeenCalledOnce()

    pending.resolve({
      PreferencesDialog: (props: { category: string }) => (
        <input aria-label={props.category} value="shared" />
      ),
    })

    const input = await screen.findByRole('textbox', { name: 'devtools' })
    expect(input).toHaveValue('shared')
    expect(loader).toHaveBeenCalledOnce()
  })

  it('falls back to Unknown error when a load rejection has an empty message', async () => {
    const [category, setCategory] = createSignal<string | null>('devtools')
    mockPreferencesCategory.current = category
    mockClosePreferences.mockImplementation(() => setCategory(null))
    _resetPreferencesDialogLoaderForTest(async () => {
      const empty = new Error('placeholder')
      empty.message = ''
      throw empty
    })

    render(() => <UserMenuDialogs />)

    await waitFor(() => {
      expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to open Preferences: Unknown error')
    })
    expect(mockClosePreferences).toHaveBeenCalledOnce()
    expect(untrack(category)).toBeNull()
  })

  it('suppresses failure side effects when Preferences closes before a failing load settles', async () => {
    const [category, setCategory] = createSignal<string | null>('devtools')
    mockPreferencesCategory.current = category
    const pending = deferred<{ PreferencesDialog: typeof PreferencesDialog }>()
    _resetPreferencesDialogLoaderForTest(() => pending.promise)

    render(() => <UserMenuDialogs />)
    setCategory(null)

    pending.reject(new Error('offline'))
    await Promise.resolve()
    await Promise.resolve()

    expect(mockShowWarnToast).not.toHaveBeenCalled()
    expect(mockClosePreferences).not.toHaveBeenCalled()
  })
})

describe('the memory view beside the shell', () => {
  // Only the identity of the store matters here.
  const store = { name: 'store' } as unknown as MemoryStore

  beforeEach(() => {
    auth.isAuthenticated = () => true
    auth.workerTrustScope = () => ({ userId: 'account-a' })
    mockPreferencesCategory.current = () => null
  })

  it('opens at what the caller asks for, and closes', async () => {
    render(() => {
      provideMemory(store)
      return <UserMenuDialogs />
    })
    expect(screen.queryByRole('button')).toBeNull()
    openMemory({ entryId: 'e1' })
    fireEvent.click(await screen.findByRole('button', { name: 'memory at e1' }))
    expect(memoryTarget()).toBeUndefined()
    expect(screen.queryByRole('button')).toBeNull()
  })

  it('closes with the account and with the shell', async () => {
    const [scope, setScope] = createSignal({ userId: 'account-a' })
    auth.workerTrustScope = scope
    const [shell, setShell] = createSignal(true)
    const Shell = () => {
      provideMemory(store)
      return null
    }
    render(() => (
      <>
        <Show when={shell()}><Shell /></Show>
        <UserMenuDialogs />
      </>
    ))
    openMemory()
    await screen.findByRole('button', { name: 'memory at the start' })
    setScope({ userId: 'account-b' })
    expect(memoryTarget()).toBeUndefined()
    openMemory()
    await screen.findByRole('button', { name: 'memory at the start' })
    setShell(false)
    expect(memoryTarget()).toBeUndefined()
    expect(screen.queryByRole('button')).toBeNull()
  })

  it('provides ContextSelectionComposer from memoryShell resolveSelectionDestination to MemoryDialog', async () => {
    mockCapturedSelectionComposer.current = undefined
    const insert = vi.fn()
    const destination = { title: 'Agent 1', insert, formatSourcePath: (path: string) => path }
    const resolveSelectionDestination = vi.fn(() => destination)

    render(() => {
      provideMemory(store)
      provideMemoryShell({
        activeWorkspaces: () => [],
        workspaceTitle: () => undefined,
        workspacesLoaded: () => true,
        repositories: () => [],
        incorporate: () => {},
        resolveSelectionDestination,
      })
      return <UserMenuDialogs />
    })

    openMemory()
    await screen.findByRole('button', { name: 'memory at the start' })

    expect(mockCapturedSelectionComposer.current).toBeTypeOf('function')
    const source = { workerId: 'wk_1' }
    expect(mockCapturedSelectionComposer.current!(source)).toBe(destination)
    expect(resolveSelectionDestination).toHaveBeenCalledWith(source)
  })
})
