import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BrowserStartPageProps } from './BrowserStartPage'
import type { BrowserDevServer } from '~/generated/proto/leapmux/v1/browser_pb'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactKind, ArtifactRevisionSchema, ArtifactRevisionViewSchema, ArtifactSummarySchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { BrowserDevServerSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { deferred } from '~/test-support/async'
import { BrowserStartPage, DEV_SERVER_REFRESH_MS, devServersByPort, devServerUrl } from './BrowserStartPage'

function server(init: MessageInitShape<typeof BrowserDevServerSchema>): BrowserDevServer {
  return create(BrowserDevServerSchema, {
    address: '127.0.0.1',
    ...init,
    url: init.url ?? `http://localhost:${init.port}`,
  })
}

const AGENT: Tab = {
  type: TabType.AGENT,
  id: 'agent-1',
  workspaceId: 'ws',
  agentProvider: AgentProvider.CLAUDE_CODE,
  title: 'fix-auth',
}

const TERMINAL: Tab = {
  type: TabType.TERMINAL,
  id: 'term-1',
  workspaceId: 'ws',
  title: 'zsh',
}

const SERVERS = [
  server({ port: 8080, terminalId: 'term-1', processName: 'python3' }),
  server({ port: 5432, processName: 'postgres' }),
  server({ port: 5173, agentId: 'agent-1', processName: 'node' }),
]

function resolveTab(id: string): Tab | undefined {
  return [AGENT, TERMINAL].find(tab => tab.id === id)
}

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  vi.useRealTimers()
})

function renderStartPage(overrides: Partial<BrowserStartPageProps> = {}) {
  const props: BrowserStartPageProps = {
    listServers: vi.fn(async () => SERVERS),
    resolveTab,
    disabledReason: undefined,
    onOpen: vi.fn(),
    ...overrides,
  }
  const result = render(() => <BrowserStartPage {...props} />)
  return { props, result }
}

/** Let the pending lookup answer. */
async function settle() {
  await vi.advanceTimersByTimeAsync(0)
}

describe('devServersByPort', () => {
  it('lists one server per port, in port order, preferring one with an owner', () => {
    const listed = devServersByPort([
      server({ port: 5173, address: '::', processName: 'node' }),
      server({ port: 3000, processName: 'ruby' }),
      server({
        port: 5173,
        address: '127.0.0.1',
        agentId: 'agent-1',
        processName: 'node',
      }),
      server({
        port: 5173,
        address: '0.0.0.0',
        terminalId: 'term-1',
        processName: 'node',
      }),
    ])
    expect(listed.map(s => [s.port, s.agentId, s.terminalId])).toEqual([
      [3000, '', ''],
      [5173, 'agent-1', ''],
    ])
  })

  it('lists nothing for no server', () => {
    expect(devServersByPort([])).toEqual([])
  })
})

describe('devServerUrl', () => {
  it('opens the Worker\'s URL, or localhost at the port when it states none', () => {
    expect(devServerUrl(server({ port: 5173, url: 'http://localhost:5173' }))).toBe('http://localhost:5173')
    expect(devServerUrl(create(BrowserDevServerSchema, { port: 3000 }))).toBe('http://localhost:3000')
  })
})

