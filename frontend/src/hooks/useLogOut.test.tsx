import type { LogOut } from './useLogOut'
import type { AuthState } from '~/context/AuthContext'
import type { PreferencesState } from '~/context/PreferencesContext'
import type { LogOutAnswer, LogOutPrompter } from '~/lib/logOutPrompt'
import { cleanup, render } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AuthProvider, useAuth } from '~/context/AuthContext'
import { PreferencesProvider, usePreferences } from '~/context/PreferencesContext'
import {
  flushStorageWrites,
  localStorageLoad,
  localStorageStore,
  PREFIX_EDITOR_DRAFT,
  storageAccountFor,
} from '~/lib/browserStorage'
import { updateKvTransaction } from '~/lib/browserStorageDb'
import { hubOrigin } from '~/lib/hubSite'
import { setLogOutPrompter } from '~/lib/logOutPrompt'
import { deferred, untilTrue } from '~/test-support/async'
import { useTestStorage } from '~/test-support/persistentStorage'
import { resetSystemInfoMock } from '~/test-support/systemInfoMock'
import { useLogOut } from './useLogOut'
import { usePreferencesForIdentity } from './usePreferencesForIdentity'

// The whole path of a sign-out, from the control to the database: the real auth
// context, the real preferences, and the real storage. Only the dialog and the Hub
// are doubles.
useTestStorage()

const hub = vi.hoisted(() => ({
  getCurrentUser: vi.fn(),
  login: vi.fn(),
  logout: vi.fn(),
}))
vi.mock('~/api/clients', () => ({
  authClient: hub,
  systemClient: {
    getSystemInfo: vi.fn().mockResolvedValue({}),
  },
  userClient: {
    listUserSettings: vi.fn().mockResolvedValue({ descriptors: [], values: [] }),
  },
}))
vi.mock('~/api/workerRpc', () => ({
  channelManager: {
    closeAll: vi.fn(),
  },
}))
vi.mock('~/api/platformBridge', () => ({
  desktopFetch: vi.fn(),
  desktopHub: () => null,
  getCapabilities: () => ({ mode: 'web', localWorker: false }),
  isTauriApp: () => false,
  platformBridge: {
    setWorkerTrustScope: () => () => {},
    onDesktopResetStatusChange: () => () => {},
    resetTunnels: vi.fn().mockResolvedValue(undefined),
    resetLocalWorker: vi.fn().mockResolvedValue(undefined),
  },
}))
vi.mock('~/lib/systemInfo', async () => (await import('~/test-support/systemInfoMock')).systemInfoMock)

const DRAFT = `${PREFIX_EDITOR_DRAFT}agent-1` as const

interface App {
  auth: AuthState
  prefs: PreferencesState
  logOut: LogOut
}

function sessionOf(id: string) {
  return {
    sessionReport: {
      user: { id, username: id, isAdmin: false },
    },
  }
}

async function mountSignedIn(id = 'alice'): Promise<App> {
  hub.getCurrentUser.mockResolvedValue(sessionOf(id))
  const app = {} as App
  const Capture = () => {
    app.auth = useAuth()
    app.prefs = usePreferences()
    app.logOut = useLogOut()
    usePreferencesForIdentity()
    return null
  }
  render(() => (
    <AuthProvider>
      <PreferencesProvider>
        <Capture />
      </PreferencesProvider>
    </AuthProvider>
  ))
  await untilTrue(() => app.auth.user() !== null)
  return app
}

async function signInAgain(app: App, id = 'alice'): Promise<void> {
  hub.login.mockResolvedValue(sessionOf(id))
  await app.auth.login(id, 'pw')
}

/** The rows of the drafts on disk for one account. */
async function storedDrafts(id = 'alice'): Promise<number> {
  await flushStorageWrites()
  const prefix = `leapmux:u:${encodeURIComponent(storageAccountFor(hubOrigin(), id))}:${PREFIX_EDITOR_DRAFT}`
  return (await updateKvTransaction(tx => tx.keysWithPrefix(prefix))).length
}

function answerWith(answer: LogOutAnswer | null) {
  const prompter = vi.fn<LogOutPrompter>(async () => answer)
  setLogOutPrompter(prompter)
  return prompter
}

beforeEach(() => {
  resetSystemInfoMock()
  hub.getCurrentUser.mockReset()
  hub.login.mockReset()
  hub.logout.mockReset().mockResolvedValue({})
})

