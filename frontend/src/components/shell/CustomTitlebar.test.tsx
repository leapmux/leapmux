import type { ExternalApp, WindowMode } from '~/api/platformBridge'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { beforeAll, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { openWebInspector, quitApp, windowClose, windowExitFullscreen, windowMinimize, windowToggleMaximize } from '~/api/platformBridge'
import { localStorageClearForTests } from '~/lib/browserStorage'
import { resetPageTitleForTests, setDashboardTitle, setPageTitle, setWorkspaceTitle } from '~/lib/pageTitle'
import { activateBindings, slotKeybindings, unbindAll } from '~/lib/shortcuts/keybindings'

import { editorApp } from '~/test-support/externalAppFixtures'
/// <reference types="vitest/globals" />
import { withPreferences } from '~/test-support/preferencesProvider'
import { CustomTitlebar } from './CustomTitlebar'

// Hoisted so the vi.mock factories below can close over them — vi.mock
// runs above any top-level `const` in the file.
const { initialMode, setShowAboutDialog, setShowTroubleshootingDialog, runtimeLocalSolo, runtimeLocalWorkerId, detectedApps } = vi.hoisted(() => ({
  initialMode: { value: 'normal' as WindowMode },
  setShowAboutDialog: vi.fn(),
  setShowTroubleshootingDialog: vi.fn(),
  runtimeLocalSolo: { value: false },
  runtimeLocalWorkerId: { value: '' },
  detectedApps: { value: [] as ExternalApp[] },
}))

vi.mock('~/lib/shortcuts/platform', () => ({
  getPlatform: () => 'linux',
  isMac: () => false,
}))

vi.mock('~/lib/systemInfo', () => ({
  isDesktopApp: () => true,
  isSystemInfoLoaded: () => true,
  isCaptchaEnabled: () => false,
}))

vi.mock('~/api/platformBridge', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/platformBridge')>()
  return {
    ...actual,
    desktopHub: () => null,
    localWorkerId: (caps: { localWorker?: boolean } | undefined = actual.getCapabilities()) => (caps?.localWorker
      ? runtimeLocalWorkerId.value
      : ''),
    getRuntimeState: () => Promise.resolve({
      shellMode: runtimeLocalSolo.value ? 'solo' : 'distributed',
      connected: true,
      hubUrl: '',
      localWorkerRunning: Boolean(runtimeLocalWorkerId.value),
      localWorkerId: runtimeLocalWorkerId.value,
      capabilities: {
        mode: runtimeLocalSolo.value ? 'tauri-desktop-solo' : 'tauri-desktop-distributed',
        tunnels: true,
        localWorker: !runtimeLocalSolo.value,
        appControl: true,
        windowControl: true,
        systemPermissions: true,
        localSolo: runtimeLocalSolo.value,
      },
    }),
    observeWindowMode: (onChange: (mode: WindowMode) => void) => {
      onChange(initialMode.value)
      return () => {}
    },
    openWebInspector: vi.fn(),
    platformBridge: {
      ...actual.platformBridge,
      listExternalApps: () => Promise.resolve(detectedApps.value),
      openInExternalApp: vi.fn(() => Promise.resolve()),
    },
    quitApp: vi.fn(),
    windowClose: vi.fn(() => Promise.resolve()),
    windowMinimize: vi.fn(() => Promise.resolve()),
    windowToggleMaximize: vi.fn(() => Promise.resolve()),
    windowExitFullscreen: vi.fn(() => Promise.resolve()),
  }
})

vi.mock('~/components/shell/UserMenuItems', () => ({
  AppAboutMenuItem: () => (
    <button role="menuitem" onClick={() => setShowAboutDialog(true)}>About LeapMux Desktop…</button>
  ),
  AppTroubleshootingMenuItem: () => (
    <button role="menuitem" onClick={() => setShowTroubleshootingDialog(true)}>Troubleshooting…</button>
  ),
  UserMenuItems: () => (
    <>
      <button role="menuitem">Profile...</button>
      <button role="menuitem" onClick={() => setShowAboutDialog(true)}>About LeapMux Desktop…</button>
      <button role="menuitem">Preferences…</button>
      <button role="menuitem">Switch Mode…</button>
      <button role="menuitem">Log Out</button>
    </>
  ),
}))
vi.mock('~/components/shell/UserMenuState', () => ({
  setShowAboutDialog,
  setShowTroubleshootingDialog,
}))

// Stub native Popover API (jsdom doesn't implement it).
beforeAll(() => {
  HTMLElement.prototype.showPopover = vi.fn()
  HTMLElement.prototype.hidePopover = vi.fn()
  HTMLElement.prototype.togglePopover = function (this: HTMLElement): boolean {
    // Emulate the toggle event so DropdownMenu's state tracker reacts.
    const event = new Event('toggle')
    Object.defineProperty(event, 'newState', { value: 'open' })
    this.dispatchEvent(event)
    return true
  }
})

