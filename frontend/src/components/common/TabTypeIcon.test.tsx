import type { Tab } from '~/stores/tab.types'
import { render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabTypeIcon } from './TabTypeIcon'
import * as styles from './TabTypeIcon.css'

/** The lucide glyph that the icon draws, by its `lucide-<name>` class. */
function glyphOf(tab: Tab): string | undefined {
  const { container } = render(() => <TabTypeIcon tab={tab} />)
  const svg = container.querySelector('svg')
  return [
    ...svg?.classList ?? [],
  ].find(name => name.startsWith('lucide-'))
}

describe('TabTypeIcon', () => {
  it('renders distinct icons for TabType.ARTIFACT and TabType.ARTIFACTS', () => {
    const library = render(() => (
      <TabTypeIcon
        tab={{
          id: 'lib-1',
          workspaceId: 'ws-1',
          type: TabType.ARTIFACTS,
        }}
      />
    ))
    const viewer = render(() => (
      <TabTypeIcon
        tab={{
          id: 'art-1',
          workspaceId: 'ws-1',
          type: TabType.ARTIFACT,
        }}
      />
    ))
    const libSvg = library.container.querySelector('svg')
    const viewerSvg = viewer.container.querySelector('svg')
    expect(libSvg).not.toBeNull()
    expect(viewerSvg).not.toBeNull()
    expect(libSvg?.innerHTML).not.toBe(viewerSvg?.innerHTML)
  })

  it('draws a globe for a browser tab', () => {
    expect(glyphOf({
      type: TabType.BROWSER,
      id: 'b1',
      workspaceId: 'ws-1',
      url: '',
      ownerTabId: '',
      boundAgentId: '',
      networkWorkerId: '',
    })).toBe('lucide-globe')
  })

  it('keeps each other payload kind on its own glyph', () => {
    expect(glyphOf({ type: TabType.FILE, id: 'f1', workspaceId: 'ws-1' })).toBe('lucide-file-text')
    expect(glyphOf({ type: TabType.IMAGE, id: 'i1', workspaceId: 'ws-1' })).toBe('lucide-image')
    expect(glyphOf({ type: TabType.TERMINAL, id: 't1', workspaceId: 'ws-1' })).toBe('lucide-terminal')
  })

  it('toggles the working animation class and attribute reactively on agent, subagent, and terminal icons', () => {
    const [working, setWorking] = createSignal(false)
    const agent = render(() => (
      <TabTypeIcon
        tab={{
          type: TabType.AGENT,
          id: 'a1',
          workspaceId: 'ws-1',
          agentProvider: AgentProvider.CLAUDE_CODE,
          parentAgentId: 'root-1',
        }}
        working={working()}
      />
    ))
    const terminal = render(() => (
      <TabTypeIcon
        tab={{
          type: TabType.TERMINAL,
          id: 't1',
          workspaceId: 'ws-1',
        }}
        working={working()}
      />
    ))
    const file = render(() => (
      <TabTypeIcon
        tab={{
          type: TabType.FILE,
          id: 'f1',
          workspaceId: 'ws-1',
        }}
        working={true}
      />
    ))

    const agentWrap = agent.container.firstElementChild as HTMLElement
    const terminalWrap = terminal.container.firstElementChild as HTMLElement
    expect(agentWrap).not.toHaveAttribute('data-working')
    expect(agentWrap).not.toHaveClass(styles.working)
    expect(agentWrap.querySelector(`.${styles.workingFrame}`)).toBeNull()
    expect(terminalWrap).not.toHaveAttribute('data-working')
    expect(terminalWrap).not.toHaveClass(styles.working)
    expect(terminalWrap.querySelector(`.${styles.workingFrame}`)).toBeNull()

    setWorking(true)
    expect(agentWrap).toHaveAttribute('data-working', 'true')
    expect(agentWrap).toHaveClass(styles.working)
    const agentFrame = agentWrap.querySelector(`.${styles.workingFrame}`)
    const agentOverlay = agentWrap.querySelector(`.${styles.subagentOverlay}`)
    expect(agentFrame).not.toBeNull()
    expect(agentFrame).toHaveAttribute('aria-hidden', 'true')
    expect(agentOverlay).not.toBeNull()
    expect(agentFrame!.compareDocumentPosition(agentOverlay!) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)

    expect(terminalWrap).toHaveAttribute('data-working', 'true')
    expect(terminalWrap).toHaveClass(styles.working)
    const terminalFrame = terminalWrap.querySelector(`.${styles.workingFrame}`)
    expect(terminalFrame).not.toBeNull()
    expect(terminalFrame).toHaveAttribute('aria-hidden', 'true')

    setWorking(false)
    expect(agentWrap).not.toHaveAttribute('data-working')
    expect(agentWrap).not.toHaveClass(styles.working)
    expect(agentWrap.querySelector(`.${styles.workingFrame}`)).toBeNull()
    expect(terminalWrap).not.toHaveAttribute('data-working')
    expect(terminalWrap).not.toHaveClass(styles.working)
    expect(terminalWrap.querySelector(`.${styles.workingFrame}`)).toBeNull()

    expect(file.container.querySelector('[data-working]')).toBeNull()
    expect(file.container.querySelector(`.${styles.workingFrame}`)).toBeNull()
  })

  it('pins working comet frame animations to timeline zero on animationstart and tolerates missing getAnimations', () => {
    const agent = render(() => (
      <TabTypeIcon
        tab={{
          type: TabType.AGENT,
          id: 'a2',
          workspaceId: 'ws-1',
          agentProvider: AgentProvider.ANTIGRAVITY_CLI,
        }}
        working={true}
      />
    ))
    const frame = agent.container.querySelector(`.${styles.workingFrame}`) as HTMLElement
    expect(frame).not.toBeNull()

    // Environment without Web Animations API (`getAnimations` absent) must not throw.
    const originalGetAnimations = frame.getAnimations
    Object.defineProperty(frame, 'getAnimations', { value: undefined, configurable: true })
    expect(() => frame.dispatchEvent(new Event('animationstart'))).not.toThrow()

    // Empty animation list must not throw.
    let receivedOptions: GetAnimationsOptions | undefined
    Object.defineProperty(frame, 'getAnimations', {
      value: (options?: GetAnimationsOptions) => {
        receivedOptions = options
        return []
      },
      configurable: true,
    })
    expect(() => frame.dispatchEvent(new Event('animationstart'))).not.toThrow()
    expect(receivedOptions).toEqual({ subtree: true })

    // Subtree pseudo-element animations are pinned to startTime = 0 for shared phase.
    const animations = [
      { startTime: 420 } as unknown as Animation,
      { startTime: 1337 } as unknown as Animation,
    ]
    Object.defineProperty(frame, 'getAnimations', {
      value: (options?: GetAnimationsOptions) => {
        receivedOptions = options
        return animations
      },
      configurable: true,
    })
    frame.dispatchEvent(new Event('animationstart'))
    expect(receivedOptions).toEqual({ subtree: true })
    expect(animations.map(a => a.startTime)).toEqual([0, 0])

    Object.defineProperty(frame, 'getAnimations', { value: originalGetAnimations, configurable: true })
  })

  it('replaces the tab icon with a spinner and suppresses working animation while closing', () => {
    const [closing, setClosing] = createSignal(false)
    const { container } = render(() => (
      <TabTypeIcon
        tab={{
          type: TabType.AGENT,
          id: 'a-close',
          workspaceId: 'ws-1',
          agentProvider: AgentProvider.CLAUDE_CODE,
        }}
        working={true}
        closing={closing()}
        class="custom-tab-icon"
      />
    ))

    expect(container.querySelector('[data-testid="tab-closing-spinner"]')).toBeNull()
    expect(container.querySelector('[data-working="true"]')).not.toBeNull()
    expect(container.querySelector(`.${styles.workingFrame}`)).not.toBeNull()

    setClosing(true)
    const spinner = container.querySelector('[data-testid="tab-closing-spinner"]')
    expect(spinner).not.toBeNull()
    expect(spinner?.classList.contains('custom-tab-icon')).toBe(true)
    expect(spinner?.classList.contains('lucide-loader-circle')).toBe(true)
    expect(container.querySelector('[data-working]')).toBeNull()
    expect(container.querySelector(`.${styles.workingFrame}`)).toBeNull()

    setClosing(false)
    expect(container.querySelector('[data-testid="tab-closing-spinner"]')).toBeNull()
    expect(container.querySelector('[data-working="true"]')).not.toBeNull()

    const terminal = render(() => (
      <TabTypeIcon
        tab={{
          type: TabType.TERMINAL,
          id: 't-close',
          workspaceId: 'ws-1',
        }}
        working={true}
        closing={true}
      />
    ))
    expect(terminal.container.querySelector('[data-testid="tab-closing-spinner"]')).not.toBeNull()
    expect(terminal.container.querySelector('[data-working]')).toBeNull()

    const file = render(() => (
      <TabTypeIcon
        tab={{
          type: TabType.FILE,
          id: 'f-close',
          workspaceId: 'ws-1',
        }}
        closing={true}
      />
    ))
    expect(file.container.querySelector('[data-testid="tab-closing-spinner"]')).not.toBeNull()
    expect(file.container.querySelector('.lucide-file-text')).toBeNull()
  })
})
