import type { BrowserAgentDirectory, BrowserBindMenuProps } from './BrowserBindMenu'
import type { AgentTab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { BrowserDevServerSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { deferred, flush } from '~/test-support/async'
import { BrowserBindMenu, browserBindSuggestions, groupAgentsByBranch, servingAgent } from './BrowserBindMenu'

function agent(id: string, title: string, branch: string, provider = AgentProvider.CLAUDE_CODE): AgentTab {
  return {
    type: TabType.AGENT,
    id,
    workspaceId: 'ws',
    workerId: 'w-1',
    agentProvider: provider,
    title,
    // The test reads the branch from here; see `branchOf` below.
    workingDir: branch,
  }
}

const FIX_AUTH = agent('a1', 'fix-auth', 'fix-auth')
const API = agent('a2', 'api', 'main', AgentProvider.CODEX)
const DOCS = agent('a3', 'docs', 'fix-auth')

function directory(agents: readonly AgentTab[], overrides: Partial<BrowserAgentDirectory> = {}): BrowserAgentDirectory {
  return {
    agents: () => agents,
    branchOf: a => ({ key: a.workingDir ?? '', label: a.workingDir ?? '(no branch)' }),
    isWorking: () => false,
    canSteer: () => false,
    openAgentOnBranch: vi.fn(async () => undefined),
    ...overrides,
  }
}

describe('browserBindSuggestions', () => {
  it('suggests the owner, the agent that serves the page, then the most recent agent', () => {
    expect(browserBindSuggestions({
      agents: [DOCS, FIX_AUTH, API],
      ownerTabId: 'a1',
      server: { agentId: 'a2', port: 5173 },
    }).map(s => [s.agent.id, s.reason])).toEqual([
      ['a1', 'owner'],
      ['a2', 'serves :5173'],
      ['a3', 'most recent'],
    ])
  })

  it('lists an agent once, with its first reason', () => {
    expect(browserBindSuggestions({
      agents: [FIX_AUTH, API],
      ownerTabId: 'a1',
      server: { agentId: 'a1', port: 5173 },
    }).map(s => [s.agent.id, s.reason])).toEqual([
      ['a1', 'owner'],
    ])
  })

  it('suggests no owner when a terminal or the user opened the tab', () => {
    expect(browserBindSuggestions({
      agents: [FIX_AUTH, API],
      ownerTabId: 'terminal-1',
      server: undefined,
    }).map(s => s.reason)).toEqual(['most recent'])
    expect(browserBindSuggestions({
      agents: [FIX_AUTH],
      ownerTabId: '',
      server: undefined,
    }).map(s => s.reason)).toEqual(['most recent'])
  })

  it('suggests no agent that the menu does not list, such as one on another Worker', () => {
    expect(browserBindSuggestions({
      agents: [API],
      ownerTabId: 'elsewhere',
      server: { agentId: 'also-elsewhere', port: 8080 },
    }).map(s => [s.agent.id, s.reason])).toEqual([
      ['a2', 'most recent'],
    ])
  })

  it('suggests no owner for a tab whose owner is unknown', () => {
    expect(browserBindSuggestions({
      agents: [FIX_AUTH, API],
      ownerTabId: undefined,
      server: { agentId: 'a2', port: 3000 },
    }).map(s => [s.agent.id, s.reason])).toEqual([
      ['a2', 'serves :3000'],
      ['a1', 'most recent'],
    ])
  })

  it('suggests the most recent agent that can receive a pick', () => {
    const readOnlyChild = { ...DOCS, parentAgentId: FIX_AUTH.id, acceptsMessages: false }
    expect(browserBindSuggestions({
      agents: [readOnlyChild, API, FIX_AUTH],
      ownerTabId: '',
      server: undefined,
    })).toEqual([
      { agent: API, reason: 'most recent' },
    ])
  })

  it('suggests nothing when no agent can receive a pick', () => {
    expect(browserBindSuggestions({
      agents: [],
      ownerTabId: 'a1',
      server: { agentId: 'a1', port: 1 },
    })).toEqual([])
  })
})

describe('servingAgent', () => {
  const servers = [
    create(BrowserDevServerSchema, { port: 5173, agentId: 'a1' }),
    create(BrowserDevServerSchema, { port: 8080, terminalId: 't1' }),
    create(BrowserDevServerSchema, { port: 80, agentId: 'a2' }),
    create(BrowserDevServerSchema, { port: 443, agentId: 'a3' }),
  ]

  it('finds the agent that serves the port of a page on this machine', () => {
    expect(servingAgent(servers, 'http://localhost:5173/settings')).toEqual({ agentId: 'a1', port: 5173 })
    expect(servingAgent(servers, 'http://127.0.0.1:5173/')).toEqual({ agentId: 'a1', port: 5173 })
    expect(servingAgent(servers, 'http://[::1]:5173/')).toEqual({ agentId: 'a1', port: 5173 })
    expect(servingAgent(servers, 'http://app.localhost:5173/')).toEqual({ agentId: 'a1', port: 5173 })
  })

  it('reads the default port of the scheme', () => {
    expect(servingAgent(servers, 'http://localhost/')).toEqual({ agentId: 'a2', port: 80 })
    expect(servingAgent(servers, 'https://localhost/')).toEqual({ agentId: 'a3', port: 443 })
  })

  it('finds none for a port that a terminal or nothing serves', () => {
    expect(servingAgent(servers, 'http://localhost:8080/')).toBeUndefined()
    expect(servingAgent(servers, 'http://localhost:9999/')).toBeUndefined()
  })

  it('finds none for a page elsewhere, about:blank, or no page', () => {
    expect(servingAgent(servers, 'http://example.com:5173/')).toBeUndefined()
    expect(servingAgent(servers, 'about:blank')).toBeUndefined()
    expect(servingAgent(servers, '')).toBeUndefined()
    expect(servingAgent(servers, undefined)).toBeUndefined()
  })

  it('reads every loopback spelling of the Worker\'s own machine', () => {
    expect(servingAgent(servers, 'http://0.0.0.0:5173/')).toEqual({ agentId: 'a1', port: 5173 })
    expect(servingAgent(servers, 'http://127.1.2.3:5173/')).toEqual({ agentId: 'a1', port: 5173 })
    expect(servingAgent(servers, 'http://LOCALHOST:5173/')).toEqual({ agentId: 'a1', port: 5173 })
    expect(servingAgent(servers, 'http://localhost.:5173/')).toEqual({ agentId: 'a1', port: 5173 })
    expect(servingAgent(servers, 'http://app.localhost.:5173/')).toEqual({ agentId: 'a1', port: 5173 })
    expect(servingAgent(servers, 'http://[0:0:0:0:0:0:0:1]:5173/')).toEqual({ agentId: 'a1', port: 5173 })
  })

  // A name that only contains `localhost` is another machine.
  it('finds none for a host that only resembles localhost', () => {
    expect(servingAgent(servers, 'http://notlocalhost:5173/')).toBeUndefined()
    expect(servingAgent(servers, 'http://localhost.example.com:5173/')).toBeUndefined()
    expect(servingAgent(servers, 'http://10.0.0.1:5173/')).toBeUndefined()
  })

  it('finds none for a scheme other than http and https', () => {
    expect(servingAgent(servers, 'ws://localhost:5173/')).toBeUndefined()
    expect(servingAgent(servers, 'ftp://localhost:5173/')).toBeUndefined()
  })

  // The Worker lists each listener of a port; a terminal's listener listed
  // first does not hide the agent's.
  it('finds the agent among the listeners of one port', () => {
    expect(servingAgent([
      create(BrowserDevServerSchema, { port: 3000, terminalId: 't1' }),
      create(BrowserDevServerSchema, { port: 3000 }),
      create(BrowserDevServerSchema, { port: 3000, agentId: 'a2' }),
    ], 'http://localhost:3000/')).toEqual({ agentId: 'a2', port: 3000 })
  })
})

describe('groupAgentsByBranch', () => {
  it('groups by branch in the order of the agents', () => {
    const groups = groupAgentsByBranch([DOCS, API, FIX_AUTH], a => ({ key: a.workingDir ?? '', label: a.workingDir ?? '' }))
    expect(groups.map(g => [
      g.branch.label,
      g.agents.map(a => a.id),
    ])).toEqual([
      [
        'fix-auth',
        ['a3', 'a1'],
      ],
      [
        'main',
        ['a2'],
      ],
    ])
  })

  it('answers no group for no agent', () => {
    expect(groupAgentsByBranch([], () => ({ key: '', label: '' }))).toEqual([])
  })
})

describe('BrowserBindMenu', () => {
  function renderMenu(overrides: Partial<BrowserBindMenuProps> = {}) {
    const props: BrowserBindMenuProps = {
      selectedAgentId: '',
      directory: directory([DOCS, API, FIX_AUTH]),
      suggestions: [],
      onSelect: vi.fn(),
      onOpen: vi.fn(),
      testId: 'bind',
      ...overrides,
    }
    render(() => <BrowserBindMenu {...props} />)
    return props
  }

  it('reads Choose agent with no agent chosen', () => {
    renderMenu()
    expect(screen.getByTestId('bind-trigger')).toHaveTextContent('To: Choose agent')
  })

  it('names the chosen agent', () => {
    renderMenu({ selectedAgentId: 'a1' })
    expect(screen.getByTestId('bind-trigger')).toHaveTextContent('To: Claude Code · fix-auth')
  })

  it('reads Choose agent for a chosen agent that it does not list', () => {
    renderMenu({ selectedAgentId: 'closed-agent' })
    expect(screen.getByTestId('bind-trigger')).toHaveTextContent('To: Choose agent')
  })

  it('lists the suggestions first with their reasons, then the agents by branch', () => {
    const props = renderMenu({
      suggestions: [
        { agent: FIX_AUTH, reason: 'owner' },
        { agent: API, reason: 'serves :5173' },
      ],
    })
    fireEvent.click(screen.getByTestId('bind-trigger'))
    expect(props.onOpen).toHaveBeenCalledOnce()

    const menu = screen.getByTestId('bind-menu')
    const rows = [
      ...menu.querySelectorAll('[role="menuitemradio"], [data-testid="bind-branch"]'),
    ]
      .map(row => row.textContent)
    expect(rows).toEqual([
      'Claude Code · fix-authowner',
      'Codex · apiserves :5173',
      'fix-auth',
      'Claude Code · docs',
      'Claude Code · fix-auth',
      'main',
      'Codex · api',
    ])
  })

  it('chooses an agent from a suggestion and from its branch', () => {
    const props = renderMenu({
      suggestions: [
        { agent: API, reason: 'most recent' },
      ],
    })
    fireEvent.click(screen.getByTestId('bind-trigger'))
    fireEvent.click(screen.getByTestId('bind-suggestion-a2'))
    fireEvent.click(screen.getByTestId('bind-trigger'))
    fireEvent.click(screen.getByTestId('bind-agent-a3'))
    expect(vi.mocked(props.onSelect).mock.calls).toEqual([
      ['a2'],
      ['a3'],
    ])
  })

  it('asks for a refresh each time it opens, and not when it closes', () => {
    const props = renderMenu()
    fireEvent.click(screen.getByTestId('bind-trigger'))
    expect(props.onOpen).toHaveBeenCalledOnce()
    fireEvent.click(screen.getByTestId('bind-trigger'))
    expect(props.onOpen).toHaveBeenCalledOnce()
    fireEvent.click(screen.getByTestId('bind-trigger'))
    expect(props.onOpen).toHaveBeenCalledTimes(2)
  })

  it('checks a chosen agent among the suggestions too', () => {
    renderMenu({
      selectedAgentId: 'a2',
      suggestions: [
        { agent: FIX_AUTH, reason: 'owner' },
        { agent: API, reason: 'most recent' },
      ],
    })
    fireEvent.click(screen.getByTestId('bind-trigger'))
    expect(screen.getByTestId('bind-suggestion-a2')).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByTestId('bind-suggestion-a1')).toHaveAttribute('aria-checked', 'false')
  })

  it('lists no Suggested section without a suggestion', () => {
    renderMenu({ suggestions: [] })
    fireEvent.click(screen.getByTestId('bind-trigger'))
    expect(screen.getByTestId('bind-menu')).not.toHaveTextContent('Suggested')
    expect(screen.queryByTestId('bind-suggestion-a1')).toBeNull()
  })

  it('states the chosen agent on its trigger for other code', () => {
    renderMenu({ selectedAgentId: 'a2' })
    expect(screen.getByTestId('bind-trigger')).toHaveAttribute('data-agent-id', 'a2')
  })

  it('checks the chosen agent', () => {
    renderMenu({ selectedAgentId: 'a2' })
    fireEvent.click(screen.getByTestId('bind-trigger'))
    expect(screen.getByTestId('bind-agent-a2')).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByTestId('bind-agent-a1')).toHaveAttribute('aria-checked', 'false')
  })

  // The new agent is chosen as an agent from the list is: the toolbar's menu
  // binds the tab to it, and the popover's menu sends the pick there.
  it('opens a new agent on the branch, and chooses it once it opened', async () => {
    const opened = deferred<string | undefined>()
    const props = renderMenu({
      directory: directory([DOCS, API, FIX_AUTH], {
        openAgentOnBranch: vi.fn(() => opened.promise),
      }),
    })
    fireEvent.click(screen.getByTestId('bind-trigger'))
    fireEvent.click(screen.getByTestId('bind-new-agent'))
    expect(props.directory.openAgentOnBranch).toHaveBeenCalledOnce()
    expect(props.onSelect).not.toHaveBeenCalled()

    opened.resolve('a9')
    await flush()
    expect(props.onSelect).toHaveBeenCalledExactlyOnceWith('a9')
  })

  it('chooses nothing when no agent opened', async () => {
    const props = renderMenu({
      directory: directory([DOCS], {
        openAgentOnBranch: vi.fn(async () => undefined),
      }),
    })
    fireEvent.click(screen.getByTestId('bind-trigger'))
    fireEvent.click(screen.getByTestId('bind-new-agent'))
    await flush()
    expect(props.onSelect).not.toHaveBeenCalled()
  })

  // The user's latest choice wins: an agent that the user chose while the new
  // one opened stays chosen.
  it('keeps an agent that the user chose while the new agent opened', async () => {
    const opened = deferred<string | undefined>()
    const [selected, setSelected] = createSignal('a1')
    const onSelect = vi.fn()
    render(() => (
      <BrowserBindMenu
        selectedAgentId={selected()}
        directory={directory([DOCS, API, FIX_AUTH], {
          openAgentOnBranch: vi.fn(() => opened.promise),
        })}
        suggestions={[]}
        onSelect={onSelect}
        testId="bind"
      />
    ))
    fireEvent.click(screen.getByTestId('bind-trigger'))
    fireEvent.click(screen.getByTestId('bind-new-agent'))
    setSelected('a2')
    opened.resolve('a9')
    await flush()
    expect(onSelect).not.toHaveBeenCalled()
  })

  it('says so when no agent can receive a pick, and still offers a new agent', () => {
    renderMenu({
      directory: directory([]),
    })
    fireEvent.click(screen.getByTestId('bind-trigger'))
    expect(screen.getByTestId('bind-empty')).toHaveTextContent('No agent in this workspace can receive a pick.')
    expect(screen.getByTestId('bind-new-agent')).toBeEnabled()
  })

  it('keeps existing agent row DOM nodes when the directory returns a fresh array with the same ids', () => {
    const [list, setList] = createSignal<readonly AgentTab[]>([DOCS, API, FIX_AUTH])
    render(() => (
      <BrowserBindMenu
        selectedAgentId="a1"
        directory={directory([], { agents: list })}
        suggestions={[]}
        onSelect={vi.fn()}
        testId="bind"
      />
    ))
    const rowBefore = screen.getByTestId('bind-agent-a1')
    const branchBefore = screen.getAllByTestId('bind-branch')[0]
    setList([
      { ...DOCS },
      { ...API },
      { ...FIX_AUTH },
    ])
    expect(screen.getByTestId('bind-agent-a1')).toBe(rowBefore)
    expect(screen.getAllByTestId('bind-branch')[0]).toBe(branchBefore)
  })

  it('handles a rejecting openAgentOnBranch callback without an unhandled rejection', async () => {
    const unhandled: unknown[] = []
    const onUnhandled = (reason: unknown) => {
      unhandled.push(reason)
    }
    process.on('unhandledRejection', onUnhandled)
    try {
      const props = renderMenu({
        directory: directory([DOCS], {
          openAgentOnBranch: vi.fn(() => Promise.reject(new Error('cannot open agent'))),
        }),
      })
      fireEvent.click(screen.getByTestId('bind-trigger'))
      fireEvent.click(screen.getByTestId('bind-new-agent'))
      await flush()
      await flush()
      expect(props.onSelect).not.toHaveBeenCalled()
      expect(unhandled).toEqual([])
    }
    finally {
      process.off('unhandledRejection', onUnhandled)
    }
  })

  it('disables itself with the reason', () => {
    const props = renderMenu({ disabledReason: 'This workspace is archived.' })
    const trigger = screen.getByTestId('bind-trigger')
    expect(trigger).toBeDisabled()
    const describedBy = trigger.getAttribute('aria-describedby')
    expect(describedBy).toBeTruthy()
    expect(document.getElementById(describedBy!)?.textContent).toBe('This workspace is archived.')
    fireEvent.click(trigger)
    expect(props.onOpen).not.toHaveBeenCalled()
  })
})
