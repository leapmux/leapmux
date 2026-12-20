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
    expect(terminalWrap).not.toHaveAttribute('data-working')
    expect(terminalWrap).not.toHaveClass(styles.working)

    setWorking(true)
    expect(agentWrap).toHaveAttribute('data-working', 'true')
    expect(agentWrap).toHaveClass(styles.working)
    expect(terminalWrap).toHaveAttribute('data-working', 'true')
    expect(terminalWrap).toHaveClass(styles.working)

    setWorking(false)
    expect(agentWrap).not.toHaveAttribute('data-working')
    expect(agentWrap).not.toHaveClass(styles.working)
    expect(terminalWrap).not.toHaveAttribute('data-working')
    expect(terminalWrap).not.toHaveClass(styles.working)

    expect(file.container.querySelector('[data-working]')).toBeNull()
  })
})
