import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BrowserAgentDirectory } from './BrowserBindMenu'
import type { BrowserPickPopoverProps, PickSend } from './BrowserPickPopover'
import type { AgentTab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import {
  AgentCommandAvailability,
  AgentCommandKind,
  AgentCommandOrigin,
  AgentCommandSchema,
  AgentCommandSource,
  AgentProvider,
  ListAgentCommandsResponseSchema,
  SideChatSourceKind,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { BrowserPickSchema, BrowserSourceLocationSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { FindFilesResponseSchema, FoundFileEntrySchema } from '~/generated/proto/leapmux/v1/file_pb'
import { setCompletionMentionsProviderForTests, setFindFilesRpcForTests } from '~/lib/completion/sources/mentionSource'
import { resetSkillSourceCacheForTests } from '~/lib/completion/sources/skillSource'
import { loadEmojiDataset, loadEntityDataset } from '~/lib/completion/unicodeLoader'
import { SideChatsContext } from '~/stores/sideChats.store'
import { deferred, flush } from '~/test-support/async'
import { renderWithPreferences } from '~/test-support/preferencesProvider'
import { sideChatsFixture } from '~/test-support/sideChats'
import { BrowserPickPopover, pickElementLine, pickPopoverPlace, pickSourceLine } from './BrowserPickPopover'

function agent(id: string, title: string): AgentTab {
  return {
    type: TabType.AGENT,
    id,
    workspaceId: 'ws',
    workerId: 'w-1',
    agentProvider: AgentProvider.CLAUDE_CODE,
    title,
  }
}

const FIX_AUTH = agent('a1', 'fix-auth')
const API = agent('a2', 'api')

function pick(init: MessageInitShape<typeof BrowserPickSchema> = {}) {
  return create(BrowserPickSchema, {
    pickId: 'k1',
    pageId: 'p1',
    ref: 'e42',
    role: 'button',
    name: 'Save changes',
    cropPng: new Uint8Array([0x89, 0x50]),
    // A message, not an init: the spread below may replace it with either.
    source: create(BrowserSourceLocationSchema, {
      framework: 'react',
      component: 'SaveBar',
      file: 'src/settings/SaveBar.tsx',
      line: 37,
      column: 5,
    }),
    block: '```leapmux-browser-pick\n```',
    ...init,
  })
}

function directory(overrides: Partial<BrowserAgentDirectory> = {}): BrowserAgentDirectory {
  return {
    agents: () => [FIX_AUTH, API],
    branchOf: () => ({ key: 'main', label: 'main' }),
    isWorking: () => false,
    canSteer: () => false,
    openAgentOnBranch: vi.fn(async () => undefined),
    ...overrides,
  }
}

/** A directory in which `working` lists the agents that work, and `steering` those whose turn takes a steer. */
function workingDirectory(working: readonly string[], steering: readonly string[] = working): BrowserAgentDirectory {
  return directory({
    isWorking: agentId => working.includes(agentId),
    canSteer: agentId => steering.includes(agentId),
  })
}

// jsdom has no object URLs, so each test installs its own and puts back what was there.
const original = {
  createObjectURL: URL.createObjectURL,
  revokeObjectURL: URL.revokeObjectURL,
}

beforeEach(() => {
  let next = 0
  URL.createObjectURL = vi.fn(() => `blob:crop-${next++}`)
  URL.revokeObjectURL = vi.fn()
})

afterEach(() => {
  URL.createObjectURL = original.createObjectURL
  URL.revokeObjectURL = original.revokeObjectURL
  resetSkillSourceCacheForTests()
  setFindFilesRpcForTests(undefined)
  setCompletionMentionsProviderForTests(undefined)
  vi.restoreAllMocks()
})

function renderPopover(overrides: Partial<BrowserPickPopoverProps> = {}) {
  const props: BrowserPickPopoverProps = {
    pick: pick(),
    workerId: 'worker',
    anchor: () => ({ x: 10, y: 20, width: 96, height: 32 }),
    boundAgentId: 'a1',
    directory: directory(),
    suggestions: [],
    onBindMenuOpen: vi.fn(),
    onSend: vi.fn(async () => {}),
    onDismiss: vi.fn(),
    ...overrides,
  }
  const result = renderWithPreferences(() => <BrowserPickPopover {...props} />)
  return { props, result }
}

describe('the Ask in Side Chat action', () => {
  function renderInShell(overrides: Partial<BrowserPickPopoverProps> = {}) {
    const f = sideChatsFixture()
    onTestFinished(f.dispose)
    onTestFinished(cleanup)
    const onDismiss = vi.fn()
    renderWithPreferences(() => (
      <SideChatsContext.Provider value={f.store}>
        <BrowserPickPopover
          workerId="worker"
          pick={pick({ url: 'https://user:secret@app.example/settings?token=abc#frag' })}
          anchor={() => null}
          boundAgentId="a1"
          directory={directory()}
          suggestions={[]}
          onBindMenuOpen={vi.fn()}
          onSend={vi.fn(async () => {})}
          onDismiss={onDismiss}
          {...overrides}
        />
      </SideChatsContext.Provider>
    ))
    return { f, onDismiss }
  }

  it('asks about the element without the secrets of its address, takes the note along, and closes', () => {
    const { f, onDismiss } = renderInShell()
    fireEvent.input(screen.getByTestId('browser-pick-note'), { target: { value: 'Why is it disabled?' } })
    fireEvent.click(screen.getByTestId('browser-pick-side-chat'))
    const [card] = f.store.floating()
    expect(f.store.get(card!.id)).toMatchObject({
      question: 'Why is it disabled?',
      source: {
        workerId: 'worker',
        excerpt: '```leapmux-browser-pick\n```',
        subject: { case: 'unanchored', value: { kind: SideChatSourceKind.BROWSER_ELEMENT, label: 'button "Save changes" on app.example/settings' } },
      },
    })
    expect(f.ask).not.toHaveBeenCalled()
    expect(onDismiss).toHaveBeenCalledOnce()
  })

  it('leaves the picked element visible, and not the popover that closes', () => {
    const { f } = renderInShell({ anchor: () => ({ x: 30, y: 40, width: 50, height: 20 }) })
    const area = screen.getByTestId('browser-pick-side-chat').closest('body > div') as HTMLElement
    vi.spyOn(area, 'getBoundingClientRect').mockReturnValue(new DOMRect(200, 100, 800, 600))
    fireEvent.click(screen.getByTestId('browser-pick-side-chat'))
    expect(f.store.floating()[0]?.card?.placement).toMatchObject({ anchor: { selection: { left: 230, top: 140, width: 50, height: 20 } } })
  })

  it('is absent without a store, and disabled without an agent', () => {
    renderPopover()
    expect(screen.queryByTestId('browser-pick-side-chat')).not.toBeInTheDocument()
    cleanup()
    const f = sideChatsFixture()
    onTestFinished(f.dispose)
    f.resolve.mockReturnValue(undefined)
    renderWithPreferences(() => (
      <SideChatsContext.Provider value={f.store}>
        <BrowserPickPopover workerId="worker" pick={pick()} anchor={() => null} boundAgentId="" directory={directory()} suggestions={[]} onBindMenuOpen={vi.fn()} onSend={vi.fn(async () => {})} onDismiss={vi.fn()} />
      </SideChatsContext.Provider>
    ))
    expect(screen.getByTestId('browser-pick-side-chat')).toBeDisabled()
  })
})

describe('pickElementLine', () => {
  it('states the role and the quoted name', () => {
    expect(pickElementLine({ role: 'button', name: 'Save changes' })).toBe('button "Save changes"')
  })

  it('states the role alone with no name, and "element" with no role', () => {
    expect(pickElementLine({ role: 'img', name: '' })).toBe('img')
    expect(pickElementLine({ role: '', name: '' })).toBe('element')
  })

  it('trims whitespace around role and name and falls back to element when role is empty', () => {
    expect(pickElementLine({ role: '  button  ', name: '  Save  ' })).toBe('button "Save"')
    expect(pickElementLine({ role: '   ', name: 'Save' })).toBe('element "Save"')
    expect(pickElementLine({ role: 'button', name: '   ' })).toBe('button')
  })
})

describe('pickSourceLine', () => {
  it('states the file and the line, or the file alone with no line', () => {
    expect(pickSourceLine(create(BrowserPickSchema, {
      source: { file: 'a.vue', line: 3 },
    }).source!)).toBe('a.vue:3')
    expect(pickSourceLine(create(BrowserPickSchema, {
      source: { file: 'a.vue', line: 0 },
    }).source!)).toBe('a.vue')
  })
})

describe('pickPopoverPlace', () => {
  const popover = { width: 300, height: 200 }
  const area = { width: 800, height: 600 }

  it('goes below the element when it fits there', () => {
    expect(pickPopoverPlace({ x: 100, y: 50, width: 96, height: 32 }, popover, area)).toEqual({ left: 100, top: 90 })
  })

  it('goes above the element when only that side fits', () => {
    expect(pickPopoverPlace({
      x: 100,
      y: 500,
      width: 96,
      height: 32,
    }, popover, area)).toEqual({ left: 100, top: 292 })
  })

  it('goes as low as it fits when neither side fits', () => {
    expect(pickPopoverPlace({
      x: 100,
      y: 150,
      width: 96,
      height: 400,
    }, popover, area)).toEqual({ left: 100, top: 392 })
  })

  it('stays inside the area across', () => {
    expect(pickPopoverPlace({ x: 700, y: 50, width: 96, height: 32 }, popover, area).left).toBe(492)
    expect(pickPopoverPlace({ x: -40, y: 50, width: 96, height: 32 }, popover, area).left).toBe(8)
  })

  it('goes to the top, centered, with no element box', () => {
    expect(pickPopoverPlace(null, popover, area)).toEqual({ left: 250, top: 8 })
  })

  // Exactly the room it needs, with the gap on both sides, is room enough.
  it('goes below the element when the room below fits it exactly', () => {
    // 50 + 32 + 8 = 90; 90 + 200 + 8 = 298, the area's height.
    expect(pickPopoverPlace({ x: 100, y: 50, width: 96, height: 32 }, popover, { width: 800, height: 298 })).toEqual({ left: 100, top: 90 })
    expect(pickPopoverPlace({ x: 100, y: 50, width: 96, height: 32 }, popover, { width: 800, height: 297 }).top).not.toBe(90)
  })

  it('goes above the element when the room above fits it exactly', () => {
    // 216 - 8 - 200 = 8, the gap at the top; below, 216 + 400 + 8 passes the area.
    expect(pickPopoverPlace({
      x: 100,
      y: 216,
      width: 96,
      height: 400,
    }, popover, area)).toEqual({ left: 100, top: 8 })
    expect(pickPopoverPlace({
      x: 100,
      y: 215,
      width: 96,
      height: 400,
    }, popover, area).top).toBe(392)
  })

  // A popover taller than the area keeps its top inside it.
  it('keeps its top at the gap in an area shorter than itself', () => {
    expect(pickPopoverPlace({ x: 100, y: 20, width: 96, height: 32 }, popover, { width: 800, height: 120 })).toEqual({ left: 100, top: 8 })
  })

  it('keeps to the start edge in an area narrower than itself', () => {
    expect(pickPopoverPlace({ x: 100, y: 0, width: 10, height: 10 }, popover, { width: 200, height: 100 })).toEqual({ left: 8, top: 8 })
  })
})

describe('BrowserPickPopover', () => {
  // The row wraps when To: leaves no room; the buttons wrap as one group, so
  // the last one never sits alone on a line.
  it('keeps its buttons in one group at the end of the row', () => {
    renderPopover({
      directory: workingDirectory(['a1']),
    })
    const group = screen.getByTestId('browser-pick-send-buttons')
    for (const testId of ['browser-pick-steer', 'browser-pick-queue'])
      expect(group).toContainElement(screen.getByTestId(testId))
    expect(group).not.toContainElement(screen.getByTestId('browser-pick-to-trigger'))
  })

  it('shows the element, its ref, its source and its crop', () => {
    renderPopover()
    expect(screen.getByTestId('browser-pick-element')).toHaveTextContent('button "Save changes"@e42')
    expect(screen.getByTestId('browser-pick-source')).toHaveTextContent('src/settings/SaveBar.tsx:37 · <SaveBar>')
    expect(screen.queryByTestId('browser-pick-approximate')).toBeNull()
    expect(screen.getByTestId('browser-pick-crop')).toHaveAttribute('src', 'blob:crop-0')
  })

  it('marks an approximate source line', () => {
    renderPopover({
      pick: pick({
        source: { file: 'src/App.tsx', line: 9, approximate: true },
      }),
    })
    expect(screen.getByTestId('browser-pick-approximate')).toHaveTextContent('≈')
    expect(screen.getByTestId('browser-pick-source')).toHaveTextContent('src/App.tsx:9')
  })

  it('shows no source line for a pick without a source, and no crop without one', () => {
    renderPopover({
      pick: pick({
        source: undefined,
        cropPng: new Uint8Array(),
      }),
    })
    expect(screen.queryByTestId('browser-pick-source')).toBeNull()
    expect(screen.queryByTestId('browser-pick-crop')).toBeNull()
  })

  it('releases the crop when it closes', () => {
    const { result } = renderPopover()
    result.unmount()
    expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:crop-0')
  })

  // A new pick in the same popover shows its own crop, and the old crop's URL
  // goes at once, not when the popover closes.
  it('replaces the crop of a new pick, and releases the old one', () => {
    const [current, setCurrent] = createSignal(pick())
    renderWithPreferences(() => (
      <BrowserPickPopover
        workerId="worker"
        pick={current()}
        anchor={() => null}
        boundAgentId="a1"
        directory={directory()}
        suggestions={[]}
        onBindMenuOpen={vi.fn()}
        onSend={vi.fn(async () => {})}
        onDismiss={vi.fn()}
      />
    ))
    expect(screen.getByTestId('browser-pick-crop')).toHaveAttribute('src', 'blob:crop-0')
    setCurrent(pick({
      pickId: 'k2',
      cropPng: new Uint8Array([1, 2, 3]),
    }))
    expect(URL.revokeObjectURL).toHaveBeenCalledExactlyOnceWith('blob:crop-0')
    expect(screen.getByTestId('browser-pick-crop')).toHaveAttribute('src', 'blob:crop-1')
    expect(screen.getByTestId('browser-pick-popover')).toHaveAttribute('data-pick-id', 'k2')
  })

  it('describes its crop for a screen reader', () => {
    renderPopover()
    expect(screen.getByTestId('browser-pick-crop')).toHaveAttribute('alt', 'The picked element: button "Save changes"')
  })

  // The page area is the popover's parent: it goes below the element there.
  it('places itself at the element in its page area', () => {
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      const size = this.dataset.testid === 'browser-pick-popover'
        ? { width: 300, height: 200 }
        : { width: 800, height: 600 }
      return DOMRect.fromRect(size)
    })
    renderPopover({
      anchor: () => ({ x: 120, y: 40, width: 96, height: 32 }),
    })
    const popover = screen.getByTestId('browser-pick-popover')
    expect(popover.style.left).toBe('120px')
    expect(popover.style.top).toBe('80px')
  })

  it('focuses the note', () => {
    renderPopover()
    expect(screen.getByTestId('browser-pick-note')).toHaveFocus()
  })

  // The input queue delivers at once while the agent is idle, so one button
  // is all that the popover needs then.
  it('shows Send alone while the chosen agent is idle, and sends to it with the note', async () => {
    const { props } = renderPopover()
    expect(screen.getByTestId('browser-pick-to-trigger')).toHaveTextContent('To: Claude Code · fix-auth')
    expect(screen.queryByTestId('browser-pick-queue')).toBeNull()
    expect(screen.queryByTestId('browser-pick-steer')).toBeNull()
    fireEvent.input(screen.getByTestId('browser-pick-note'), {
      target: { value: 'Why grey?' },
    })
    fireEvent.click(screen.getByTestId('browser-pick-send'))
    await flush()
    expect(props.onSend).toHaveBeenCalledExactlyOnceWith({ agentId: 'a1', note: 'Why grey?', mode: 'send' })
  })

  it('shows Steer and Queue instead of Send while the chosen agent works', () => {
    renderPopover({
      directory: workingDirectory(['a1']),
    })
    expect(screen.queryByTestId('browser-pick-send')).toBeNull()
    expect(screen.getByTestId('browser-pick-steer')).toBeEnabled()
    expect(screen.getByTestId('browser-pick-queue')).toBeEnabled()
  })

  it('queues to the chosen agent after its turn', async () => {
    const { props } = renderPopover({
      directory: workingDirectory(['a1']),
    })
    fireEvent.click(screen.getByTestId('browser-pick-queue'))
    await flush()
    expect(props.onSend).toHaveBeenCalledExactlyOnceWith({ agentId: 'a1', note: '', mode: 'queue' })
  })

  it('steers into the turn of the chosen agent', async () => {
    const { props } = renderPopover({
      directory: workingDirectory(['a1']),
    })
    fireEvent.click(screen.getByTestId('browser-pick-steer'))
    await flush()
    expect(props.onSend).toHaveBeenCalledExactlyOnceWith({ agentId: 'a1', note: '', mode: 'steer' })
  })

  // A provider that cannot steer still has a turn that a queued pick waits for.
  it('disables Steer and keeps Queue while the agent works but takes no steer', () => {
    renderPopover({
      directory: workingDirectory(['a1'], []),
    })
    expect(screen.getByTestId('browser-pick-steer')).toBeDisabled()
    expect(screen.getByTestId('browser-pick-queue')).toBeEnabled()
    expect(screen.queryByTestId('browser-pick-send')).toBeNull()
  })

  it('switches between Send and Queue with Steer as the agent starts and ends its work', () => {
    const [working, setWorking] = createSignal(false)
    renderPopover({
      directory: directory({
        isWorking: () => working(),
        canSteer: () => working(),
      }),
    })
    expect(screen.getByTestId('browser-pick-send')).toBeEnabled()
    setWorking(true)
    expect(screen.queryByTestId('browser-pick-send')).toBeNull()
    expect(screen.getByTestId('browser-pick-queue')).toBeEnabled()
    expect(screen.getByTestId('browser-pick-steer')).toBeEnabled()
    setWorking(false)
    expect(screen.getByTestId('browser-pick-send')).toBeEnabled()
    expect(screen.queryByTestId('browser-pick-queue')).toBeNull()
    expect(screen.queryByTestId('browser-pick-steer')).toBeNull()
  })

  // The buttons follow the agent that the pick goes to, not the bound one.
  it('follows the work of the agent that the user chose', () => {
    renderPopover({
      directory: workingDirectory(['a2']),
    })
    expect(screen.getByTestId('browser-pick-send')).toBeEnabled()
    fireEvent.click(screen.getByTestId('browser-pick-to-trigger'))
    fireEvent.click(screen.getByTestId('browser-pick-to-agent-a2'))
    expect(screen.queryByTestId('browser-pick-send')).toBeNull()
    expect(screen.getByTestId('browser-pick-queue')).toBeEnabled()
  })

  it('reads Choose Agent with no binding, and sends nothing until the user chooses', async () => {
    const { props } = renderPopover({ boundAgentId: '' })
    expect(screen.getByTestId('browser-pick-to-trigger')).toHaveTextContent('To: Choose Agent')
    expect(screen.getByTestId('browser-pick-send')).toBeDisabled()
    expect(screen.queryByTestId('browser-pick-queue')).toBeNull()
    expect(screen.queryByTestId('browser-pick-steer')).toBeNull()
    fireEvent.click(screen.getByTestId('browser-pick-to-trigger'))
    expect(props.onBindMenuOpen).toHaveBeenCalledOnce()
    fireEvent.click(screen.getByTestId('browser-pick-to-agent-a2'))
    expect(screen.getByTestId('browser-pick-to-trigger')).toHaveTextContent('To: Claude Code · api')
    fireEvent.click(screen.getByTestId('browser-pick-send'))
    await flush()
    expect(props.onSend).toHaveBeenCalledExactlyOnceWith({ agentId: 'a2', note: '', mode: 'send' })
  })

  // The menu chooses the new agent once its tab exists, as it chooses a listed one.
  it('sends to the agent that New Agent on This Branch opened', async () => {
    const NEW_AGENT = agent('a9', 'new-agent')
    const [agents, setAgents] = createSignal<readonly AgentTab[]>([FIX_AUTH, API])
    const { props } = renderPopover({
      boundAgentId: '',
      directory: directory({
        agents,
        openAgentOnBranch: vi.fn(async () => {
          setAgents([NEW_AGENT, FIX_AUTH, API])
          return NEW_AGENT.id
        }),
      }),
    })
    fireEvent.click(screen.getByTestId('browser-pick-to-trigger'))
    fireEvent.click(screen.getByTestId('browser-pick-to-new-agent'))
    await waitFor(() => expect(screen.getByTestId('browser-pick-to-trigger')).toHaveTextContent('To: Claude Code · new-agent'))
    fireEvent.click(screen.getByTestId('browser-pick-send'))
    await flush()
    expect(props.onSend).toHaveBeenCalledExactlyOnceWith({ agentId: 'a9', note: '', mode: 'send' })
  })

  // The send carries the note as the user typed it; the message trims it.
  it('sends the note unchanged', async () => {
    const { props } = renderPopover()
    fireEvent.input(screen.getByTestId('browser-pick-note'), {
      target: { value: '  Fix\nthe padding.  ' },
    })
    fireEvent.click(screen.getByTestId('browser-pick-send'))
    await flush()
    expect(props.onSend).toHaveBeenCalledExactlyOnceWith({ agentId: 'a1', note: '  Fix\nthe padding.  ', mode: 'send' })
  })

  it('sends nothing from a disabled Send with no agent chosen', async () => {
    const { props } = renderPopover({ boundAgentId: '' })
    fireEvent.click(screen.getByTestId('browser-pick-send'))
    await flush()
    expect(props.onSend).not.toHaveBeenCalled()
  })

  it('ignores a binding to an agent that the menu does not list', () => {
    renderPopover({ boundAgentId: 'closed-agent' })
    expect(screen.getByTestId('browser-pick-to-trigger')).toHaveTextContent('To: Choose Agent')
    expect(screen.getByTestId('browser-pick-send')).toBeDisabled()
  })

  it('follows the binding until the user chooses an agent', () => {
    const [bound, setBound] = createSignal('a1')
    renderWithPreferences(() => (
      <BrowserPickPopover
        workerId="worker"
        pick={pick()}
        anchor={() => null}
        boundAgentId={bound()}
        directory={directory()}
        suggestions={[]}
        onBindMenuOpen={vi.fn()}
        onSend={vi.fn(async () => {})}
        onDismiss={vi.fn()}
      />
    ))
    setBound('a2')
    expect(screen.getByTestId('browser-pick-to-trigger')).toHaveTextContent('To: Claude Code · api')
    fireEvent.click(screen.getByTestId('browser-pick-to-trigger'))
    fireEvent.click(screen.getByTestId('browser-pick-to-agent-a1'))
    setBound('a2')
    expect(screen.getByTestId('browser-pick-to-trigger')).toHaveTextContent('To: Claude Code · fix-auth')
  })

  it('holds its buttons while a send is on its way, and frees them when it fails', async () => {
    const reply = deferred<void>()
    const sends: PickSend[] = []
    renderPopover({
      directory: workingDirectory(['a1']),
      onSend: (send) => {
        sends.push(send)
        return reply.promise
      },
    })
    fireEvent.click(screen.getByTestId('browser-pick-queue'))
    await flush()
    expect(screen.getByTestId('browser-pick-queue')).toBeDisabled()
    expect(screen.getByTestId('browser-pick-steer')).toBeDisabled()
    fireEvent.click(screen.getByTestId('browser-pick-steer'))
    expect(sends).toHaveLength(1)
    reply.reject(new Error('the channel closed'))
    await waitFor(() => expect(screen.getByTestId('browser-pick-queue')).toBeEnabled())
    expect(screen.getByTestId('browser-pick-popover')).toBeInTheDocument()
  })

  it('holds Send while a send is on its way', async () => {
    const reply = deferred<void>()
    const sends: PickSend[] = []
    const [working, setWorking] = createSignal(false)
    renderPopover({
      directory: directory({ isWorking: working }),
      onSend: (send) => {
        sends.push(send)
        return reply.promise
      },
    })
    fireEvent.click(screen.getByTestId('browser-pick-send'))
    await flush()
    setWorking(true)
    expect(screen.getByTestId('browser-pick-send')).toBeDisabled()
    expect(screen.getByTestId('browser-pick-send')).toHaveAttribute('aria-busy', 'true')
    expect(screen.getByTestId('browser-pick-send-spinner')).toBeInTheDocument()
    fireEvent.click(screen.getByTestId('browser-pick-send'))
    expect(sends).toHaveLength(1)
    setWorking(false)
    reply.resolve()
    await waitFor(() => expect(screen.getByTestId('browser-pick-send')).toBeEnabled())
    expect(screen.queryByTestId('browser-pick-send-spinner')).toBeNull()
  })

  it('closes on Esc and on its close button', () => {
    const { props } = renderPopover()
    fireEvent.keyDown(screen.getByTestId('browser-pick-note'), { key: 'Escape' })
    expect(props.onDismiss).toHaveBeenCalledOnce()
    fireEvent.click(screen.getByTestId('browser-pick-close'))
    expect(props.onDismiss).toHaveBeenCalledTimes(2)
  })

  // The Escape is the popover's: the shell's shortcuts, which listen on the
  // window, must not also act on it.
  it('keeps its Escape from the shortcuts of the shell', () => {
    const { props } = renderPopover()
    const shortcuts = vi.fn()
    window.addEventListener('keydown', shortcuts)
    try {
      const event = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
      screen.getByTestId('browser-pick-note').dispatchEvent(event)
      expect(props.onDismiss).toHaveBeenCalledOnce()
      expect(event.defaultPrevented).toBe(true)
      expect(shortcuts).not.toHaveBeenCalled()
    }
    finally {
      window.removeEventListener('keydown', shortcuts)
    }
  })

  // An Escape that ends an IME composition belongs to the composition.
  it('stays open on an Escape that ends a composition', () => {
    const { props } = renderPopover()
    fireEvent.keyDown(screen.getByTestId('browser-pick-note'), { key: 'Escape', isComposing: true })
    expect(props.onDismiss).not.toHaveBeenCalled()
  })

  it('stays open on a key other than Escape', () => {
    const { props } = renderPopover()
    fireEvent.keyDown(screen.getByTestId('browser-pick-note'), { key: 'Enter' })
    expect(props.onDismiss).not.toHaveBeenCalled()
  })

  it('leaves an Escape that a layer inside it took', () => {
    const { props } = renderPopover()
    const note = screen.getByTestId('browser-pick-note')
    note.addEventListener('keydown', e => e.preventDefault())
    fireEvent.keyDown(note, { key: 'Escape' })
    expect(props.onDismiss).not.toHaveBeenCalled()
  })

  it('saves the pick crop as an artifact when cropPng is present and hides or disables otherwise', async () => {
    const onSaveCrop = vi.fn(async () => {})
    const picked = pick({
      cropPng: new Uint8Array([137, 80, 78, 71]),
    })
    const { result } = renderPopover({ pick: picked, onSaveCrop })
    fireEvent.click(screen.getByTestId('browser-pick-save-artifact'))
    await flush()
    expect(onSaveCrop).toHaveBeenCalledExactlyOnceWith(picked)
    result.unmount()

    renderPopover({
      pick: pick({
        cropPng: new Uint8Array(),
      }),
      onSaveCrop,
    })
    expect(screen.queryByTestId('browser-pick-save-artifact')).toBeNull()
  })

  it('disables saving the pick crop when the workspace is archived', async () => {
    const onSaveCrop = vi.fn(async () => {})
    const picked = pick({
      cropPng: new Uint8Array([137, 80, 78, 71]),
    })
    renderPopover({ pick: picked, onSaveCrop, archived: true })
    const button = screen.getByTestId('browser-pick-save-artifact')
    expect(button).toBeDisabled()
    fireEvent.click(button)
    await flush()
    expect(onSaveCrop).not.toHaveBeenCalled()
  })

  it('disables To: menu and Send/Steer/Queue actions when the workspace is archived', async () => {
    const { props, result } = renderPopover({ archived: true })
    expect(screen.getByTestId('browser-pick-to-trigger')).toBeDisabled()
    const sendButton = screen.getByTestId('browser-pick-send')
    expect(sendButton).toBeDisabled()
    fireEvent.click(sendButton)
    await flush()
    expect(props.onSend).not.toHaveBeenCalled()
    result.unmount()

    const running = renderPopover({
      archived: true,
      directory: workingDirectory(['a1']),
    })
    expect(screen.getByTestId('browser-pick-to-trigger')).toBeDisabled()
    const steerButton = screen.getByTestId('browser-pick-steer')
    const queueButton = screen.getByTestId('browser-pick-queue')
    expect(steerButton).toBeDisabled()
    expect(queueButton).toBeDisabled()
    fireEvent.click(steerButton)
    fireEvent.click(queueButton)
    await flush()
    expect(running.props.onSend).not.toHaveBeenCalled()
  })

  it('disables Send when an explicitly chosen agent leaves the directory', () => {
    const [agents, setAgents] = createSignal([FIX_AUTH, API])
    renderWithPreferences(() => (
      <BrowserPickPopover
        workerId="worker"
        pick={pick()}
        anchor={() => null}
        boundAgentId="a1"
        directory={directory({ agents })}
        suggestions={[]}
        onBindMenuOpen={vi.fn()}
        onSend={vi.fn(async () => {})}
        onDismiss={vi.fn()}
      />
    ))
    fireEvent.click(screen.getByTestId('browser-pick-to-trigger'))
    fireEvent.click(screen.getByTestId('browser-pick-to-agent-a2'))
    expect(screen.getByTestId('browser-pick-send')).toBeEnabled()

    setAgents([FIX_AUTH])
    expect(screen.getByTestId('browser-pick-to-trigger')).toHaveTextContent('To: Choose Agent')
    expect(screen.getByTestId('browser-pick-send')).toBeDisabled()
  })

  it('resets saving state without an unhandled rejection when onSaveCrop rejects', async () => {
    const unhandled: unknown[] = []
    const onUnhandled = (reason: unknown) => {
      unhandled.push(reason)
    }
    process.on('unhandledRejection', onUnhandled)
    try {
      const onSaveCrop = vi.fn(() => Promise.reject(new Error('save failed')))
      const picked = pick({
        cropPng: new Uint8Array([137, 80, 78, 71]),
      })
      renderPopover({ pick: picked, onSaveCrop })
      const button = screen.getByTestId('browser-pick-save-artifact')
      fireEvent.click(button)
      await flush()
      await flush()
      expect(button).toBeEnabled()
      expect(unhandled).toEqual([])
    }
    finally {
      process.off('unhandledRejection', onUnhandled)
    }
  })

  it('passes selected agent workerId and workingDir to @skill and @file completion, blocks /, supports : and &, and closes completion on Escape before dismissing', async () => {
    await Promise.all([loadEmojiDataset(), loadEntityDataset()])
    const listCommandsRpc = vi.fn(async (workerId: string) => create(ListAgentCommandsResponseSchema, {
      commands: [
        create(AgentCommandSchema, {
          name: workerId === 'w-2' ? 'api-check' : 'deploy',
          description: 'Run deployment',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.PROJECT,
          leadingText: `/${workerId === 'w-2' ? 'api-check' : 'deploy'} `,
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        }),
      ],
      origin: AgentCommandOrigin.LIVE,
      triggerPrefixes: ['/'],
      revision: 1n,
    }))
    const findFilesRpc = vi.fn(async (_workerId: string, req: { rootPath: string }) => create(FindFilesResponseSchema, {
      entries: [
        create(FoundFileEntrySchema, {
          path: req.rootPath === '/repo/api' ? 'src/api.ts' : 'src/settings/SaveBar.tsx',
          isDir: false,
          score: 100,
        }),
      ],
      totalIndexed: 1,
      truncated: false,
      usedGitIndex: true,
    }))
    resetSkillSourceCacheForTests(listCommandsRpc)
    setFindFilesRpcForTests(findFilesRpc)

    const authAgent: AgentTab = {
      ...FIX_AUTH,
      workerId: 'w-1',
      workingDir: '/repo/app',
      workspaceId: 'ws-1',
    }
    const apiAgent: AgentTab = {
      ...API,
      workerId: 'w-2',
      workingDir: '/repo/api',
      workspaceId: 'ws-2',
    }
    const { props } = renderPopover({
      boundAgentId: 'a1',
      directory: directory({ agents: () => [authAgent, apiAgent] }),
    })

    const note = screen.getByTestId('browser-pick-note') as HTMLTextAreaElement

    // Leading `/` stays closed and does not fetch skills.
    note.value = '/dep'
    note.setSelectionRange(4, 4)
    fireEvent.input(note)
    await flush()
    expect(screen.queryByRole('option')).toBeNull()
    expect(listCommandsRpc).not.toHaveBeenCalled()

    // `@skill:` queries the selected agent's workerId and agentId.
    note.value = 'Run @skill:dep'
    note.setSelectionRange(14, 14)
    fireEvent.input(note)
    const skillOption = await screen.findByRole('option', { name: /\/deploy/ })
    expect(skillOption).toBeInTheDocument()
    expect(listCommandsRpc).toHaveBeenCalledWith('w-1', expect.objectContaining({
      target: { case: 'agentId', value: 'a1' },
    }))

    // Escape closes the open completion popover without dismissing BrowserPickPopover.
    const esc = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    note.dispatchEvent(esc)
    expect(esc.defaultPrevented).toBe(true)
    expect(props.onDismiss).not.toHaveBeenCalled()

    // `@file:` queries FindFiles using the selected agent's workerId and workingDir.
    note.value = 'Check @file:Save'
    note.setSelectionRange(16, 16)
    fireEvent.input(note)
    await screen.findByRole('option', { name: /src\/settings\/SaveBar\.tsx/ })
    expect(findFilesRpc).toHaveBeenCalledWith('w-1', expect.objectContaining({
      rootPath: '/repo/app',
    }), expect.anything())
    note.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    expect(note.value).toBe('Check [src/settings/SaveBar.tsx](leapmux:file/src/settings/SaveBar.tsx) ')

    // Switching target agent via To: updates workerId and workingDir for completion.
    fireEvent.click(screen.getByTestId('browser-pick-to-trigger'))
    fireEvent.click(screen.getByTestId('browser-pick-to-agent-a2'))
    note.value = 'Inspect @file:api'
    note.setSelectionRange(17, 17)
    fireEvent.input(note)
    await screen.findByRole('option', { name: /src\/api\.ts/ })
    expect(findFilesRpc).toHaveBeenLastCalledWith('w-2', expect.objectContaining({
      rootPath: '/repo/api',
    }), expect.anything())

    // `:` emoji and `&` character auto-replace work inside the pick note.
    note.value = ':laugh:'
    note.setSelectionRange(7, 7)
    fireEvent.input(note)
    expect(note.value).toBe('😆')
    note.value = '&middot;'
    note.setSelectionRange(8, 8)
    fireEvent.input(note)
    expect(note.value).toBe('·')
  })
})
