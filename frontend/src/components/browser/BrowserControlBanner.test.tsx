import type { BrowserControlBannerProps } from './BrowserControlBanner'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { BrowserController } from '~/generated/proto/leapmux/v1/browser_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { spinner } from '~/styles/animations.css'
import { browserActorLabel, BrowserControlBanner } from './BrowserControlBanner'

function renderBanner(overrides: Partial<BrowserControlBannerProps> = {}) {
  const props: BrowserControlBannerProps = {
    controller: BrowserController.AGENT,
    picking: false,
    disabledReason: undefined,
    busy: false,
    onTakeControl: vi.fn(),
    onHandBack: vi.fn(),
    ...overrides,
  }
  render(() => <BrowserControlBanner {...props} />)
  return props
}

describe('browserActorLabel', () => {
  it('names an agent by its provider and its title', () => {
    expect(browserActorLabel({
      type: TabType.AGENT,
      id: 'a1',
      workspaceId: 'ws',
      agentProvider: AgentProvider.CLAUDE_CODE,
      title: 'fix-auth',
    }))
      .toBe('Claude Code · fix-auth')
  })

  it('names an untitled agent by its provider', () => {
    expect(browserActorLabel({
      type: TabType.AGENT,
      id: 'a1',
      workspaceId: 'ws',
      agentProvider: AgentProvider.CODEX,
    })).toBe('Codex')
  })

  it('names a terminal by its label', () => {
    expect(browserActorLabel({
      type: TabType.TERMINAL,
      id: 't1',
      workspaceId: 'ws',
      title: 'zsh',
    })).toBe('Terminal · zsh')
  })

  it('names an untitled terminal by the title that its shell set', () => {
    expect(browserActorLabel({
      type: TabType.TERMINAL,
      id: 't1',
      workspaceId: 'ws',
      ptyTitle: 'vim',
    })).toBe('Terminal · vim')
  })

  it('names a terminal with no title once', () => {
    expect(browserActorLabel({
      type: TabType.TERMINAL,
      id: 't1',
      workspaceId: 'ws',
    })).toBe('Terminal')
  })

  it('names a tab of another kind by its display label', () => {
    expect(browserActorLabel({
      type: TabType.FILE,
      id: 'f1',
      workspaceId: 'ws',
      filePath: '/home/alice/notes.md',
    })).toBe('notes.md')
  })

  it('names nothing for no tab', () => {
    expect(browserActorLabel(undefined)).toBeUndefined()
  })

  it('falls back to cachedTitle for unhydrated agent and terminal tabs', () => {
    expect(browserActorLabel({
      type: TabType.AGENT,
      id: 'a-cached',
      workspaceId: 'ws',
      agentProvider: AgentProvider.CLAUDE_CODE,
      cachedTitle: 'Offline Agent',
    })).toBe('Claude Code · Offline Agent')
    expect(browserActorLabel({
      type: TabType.TERMINAL,
      id: 't-cached',
      workspaceId: 'ws',
      cachedTitle: 'cached-shell',
    })).toBe('Terminal · cached-shell')
  })
})

