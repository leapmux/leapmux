import type { LocationChange } from '@solidjs/router'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { createMemoryHistory, MemoryRouter, Route } from '@solidjs/router'
import { cleanup, render, waitFor } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { showWarnToast } from '~/components/common/Toast'
import { hostToasts } from '~/components/common/toastLayer'
import { DEFAULT_NAV_GROUP_ID } from '~/components/settings/navGroups'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { setWorkerTrustScopeReader } from '~/lib/workerTrustScope'
import { collectFiles, frontendRoot, posixRelative } from '~/test-support/sourceTree'
import {
  clearPreferencesTarget,
  closePreferences,
  isPreferencesTopmostDialog,
  openAgentDiagnostics,
  openDevtools,
  openDevtoolsFromNativeMenu,
  openPreferences,
  PreferencesAddress,
  preferencesTarget,
  showPreferencesDialog,
} from './UserMenuState'

vi.mock('~/components/common/Toast', () => ({
  showWarnToast: vi.fn(),
}))

/**
 * A memory history that RECORDS what the router writes to it.
 *
 * The push-or-replace choice is the whole behaviour here, and the address
 * alone cannot show it: an open that pushed and an open that replaced leave
 * the same string in `get()`. Only the write says which happened.
 */
function mountAddress(start = '/') {
  const base = createMemoryHistory()
  if (start !== '/')
    base.set({ value: start, replace: true })
  const writes: { value: string, replace: boolean }[] = []
  const history = {
    ...base,
    set(change: LocationChange) {
      writes.push({ value: change.value, replace: change.replace === true })
      base.set(change)
    },
  }
  const result = render(() => (
    <MemoryRouter history={history}>
      <Route path="/" component={PreferencesAddress} />
    </MemoryRouter>
  ))
  return { ...result, history, writes }
}

