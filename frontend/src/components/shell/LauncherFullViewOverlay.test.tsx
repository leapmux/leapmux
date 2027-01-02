// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { createTestTabCreation } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { draftGreeting } from './draftGreeting'
import { LauncherFullViewOverlay } from './LauncherFullViewOverlay'
import { useLauncher } from './useLauncher'

const reducedMotion = vi.hoisted(() => ({ value: false }))

vi.mock('~/lib/prefersReducedMotion', () => ({
  prefersReducedMotion: () => reducedMotion.value,
}))

vi.mock('~/api/clients', () => ({
  userClient: {
    listUserSettings: vi.fn().mockResolvedValue({ descriptors: [], values: [] }),
    updateUserSetting: vi.fn().mockResolvedValue({}),
    resetUserSetting: vi.fn().mockResolvedValue({}),
  },
  authClient: {},
}))

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  reducedMotion.value = false
})

function setupOverlay() {
  const stores = createTestTabStores('ws-overlay')
  const repoGitStore = createRepoGitStore()
  const drafts = createDraftTabStore()
  const tileId = stores.layoutStore.focusedTileId()!
  const draft = drafts.openDraft({
    workspaceId: 'ws-overlay',
    tileId,
    mode: 'agent',
  })
  const launcher = useLauncher({
    metadata: stores.metadata,
    drafts,
    view: stores.view,
    selection: stores.selection,
    layout: stores.layoutStore,
    activeWorkspace: () => 'ws-overlay',
    writable: () => true,
    ready: () => true,
    retry: vi.fn(),
    creation: createTestTabCreation(stores),
    browser: vi.fn(async () => true),
    computer: vi.fn(async () => true),
    selectWorkspace: vi.fn(),
    selectTab: vi.fn(),
    openChildFile: vi.fn(),
    pins: createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      repoGit: repoGitStore,
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    }),
  })
  const rendered = render(() => (
    <PreferencesProvider>
      <LauncherFullViewOverlay
        launcher={launcher}
        view={stores.view}
        repoGitStore={repoGitStore}
        activity={() => undefined}
      />
    </PreferencesProvider>
  ))
  return {
    ...rendered,
    launcher,
    draft,
  }
}

describe('LauncherFullViewOverlay', () => {
  it('stays unmounted until expanded, opens without inert, and closes via the Exit full view button on transform transitionend', () => {
    const { launcher, draft } = setupOverlay()

    expect(screen.queryByTestId('launcher-full-view')).toBeNull()

    launcher.expand(draft.id)
    const panel = screen.getByTestId('launcher-full-view')
    expect(panel).toHaveAttribute('data-launcher-overlay-open', 'true')
    expect(screen.getByRole('heading', { level: 1, name: draftGreeting(draft.id) })).toBeInTheDocument()
    expect(panel).not.toHaveAttribute('aria-hidden')
    expect(panel.hasAttribute('inert')).toBe(false)

    // Clicking the top-right close button starts the closing slide and marks the panel inert.
    fireEvent.click(screen.getByTestId('launcher-full-view-close'))
    expect(launcher.expandedDraft()).toBeUndefined()
    expect(panel).toHaveAttribute('data-launcher-overlay-open', 'false')
    expect(panel).toHaveAttribute('aria-hidden', 'true')
    expect(panel.hasAttribute('inert')).toBe(true)

    // Non-transform transitions do not unmount prematurely.
    const opacityEnd = new Event('transitionend', { bubbles: true })
    Object.defineProperty(opacityEnd, 'propertyName', { value: 'opacity' })
    panel.dispatchEvent(opacityEnd)
    expect(screen.getByTestId('launcher-full-view')).toBeInTheDocument()

    // Transform transitionend on the panel unmounts the overlay cleanly.
    const transformEnd = new Event('transitionend', { bubbles: true })
    Object.defineProperty(transformEnd, 'propertyName', { value: 'transform' })
    panel.dispatchEvent(transformEnd)
    expect(screen.queryByTestId('launcher-full-view')).toBeNull()
  })

  it('unmounts via the fallback timeout when transitionend never fires', () => {
    vi.useFakeTimers()
    const { launcher, draft } = setupOverlay()

    launcher.expand(draft.id)
    expect(screen.getByTestId('launcher-full-view')).toBeInTheDocument()

    launcher.collapse(draft.id)
    expect(screen.getByTestId('launcher-full-view')).toHaveAttribute('data-launcher-overlay-open', 'false')

    vi.advanceTimersByTime(500)
    expect(screen.queryByTestId('launcher-full-view')).toBeNull()
  })

  it('unmounts immediately on collapse when reduced motion is preferred', () => {
    reducedMotion.value = true
    const { launcher, draft } = setupOverlay()

    launcher.expand(draft.id)
    expect(screen.getByTestId('launcher-full-view')).toBeInTheDocument()

    launcher.collapse(draft.id)
    expect(screen.queryByTestId('launcher-full-view')).toBeNull()
  })

  it('arms the first slide from false to true and reverses cleanly when re-expanded mid-close', () => {
    vi.useFakeTimers()
    const { launcher, draft } = setupOverlay()

    const observer = new MutationObserver(() => {})
    observer.observe(document.body, {
      subtree: true,
      attributes: true,
      attributeOldValue: true,
      attributeFilter: ['data-launcher-overlay-open'],
    })
    launcher.expand(draft.id)
    const flips = observer.takeRecords().map(record => record.oldValue)
    observer.disconnect()
    expect(flips).toEqual(['false'])

    const panel = screen.getByTestId('launcher-full-view')
    expect(panel).toHaveAttribute('data-launcher-overlay-open', 'true')

    launcher.collapse(draft.id)
    expect(panel).toHaveAttribute('data-launcher-overlay-open', 'false')
    expect(panel.hasAttribute('inert')).toBe(true)

    vi.advanceTimersByTime(100)
    launcher.expand(draft.id)
    expect(panel).toHaveAttribute('data-launcher-overlay-open', 'true')
    expect(panel.hasAttribute('inert')).toBe(false)

    vi.advanceTimersByTime(500)
    expect(screen.getByTestId('launcher-full-view')).toBe(panel)
  })
})
