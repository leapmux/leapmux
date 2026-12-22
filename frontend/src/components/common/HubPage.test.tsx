import type { Component } from 'solid-js'
import { MemoryRouter, Route } from '@solidjs/router'
import { cleanup, render, screen } from '@solidjs/testing-library'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { pageTitle, resetPageTitleForTests, setPageTitle } from '~/lib/pageTitle'
import { HubPage } from './HubPage'

const ceremoniesInBrowser = vi.hoisted(() => vi.fn<() => boolean>())

vi.mock('~/lib/hubSite', () => ({
  ceremoniesRunInBrowser: () => ceremoniesInBrowser(),
  openHubPage: vi.fn(),
  hubPageUrl: vi.fn(),
  hubOrigin: vi.fn(),
}))

vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({
    loading: () => false,
    refreshUser: vi.fn(),
  }),
}))

// Constructed (not merely rendered): in remote mode the children must never
// even mount, so the marker runs in the component body.
const childConstructed = vi.fn()
function Child() {
  childConstructed()
  return <div data-testid="child">child content</div>
}

const CustomDesktop: Component = () => <div data-testid="custom-desktop" />

/** Renders `page` at `/` inside a real router, so `useNavigate` has a route. */
function renderPage(page: Component) {
  return render(() => (
    <MemoryRouter>
      <Route path="/" component={page} />
    </MemoryRouter>
  ))
}

describe('HubPage', () => {
  beforeEach(() => {
    ceremoniesInBrowser.mockReset()
    childConstructed.mockClear()
    resetPageTitleForTests()
  })

  it('renders the children in a browser', () => {
    ceremoniesInBrowser.mockReturnValue(false)

    renderPage(() => (
      <HubPage>
        <Child />
      </HubPage>
    ))

    expect(screen.getByTestId('child')).toBeInTheDocument()
    expect(childConstructed).toHaveBeenCalledTimes(1)
  })

  // In remote-Hub mode the children cannot complete -- passkeys, OAuth and
  // captcha need the Hub's origin -- so the desktop view renders instead and
  // the children never mount.
  it('renders the desktop view instead of the children in remote mode', () => {
    ceremoniesInBrowser.mockReturnValue(true)

    // The default desktop view.
    renderPage(() => (
      <HubPage>
        <Child />
      </HubPage>
    ))
    expect(screen.getByText('Continue in Your Browser')).toBeInTheDocument()
    expect(childConstructed).not.toHaveBeenCalled()
    cleanup()

    // A custom desktop view replaces the default.
    renderPage(() => (
      <HubPage inDesktop={() => <CustomDesktop />}>
        <Child />
      </HubPage>
    ))
    expect(screen.getByTestId('custom-desktop')).toBeInTheDocument()
    expect(childConstructed).not.toHaveBeenCalled()
  })

  it('sets the page title whether rendering children or the remote-mode fallback', () => {
    ceremoniesInBrowser.mockReturnValue(false)
    renderPage(() => (
      <HubPage title="Login">
        <Child />
      </HubPage>
    ))
    expect(pageTitle()).toBe('Login – LeapMux Web')
    expect(document.title).toBe('Login – LeapMux Web')
    cleanup()

    ceremoniesInBrowser.mockReturnValue(true)
    renderPage(() => (
      <HubPage title="Verify Your Email" inDesktop={() => <CustomDesktop />}>
        <Child />
      </HubPage>
    ))
    expect(pageTitle()).toBe('Verify Your Email – LeapMux Web')
    expect(document.title).toBe('Verify Your Email – LeapMux Web')
  })

  it('leaves the existing page title unchanged when title is omitted', () => {
    setPageTitle('Existing')
    ceremoniesInBrowser.mockReturnValue(false)

    renderPage(() => (
      <HubPage>
        <Child />
      </HubPage>
    ))

    expect(pageTitle()).toBe('Existing – LeapMux Web')
    expect(document.title).toBe('Existing – LeapMux Web')
  })
})