describe('preferences address', () => {
  afterEach(cleanup)

  // The deep link. Preferences is reachable by address, so a pasted or
  // bookmarked link opens the dialog on the section it specifies.
  it('guides the native menu to a workspace when Preferences is unavailable', async () => {
    vi.mocked(showWarnToast).mockClear()
    openDevtoolsFromNativeMenu()
    expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('Open a connected workspace to use developer tools')

    const address = mountAddress()
    openDevtoolsFromNativeMenu()
    await waitFor(() => expect(showPreferencesDialog()).toBe('devtools'))
    expect(showWarnToast).toHaveBeenCalledTimes(1)
    address.unmount()

    openDevtoolsFromNativeMenu()
    expect(showWarnToast).toHaveBeenCalledTimes(2)
  })

  it('opens on the category the address specifies', () => {
    mountAddress('/?prefs=admin-email')
    expect(showPreferencesDialog()).toBe('admin-email')
  })

  it('is closed while the address carries no category', () => {
    mountAddress()
    expect(showPreferencesDialog()).toBeNull()
  })

  // `?prefs=` carries no category, so it means the same as no parameter. The
  // router drops an empty value of its own, so this address can only be typed
  // by hand -- and an empty string is not a NAV_GROUPS id, so treating it as
  // one opens the dialog on a section that does not exist.
  it('is closed while the parameter carries an empty value', () => {
    mountAddress('/?prefs=')
    expect(showPreferencesDialog()).toBeNull()
  })

  // The three no-argument callers -- the user menu, the $mod+, shortcut and
  // the desktop menu item -- all reach this branch.
  it('opens the default group when a caller asks for no section', async () => {
    const { history, writes } = mountAddress()

    openPreferences()

    await waitFor(() => expect(showPreferencesDialog()).toBe(DEFAULT_NAV_GROUP_ID))
    expect(history.get()).toBe(`/?prefs=${DEFAULT_NAV_GROUP_ID}`)
    // PUSHED, which is what gives the Back button something to close.
    expect(writes).toEqual([
      { value: `/?prefs=${DEFAULT_NAV_GROUP_ID}`, replace: false },
    ])
  })

  it('closes when the browser goes back', async () => {
    const { history } = mountAddress()
    openPreferences('appearance')
    await waitFor(() => expect(showPreferencesDialog()).toBe('appearance'))

    history.back()

    await waitFor(() => expect(showPreferencesDialog()).toBeNull())
    expect(history.get()).toBe('/')
  })

  // Browsing the sections must not fill the history: the section is part of
  // one address rather than a page of its own.
  it('replaces the entry when it moves an open dialog to another section', async () => {
    const { history, writes } = mountAddress()
    openPreferences()
    await waitFor(() => expect(showPreferencesDialog()).toBe(DEFAULT_NAV_GROUP_ID))

    openPreferences('notifications')

    await waitFor(() => expect(showPreferencesDialog()).toBe('notifications'))
    expect(writes.map(w => w.replace)).toEqual([false, true])
    expect(history.get()).toBe('/?prefs=notifications')
  })

  // The close matches the open. Writing the plain address again would leave a
  // second copy of the page the user is already on in the history, and every
  // open-and-close would add one more Back press that does nothing.
  it('steps back over the entry it pushed when it closes', async () => {
    const { history, writes } = mountAddress()
    openPreferences('account')
    await waitFor(() => expect(showPreferencesDialog()).toBe('account'))

    closePreferences()

    await waitFor(() => expect(showPreferencesDialog()).toBeNull())
    expect(history.get()).toBe('/')
    expect(writes).toHaveLength(1)
  })

  // A deep link owns no entry of this app's making. Stepping back there leads
  // to another site, or -- as here, where it is the first entry -- nowhere at
  // all, which would leave the dialog open with no way to dismiss it.
  it('removes the parameter in place when it did not push the entry', async () => {
    const { history, writes } = mountAddress('/?prefs=account')
    expect(showPreferencesDialog()).toBe('account')

    closePreferences()

    await waitFor(() => expect(showPreferencesDialog()).toBeNull())
    expect(history.get()).toBe('/')
    expect(writes).toEqual([
      { value: '/', replace: true },
    ])
  })

  // The claim on a pushed entry belongs to the tree that made it. This
  // registration unmounts under a running app -- the app-root ErrorBoundary
  // tears its subtree down when it catches, and the desktop launcher does the
  // same when the connection drops -- and the tree that comes back pushed
  // nothing. A claim that outlives the unmount makes the next close step back
  // over an entry that this app never wrote, which leads to another site and
  // leaves the dialog open.
  it('drops its claim on the pushed entry when the router goes away', async () => {
    const first = mountAddress()
    openPreferences('account')
    await waitFor(() => expect(showPreferencesDialog()).toBe('account'))

    first.unmount()

    const { history, writes } = mountAddress('/?prefs=account')
    expect(showPreferencesDialog()).toBe('account')

    closePreferences()

    await waitFor(() => expect(showPreferencesDialog()).toBeNull())
    expect(history.get()).toBe('/')
    expect(writes).toEqual([
      { value: '/', replace: true },
    ])
  })

  it('keeps the other search parameters', async () => {
    const { history } = mountAddress('/?tab=logs')

    openPreferences('appearance')
    await waitFor(() => expect(history.get()).toBe('/?tab=logs&prefs=appearance'))

    closePreferences()
    await waitFor(() => expect(history.get()).toBe('/?tab=logs'))
  })

  // The desktop launcher registers the Apple-menu item for the whole session,
  // and it runs before the app connects -- where there is no Router, and no
  // mount of the dialog either.
  it('does nothing while no Router is mounted', () => {
    expect(showPreferencesDialog()).toBeNull()
    openPreferences('appearance')
    closePreferences()
    expect(showPreferencesDialog()).toBeNull()
  })

  it('stores preferencesTarget for devtools and agents and clears it on category change, closePreferences, and trust-scope abort', async () => {
    mountAddress()
    const controller = new AbortController()
    const clearScopeReader = setWorkerTrustScopeReader(() => ({
      userId: 'u-1',
      storageAccount: storageAccountFor(TEST_HUB, 'u-1'),
      generation: 1,
      signal: controller.signal,
    }))
    try {
      openDevtools('w-remote')
      await waitFor(() => expect(showPreferencesDialog()).toBe('devtools'))
      expect(preferencesTarget('devtools')).toBe('w-remote')
      expect(preferencesTarget('agents')).toBeNull()

      closePreferences()
      await waitFor(() => expect(showPreferencesDialog()).toBeNull())
      expect(preferencesTarget('devtools')).toBeNull()

      openAgentDiagnostics('w-agent-1')
      await waitFor(() => expect(showPreferencesDialog()).toBe('agents'))
      expect(preferencesTarget('agents')).toBe('w-agent-1')
      expect(preferencesTarget('devtools')).toBeNull()

      openPreferences('appearance')
      await waitFor(() => expect(showPreferencesDialog()).toBe('appearance'))
      expect(preferencesTarget('agents')).toBeNull()

      openDevtools('desktop')
      expect(preferencesTarget('devtools')).toBe('desktop')
      controller.abort()
      expect(preferencesTarget('devtools')).toBeNull()

      clearPreferencesTarget()
    }
    finally {
      clearScopeReader()
    }
  })

  it('reports isPreferencesTopmostDialog true only when Preferences is open and last in OPEN_DIALOG_SELECTOR order', async () => {
    mountAddress()
    expect(isPreferencesTopmostDialog()).toBe(false)

    const prefsDialog = document.createElement('dialog')
    const confirmDialog = document.createElement('dialog')
    const sheet = document.createElement('div')
    try {
      // Sole Preferences dialog open -> true.
      openPreferences('appearance')
      await waitFor(() => expect(showPreferencesDialog()).toBe('appearance'))
      prefsDialog.setAttribute('open', '')
      prefsDialog.setAttribute('data-testid', 'preferences-dialog')
      document.body.appendChild(prefsDialog)
      expect(isPreferencesTopmostDialog()).toBe(true)

      // Stacked native <dialog open> after Preferences -> false.
      confirmDialog.setAttribute('open', '')
      document.body.appendChild(confirmDialog)
      expect(isPreferencesTopmostDialog()).toBe(false)
      confirmDialog.remove()
      expect(isPreferencesTopmostDialog()).toBe(true)

      // Stacked non-native [role="dialog"] (e.g. TabSheet) after Preferences -> false.
      sheet.setAttribute('role', 'dialog')
      document.body.appendChild(sheet)
      expect(isPreferencesTopmostDialog()).toBe(false)
      sheet.remove()
      expect(isPreferencesTopmostDialog()).toBe(true)

      // Closing Preferences -> false even if DOM element remains.
      closePreferences()
      await waitFor(() => expect(showPreferencesDialog()).toBeNull())
      expect(isPreferencesTopmostDialog()).toBe(false)
    }
    finally {
      confirmDialog.remove()
      sheet.remove()
      prefsDialog.remove()
    }
  })

  it('uses toastLayer open order so an earlier-DOM modal opened above Preferences returns false', async () => {
    mountAddress()
    const earlierDialog = document.createElement('dialog')
    const prefsDialog = document.createElement('dialog')
    earlierDialog.setAttribute('open', '')
    prefsDialog.setAttribute('open', '')
    prefsDialog.setAttribute('data-testid', 'preferences-dialog')
    // Earlier DOM node, but opened AFTER Preferences.
    document.body.appendChild(earlierDialog)
    document.body.appendChild(prefsDialog)
    let releasePrefs: (() => void) | undefined
    let releaseEarlier: (() => void) | undefined
    try {
      openPreferences('appearance')
      await waitFor(() => expect(showPreferencesDialog()).toBe('appearance'))
      releasePrefs = hostToasts(prefsDialog)
      expect(isPreferencesTopmostDialog()).toBe(true)

      releaseEarlier = hostToasts(earlierDialog)
      expect(isPreferencesTopmostDialog()).toBe(false)

      releaseEarlier()
      releaseEarlier = undefined
      expect(isPreferencesTopmostDialog()).toBe(true)
    }
    finally {
      releaseEarlier?.()
      releasePrefs?.()
      earlierDialog.remove()
      prefsDialog.remove()
    }
  })
})

