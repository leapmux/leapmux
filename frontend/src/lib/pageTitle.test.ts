import { clearMocks, mockIPC, mockWindows } from '@tauri-apps/api/mocks'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { resetDesktopBridgeStateForTests, resetPlatformRuntimeState } from '~/api/platformBridge'
import { formatPageTitle, pageTitle, resetPageTitleForTests, setDashboardTitle, setPageTitle, setPendingWorkspaceTitle, setWorkspaceTitle } from './pageTitle'

const ORIGINAL_TITLE = document.title

function enableTauriDesktop(calls: Array<{ cmd: string, args: Record<string, unknown> }>): void {
  mockWindows('main')
  mockIPC((cmd, args) => {
    calls.push({ cmd, args: (args ?? {}) as Record<string, unknown> })
    return null
  })
}

beforeEach(() => {
  clearMocks()
  delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  resetPlatformRuntimeState()
  resetDesktopBridgeStateForTests()
  resetPageTitleForTests()
  document.title = ''
})

afterEach(() => {
  clearMocks()
  delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  resetPlatformRuntimeState()
  resetDesktopBridgeStateForTests()
  resetPageTitleForTests()
  document.title = ORIGINAL_TITLE
})

describe('pageTitle', () => {
  it('defaults to "LeapMux Web" in a browser before any title is set', () => {
    expect(pageTitle()).toBe('LeapMux Web')
    expect(formatPageTitle()).toBe('LeapMux Web')
  })

  it('defaults to "LeapMux Desktop" inside the desktop app', () => {
    enableTauriDesktop([])
    expect(pageTitle()).toBe('LeapMux Desktop')
    expect(formatPageTitle()).toBe('LeapMux Desktop')
  })

  it('uses "LeapMux Web" when Tauri runs in mobile capability mode', () => {
    enableTauriDesktop([])
    const originalUserAgent = navigator.userAgent
    Object.defineProperty(navigator, 'userAgent', { value: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)', configurable: true })
    try {
      expect(pageTitle()).toBe('LeapMux Web')
      expect(formatPageTitle('Login')).toBe('Login – LeapMux Web')
    }
    finally {
      Object.defineProperty(navigator, 'userAgent', { value: originalUserAgent, configurable: true })
    }
  })
})

describe('setPendingWorkspaceTitle', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('says that the title loads only after a wait that a reload does not reach', () => {
    setPendingWorkspaceTitle('Loading title…', 'zsh')
    expect(document.title).toBe('zsh – LeapMux Web')
    vi.advanceTimersByTime(299)
    expect(document.title).toBe('zsh – LeapMux Web')
    vi.advanceTimersByTime(1)
    expect(document.title).toBe('zsh · Loading title… – LeapMux Web')
  })

  it('leaves a title alone that arrived during the wait', () => {
    const stop = setPendingWorkspaceTitle('Loading title…')
    expect(document.title).toBe('LeapMux Web')
    stop()
    setWorkspaceTitle('Auth PKCE')
    vi.advanceTimersByTime(1000)
    expect(document.title).toBe('Auth PKCE – LeapMux Web')
  })
})

describe('setPageTitle', () => {
  it('renders "$part – LeapMux Web" for a non-empty part in a browser', () => {
    setPageTitle('Login')
    expect(document.title).toBe('Login – LeapMux Web')
    expect(pageTitle()).toBe('Login – LeapMux Web')
  })

  it('falls back to bare "LeapMux Web" when part is empty or whitespace', () => {
    setPageTitle('')
    expect(document.title).toBe('LeapMux Web')
    expect(pageTitle()).toBe('LeapMux Web')

    setPageTitle('  \n\t ')
    expect(document.title).toBe('LeapMux Web')
    expect(pageTitle()).toBe('LeapMux Web')
  })

  it('handles parts with separator characters and collapses line breaks', () => {
    setPageTitle('User - Settings')
    expect(document.title).toBe('User - Settings – LeapMux Web')

    setPageTitle('First line\nSecond line')
    expect(document.title).toBe('First line Second line – LeapMux Web')
  })

  it('overwrites the previous title on each call', () => {
    setPageTitle('First')
    setPageTitle('Second')
    expect(document.title).toBe('Second – LeapMux Web')
    expect(pageTitle()).toBe('Second – LeapMux Web')
  })

  it('synchronizes document.title, reactive pageTitle, and native desktop window title', async () => {
    const calls: Array<{ cmd: string, args: Record<string, unknown> }> = []
    enableTauriDesktop(calls)

    setPageTitle('Login')
    expect(document.title).toBe('Login – LeapMux Desktop')
    expect(pageTitle()).toBe('Login – LeapMux Desktop')

    await vi.waitFor(() => {
      const titleCalls = calls.filter(c => c.cmd === 'plugin:window|set_title')
      expect(titleCalls).toHaveLength(1)
      expect(titleCalls[0]!.args).toMatchObject({ label: 'main', value: 'Login – LeapMux Desktop' })
    })
  })
})