beforeEach(() => {
  vi.clearAllMocks()
  resetPageTitleForTests()
  initialMode.value = 'normal'
})

function renderTitlebar(localWorkingDir?: () => string | undefined) {
  return render(withPreferences(() => (
    <CustomTitlebar
      onToggleLeftSidebar={() => {}}
      onToggleRightSidebar={() => {}}
      leftSidebarVisible
      rightSidebarVisible
      {...(localWorkingDir !== undefined
        ? { localWorkingDir }
        : {})}
    />
  )))
}

function renderMinimalTitlebar() {
  return render(withPreferences(() => (
    <CustomTitlebar variant="minimal" />
  )))
}

function getMenuItemLabels(container: HTMLElement) {
  const popover = container.querySelector('[data-testid="app-menu"]')
  expect(popover).not.toBeNull()
  const items = popover!.querySelectorAll<HTMLButtonElement>('button[role="menuitem"]')
  return Array.from(items, el => el.textContent?.trim() ?? '')
}

function clickMenuItem(labelPrefix: string, renderFn = renderTitlebar) {
  const { container } = renderFn()
  const popover = container.querySelector('[data-testid="app-menu"]')!
  const items = Array.from(popover.querySelectorAll<HTMLButtonElement>('button[role="menuitem"]'))
  const match = items.find(el => (el.textContent ?? '').trim().startsWith(labelPrefix))
  if (!match)
    throw new Error(`menuitem not found for "${labelPrefix}"`)
  fireEvent.click(match)
  return container
}

describe('CustomTitlebar hamburger menu', () => {
  it('renders the hamburger trigger on Linux desktop', () => {
    renderTitlebar()
    expect(screen.getByTestId('app-menu-trigger')).toBeInTheDocument()
  })

  it('dropdown exposes merged account and app items', () => {
    const { container } = renderTitlebar()
    const labels = getMenuItemLabels(container)
    expect(labels).toEqual([
      'Profile...',
      'About LeapMux Desktop…',
      'Preferences…',
      'Switch Mode…',
      'Log Out',
      'Minimize',
      'Maximize',
      'Open Web Inspector',
      expect.stringMatching(/^Quit/),
    ])
  })

  it('quit invokes quitApp', () => {
    clickMenuItem('Quit')
    expect(quitApp).toHaveBeenCalledTimes(1)
  })

  it('minimize invokes windowMinimize', () => {
    clickMenuItem('Minimize')
    expect(windowMinimize).toHaveBeenCalledTimes(1)
  })

  it('maximize invokes windowToggleMaximize', () => {
    clickMenuItem('Maximize')
    expect(windowToggleMaximize).toHaveBeenCalledTimes(1)
  })

  // The account settings load after the titlebar mounts, so the first hint is the default key.
  it('shows the key of a command that the user changed after the menu mounted', () => {
    onTestFinished(() => unbindAll())
    activateBindings(slotKeybindings('core', []), 'core')
    const { container } = renderTitlebar()
    expect(getMenuItemLabels(container)).toContain('QuitCtrl+Q')
    activateBindings(slotKeybindings('core', [
      { key: 'F8', command: 'app.quit' },
      { key: '', command: 'app.openWebInspector' },
    ]), 'core')
    expect(getMenuItemLabels(container)).toEqual(expect.arrayContaining(['QuitF8', 'Open Web Inspector']))
  })

  it('about… sets the about-dialog signal', () => {
    setShowAboutDialog.mockClear()
    clickMenuItem('About LeapMux Desktop')
    expect(setShowAboutDialog).toHaveBeenCalledWith(true)
  })

  it('open Web Inspector invokes openWebInspector', () => {
    clickMenuItem('Open Web Inspector')
    expect(openWebInspector).toHaveBeenCalledTimes(1)
  })

  it('menu item reads "Restore" when the window is maximized', () => {
    initialMode.value = 'maximized'
    const { container } = renderTitlebar()
    const labels = getMenuItemLabels(container)
    expect(labels).toContain('Restore')
    expect(labels).not.toContain('Maximize')
  })

  it('right-side window-control button title switches between Maximize and Restore', () => {
    initialMode.value = 'maximized'
    renderTitlebar()
    // The Linux window-controls cluster exposes the maximize/restore button via aria-label.
    expect(screen.getByLabelText('Restore')).toBeInTheDocument()
    expect(screen.queryByLabelText('Maximize')).toBeNull()
  })

  it('menu item reads "Exit Full Screen" and exits fullscreen when the window is fullscreen', () => {
    initialMode.value = 'fullscreen'
    clickMenuItem('Exit Full Screen')
    // Must route to setFullscreen(false); toggleMaximize can't leave fullscreen.
    expect(windowExitFullscreen).toHaveBeenCalledTimes(1)
    expect(windowToggleMaximize).not.toHaveBeenCalled()
  })

  it('right-side window-control button relabels to "Exit Full Screen" in fullscreen and exits it', () => {
    initialMode.value = 'fullscreen'
    renderTitlebar()
    expect(screen.queryByLabelText('Maximize')).toBeNull()
    const button = screen.getByLabelText('Exit Full Screen')
    fireEvent.click(button)
    expect(windowExitFullscreen).toHaveBeenCalledTimes(1)
    expect(windowToggleMaximize).not.toHaveBeenCalled()
  })
})

