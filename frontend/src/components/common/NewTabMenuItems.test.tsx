import type { Mock } from 'vitest'
import type { NewTabMenuItemsProps } from './NewTabMenuItems'
import type { WorkerBrowserInfo } from '~/stores/workerBrowserInfo.store'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PROVIDER_DISPLAY_NAME } from '~/generated/contracts/providers'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { WORKSPACE_KEYBINDINGS } from '~/lib/shortcuts/defaults'
import { activateBindings, unbindAll } from '~/lib/shortcuts/keybindings'
import { providerGroups } from '../../../tests/e2e/feature-matrix/checklist.json'
import { NewTabMenuItems, resolveBrowserMenuInfo } from './NewTabMenuItems'

// The hints read a module singleton that only `activateBindings` fills, so the
// shortcut cases arm it themselves and every case unbinds afterwards.
afterEach(() => {
  unbindAll()
})

type Handlers = { [K in 'onNewAgent' | 'onNewAgentAdvanced' | 'onNewTerminalWithShell' | 'onNewTerminalAdvanced' | 'onNewBrowser' | 'onNewComputer']: Mock<NewTabMenuItemsProps[K]> }

// Optional keys accept an explicit `undefined`: these tests use it as the
// "still unknown" fixture, distinct from leaving the key out (which takes the
// defaults below), so the fixture shape spells that difference out.
function renderItems(overrides: {
  availableProviders?: AgentProvider[] | undefined
  availableShells?: string[] | undefined
  defaultShell?: string | undefined
  shortcuts?: boolean | undefined
  disabledReason?: string | undefined
  browserInfo?: WorkerBrowserInfo | undefined
} = {}) {
  const handlers: Handlers = {
    onNewAgent: vi.fn(),
    onNewAgentAdvanced: vi.fn(),
    onNewTerminalWithShell: vi.fn(),
    onNewTerminalAdvanced: vi.fn(),
    onNewBrowser: vi.fn(),
    onNewComputer: vi.fn(),
  }
  // `in`, not `??`: the two "still unknown" cases pass an explicit `undefined`,
  // which a nullish default would silently replace with the populated list.
  const providers = 'availableProviders' in overrides
    ? overrides.availableProviders
    : [AgentProvider.CLAUDE_CODE, AgentProvider.CODEX]
  const shells = 'availableShells' in overrides
    ? overrides.availableShells
    : ['/bin/zsh', '/bin/bash']
  const defaultShell = 'defaultShell' in overrides
    ? overrides.defaultShell
    : '/bin/zsh'
  const result = render(() => (
    <menu>
      <NewTabMenuItems
        {...(providers !== undefined
          ? { availableProviders: providers }
          : {})}
        {...(shells !== undefined
          ? { availableShells: shells }
          : {})}
        {...(defaultShell !== undefined
          ? { defaultShell }
          : {})}
        {...(overrides.shortcuts !== undefined
          ? { shortcuts: overrides.shortcuts }
          : {})}
        {...(overrides.disabledReason !== undefined
          ? { disabledReason: overrides.disabledReason }
          : {})}
        browserInfo={overrides.browserInfo}
        {...handlers}
      />
    </menu>
  ))
  return {
    ...handlers,
    ...result,
  }
}

/** The `<button>` of the item labelled `label` — the text node's own element is not it. */
function item(label: string): HTMLElement {
  const el = screen.getByText(label).closest('button')
  expect(el).not.toBeNull()
  return el!
}