afterEach(() => {
  cleanup()
  setLogOutPrompter(null)
})

describe('useLogOut', () => {
  it('keeps an unsent message when the user does not ask for the deletion', async () => {
    const app = await mountSignedIn()
    await localStorageStore(DRAFT, { content: 'unsent' }).durable
    answerWith({ deleteData: false, remember: false })

    await expect(app.logOut.run()).resolves.toBe(true)

    expect(app.auth.user()).toBeNull()
    await signInAgain(app)
    await expect(localStorageLoad(DRAFT)).resolves.toEqual({ content: 'unsent' })
    expect(app.prefs.dataAtLogOut()).toBe('ask')
  })

  it('deletes what the end of the account saves, and only the data of that account', async () => {
    const bob = await mountSignedIn('bob')
    await localStorageStore(DRAFT, { content: 'of bob' }).durable
    expect(bob.auth.user()?.id).toBe('bob')
    cleanup()
    const app = await mountSignedIn('alice')
    app.auth.onAccountEnd(() => {
      localStorageStore(DRAFT, { content: 'saved by the unmount' })
      void flushStorageWrites()
    })
    answerWith({ deleteData: true, remember: false })

    await expect(app.logOut.run()).resolves.toBe(true)

    await signInAgain(app)
    await expect(localStorageLoad(DRAFT)).resolves.toBeUndefined()
    expect(await storedDrafts('alice')).toBe(0)
    expect(await storedDrafts('bob')).toBe(1)
  })

  it('remembers the choice across the deletion, and applies it to the next sign-out without a dialog', async () => {
    const app = await mountSignedIn()
    const prompter = answerWith({ deleteData: true, remember: true })
    expect(app.logOut.asks()).toBe(true)
    await app.logOut.run()
    expect(prompter).toHaveBeenCalledOnce()

    await signInAgain(app)
    expect(app.prefs.dataAtLogOut()).toBe('delete')
    expect(app.logOut.asks()).toBe(false)
    await localStorageStore(DRAFT, { content: 'unsent' }).durable
    await expect(app.logOut.run()).resolves.toBe(true)
    expect(prompter).toHaveBeenCalledOnce()
    await signInAgain(app)
    await expect(localStorageLoad(DRAFT)).resolves.toBeUndefined()

    // The user changes the setting in Preferences.
    app.prefs.setDataAtLogOut('ask')
    await app.logOut.run()
    expect(prompter).toHaveBeenCalledTimes(2)
  })

  it('remembers to keep the data', async () => {
    const app = await mountSignedIn()
    answerWith({ deleteData: false, remember: true })
    await app.logOut.run()
    await signInAgain(app)
    expect(app.prefs.dataAtLogOut()).toBe('keep')
  })

  it('stores nothing and stays signed in when the user cancels', async () => {
    const app = await mountSignedIn()
    answerWith(null)

    await expect(app.logOut.run()).resolves.toBe(false)

    expect(hub.logout).not.toHaveBeenCalled()
    expect(app.auth.user()?.id).toBe('alice')
    expect(app.prefs.dataAtLogOut()).toBe('ask')
  })

  it('does not apply the answer to a session that began while the dialog was open', async () => {
    const app = await mountSignedIn()
    const answer = deferred<LogOutAnswer | null>()
    setLogOutPrompter(() => answer.promise)
    const result = app.logOut.run()

    await signInAgain(app)
    answer.resolve({ deleteData: true, remember: true })

    await expect(result).resolves.toBe(false)
    expect(hub.logout).not.toHaveBeenCalled()
    expect(app.prefs.dataAtLogOut()).toBe('ask')
  })

  it('runs one sign-out for two clicks, and asks again after a cancel', async () => {
    const app = await mountSignedIn()
    const first = deferred<LogOutAnswer | null>()
    const prompter = vi.fn<LogOutPrompter>()
      .mockReturnValueOnce(first.promise)
      .mockResolvedValueOnce({ deleteData: false, remember: false })
    setLogOutPrompter(prompter)

    const one = app.logOut.run()
    const two = app.logOut.run()
    await vi.waitFor(() => expect(prompter).toHaveBeenCalledOnce())
    first.resolve(null)
    await expect(Promise.all([one, two])).resolves.toEqual([false, false])

    await expect(app.logOut.run()).resolves.toBe(true)
    expect(prompter).toHaveBeenCalledTimes(2)
    expect(hub.logout).toHaveBeenCalledOnce()
  })
})