describe('CustomTitlebar minimal variant', () => {
  it('renders the minimal app and window menu', () => {
    const { container } = renderMinimalTitlebar()
    expect(screen.getByTestId('app-menu-trigger')).toBeInTheDocument()
    expect(getMenuItemLabels(container)).toEqual([
      'About LeapMux Desktop…',
      'Troubleshooting…',
      'Minimize',
      'Maximize',
      'Open Web Inspector',
      expect.stringMatching(/^Quit/),
    ])
  })

  it('omits workspace and account actions', () => {
    const { container } = renderMinimalTitlebar()
    const text = container.textContent ?? ''
    expect(text).not.toContain('Switch Mode')
    expect(text).not.toContain('Preferences')
    expect(text).not.toContain('Profile')
    expect(text).not.toContain('Log Out')
    expect(container.querySelector('[data-testid="open-in-app"]')).toBeNull()
    expect(container.querySelector('button[aria-label^="Toggle Left Sidebar"]')).toBeNull()
    expect(container.querySelector('button[aria-label^="Toggle Right Sidebar"]')).toBeNull()
  })

  it('about sets the about-dialog signal', () => {
    clickMenuItem('About LeapMux Desktop', renderMinimalTitlebar)
    expect(setShowAboutDialog).toHaveBeenCalledWith(true)
  })

  it('troubleshooting sets the troubleshooting-dialog signal', () => {
    clickMenuItem('Troubleshooting', renderMinimalTitlebar)
    expect(setShowTroubleshootingDialog).toHaveBeenCalledWith(true)
  })

  it('window menu actions invoke desktop APIs', () => {
    clickMenuItem('Minimize', renderMinimalTitlebar)
    expect(windowMinimize).toHaveBeenCalledTimes(1)

    clickMenuItem('Maximize', renderMinimalTitlebar)
    expect(windowToggleMaximize).toHaveBeenCalledTimes(1)

    clickMenuItem('Open Web Inspector', renderMinimalTitlebar)
    expect(openWebInspector).toHaveBeenCalledTimes(1)

    clickMenuItem('Quit', renderMinimalTitlebar)
    expect(quitApp).toHaveBeenCalledTimes(1)
  })

  it('right-side window controls include minimize, maximize, and close', () => {
    renderMinimalTitlebar()
    fireEvent.click(screen.getByLabelText('Minimize'))
    expect(windowMinimize).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByLabelText('Maximize'))
    expect(windowToggleMaximize).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByLabelText('Close'))
    expect(windowClose).toHaveBeenCalledTimes(1)
  })
})