/**
 * Where the registration mounts, pinned rather than left to a reviewer.
 *
 * Neither half fails loudly on its own. Every case above mounts
 * `PreferencesAddress` itself, so removing the one production mount leaves
 * this file green while `openPreferences` does nothing anywhere in the app --
 * the user menu item, the $mod+, shortcut and the desktop Apple-menu item all
 * stop opening Preferences, and no unit test says a word. A SECOND mount is
 * the other failure: the registration is one module-level signal, so the
 * second one replaces the first, and the copy that survives is whichever
 * subtree rendered last.
 *
 * A source scan rather than a render: mounting is a fact about the app tree,
 * and rendering the real root here would need the whole provider stack, the
 * router and the platform bridge. The same shape as the guard in
 * `ElevationPromptHost.test.tsx`, which pins the sibling registration.
 */
describe('PreferencesAddress mounting', () => {
  const srcRoot = join(frontendRoot, 'src')
  // A JSX MOUNT, never the bare name: this module defines the component and
  // several files carry prose about it, and neither is a mount.
  const MOUNT = /<PreferencesAddress[\s/>]/

  it('mounts once, at the app root, inside the Router', () => {
    const mounts = collectFiles(srcRoot, {
      matches: name => (name.endsWith('.ts') || name.endsWith('.tsx')) && !name.includes('.test.'),
      alsoSkip: new Set(['generated']),
    })
      .filter(file => MOUNT.test(readFileSync(file, 'utf-8')))
      .map(file => posixRelative(frontendRoot, file))
      .sort()

    expect(
      mounts,
      'The Preferences address registration mounts ONCE, in src/app.tsx, inside '
      + 'the Router. Without it every entry point to Preferences does nothing; '
      + 'a second mount replaces the first registration.',
    ).toEqual(['src/app.tsx'])
  })
})