describe('NewTabMenuItems', () => {
  it('renders every section header', () => {
    renderItems()
    expect(screen.getByText('Agents')).toBeInTheDocument()
    expect(screen.getByText('Terminals')).toBeInTheDocument()
    expect(screen.getByText('Browser', { selector: 'li' })).toBeInTheDocument()
  })

  describe('the browser section', () => {
    /** The reason a disabled control carries, read the way a screen reader gets it. */
    function reasonOf(control: HTMLElement): string {
      const describedBy = control.getAttribute('aria-describedby')
      expect(describedBy).toBeTruthy()
      return document.getElementById(describedBy!)?.textContent ?? ''
    }

    it('opens a browser tab from its one item', async () => {
      const { onNewBrowser, onNewAgentAdvanced } = renderItems()
      await fireEvent.click(screen.getByTestId('menu-new-browser'))
      expect(onNewBrowser).toHaveBeenCalledTimes(1)
      expect(onNewAgentAdvanced).not.toHaveBeenCalled()
    })

    it('opens the Computer launcher from its one item', async () => {
      const { onNewComputer, onNewBrowser } = renderItems()
      await fireEvent.click(screen.getByTestId('menu-new-computer'))
      expect(onNewComputer).toHaveBeenCalledTimes(1)
      expect(onNewBrowser).not.toHaveBeenCalled()
    })

    // The system info has not arrived: the tab itself states the Worker's
    // answer, so the menu does not guess one.
    it('leaves the item enabled while the system info is unknown', () => {
      renderItems({ browserInfo: undefined })
      expect(screen.getByTestId('menu-new-browser')).toBeEnabled()
    })

    it('leaves the item enabled when the Worker reports a browser', () => {
      renderItems({
        browserInfo: { browserAvailable: true, browserEnabled: true },
      })
      expect(screen.getByTestId('menu-new-browser')).toBeEnabled()
    })

    it('disables the item with the Worker\'s reason when no browser is available', async () => {
      const reason = 'Chrome for Testing needs libraries that this system lacks: libnss3.so.'
      const { onNewBrowser } = renderItems({
        browserInfo: { browserAvailable: false, browserEnabled: true, browserReason: reason },
      })
      const item = screen.getByTestId('menu-new-browser')
      expect(item).toBeDisabled()
      expect(item).not.toHaveAttribute('title')
      expect(reasonOf(item)).toBe(reason)
      await fireEvent.click(item)
      expect(onNewBrowser).not.toHaveBeenCalled()
    })

    it('states a reason of its own when an unavailable Worker gives none', () => {
      renderItems({
        browserInfo: { browserAvailable: false, browserEnabled: true, browserReason: '' },
      })
      expect(reasonOf(screen.getByTestId('menu-new-browser'))).toBe('This Worker cannot run a browser.')
    })

    it('states a reason of its own when the info of an unavailable Worker holds no reason', () => {
      renderItems({
        browserInfo: { browserAvailable: false },
      })
      const item = screen.getByTestId('menu-new-browser')
      expect(item).toBeDisabled()
      expect(reasonOf(item)).toBe('This Worker cannot run a browser.')
    })

    // A cached system info may hold none of the browser facts. Only an
    // explicit `false` disables the item.
    it('leaves the item enabled when the system info states no browser facts', async () => {
      const { onNewBrowser } = renderItems({ browserInfo: {} })
      const item = screen.getByTestId('menu-new-browser')
      expect(item).toBeEnabled()
      await fireEvent.click(item)
      expect(onNewBrowser).toHaveBeenCalledOnce()
    })

    it('disables the item when the Worker turns browser tabs off', () => {
      renderItems({
        browserInfo: { browserAvailable: true, browserEnabled: false },
      })
      const item = screen.getByTestId('menu-new-browser')
      expect(item).toBeDisabled()
      expect(reasonOf(item)).toBe('Browser tabs are turned off on this Worker (--browser-enabled=false).')
    })

    it.each([true, false])('shows the Worker reason while disabled and availability is %s', (browserAvailable) => {
      renderItems({
        browserInfo: { browserAvailable, browserEnabled: false, browserReason: 'Browser tabs are disabled by this Worker.' },
      })
      const item = screen.getByTestId('menu-new-browser')
      expect(item).toBeDisabled()
      expect(reasonOf(item)).toBe('Browser tabs are disabled by this Worker.')
    })

    it('gives the block\'s own reason first', () => {
      renderItems({
        disabledReason: 'This Worker is offline.',
        browserInfo: { browserAvailable: false, browserEnabled: true, browserReason: 'No browser.' },
      })
      expect(reasonOf(screen.getByTestId('menu-new-browser'))).toBe('This Worker is offline.')
    })
  })

  describe('the provider glyph row', () => {
    it('shows the available providers in website order across groups', () => {
      const availableProviders = [
        AgentProvider.QODER,
        AgentProvider.OPENCODE,
        AgentProvider.ANTIGRAVITY_CLI,
        AgentProvider.CODEX,
      ]
      const labels = availableProviders.map(provider => PROVIDER_DISPLAY_NAME[provider])
      renderItems({ availableProviders })
      const buttons = screen.getAllByTestId(/^menu-new-agent-\d+$/)
      expect(buttons.map(button => button.getAttribute('aria-label'))).toEqual(
        providerGroups.flat().filter(({ label }) => labels.includes(label)).map(({ label }) => `New ${label} Agent`),
      )
    })

    it('renders one button per provider', () => {
      renderItems()
      expect(screen.getByTestId(`menu-new-agent-${AgentProvider.CLAUDE_CODE}`)).toBeInTheDocument()
      expect(screen.getByTestId(`menu-new-agent-${AgentProvider.CODEX}`)).toBeInTheDocument()
      // Addressable BY NAME, not only by test id. The button holds a glyph and
      // no text, so without the tooltip's `ariaLabel` a screen reader announces
      // an unnamed button -- and this very lookup is the one a user of that
      // reader performs.
      expect(screen.getByRole('button', { name: 'New Claude Code Agent' })).toBeInTheDocument()
    })

    it('opens the clicked provider directly', async () => {
      const { onNewAgent, onNewAgentAdvanced } = renderItems()
      await fireEvent.click(screen.getByTestId(`menu-new-agent-${AgentProvider.CODEX}`))
      expect(onNewAgent).toHaveBeenCalledTimes(1)
      expect(onNewAgent).toHaveBeenCalledWith(AgentProvider.CODEX)
      expect(onNewAgentAdvanced).not.toHaveBeenCalled()
    })

    // An empty row would still take a gap slot in the menu and say nothing.
    it('renders no row for an empty list', () => {
      renderItems({ availableProviders: [] })
      expect(screen.queryByTestId(`menu-new-agent-${AgentProvider.CLAUDE_CODE}`)).toBeNull()
      expect(screen.getByText('Agents')).toBeInTheDocument()
    })

    it('renders no row while the list is still unknown', () => {
      renderItems({ availableProviders: undefined })
      expect(screen.queryByTestId(`menu-new-agent-${AgentProvider.CLAUDE_CODE}`)).toBeNull()
    })
  })

  describe('the shell list', () => {
    it('renders one item per shell and marks the default', () => {
      renderItems()
      expect(item('/bin/zsh').textContent).toContain('(default)')
      expect(item('/bin/bash').textContent).not.toContain('(default)')
    })

    it('opens the clicked shell directly', async () => {
      const { onNewTerminalWithShell, onNewTerminalAdvanced } = renderItems()
      await fireEvent.click(item('/bin/bash'))
      expect(onNewTerminalWithShell).toHaveBeenCalledTimes(1)
      expect(onNewTerminalWithShell).toHaveBeenCalledWith('/bin/bash')
      expect(onNewTerminalAdvanced).not.toHaveBeenCalled()
    })

    it('renders no shell item for an empty list', () => {
      renderItems({ availableShells: [] })
      expect(screen.queryByText('/bin/zsh')).toBeNull()
      expect(screen.getByText('Terminals')).toBeInTheDocument()
    })

    // Nothing is the worker's default while the list has not landed, so no item
    // may claim the marker.
    it('marks nothing when no default is reported', () => {
      renderItems({ defaultShell: undefined })
      expect(screen.queryByText('(default)')).toBeNull()
    })
  })

  it('routes the two dialog items to their own handlers', async () => {
    const { onNewAgentAdvanced, onNewTerminalAdvanced } = renderItems()
    await fireEvent.click(item('New Agent…'))
    await fireEvent.click(item('New Terminal…'))
    expect(onNewAgentAdvanced).toHaveBeenCalledTimes(1)
    expect(onNewTerminalAdvanced).toHaveBeenCalledTimes(1)
  })

  // The hints specify app.newAgent / app.newTerminal, which act on the
  // CURRENT tab context. A surface that acts on something else asks for none.
  describe('shortcut hints', () => {
    it('adds a hint beside each dialog item when asked', () => {
      activateBindings(WORKSPACE_KEYBINDINGS, 'workspace')
      renderItems({ shortcuts: true })
      expect(item('New Agent…').textContent).toMatch(/New Agent….+/)
      expect(item('New Terminal…').textContent).toMatch(/New Terminal….+/)
    })

    it('omits them by default, even with the bindings armed', () => {
      activateBindings(WORKSPACE_KEYBINDINGS, 'workspace')
      renderItems()
      expect(item('New Agent…').textContent).toBe('New Agent…')
      expect(item('New Terminal…').textContent).toBe('New Terminal…')
    })
  })

  describe('when a reason is given', () => {
    const reason = 'This Worker is offline.'

    it('disables every item and describes it with the reason', () => {
      renderItems({ disabledReason: reason })
      const controls = [
        screen.getByTestId(`menu-new-agent-${AgentProvider.CLAUDE_CODE}`),
        screen.getByTestId(`menu-new-agent-${AgentProvider.CODEX}`),
        item('New Agent…'),
        item('New Terminal…'),
        item('/bin/zsh'),
        item('/bin/bash'),
        screen.getByTestId('menu-new-browser'),
      ]
      for (const control of controls) {
        expect(control).toBeDisabled()
        // Through the Tooltip's offscreen description, never `title`: a reason
        // on `title` becomes the control's accessible name.
        expect(control).not.toHaveAttribute('title')
        const describedBy = control.getAttribute('aria-describedby')
        expect(describedBy).toBeTruthy()
        expect(document.getElementById(describedBy!)?.textContent).toBe(reason)
      }
    })

    it('keeps each icon button named after what it does, not after the reason', () => {
      renderItems({ disabledReason: reason })
      // The provider buttons hold a glyph and no text, so they need an
      // `aria-label`. It must be their own NAME: an `ariaLabel` that reused the
      // tooltip's `text` made the blocked reason the name once the worker went
      // offline, which is the exact failure `title` is banned for. The reason
      // travels as the DESCRIPTION asserted above.
      const button = screen.getByTestId(`menu-new-agent-${AgentProvider.CLAUDE_CODE}`)
      expect(button).toHaveAccessibleName('New Claude Code Agent')
      expect(button.getAttribute('aria-label')).not.toBe(reason)
    })

    it('fires nothing while disabled', async () => {
      const handlers = renderItems({ disabledReason: reason })
      await fireEvent.click(screen.getByTestId(`menu-new-agent-${AgentProvider.CODEX}`))
      await fireEvent.click(item('New Agent…'))
      await fireEvent.click(item('New Terminal…'))
      await fireEvent.click(item('/bin/zsh'))
      await fireEvent.click(screen.getByTestId('menu-new-browser'))
      expect(handlers.onNewAgent).not.toHaveBeenCalled()
      expect(handlers.onNewAgentAdvanced).not.toHaveBeenCalled()
      expect(handlers.onNewTerminalAdvanced).not.toHaveBeenCalled()
      expect(handlers.onNewTerminalWithShell).not.toHaveBeenCalled()
      expect(handlers.onNewBrowser).not.toHaveBeenCalled()
    })

    it('leaves everything enabled without one', () => {
      renderItems()
      expect(screen.getByTestId(`menu-new-agent-${AgentProvider.CODEX}`)).toBeEnabled()
      expect(item('New Agent…')).toBeEnabled()
      expect(item('/bin/zsh')).toBeEnabled()
    })
  })
})