describe('CustomTitlebar open-in-app slot', () => {
  beforeEach(() => {
    runtimeLocalSolo.value = false
    runtimeLocalWorkerId.value = ''
    detectedApps.value = []
    localStorageClearForTests()
  })

  it('hides the open-in-app button when not in solo mode (e.g. web)', async () => {
    runtimeLocalSolo.value = false
    detectedApps.value = [
      editorApp('vscode', 'Visual Studio Code'),
    ]
    const { container } = renderTitlebar(() => '/home/u/proj')
    await new Promise(r => setTimeout(r, 0))
    expect(container.querySelector('[data-testid="open-in-app"]')).toBeNull()
  })

  it('shows the open-in-app button before the left-sidebar toggle in solo mode', async () => {
    runtimeLocalSolo.value = true
    detectedApps.value = [
      editorApp('vscode', 'Visual Studio Code'),
    ]
    const { container } = renderTitlebar(() => '/home/u/proj')
    const button = await screen.findByTestId('open-in-app')
    const sidebarToggle = container.querySelector('button[aria-label^="Toggle Left Sidebar"]')
    expect(sidebarToggle).not.toBeNull()
    // Render order: open-in-app first, then the left-sidebar toggle.
    const cmp = button.compareDocumentPosition(sidebarToggle!)
    expect(cmp & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('shows the open-in-app button for Distributed local Worker tabs and hides it when localWorkingDir is absent', async () => {
    runtimeLocalSolo.value = false
    runtimeLocalWorkerId.value = 'dist-local'
    detectedApps.value = [
      editorApp('vscode', 'Visual Studio Code'),
    ]

    const local = renderTitlebar(() => '/home/u/proj')
    await screen.findByTestId('open-in-app')
    local.unmount()

    const remote = renderTitlebar(() => undefined)
    await new Promise(r => setTimeout(r, 0))
    expect(remote.container.querySelector('[data-testid="open-in-app"]')).toBeNull()
  })
})

describe('CustomTitlebar title text', () => {
  it('displays the reactive pageTitle matching document.title across workspace, tab, and dashboard changes', () => {
    renderTitlebar()
    const titleEl = screen.getByTestId('titlebar-title')
    expect(titleEl).toHaveTextContent('LeapMux Web')

    setWorkspaceTitle('LeapMux', 'Fix window title')
    expect(titleEl).toHaveTextContent('Fix window title · LeapMux – LeapMux Web')
    expect(titleEl.textContent).toBe(document.title)

    setWorkspaceTitle('LeapMux')
    expect(titleEl).toHaveTextContent('LeapMux – LeapMux Web')
    expect(titleEl.textContent).toBe(document.title)

    setDashboardTitle()
    expect(titleEl).toHaveTextContent('Dashboard – LeapMux Web')
    expect(titleEl.textContent).toBe(document.title)
  })

  it('displays the same reactive pageTitle in the minimal variant', () => {
    setPageTitle('Login')
    renderMinimalTitlebar()
    const titleEl = screen.getByTestId('titlebar-title')
    expect(titleEl).toHaveTextContent('Login – LeapMux Web')
    expect(titleEl.textContent).toBe(document.title)

    setPageTitle('')
    expect(titleEl).toHaveTextContent('LeapMux Web')
    expect(titleEl.textContent).toBe(document.title)
  })

  it('renders navigation arrows between hamburger menu and drag region in workspace variant and omits them in minimal variant', () => {
    const view = render(withPreferences(() => (
      <CustomTitlebar
        onToggleLeftSidebar={() => {}}
        onToggleRightSidebar={() => {}}
        leftSidebarVisible={true}
        rightSidebarVisible={false}
        navigation={{
          canGoBack: () => true,
          canGoForward: () => false,
          backLabel: () => 'auth.go',
          forwardLabel: () => undefined,
          onBack: () => {},
          onForward: () => {},
          entries: () => ({ forward: [], current: undefined, back: [] }),
          onJumpToVisit: () => {},
        }}
      />
    )))

    const menuTrigger = screen.getByTestId('app-menu-trigger')
    const backBtn = screen.getByTestId('nav-back-button')
    const titleEl = screen.getByTestId('titlebar-title')
    expect(menuTrigger.compareDocumentPosition(backBtn) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(backBtn.compareDocumentPosition(titleEl) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    view.unmount()

    renderMinimalTitlebar()
    expect(screen.queryByTestId('nav-back-button')).toBeNull()
    expect(screen.queryByTestId('nav-forward-button')).toBeNull()
  })
})

describe('CustomTitlebar drafts trigger pill', () => {
  it('shows Drafts (N) before the sidebar toggles when count > 0 or open, and hides when count === 0 and closed', () => {
    const onToggle = vi.fn()
    const hidden = render(withPreferences(() => (
      <CustomTitlebar
        onToggleLeftSidebar={() => {}}
        onToggleRightSidebar={() => {}}
        leftSidebarVisible
        rightSidebarVisible
        draftCount={0}
        draftsDrawerOpen={false}
        onToggleDraftsDrawer={onToggle}
      />
    )))
    expect(screen.queryByTestId('titlebar-drafts-pill')).toBeNull()
    hidden.unmount()

    const { container } = render(withPreferences(() => (
      <CustomTitlebar
        onToggleLeftSidebar={() => {}}
        onToggleRightSidebar={() => {}}
        leftSidebarVisible
        rightSidebarVisible
        draftCount={3}
        draftsDrawerOpen={false}
        onToggleDraftsDrawer={onToggle}
      />
    )))
    const pill = screen.getByTestId('titlebar-drafts-pill')
    expect(pill).toHaveTextContent('Drafts')
    expect(screen.getByTestId('drafts-trigger-count')).toHaveTextContent('3')
    const sidebarToggle = container.querySelector('button[aria-label^="Toggle Left Sidebar"]')!
    expect(pill.compareDocumentPosition(sidebarToggle) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    fireEvent.click(pill)
    expect(onToggle).toHaveBeenCalledOnce()
  })
})