describe('BrowserStartPage', () => {
  it('lists the dev servers with who serves each one', async () => {
    renderStartPage()
    expect(screen.getByTestId('browser-dev-servers-loading')).toHaveTextContent('Looking for dev servers…')
    await settle()
    expect(screen.getByTestId('browser-dev-server-5173')).toHaveTextContent('localhost:5173served by Claude Code · fix-auth')
    expect(screen.getByTestId('browser-dev-server-8080')).toHaveTextContent('localhost:8080served by Terminal · zsh')
    expect(screen.getByTestId('browser-dev-server-5432')).toHaveTextContent('localhost:5432postgres')
    const ports = screen.getAllByRole('button').map(button => button.dataset.testid)
    expect(ports).toEqual(['browser-dev-server-5173', 'browser-dev-server-5432', 'browser-dev-server-8080'])
  })

  it('names the process when the owner tab is unknown here', async () => {
    renderStartPage({
      listServers: async () => [
        server({ port: 4000, agentId: 'gone', processName: 'vite' }),
      ],
    })
    await settle()
    expect(screen.getByTestId('browser-dev-server-4000')).toHaveTextContent('localhost:4000vite')
  })

  it('opens a server on click', async () => {
    const { props } = renderStartPage()
    await settle()
    fireEvent.click(screen.getByTestId('browser-dev-server-5173'))
    expect(props.onOpen).toHaveBeenCalledExactlyOnceWith('http://localhost:5173')
  })

  it('disables every server while it cannot open one', async () => {
    const { props } = renderStartPage({ disabledReason: 'An agent controls this browser.' })
    await settle()
    const button = screen.getByTestId('browser-dev-server-5173')
    expect(button).toBeDisabled()
    fireEvent.click(button)
    expect(props.onOpen).not.toHaveBeenCalled()
  })

  it('says so when no dev server listens', async () => {
    renderStartPage({
      listServers: async () => [],
    })
    await settle()
    expect(screen.getByTestId('browser-dev-servers-empty')).toHaveTextContent('No dev server listens on this Worker.')
  })

  it('asks again every 5 s, one request at a time, and stops when it closes', async () => {
    const listServers = vi.fn(async () => SERVERS)
    const { result } = renderStartPage({ listServers })
    await settle()
    expect(listServers).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(DEV_SERVER_REFRESH_MS - 1)
    expect(listServers).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(listServers).toHaveBeenCalledTimes(2)
    result.unmount()
    await vi.advanceTimersByTimeAsync(DEV_SERVER_REFRESH_MS * 3)
    expect(listServers).toHaveBeenCalledTimes(2)
  })

  it('shows a new server at the next refresh', async () => {
    const listServers = vi.fn<() => Promise<readonly BrowserDevServer[]>>()
      .mockResolvedValueOnce([])
      .mockResolvedValue([
        server({ port: 3000, processName: 'ruby' }),
      ])
    renderStartPage({ listServers })
    await settle()
    expect(screen.queryByTestId('browser-dev-server-3000')).toBeNull()
    await vi.advanceTimersByTimeAsync(DEV_SERVER_REFRESH_MS)
    expect(screen.getByTestId('browser-dev-server-3000')).toBeInTheDocument()
  })

  it('states a failed lookup, keeps the last list, and asks again', async () => {
    const listServers = vi.fn<() => Promise<readonly BrowserDevServer[]>>()
      .mockRejectedValueOnce(new Error('the Worker is offline'))
      .mockResolvedValueOnce(SERVERS)
      .mockRejectedValueOnce(new Error('lsof timed out'))
    renderStartPage({ listServers })
    await settle()
    expect(screen.getByTestId('browser-dev-servers-loading')).toHaveTextContent('the Worker is offline')
    await vi.advanceTimersByTimeAsync(DEV_SERVER_REFRESH_MS)
    expect(screen.getByTestId('browser-dev-server-5173')).toBeInTheDocument()
    // The answer cleared the first failure.
    expect(screen.queryByTestId('browser-dev-servers-error')).toBeNull()
    expect(screen.queryByTestId('browser-dev-servers-loading')).toBeNull()
    await vi.advanceTimersByTimeAsync(DEV_SERVER_REFRESH_MS)
    expect(screen.getByTestId('browser-dev-servers-error')).toHaveTextContent('lsof timed out')
    expect(screen.getByTestId('browser-dev-server-5173')).toBeInTheDocument()
  })

  it('clears a failure once the Worker answers again', async () => {
    const listServers = vi.fn<() => Promise<readonly BrowserDevServer[]>>()
      .mockResolvedValueOnce(SERVERS)
      .mockRejectedValueOnce(new Error('lsof timed out'))
      .mockResolvedValue(SERVERS)
    renderStartPage({ listServers })
    await settle()
    await vi.advanceTimersByTimeAsync(DEV_SERVER_REFRESH_MS)
    expect(screen.getByTestId('browser-dev-servers-error')).toHaveTextContent('lsof timed out')
    await vi.advanceTimersByTimeAsync(DEV_SERVER_REFRESH_MS)
    expect(screen.queryByTestId('browser-dev-servers-error')).toBeNull()
    expect(screen.getByTestId('browser-dev-server-5173')).toBeInTheDocument()
  })

  it('states its own words for a failure that carries no message', async () => {
    renderStartPage({
      listServers: () => Promise.reject(new Response()),
    })
    await settle()
    expect(screen.getByTestId('browser-dev-servers-loading')).toHaveTextContent('Cannot list the dev servers of this Worker.')
  })

  // The next lookup starts 5 s after the last answer, so a slow Worker never
  // has two lookups waiting.
  it('starts no lookup while one waits for its answer', async () => {
    const first = deferred<readonly BrowserDevServer[]>()
    const listServers = vi.fn<() => Promise<readonly BrowserDevServer[]>>()
      .mockReturnValueOnce(first.promise)
      .mockResolvedValue(SERVERS)
    renderStartPage({ listServers })
    await vi.advanceTimersByTimeAsync(DEV_SERVER_REFRESH_MS * 3)
    expect(listServers).toHaveBeenCalledTimes(1)
    first.resolve([])
    await settle()
    await vi.advanceTimersByTimeAsync(DEV_SERVER_REFRESH_MS - 1)
    expect(listServers).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(listServers).toHaveBeenCalledTimes(2)
  })

  // An answer that arrives after the page closed schedules nothing more.
  it.each([
    [
      'an answer',
      (lookup: ReturnType<typeof deferred<readonly BrowserDevServer[]>>) => lookup.resolve(SERVERS),
    ],
    [
      'a failure',
      (lookup: ReturnType<typeof deferred<readonly BrowserDevServer[]>>) => lookup.reject(new Error('the Worker is offline')),
    ],
  ])('asks nothing more after %s that arrives once it closed', async (_, settleLookup) => {
    const lookup = deferred<readonly BrowserDevServer[]>()
    const listServers = vi.fn<() => Promise<readonly BrowserDevServer[]>>()
      .mockReturnValueOnce(lookup.promise)
      .mockResolvedValue(SERVERS)
    const { result } = renderStartPage({ listServers })
    await settle()
    result.unmount()
    settleLookup(lookup)
    await settle()
    await vi.advanceTimersByTimeAsync(DEV_SERVER_REFRESH_MS * 3)
    expect(listServers).toHaveBeenCalledTimes(1)
  })

  it('opens the server at the URL that the Worker states', async () => {
    const { props } = renderStartPage({
      listServers: async () => [
        server({ port: 8443, url: 'https://localhost:8443/app', processName: 'caddy' }),
      ],
    })
    await settle()
    fireEvent.click(screen.getByTestId('browser-dev-server-8443'))
    expect(props.onOpen).toHaveBeenCalledExactlyOnceWith('https://localhost:8443/app')
  })

  it('lists HTML artifacts when expanded and opens the chosen artifact in offline Browser mode', async () => {
    const summary = create(ArtifactSummarySchema, {
      latest: create(ArtifactRevisionViewSchema, {
        revision: create(ArtifactRevisionSchema, {
          ref: { artifactId: 'html-a', revisionId: 'rev-1' },
          kind: ArtifactKind.HTML,
          title: 'Interactive Prototype',
          fileName: 'proto.html',
        }),
      }),
    })
    const listHtmlArtifacts = vi.fn(async () => [summary])
    const onOpenOfflineArtifact = vi.fn()
    renderStartPage({ listHtmlArtifacts, onOpenOfflineArtifact })
    await settle()

    expect(listHtmlArtifacts).not.toHaveBeenCalled()
    const details = screen.getByTestId('browser-start-html-artifacts') as HTMLDetailsElement
    details.open = true
    fireEvent(details, new Event('toggle'))
    await settle()

    expect(listHtmlArtifacts).toHaveBeenCalledOnce()
    const btn = screen.getByTestId('browser-start-artifact-html-a')
    expect(btn).toHaveTextContent('Interactive Prototype')
    fireEvent.click(btn)
    expect(onOpenOfflineArtifact).toHaveBeenCalledExactlyOnceWith(summary)
  })

  it('pauses dev-server polling while the document is hidden and refreshes immediately when visible again', async () => {
    let visibility: DocumentVisibilityState = 'visible'
    const originalDesc = Object.getOwnPropertyDescriptor(document, 'visibilityState')
    Object.defineProperty(document, 'visibilityState', {
      configurable: true,
      get: () => visibility,
    })
    try {
      const listServers = vi.fn(async () => SERVERS)
      renderStartPage({ listServers })
      await settle()
      expect(listServers).toHaveBeenCalledTimes(1)

      // Hide the document: polling must pause across multiple refresh intervals.
      visibility = 'hidden'
      document.dispatchEvent(new Event('visibilitychange'))
      await vi.advanceTimersByTimeAsync(DEV_SERVER_REFRESH_MS * 4)
      expect(listServers).toHaveBeenCalledTimes(1)

      // Become visible again: refresh fires immediately and resumes 5 s polling.
      visibility = 'visible'
      document.dispatchEvent(new Event('visibilitychange'))
      await settle()
      expect(listServers).toHaveBeenCalledTimes(2)

      await vi.advanceTimersByTimeAsync(DEV_SERVER_REFRESH_MS)
      expect(listServers).toHaveBeenCalledTimes(3)
    }
    finally {
      if (originalDesc)
        Object.defineProperty(document, 'visibilityState', originalDesc)
      else
        delete (document as unknown as Record<string, unknown>).visibilityState
    }
  })

  it('keeps HTML artifact buttons enabled while an agent controls the current tab and scopes summary to the Worker', async () => {
    const summary = create(ArtifactSummarySchema, {
      latest: create(ArtifactRevisionViewSchema, {
        revision: create(ArtifactRevisionSchema, {
          ref: { artifactId: 'html-b', revisionId: 'rev-1' },
          kind: ArtifactKind.HTML,
          title: 'Very Long HTML Artifact Title That Must Truncate Inside The 420px Section',
          fileName: 'long.html',
        }),
      }),
    })
    const onOpenOfflineArtifact = vi.fn()
    renderStartPage({
      disabledReason: 'An agent controls this browser. Take control to open a page.',
      listHtmlArtifacts: vi.fn(async () => [summary]),
      onOpenOfflineArtifact,
    })
    await settle()

    const details = screen.getByTestId('browser-start-html-artifacts') as HTMLDetailsElement
    expect(details.querySelector('summary')).toHaveTextContent('HTML artifacts on this Worker')
    details.open = true
    fireEvent(details, new Event('toggle'))
    await settle()

    const btn = screen.getByTestId('browser-start-artifact-html-b')
    expect(btn).toBeEnabled()
    fireEvent.click(btn)
    expect(onOpenOfflineArtifact).toHaveBeenCalledExactlyOnceWith(summary)
  })

  it('preserves dev-server button DOM nodes across 5 s polls when ports stay the same', async () => {
    const listServers = vi.fn(async () => [
      server({ port: 5173, agentId: 'agent-1', processName: 'node' }),
      server({ port: 8080, terminalId: 'term-1', processName: 'python3' }),
    ])
    renderStartPage({ listServers })
    await settle()
    const buttonBefore = screen.getByTestId('browser-dev-server-5173')

    await vi.advanceTimersByTimeAsync(DEV_SERVER_REFRESH_MS)
    await settle()
    expect(listServers).toHaveBeenCalledTimes(2)
    expect(screen.getByTestId('browser-dev-server-5173')).toBe(buttonBefore)
  })
})