describe('resolveBrowserMenuInfo', () => {
  it('returns the target Worker info when it can run a browser or is still unknown', () => {
    const read = vi.fn((id: string): WorkerBrowserInfo | undefined =>
      id === 'w-1'
        ? { browserAvailable: true, browserEnabled: true }
        : undefined)
    expect(resolveBrowserMenuInfo('w-1', ['w-1', 'w-2'], read)).toEqual({ browserAvailable: true, browserEnabled: true })
    expect(read).toHaveBeenCalledExactlyOnceWith('w-1')

    read.mockReset()
    read.mockReturnValue(undefined)
    expect(resolveBrowserMenuInfo('w-1', ['w-1', 'w-2'], read)).toBeUndefined()
    expect(read).toHaveBeenCalledExactlyOnceWith('w-1')
  })

  it('keeps Browser enabled when the target Worker cannot host one but another online Worker can', () => {
    const infoById = new Map<string, WorkerBrowserInfo>([
      [
        'w-1',
        { browserAvailable: false, browserEnabled: true, browserReason: 'No Chromium on w-1.' },
      ],
      [
        'w-2',
        { browserAvailable: true, browserEnabled: true },
      ],
    ])
    expect(resolveBrowserMenuInfo('w-1', ['w-1', 'w-2'], id => infoById.get(id))).toBeUndefined()
  })

  it('keeps Browser enabled while another online Worker has not reported availability yet', () => {
    const infoById = new Map<string, WorkerBrowserInfo>([
      [
        'w-1',
        { browserAvailable: false, browserEnabled: true },
      ],
    ])
    expect(resolveBrowserMenuInfo('w-1', ['w-1', 'w-2'], id => infoById.get(id))).toBeUndefined()
  })

  it('disables Browser with a fleet reason only when every online Worker reports unavailable', () => {
    const infoById = new Map<string, WorkerBrowserInfo>([
      [
        'w-1',
        { browserAvailable: false, browserEnabled: true, browserReason: 'Missing libs' },
      ],
      [
        'w-2',
        { browserAvailable: true, browserEnabled: false, browserReason: 'Disabled' },
      ],
    ])
    expect(resolveBrowserMenuInfo('w-1', ['w-1', 'w-2'], id => infoById.get(id))).toEqual({
      browserAvailable: false,
      browserReason: 'No online Worker can run a browser.',
    })
  })

  it('returns the target Worker reason when it is the only online Worker', () => {
    const targetInfo: WorkerBrowserInfo = {
      browserAvailable: false,
      browserEnabled: true,
      browserReason: 'Missing libs',
    }
    expect(resolveBrowserMenuInfo('w-1', ['w-1'], () => targetInfo)).toEqual(targetInfo)
  })
})
