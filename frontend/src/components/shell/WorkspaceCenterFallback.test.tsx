// @vitest-environment jsdom
import type { JSX } from 'solid-js'
import { cleanup, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { createTestTabCreation } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { draftGreetings } from './draftGreeting'
import { useLauncher } from './useLauncher'
import { WorkspaceCenterFallback } from './WorkspaceCenterFallback'

// The account tier stays at its defaults; nothing here reads it.
vi.mock('~/api/clients', () => ({
  userClient: {
    listUserSettings: vi.fn().mockResolvedValue({ descriptors: [], values: [] }),
    updateUserSetting: vi.fn().mockResolvedValue({}),
    resetUserSetting: vi.fn().mockResolvedValue({}),
  },
  authClient: {},
}))

afterEach(cleanup)

function createFallbackDeps() {
  const stores = createTestTabStores('ws-test')
  const repoGitStore = createRepoGitStore()
  const drafts = createDraftTabStore()
  const launcher = useLauncher({
    metadata: stores.metadata,
    drafts,
    view: stores.view,
    selection: stores.selection,
    layout: stores.layoutStore,
    activeWorkspace: () => null,
    writable: () => true,
    ready: () => true,
    retry: vi.fn(),
    creation: createTestTabCreation(stores),
    browser: vi.fn(async () => true),
    computer: vi.fn(async () => true),
    selectWorkspace: vi.fn(),
    selectTab: vi.fn(),
    openChildFile: vi.fn(),
    ensureWorkspace: vi.fn(async () => ({ workspaceId: 'ws-auto', tileId: 'tile-auto' })),
    pins: createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      repoGit: repoGitStore,
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    }),
  })
  return {
    launcher,
    view: stores.view,
    repoGitStore,
    activity: () => undefined,
  }
}

/**
 * Mount inside a `PreferencesProvider`, which is where `AppShell` mounts this.
 *
 * The wrapper is not decoration: the theme chooser inside `TabLauncher` reads
 * the preference through `useThemeChooser`, which THROWS outside the provider.
 */
function renderFallback(ui: (deps: ReturnType<typeof createFallbackDeps>) => JSX.Element) {
  const deps = createFallbackDeps()
  return render(() => <PreferencesProvider>{ui(deps)}</PreferencesProvider>)
}

describe('WorkspaceCenterFallback', () => {
  it('renders the New Tab launcher with the theme chooser and utility footer when there is no workspace', () => {
    renderFallback(deps => (
      <WorkspaceCenterFallback noWorkspace bootstrapTimedOut={false} {...deps} />
    ))

    expect(screen.getByTestId('no-workspace-empty-state')).toBeInTheDocument()
    expect(screen.getByTestId('tab-launcher')).toBeInTheDocument()
    expect(draftGreetings).toContain(screen.getByRole('heading', { level: 1 }).textContent)
    expect(screen.getByTestId('launcher-footer')).toBeInTheDocument()
    expect(screen.getByTestId('theme-chooser')).toBeInTheDocument()
    expect(screen.getByRole('radiogroup', { name: 'Theme mode' })).toBeInTheDocument()
    expect(screen.queryByTestId('workspace-bootstrap-failed')).toBeNull()
  })

  it('reports a bootstrap the watchdog gave up on instead of leaving a blank panel', () => {
    renderFallback(deps => (
      <WorkspaceCenterFallback noWorkspace={false} bootstrapTimedOut {...deps} />
    ))

    expect(screen.getByTestId('workspace-bootstrap-failed')).toBeInTheDocument()
    expect(screen.getByText(/state never arrived/i)).toBeInTheDocument()
    expect(screen.queryByTestId('tab-launcher')).toBeNull()
  })

  it('renders nothing while a selected workspace might still be arriving', () => {
    const { container } = renderFallback(deps => (
      <WorkspaceCenterFallback noWorkspace={false} bootstrapTimedOut={false} {...deps} />
    ))

    expect(container.innerHTML).toBe('')
  })

  it('keeps the theme picker out of the bootstrap-failure state', () => {
    // That branch reports an error and offers a reload. Offering a palette there
    // would read as a remedy for a failure it has nothing to do with.
    renderFallback(deps => (
      <WorkspaceCenterFallback noWorkspace={false} bootstrapTimedOut {...deps} />
    ))

    expect(screen.queryByTestId('theme-chooser')).toBeNull()
  })
})