describe('setWorkspaceTitle', () => {
  it('renders "[tab title] · [workspace name] – LeapMux Web" when a tab title is present', () => {
    setWorkspaceTitle('My Workspace', 'Fix login flow')
    expect(document.title).toBe('Fix login flow · My Workspace – LeapMux Web')
    expect(pageTitle()).toBe('Fix login flow · My Workspace – LeapMux Web')
  })

  it('renders "[tab title] · [workspace name] – LeapMux Desktop" and updates the native window frame', async () => {
    const calls: Array<{ cmd: string, args: Record<string, unknown> }> = []
    enableTauriDesktop(calls)

    setWorkspaceTitle('LeapMux', 'Agent chat')
    expect(document.title).toBe('Agent chat · LeapMux – LeapMux Desktop')
    expect(pageTitle()).toBe('Agent chat · LeapMux – LeapMux Desktop')

    await vi.waitFor(() => {
      const titleCalls = calls.filter(c => c.cmd === 'plugin:window|set_title')
      expect(titleCalls).toHaveLength(1)
      expect(titleCalls[0]!.args).toMatchObject({ value: 'Agent chat · LeapMux – LeapMux Desktop' })
    })
  })

  it('omits the tab segment when tab title is absent or whitespace', () => {
    setWorkspaceTitle('My Workspace')
    expect(document.title).toBe('My Workspace – LeapMux Web')

    setWorkspaceTitle('My Workspace', null)
    expect(document.title).toBe('My Workspace – LeapMux Web')

    setWorkspaceTitle('My Workspace', '')
    expect(document.title).toBe('My Workspace – LeapMux Web')

    setWorkspaceTitle('My Workspace', '   ')
    expect(document.title).toBe('My Workspace – LeapMux Web')
  })

  it('falls back to "Untitled" when the workspace title is undefined, null, empty, or whitespace', () => {
    setWorkspaceTitle(undefined)
    expect(document.title).toBe('Untitled – LeapMux Web')

    setWorkspaceTitle(null)
    expect(document.title).toBe('Untitled – LeapMux Web')

    setWorkspaceTitle('')
    expect(document.title).toBe('Untitled – LeapMux Web')

    setWorkspaceTitle('  ', 'Terminal')
    expect(document.title).toBe('Terminal · Untitled – LeapMux Web')
  })

  it('trims whitespace and collapses line breaks in both workspace and tab titles', () => {
    setWorkspaceTitle('  My\r\nWorkspace  ', '\n  Fix\nTitle  ')
    expect(document.title).toBe('Fix Title · My Workspace – LeapMux Web')
    expect(pageTitle()).toBe('Fix Title · My Workspace – LeapMux Web')
  })
})

describe('setDashboardTitle', () => {
  it('renders "Dashboard – LeapMux Web" in a browser', () => {
    setDashboardTitle()
    expect(document.title).toBe('Dashboard – LeapMux Web')
    expect(pageTitle()).toBe('Dashboard – LeapMux Web')
  })

  it('renders "Dashboard – LeapMux Desktop" in the desktop app', async () => {
    const calls: Array<{ cmd: string, args: Record<string, unknown> }> = []
    enableTauriDesktop(calls)

    setDashboardTitle()
    expect(document.title).toBe('Dashboard – LeapMux Desktop')
    expect(pageTitle()).toBe('Dashboard – LeapMux Desktop')

    await vi.waitFor(() => {
      const titleCalls = calls.filter(c => c.cmd === 'plugin:window|set_title')
      expect(titleCalls).toHaveLength(1)
      expect(titleCalls[0]!.args).toMatchObject({ value: 'Dashboard – LeapMux Desktop' })
    })
  })
})