describe('BrowserControlBanner', () => {
  it('shows agent control and offers Take control', () => {
    const props = renderBanner()
    expect(screen.getByTestId('browser-control-banner')).toHaveTextContent('Agents control this browser')
    fireEvent.click(screen.getByTestId('browser-take-control'))
    expect(props.onTakeControl).toHaveBeenCalledOnce()
    expect(screen.queryByTestId('browser-hand-back')).toBeNull()
  })

  it('tells the user who controls, with Hand back', () => {
    const props = renderBanner({ controller: BrowserController.USER })
    expect(screen.getByTestId('browser-control-banner')).toHaveTextContent('You control this browser. Agents wait.')
    fireEvent.click(screen.getByTestId('browser-hand-back'))
    expect(props.onHandBack).toHaveBeenCalledOnce()
    expect(screen.queryByTestId('browser-take-control')).toBeNull()
  })

  it('says how to pick while the picker runs, and keeps Hand back', () => {
    const props = renderBanner({ controller: BrowserController.USER, picking: true })
    expect(screen.getByTestId('browser-control-banner')).toHaveTextContent('Click an element to select it. Esc cancels.')
    expect(screen.getByTestId('browser-control-banner')).not.toHaveTextContent('Agents wait')
    fireEvent.click(screen.getByTestId('browser-hand-back'))
    expect(props.onHandBack).toHaveBeenCalledOnce()
  })

  it('shows the agent\'s hand-off request above the user\'s line, with Hand back', () => {
    const props = renderBanner({
      controller: BrowserController.USER,
      handoff: { agentName: 'Claude Code · fix-auth', message: 'Sign in to the staging dashboard, then hand back.' },
    })
    const banner = screen.getByTestId('browser-control-banner')
    expect(screen.getByTestId('browser-handoff')).toHaveTextContent('Claude Code · fix-auth asks: "Sign in to the staging dashboard, then hand back."')
    expect(banner.textContent!.indexOf('asks:')).toBeLessThan(banner.textContent!.indexOf('You control this browser. Agents wait.'))
    fireEvent.click(screen.getByTestId('browser-hand-back'))
    expect(props.onHandBack).toHaveBeenCalledOnce()
  })

  it('names an agent that this client does not know in a hand-off', () => {
    renderBanner({
      controller: BrowserController.USER,
      handoff: { agentName: undefined, message: 'Solve the captcha.' },
    })
    expect(screen.getByTestId('browser-handoff')).toHaveTextContent('An agent asks: "Solve the captcha."')
  })

  it('shows no hand-off line without a request', () => {
    renderBanner({ controller: BrowserController.USER })
    expect(screen.queryByTestId('browser-handoff')).toBeNull()
  })

  // The hand-off made the user the controller, so a request under AGENT is
  // a state on its way out; the agent's banner does not repeat it.
  it('shows no hand-off line while an agent controls', () => {
    renderBanner({
      handoff: { agentName: 'Claude Code', message: 'Sign in.' },
    })
    expect(screen.queryByTestId('browser-handoff')).toBeNull()
  })

  describe('while the window is shown', () => {
    it('says that the window ignores input while an agent controls, with Take control', () => {
      const props = renderBanner({ windowShown: true })
      expect(screen.getByTestId('browser-control-banner')).toHaveTextContent('Agents control this browser. The window ignores input.')
      fireEvent.click(screen.getByTestId('browser-take-control'))
      expect(props.onTakeControl).toHaveBeenCalledOnce()
    })

    it('says that the user acts in the pane or the window, with Hand back', () => {
      const props = renderBanner({ controller: BrowserController.USER, windowShown: true })
      expect(screen.getByTestId('browser-control-banner')).toHaveTextContent('You control this browser, in the pane or its window. Agents wait.')
      fireEvent.click(screen.getByTestId('browser-hand-back'))
      expect(props.onHandBack).toHaveBeenCalledOnce()
    })

    it('says how to pick while the picker runs', () => {
      renderBanner({ controller: BrowserController.USER, picking: true, windowShown: true })
      expect(screen.getByTestId('browser-control-banner')).toHaveTextContent('Click an element to select it. Esc cancels.')
      expect(screen.getByTestId('browser-control-banner')).not.toHaveTextContent('its window')
    })

    it('says nothing of a window that is hidden', () => {
      renderBanner({ windowShown: false })
      expect(screen.getByTestId('browser-control-banner')).not.toHaveTextContent('The window')
    })
  })

  it('shows nothing before the stream states a controller', () => {
    renderBanner({ controller: BrowserController.UNSPECIFIED })
    expect(screen.queryByTestId('browser-control-banner')).toBeNull()
  })

  it('disables its button with the reason while nothing can act', () => {
    const props = renderBanner({ disabledReason: 'This workspace is archived.' })
    const button = screen.getByTestId('browser-take-control')
    expect(button).toBeDisabled()
    expect(button).not.toHaveAttribute('title')
    expect(document.getElementById(button.getAttribute('aria-describedby')!)?.textContent).toBe('This workspace is archived.')
    fireEvent.click(button)
    expect(props.onTakeControl).not.toHaveBeenCalled()
  })

  it('holds its button while a change is on its way', () => {
    renderBanner({ controller: BrowserController.USER, busy: true })
    expect(screen.getByTestId('browser-hand-back')).toBeDisabled()
  })

  it('shows the spinner in place of the icon, and ignores a click, while a change is on its way', () => {
    const props = renderBanner({ busy: true })
    const button = screen.getByTestId('browser-take-control')
    expect(button).toBeDisabled()
    expect(button.querySelectorAll('svg')).toHaveLength(1)
    expect(button.querySelector(`.${spinner}`)).not.toBeNull()
    fireEvent.click(button)
    expect(props.onTakeControl).not.toHaveBeenCalled()
  })

  it('shows the icon and no spinner while no change is on its way', () => {
    renderBanner({ controller: BrowserController.USER })
    const button = screen.getByTestId('browser-hand-back')
    expect(button).toBeEnabled()
    expect(button.querySelectorAll('svg')).toHaveLength(1)
    expect(button.querySelector(`.${spinner}`)).toBeNull()
    expect(button).not.toHaveAttribute('aria-describedby')
  })

  it('hands its Take control button to the pane', () => {
    let button: HTMLButtonElement | undefined
    renderBanner({
      takeControlRef: (el) => {
        button = el
      },
    })
    expect(button).toBe(screen.getByTestId('browser-take-control'))
  })

  it('hands its Take control button to the pane when controller switches from user to agent', () => {
    const [controller, setController] = createSignal(BrowserController.USER)
    let button: HTMLButtonElement | undefined
    render(() => (
      <BrowserControlBanner
        controller={controller()}
        picking={false}
        disabledReason={undefined}
        busy={false}
        onTakeControl={() => {}}
        onHandBack={() => {}}
        takeControlRef={(el) => {
          button = el
        }}
      />
    ))
    expect(button).toBeUndefined()
    setController(BrowserController.AGENT)
    expect(button).toBe(screen.getByTestId('browser-take-control'))
  })

  it('states a line below the controller', () => {
    render(() => (
      <BrowserControlBanner controller={BrowserController.AGENT} picking={false} disabledReason={undefined} busy={false} onTakeControl={() => {}} onHandBack={() => {}}>
        <div data-testid="extra">A dialog waits</div>
      </BrowserControlBanner>
    ))
    expect(screen.getByTestId('browser-control-banner')).toContainElement(screen.getByTestId('extra'))
  })

  it('states a line below the user\'s state too', () => {
    render(() => (
      <BrowserControlBanner controller={BrowserController.USER} picking={false} disabledReason={undefined} busy={false} onTakeControl={() => {}} onHandBack={() => {}}>
        <div data-testid="extra">A dialog waits</div>
      </BrowserControlBanner>
    ))
    const banner = screen.getByTestId('browser-control-banner')
    expect(banner).toHaveAttribute('data-controller', 'user')
    expect(banner).toContainElement(screen.getByTestId('extra'))
  })

  it('shows no line below while no banner shows', () => {
    render(() => (
      <BrowserControlBanner controller={BrowserController.UNSPECIFIED} picking={false} disabledReason={undefined} busy={false} onTakeControl={() => {}} onHandBack={() => {}}>
        <div data-testid="extra">A dialog waits</div>
      </BrowserControlBanner>
    ))
    expect(screen.queryByTestId('extra')).toBeNull()
  })

  it('renders an Offline preview badge when offline is true and omits it when false', () => {
    const first = render(() => (
      <BrowserControlBanner controller={BrowserController.USER} picking={false} offline disabledReason={undefined} busy={false} onTakeControl={() => {}} onHandBack={() => {}} />
    ))
    expect(screen.getByTestId('browser-offline-badge')).toHaveTextContent('Offline preview')
    first.unmount()

    render(() => (
      <BrowserControlBanner controller={BrowserController.USER} picking={false} offline={false} disabledReason={undefined} busy={false} onTakeControl={() => {}} onHandBack={() => {}} />
    ))
    expect(screen.queryByTestId('browser-offline-badge')).toBeNull()
  })

  it('keeps children mounted without remounting when controller flips between agent and user', () => {
    const [controller, setController] = createSignal(BrowserController.AGENT)
    render(() => (
      <BrowserControlBanner controller={controller()} picking={false} disabledReason={undefined} busy={false} onTakeControl={() => {}} onHandBack={() => {}}>
        <div data-testid="extra">A dialog waits</div>
      </BrowserControlBanner>
    ))
    const childBefore = screen.getByTestId('extra')
    setController(BrowserController.USER)
    expect(screen.getByTestId('extra')).toBe(childBefore)
  })

  it('disables Hand Back with tooltip explanation when handBackDisabledReason is set', () => {
    const reason = 'Bind an agent and open the browser before handing it back.'
    const props = renderBanner({
      controller: BrowserController.USER,
      handBackDisabledReason: reason,
    })
    const button = screen.getByTestId('browser-hand-back')
    expect(button).toBeDisabled()
    expect(button).not.toHaveAttribute('title')
    expect(document.getElementById(button.getAttribute('aria-describedby')!)?.textContent).toBe(reason)
    fireEvent.click(button)
    expect(props.onHandBack).not.toHaveBeenCalled()
  })

  it('does not apply handBackDisabledReason to Take Control while an agent controls', () => {
    const props = renderBanner({
      controller: BrowserController.AGENT,
      handBackDisabledReason: 'Bind an agent and open the browser before handing it back.',
    })
    const button = screen.getByTestId('browser-take-control')
    expect(button).toBeEnabled()
    expect(button).not.toHaveAttribute('aria-describedby')
    fireEvent.click(button)
    expect(props.onTakeControl).toHaveBeenCalledOnce()
  })

  it('prefers disabledReason over handBackDisabledReason when both are set', () => {
    renderBanner({
      controller: BrowserController.USER,
      disabledReason: 'This workspace is archived.',
      handBackDisabledReason: 'Bind an agent and open the browser before handing it back.',
    })
    const button = screen.getByTestId('browser-hand-back')
    expect(button).toBeDisabled()
    expect(document.getElementById(button.getAttribute('aria-describedby')!)?.textContent).toBe('This workspace is archived.')
  })

  it('names the bound agent in Hand Back aria-label when handBackTarget is set', () => {
    const first = render(() => (
      <BrowserControlBanner
        controller={BrowserController.USER}
        picking={false}
        disabledReason={undefined}
        handBackTarget="Claude Code · fix-auth"
        busy={false}
        onTakeControl={() => {}}
        onHandBack={() => {}}
      />
    ))
    const handBack = screen.getByTestId('browser-hand-back')
    expect(handBack).toHaveTextContent('Hand Back')
    expect(handBack).toHaveAttribute('aria-label', 'Hand back to Claude Code · fix-auth')
    first.unmount()

    render(() => (
      <BrowserControlBanner
        controller={BrowserController.AGENT}
        picking={false}
        disabledReason={undefined}
        handBackTarget="Claude Code · fix-auth"
        busy={false}
        onTakeControl={() => {}}
        onHandBack={() => {}}
      />
    ))
    expect(screen.getByTestId('browser-take-control')).not.toHaveAttribute('aria-label')
  })
})
