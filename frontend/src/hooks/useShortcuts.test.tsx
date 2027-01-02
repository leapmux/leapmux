import type { UseShortcutsProps } from './useShortcuts'
import type { Launcher } from '~/components/shell/useLauncher'
import type { WorkspaceTabOrder } from '~/components/workspace/workspaceTabOrder'
import type { FocusedChatPanel } from '~/stores/focusedChatPanel.store'
import type { BaseTab, Tab } from '~/stores/tab.types'
import { createMemoryHistory, MemoryRouter, Route } from '@solidjs/router'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal, untrack } from 'solid-js'
import { afterEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { automationFormTarget, closeAutomationForm } from '~/components/automation/automationShell'
import { openPreferences, PreferencesAddress, showPreferencesDialog } from '~/components/shell/UserMenuState'
import { setLocationSortOrder } from '~/components/workspace/workspaceListState'
import { createWorkspaceTabOrder } from '~/components/workspace/workspaceTabOrder'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { executeCommand, getCommand, resetCommands } from '~/lib/shortcuts/commands'
import { deleteContext, evaluateWhen, getContext, setContext } from '~/lib/shortcuts/context'
import { CORE_KEYBINDINGS, WORKSPACE_KEYBINDINGS } from '~/lib/shortcuts/defaults'
import { isCommandAvailable, suspendBindings } from '~/lib/shortcuts/keybindings'
import { isMac } from '~/lib/shortcuts/platform'
import { createDraftTabStore, NO_WORKSPACE_TILE_ID } from '~/stores/draftTabs.store'
import { registerEditorRef } from '~/stores/editorRef.store'
import { BROWSER_PANE_ATTRIBUTE, registerBrowserPane } from '~/stores/focusedBrowserPane.store'
import { registerChatPanel, unregisterChatPanel } from '~/stores/focusedChatPanel.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { tabKey } from '~/stores/tab.helpers'
import { createTabMetadataStore } from '~/stores/tabMetadata.store'
import { submitTabOrder } from '~/stores/tabOps'
import { createTabStatusStore } from '~/stores/tabStatus.store'
import { createTabView } from '~/stores/tabView'
import { deferred, flush } from '~/test-support/async'
import { editorApp, fileManagerApp } from '~/test-support/externalAppFixtures'
import { addTestTab, seedWorkspace, withTestLayoutBridge } from '~/test-support/layoutBridge'
import { projectionMemo } from '~/test-support/tabStores'
import { useShortcuts } from './useShortcuts'

const refreshFileTree = vi.fn()
const refreshDialogFileTree = vi.fn()
const toggleHiddenFiles = vi.fn()

const openInExternalAppMock = vi.fn()
const loadExternalAppsMock = vi.fn()
const showWarnToastMock = vi.fn()

vi.mock('~/api/platformBridge', () => ({
  desktopHub: () => null,
  isTauriApp: () => false,
  openWebInspector: vi.fn(),
  platformBridge: {
    openInExternalApp: (...args: unknown[]) => openInExternalAppMock(...args),
  },
  quitApp: vi.fn(),
  resetWebviewZoom: vi.fn(),
  setMenuItemAccelerator: vi.fn(),
  zoomInWebview: vi.fn(),
  zoomOutWebview: vi.fn(),
}))

// Only the DETECTION is mocked. `resolvePreferredExternalApp` takes the pin and
// the writer as arguments, so the real one runs here — a hand-mirrored copy
// of its logic in this file could pass while the real function was wrong.
vi.mock('~/lib/externalApps', async importOriginal => ({
  ...await importOriginal<typeof import('~/lib/externalApps')>(),
  loadExternalApps: () => loadExternalAppsMock(),
}))

// Spread the original: this module has other exports, and the graph under test
// reaches them through modules this file never names.
vi.mock('~/components/common/Toast', async importOriginal => ({
  ...await importOriginal<typeof import('~/components/common/Toast')>(),
  showWarnToastWithLoggedCause: (...args: unknown[]) => showWarnToastMock(...args),
}))

vi.mock('~/lib/fileTreeOps', () => ({
  refreshDialogFileTree: () => refreshDialogFileTree(),
  refreshFileTree: () => refreshFileTree(),
  toggleHiddenFiles: () => toggleHiddenFiles(),
}))

afterEach(() => {
  cleanup()
  document.body.innerHTML = ''
  deleteContext('platform')
  deleteContext('isFirefoxWeb')
  resetCommands()
  refreshDialogFileTree.mockReset()
  refreshFileTree.mockReset()
  toggleHiddenFiles.mockReset()
  // Reset to a RESOLVED promise, not to undefined: `openInExternalApp` is
  // declared `Promise<void>`, and the launch path attaches a `.catch` to it.
  openInExternalAppMock.mockReset()
  openInExternalAppMock.mockResolvedValue(undefined)
  loadExternalAppsMock.mockReset()
  showWarnToastMock.mockReset()
})

function makeTab(type: Tab['type'], fields: Omit<BaseTab, 'workspaceId'> & { workspaceId?: string }): Tab {
  const base: BaseTab = { workspaceId: 'ws-1', ...fields }
  switch (type) {
    case TabType.AGENT:
      return { ...base, type: TabType.AGENT }
    case TabType.TERMINAL:
      return { ...base, type: TabType.TERMINAL }
    case TabType.FILE:
      return { ...base, type: TabType.FILE }
    case TabType.IMAGE:
      return { ...base, type: TabType.IMAGE }
    case TabType.ARTIFACT_GROUP:
      return { ...base, type: TabType.ARTIFACT_GROUP }
    case TabType.ARTIFACT:
      return { ...base, type: TabType.ARTIFACT }
    case TabType.ARTIFACTS:
      return { ...base, type: TabType.ARTIFACTS }
    case TabType.USAGE:
      return { ...base, type: TabType.USAGE }
    case TabType.SIDE_CHATS:
      return { ...base, type: TabType.SIDE_CHATS }
    case TabType.AUTOMATION:
    case TabType.MEMORY:
    case TabType.SEARCH:
    case TabType.PREVIOUS_ATTEMPT:
    case TabType.OVERVIEW:
      return { ...base, type }
    case TabType.BROWSER:
      return {
        ...base,
        type: TabType.BROWSER,
        url: '',
        ownerTabId: '',
        boundAgentId: '',
        networkWorkerId: '',
      }
    case TabType.COMPUTER:
      return {
        ...base,
        type: TabType.COMPUTER,
        ownerTabId: '',
        boundAgentId: '',
      }
  }
}

function makeProps() {
  return {
    view: {
      forTile: (): Tab[] => [],
      forWorkspace: (): Tab[] => [],
    },
    selection: {
      activeKeyForTile: (): string | null => null,
      activeKeyForWorkspace: (): string | null => null,
    },
    getActiveWorkspaceId: (): string | null => null,
    layoutStore: {
      focusedTileId: () => '',
    },
    tabOps: {
      handleTabClose: vi.fn(),
      handleTabSelect: vi.fn(),
      handleTogglePin: vi.fn(),
    },
    openAgentDraft: vi.fn(),
    openTerminalDraft: vi.fn(),
    openBrowserDraft: vi.fn(),
    openComputerDraft: vi.fn(),
    startWorkspace: vi.fn(),
    hasActiveWorkspace: (): boolean => true,
    toggleFloatingTab: vi.fn(),
    toggleLeftSidebar: vi.fn(),
    toggleRightSidebar: vi.fn(),
    activeTabType: (): TabType | null => null,
    resolveFocusedTab: (): Tab | null => null,
    isActiveWorkspaceArchived: (): boolean => false,
    splitFocusedTile: vi.fn(),
    advanceFocusedInputQueue: vi.fn(async () => {}),
    scrollFocusedTabPage: vi.fn(),
    stepFocusedChat: vi.fn(),
    toggleFocusedChatOutline: vi.fn(),
    backFocusedChat: vi.fn(),
    writeToFocusedTerminal: vi.fn(),
    getLocalActiveWorkingDir: (): string | undefined => undefined,
    customKeybindings: () => [],
    preferredExternalAppId: (): string | undefined => undefined,
    setPreferredExternalAppId: vi.fn(),
    quakePanel: {
      open: vi.fn(),
      close: vi.fn(),
      toggle: vi.fn(),
    },
  } satisfies UseShortcutsProps
}

function renderShortcuts(props: UseShortcutsProps = makeProps()) {
  render(() => {
    useShortcuts(props)
    return null
  })
}

it('uses the shared tree order for digit and neighbor shortcuts while preserving source order', async () => {
  await withTestLayoutBridge(async (harness) => {
    const { workspaceId, rootTileId } = harness
    const metadata = createTabMetadataStore()
    const { projection, state } = projectionMemo()
    let order: WorkspaceTabOrder
    const view = createTabView({ projection, state, metadata, statuses: createTabStatusStore(), orderedKeys: (id, tile) => id === workspaceId ? order.keysForTile(tile) : undefined })
    order = createWorkspaceTabOrder({
      workspaceId,
      get tabs() { return view.forWorkspace(workspaceId) },
      repoGitStore: createRepoGitStore(),
    })
    setLocationSortOrder({ key: 'name', direction: 'asc' })
    const tabs = [
      { id: 'parent', position: 'd', path: '/app' },
      { id: 'docs', position: 'a', path: '/docs' },
      { id: 'sibling', position: 'c', path: '/app' },
      { id: 'child', position: 'z', path: '/app', pinned: true, parentTabId: 'parent' },
    ]
    for (const { path, ...tab } of tabs) {
      addTestTab({ type: TabType.AGENT, workerId: 'w', tileId: rootTileId, ...tab })
      metadata.patch(tab.id, { workingDir: path, hydrated: true })
    }
    const source = () => view.forWorkspace(workspaceId).map(row => row.id)
    const display = () => view.forTile(rootTileId)
    const keys = () => order.keysForTile(rootTileId)
    const before = keys()
    const first = display()
    expect(source()).toEqual(['child', 'docs', 'sibling', 'parent'])
    expect(first.map(row => row.id)).toEqual(['child', 'sibling', 'parent', 'docs'])
    expect(display()).toBe(first)
    expect(order.row('1:child')).toMatchObject({ parent: '1:parent', pinned: true })

    seedWorkspace(harness, 'other', 'peer-tile')
    addTestTab({ id: 'peer', type: TabType.AGENT, workerId: 'w', tileId: 'peer-tile', workspaceId: 'other' })
    metadata.patch('peer', { workingDir: '/other' })
    expect(keys()).toBe(before)

    const props = makeProps()
    const [active, setActive] = createSignal('1:parent')
    props.layoutStore.focusedTileId = () => rootTileId
    props.getActiveWorkspaceId = () => workspaceId
    props.selection.activeKeyForTile = active
    props.tabOps.handleTabSelect.mockImplementation((selected: Tab) => setActive(tabKey(selected)))
    renderShortcuts({ ...props, view })
    await flush()
    const mod = isMac() ? { metaKey: true } : { ctrlKey: true }
    const digitTwo = () => window.dispatchEvent(new KeyboardEvent('keydown', {
      key: '2',
      code: 'Digit2',
      ...mod,
      bubbles: true,
      cancelable: true,
    }))
    digitTwo()
    expect(untrack(active)).toBe('1:sibling')
    executeCommand('app.nextTab')
    expect(untrack(active)).toBe('1:parent')

    expect((await submitTabOrder(workspaceId, 'parent', 'sibling', false)).kind).toBe('committed')
    expect(source()).toEqual(['child', 'docs', 'parent', 'sibling'])
    const reordered = display()
    expect(reordered).not.toBe(first)
    expect(reordered[1]).toBe(view.getAgentTab('parent'))
    expect(display()).toBe(reordered)
    digitTwo()
    expect(untrack(active)).toBe('1:parent')
    executeCommand('app.previousTab')
    expect(untrack(active)).toBe('1:child')
  })
})

function mountChatPanel(overrides: Partial<FocusedChatPanel> = {}) {
  const panel = document.createElement('div')
  panel.setAttribute('data-chat-panel', '')
  const input = document.createElement('input')
  panel.appendChild(input)
  document.body.appendChild(panel)
  const send = overrides.send ?? vi.fn()
  const hasPendingInput = overrides.hasPendingInput ?? (() => false)
  registerChatPanel(panel, { send, hasPendingInput })
  onTestFinished(() => unregisterChatPanel(panel))
  return {
    panel,
    input,
    send,
  }
}

describe('useShortcuts', () => {
  it('registers file-tree shortcut commands that call the direct helpers', () => {
    renderShortcuts()

    expect(getCommand('app.refreshDirectoryTree')).toBeDefined()
    expect(getCommand('app.toggleHiddenFiles')).toBeDefined()

    executeCommand('app.refreshDirectoryTree')
    executeCommand('app.toggleHiddenFiles')

    expect(refreshFileTree).toHaveBeenCalledOnce()
    expect(toggleHiddenFiles).toHaveBeenCalledOnce()
  })

  it('routes page scroll commands through the focused-tile dispatcher for chat and terminal tabs', () => {
    const props = makeProps()
    let activeTabType: TabType | null = TabType.AGENT
    props.activeTabType = () => activeTabType

    renderShortcuts(props)

    executeCommand('app.scrollActiveTabPageUp')
    activeTabType = TabType.TERMINAL
    executeCommand('app.scrollActiveTabPageDown')

    expect(props.scrollFocusedTabPage).toHaveBeenNthCalledWith(1, -1)
    expect(props.scrollFocusedTabPage).toHaveBeenNthCalledWith(2, 1)
  })

  it('routes the seven chat landmark navigation commands to their focused-chat handlers', () => {
    const props = makeProps()
    renderShortcuts(props)

    executeCommand('chat.previousPrompt')
    executeCommand('chat.nextPrompt')
    executeCommand('chat.previousAttention')
    executeCommand('chat.nextAttention')
    executeCommand('chat.nextError')
    executeCommand('chat.toggleOutline')
    executeCommand('chat.navigateBack')

    expect(props.stepFocusedChat).toHaveBeenNthCalledWith(1, 'prompt', -1)
    expect(props.stepFocusedChat).toHaveBeenNthCalledWith(2, 'prompt', 1)
    expect(props.stepFocusedChat).toHaveBeenNthCalledWith(3, 'attention', -1)
    expect(props.stepFocusedChat).toHaveBeenNthCalledWith(4, 'attention', 1)
    expect(props.stepFocusedChat).toHaveBeenNthCalledWith(5, 'error', 1)
    expect(props.toggleFocusedChatOutline).toHaveBeenCalledOnce()
    expect(props.backFocusedChat).toHaveBeenCalledOnce()
  })

  it('routes terminal write commands through the focused terminal dispatcher', () => {
    const props = makeProps()

    renderShortcuts(props)

    executeCommand('terminal.lineStart')
    executeCommand('terminal.lineEnd')
    executeCommand('terminal.wordLeft')
    executeCommand('terminal.wordRight')
    executeCommand('terminal.sendCtrlK')

    expect(props.writeToFocusedTerminal).toHaveBeenNthCalledWith(1, '\x01')
    expect(props.writeToFocusedTerminal).toHaveBeenNthCalledWith(2, '\x05')
    expect(props.writeToFocusedTerminal).toHaveBeenNthCalledWith(3, '\x1Bb')
    expect(props.writeToFocusedTerminal).toHaveBeenNthCalledWith(4, '\x1Bf')
    expect(props.writeToFocusedTerminal).toHaveBeenNthCalledWith(5, '\x0B')
  })

  it('closes a focused Preferences tab without closing the workspace tab beside it', async () => {
    const props = makeProps()
    props.resolveFocusedTab = () => makeTab(TabType.TERMINAL, { id: 'term-1', tileId: 'tile-1' })
    render(() => (
      <MemoryRouter history={createMemoryHistory()}>
        <Route path="/" component={PreferencesAddress} />
      </MemoryRouter>
    ))
    renderShortcuts(props)
    openPreferences('appearance')
    await waitFor(() => expect(showPreferencesDialog()).toBe('appearance'))
    const tab = document.createElement('section')
    tab.dataset.testid = 'preferences-tab'
    tab.tabIndex = -1
    document.body.append(tab)
    onTestFinished(() => tab.remove())
    tab.focus()
    executeCommand('app.closeActiveTab')
    expect(props.tabOps.handleTabClose).not.toHaveBeenCalled()
    await waitFor(() => expect(showPreferencesDialog()).toBeNull())
  })

  it('closes the active tab from the focused tile', () => {
    const props = makeProps()
    const tab: Tab = {
      type: TabType.TERMINAL,
      id: 'term-1',
      workspaceId: 'ws-1',
      tileId: 'tile-1',
    }
    props.resolveFocusedTab = () => tab

    renderShortcuts(props)

    executeCommand('app.closeActiveTab')

    expect(props.tabOps.handleTabClose).toHaveBeenCalledWith(tab)
  })

  it('restores keyboard focus after the Hub accepts an artifact close', async () => {
    const props = makeProps()
    props.layoutStore.focusedTileId = () => 'tile-1'
    props.resolveFocusedTab = () => makeTab(TabType.ARTIFACT, { id: 'viewer', tileId: 'tile-1' })
    const completion = deferred<boolean>()
    vi.mocked(props.tabOps.handleTabClose).mockReturnValue(completion.promise)

    renderShortcuts(props)
    render(() => (
      <div data-testid="tab-bar" data-tab-bar-tile-id="tile-1">
        <button type="button" role="tab" aria-selected="true">Agent</button>
      </div>
    ))

    const target = screen.getByRole('tab', { name: 'Agent' })
    executeCommand('app.closeActiveTab')
    expect(target).not.toHaveFocus()

    completion.resolve(true)
    await completion.promise
    expect(target).toHaveFocus()
  })

  it.each([
    TabType.AGENT,
    TabType.TERMINAL,
    TabType.FILE,
    TabType.IMAGE,
  ] as const)(
    'refuses to close tab type %s in an archived workspace',
    (type) => {
      const props = makeProps()
      props.resolveFocusedTab = () => makeTab(type, { id: 'tab-1', tileId: 'tile-1' })
      props.isActiveWorkspaceArchived = () => true

      renderShortcuts(props)

      executeCommand('app.closeActiveTab')

      expect(props.tabOps.handleTabClose).not.toHaveBeenCalled()
    },
  )

  describe('a new workspace', () => {
    it.each([
      ['app.newWorkspace', 'New Workspace', []],
      ['app.newScratchAgent', 'New Scratch Agent', [{ mode: 'agent', scratch: true }]],
      ['app.newScratchTerminal', 'New Scratch Terminal', [{ mode: 'terminal', scratch: true }]],
    ])('%s shows the launcher and starts nothing', (command, title, args) => {
      const props = makeProps()
      renderShortcuts(props)
      expect(getCommand(command)?.title).toBe(title)
      executeCommand(command)
      expect(props.startWorkspace.mock.calls).toEqual([args])
      expect(props.openAgentDraft).not.toHaveBeenCalled()
      expect(props.openTerminalDraft).not.toHaveBeenCalled()
    })

    it('app.newAutomation opens the form of a new Automation', () => {
      renderShortcuts(makeProps())
      expect(getCommand('app.newAutomation')?.title).toBe('New Automation…')
      executeCommand('app.newAutomation')
      expect(automationFormTarget()).toEqual({ kind: 'new' })
      closeAutomationForm()
    })

    it('has a key', () => {
      const props = makeProps()
      renderShortcuts(props)
      fireEvent.keyDown(document.body, { key: 'n', code: 'KeyN', altKey: true, ctrlKey: !isMac(), metaKey: isMac() })
      expect(props.startWorkspace).toHaveBeenCalledOnce()
    })
  })

  describe('without an active workspace', () => {
    function makeNoWorkspaceProps() {
      const props = makeProps()
      props.hasActiveWorkspace = () => false
      return props
    }

    it('opens the Agent and Terminal draft tabs inside an active workspace', () => {
      const props = makeProps()

      renderShortcuts(props)

      executeCommand('app.newAgent')
      executeCommand('app.newTerminal')

      expect(props.openAgentDraft).toHaveBeenCalledWith({})
      expect(props.openTerminalDraft).toHaveBeenCalledWith({})
    })

    it('switches the welcome launcher mode when a launcher is attached', () => {
      const welcome = { id: 'welcome-draft' }
      const changeMode = vi.fn()
      const props: UseShortcutsProps = {
        ...makeNoWorkspaceProps(),
        launcher: {
          welcomeDraft: vi.fn(() => welcome),
          changeMode,
        } as never,
      }

      renderShortcuts(props)

      executeCommand('app.newTerminal')
      executeCommand('app.newAgent')
      expect(changeMode).toHaveBeenNthCalledWith(1, welcome, 'terminal')
      expect(changeMode).toHaveBeenNthCalledWith(2, welcome, 'agent')
      expect(props.startWorkspace).not.toHaveBeenCalled()
      expect(props.openAgentDraft).not.toHaveBeenCalled()
      expect(props.openTerminalDraft).not.toHaveBeenCalled()
    })
  })

  it('routes Insert Emoji to the active writable agent and respects a read-only editor', () => {
    const props = makeProps()
    const tab = makeTab(TabType.AGENT, { id: 'emoji-agent' })
    props.resolveFocusedTab = () => tab
    props.activeTabType = () => TabType.AGENT
    const openCharacterPicker = vi.fn()
    let writable = true
    onTestFinished(registerEditorRef(tab.id, {
      writable: () => writable,
      get: () => '',
      set: vi.fn(),
      insert: vi.fn(),
      focus: vi.fn(),
      openCharacterPicker,
    }))
    renderShortcuts(props)
    expect(getCommand('chat.insertEmoji')).toMatchObject({ title: 'Insert Emoji', category: 'Chat' })
    executeCommand('chat.insertEmoji')
    expect(openCharacterPicker).toHaveBeenCalledExactlyOnceWith('emoji')
    executeCommand('chat.insertUnicode')
    expect(openCharacterPicker).toHaveBeenLastCalledWith('unicode')
    writable = false
    executeCommand('chat.insertEmoji')
    expect(openCharacterPicker).toHaveBeenCalledTimes(2)
  })

  describe('chat.sendMessage', () => {
    it('invokes the registered send fn for the panel containing focused element', () => {
      renderShortcuts()
      const { input, send } = mountChatPanel({
        hasPendingInput: () => true,
      })
      input.focus()

      executeCommand('chat.sendMessage')
      expect(send).toHaveBeenCalledOnce()
    })

    it('is a no-op when focus is not inside a chat panel', () => {
      renderShortcuts()
      const { send } = mountChatPanel({
        hasPendingInput: () => true,
      })

      const outside = document.createElement('input')
      document.body.appendChild(outside)
      outside.focus()

      executeCommand('chat.sendMessage')
      expect(send).not.toHaveBeenCalled()
    })

    it('reports chatInputFocused as true only when focus is inside [data-chat-input]', () => {
      renderShortcuts()

      const editor = document.createElement('div')
      editor.setAttribute('data-chat-input', '')
      const inside = document.createElement('input')
      editor.appendChild(inside)

      const outside = document.createElement('input')
      document.body.append(editor, outside)

      inside.focus()
      expect(evaluateWhen('chatInputFocused')).toBe(true)

      outside.focus()
      expect(evaluateWhen('chatInputFocused')).toBe(false)
    })
  })

  // A Browser tab's page takes its keys while the pane holds focus, as a
  // terminal does: every binding that stands down for a terminal stands down
  // for the page too.
  describe('browserFocused', () => {
    function mountViewport() {
      const viewport = document.createElement('div')
      viewport.setAttribute('data-browser-viewport', '')
      const sink = document.createElement('textarea')
      viewport.appendChild(sink)
      const outside = document.createElement('input')
      document.body.append(viewport, outside)
      return { sink, outside }
    }

    /** The chord of `chat.previousPrompt`, as the platform's keyboard sends it. */
    function pressPreviousPrompt(target: Element) {
      target.dispatchEvent(new KeyboardEvent('keydown', {
        key: 'ArrowUp',
        code: 'ArrowUp',
        ctrlKey: true,
        altKey: true,
        bubbles: true,
        cancelable: true,
      }))
    }

    it('reports browserFocused as true only when focus is inside [data-browser-viewport]', () => {
      renderShortcuts()
      const { sink, outside } = mountViewport()

      sink.focus()
      expect(evaluateWhen('browserFocused')).toBe(true)

      outside.focus()
      expect(evaluateWhen('browserFocused')).toBe(false)
    })

    it('keeps an app shortcut from taking a key while focus is in the browser viewport', () => {
      const props = makeProps()
      renderShortcuts({
        ...props,
        activeTabType: () => TabType.AGENT,
      })
      const { sink, outside } = mountViewport()

      sink.focus()
      pressPreviousPrompt(sink)
      expect(props.stepFocusedChat).not.toHaveBeenCalled()

      outside.focus()
      pressPreviousPrompt(outside)
      expect(props.stepFocusedChat).toHaveBeenCalledWith('prompt', -1)
    })

    it('stops answering once the hook tears down', () => {
      renderShortcuts()
      cleanup()
      expect(getContext('browserFocused')).toBeUndefined()
    })
  })

  // Select element acts on the Browser tab's pane that holds focus, wherever
  // in the pane the focus is: while an agent controls, the page takes none.
  describe('browser.selectElement', () => {
    function mountPane() {
      const pane = document.createElement('div')
      pane.setAttribute(BROWSER_PANE_ATTRIBUTE, '')
      const toolbarButton = document.createElement('button')
      pane.appendChild(toolbarButton)
      const outside = document.createElement('input')
      document.body.append(pane, outside)
      const handle = {
        toggleElementPicker: vi.fn(),
      }
      onTestFinished(registerBrowserPane(pane, handle))
      return { toolbarButton, outside, handle }
    }

    /** `$mod+Shift+e` as a keyboard off macOS sends it. */
    function pressSelectElement(target: Element) {
      target.dispatchEvent(new KeyboardEvent('keydown', {
        key: 'E',
        code: 'KeyE',
        ctrlKey: true,
        shiftKey: true,
        bubbles: true,
        cancelable: true,
      }))
    }

    it('registers the command under Browser', () => {
      renderShortcuts()
      expect(getCommand('browser.selectElement')).toMatchObject({ title: 'Select Element', category: 'Browser' })
    })

    it('reports browserPaneFocused as true only when focus is inside a pane', () => {
      renderShortcuts()
      const { toolbarButton, outside } = mountPane()
      toolbarButton.focus()
      expect(evaluateWhen('browserPaneFocused')).toBe(true)
      outside.focus()
      expect(evaluateWhen('browserPaneFocused')).toBe(false)
    })

    it('toggles the picker of the focused pane on the chord, and leaves the chord alone elsewhere', () => {
      renderShortcuts()
      const { toolbarButton, outside, handle } = mountPane()
      toolbarButton.focus()
      pressSelectElement(toolbarButton)
      expect(handle.toggleElementPicker).toHaveBeenCalledOnce()

      outside.focus()
      const elsewhere = new KeyboardEvent('keydown', {
        key: 'E',
        code: 'KeyE',
        ctrlKey: true,
        shiftKey: true,
        bubbles: true,
        cancelable: true,
      })
      outside.dispatchEvent(elsewhere)
      expect(handle.toggleElementPicker).toHaveBeenCalledOnce()
      expect(elsewhere.defaultPrevented).toBe(false)
    })

    it('does nothing when no pane holds focus', () => {
      renderShortcuts()
      const { outside, handle } = mountPane()
      outside.focus()
      executeCommand('browser.selectElement')
      expect(handle.toggleElementPicker).not.toHaveBeenCalled()
    })

    // The Desktop app binds the same chord to Open in External App. Inside a
    // pane the chord picks, and nothing launches; the external app keeps it
    // everywhere else.
    it('takes the chord from the Desktop external-app binding while a pane holds focus', async () => {
      setContext('isDesktop', true)
      onTestFinished(() => deleteContext('isDesktop'))
      const props = makeProps()
      props.getLocalActiveWorkingDir = () => '/p'
      loadExternalAppsMock.mockResolvedValue([
        editorApp('vscode', 'VS Code'),
      ])
      renderShortcuts(props)
      const { toolbarButton, outside, handle } = mountPane()

      toolbarButton.focus()
      pressSelectElement(toolbarButton)
      expect(handle.toggleElementPicker).toHaveBeenCalledOnce()
      expect(loadExternalAppsMock).not.toHaveBeenCalled()

      outside.focus()
      pressSelectElement(outside)
      await vi.waitFor(() => expect(openInExternalAppMock).toHaveBeenCalledExactlyOnceWith('vscode', '/p'))
      expect(handle.toggleElementPicker).toHaveBeenCalledOnce()
    })

    it('leaves the chord alone while a dialog is open', () => {
      const dialog = document.createElement('dialog')
      dialog.setAttribute('open', '')
      document.body.appendChild(dialog)
      renderShortcuts()
      const { toolbarButton, handle } = mountPane()
      toolbarButton.focus()

      const press = new KeyboardEvent('keydown', {
        key: 'E',
        code: 'KeyE',
        ctrlKey: true,
        shiftKey: true,
        bubbles: true,
        cancelable: true,
      })
      toolbarButton.dispatchEvent(press)
      expect(handle.toggleElementPicker).not.toHaveBeenCalled()
      expect(press.defaultPrevented).toBe(false)
    })

    it('stops answering once the hook tears down', () => {
      renderShortcuts()
      cleanup()
      expect(getContext('browserPaneFocused')).toBeUndefined()
    })
  })

  describe('chat.advanceInputQueue', () => {
    // `TileRenderer` owns the queue snapshot, in-flight guard, login-recovery
    // routing, and `AdvanceAgentInputQueue` RPC. This command only decides
    // whether the press reaches `advanceFocusedInputQueue`.
    function setup(tab: Tab | null) {
      const props = makeProps()
      props.resolveFocusedTab = () => tab
      renderShortcuts(props)
      return props.advanceFocusedInputQueue
    }

    const agentTab: Tab = { type: TabType.AGENT, id: 'a1', workspaceId: 'ws-1' }

    it('hands the press to advanceFocusedInputQueue when an agent tab is focused', () => {
      const advance = setup(agentTab)
      executeCommand('chat.advanceInputQueue')
      expect(advance).toHaveBeenCalledOnce()
    })

    // `executeCommand` attaches its catch to the RETURNED promise and returns
    // nothing itself, so the handler is called directly.
    it('returns the promise of advanceFocusedInputQueue', () => {
      const advance = setup(agentTab)
      const pending = Promise.resolve()
      advance.mockReturnValueOnce(pending)
      const result = getCommand('chat.advanceInputQueue')!.handler()
      expect(advance).toHaveBeenCalledOnce()
      expect(result).toBe(pending)
    })

    it('routes mode, number 9, cycling and close shortcuts without acting on the agent under a draft', () => {
      const props = makeProps()
      const drafts = createDraftTabStore()
      const tabs = Array.from({ length: 8 }, (_, index) => makeTab(TabType.AGENT, { id: `agent-${index}`, tileId: 'tile' }))
      const real = tabs[7]!
      let active = real
      const draft = drafts.openDraft({ workspaceId: 'ws-1', tileId: 'tile' }, tabs, real.id)
      drafts.selectReal('tile')
      props.layoutStore.focusedTileId = () => 'tile'
      props.view.forTile = () => tabs
      props.selection.activeKeyForTile = () => tabKey(active)
      props.tabOps.handleTabSelect.mockImplementation((tab: Tab) => {
        active = tab
        drafts.selectReal('tile')
      })
      props.resolveFocusedTab = () => {
        const item = drafts.displayedItem('tile', active, tabs)
        return item?.kind === 'crdt'
          ? item.tab
          : null
      }
      const close = vi.fn(() => drafts.closeDraft(draft.id, tabs))
      const changeMode: Launcher['changeMode'] = (selected, mode) => {
        drafts.update(selected.id, { mode })
        return true
      }
      renderShortcuts({
        ...props,
        launcher: { drafts, close, changeMode } as unknown as Launcher,
      })
      const press = (key: string, code: string, options: KeyboardEventInit) => {
        window.dispatchEvent(new KeyboardEvent('keydown', {
          key,
          code,
          cancelable: true,
          ...options,
        }))
      }
      const mod = navigator.platform.includes('Mac')
        ? { metaKey: true }
        : { ctrlKey: true }
      press('9', 'Digit9', { altKey: true, isComposing: true })
      expect(drafts.selected('tile')).toBeUndefined()
      press('9', 'Digit9', { altKey: true })
      expect(drafts.selected('tile')?.id).toBe(draft.id)
      press('t', 'KeyT', mod)
      expect(drafts.selected('tile')).toMatchObject({ id: draft.id, mode: 'terminal' })
      press('n', 'KeyN', mod)
      expect(drafts.selected('tile')).toMatchObject({ id: draft.id, mode: 'agent' })
      expect(props.openAgentDraft).not.toHaveBeenCalled()
      expect(props.openTerminalDraft).not.toHaveBeenCalled()
      press('Enter', 'Enter', mod)
      expect(props.advanceFocusedInputQueue).not.toHaveBeenCalled()
      press('[', 'BracketLeft', { ...mod, shiftKey: true })
      expect(props.tabOps.handleTabSelect).toHaveBeenCalledExactlyOnceWith(real)
      press(']', 'BracketRight', { ...mod, shiftKey: true })
      expect(drafts.selected('tile')?.id).toBe(draft.id)
      press('w', 'KeyW', mod)
      expect(close).toHaveBeenCalledTimes(1)
      expect(props.tabOps.handleTabClose).not.toHaveBeenCalled()
      expect(props.advanceFocusedInputQueue).not.toHaveBeenCalled()
    })

    it('does nothing when no tab is focused', () => {
      const advance = setup(null)
      executeCommand('chat.advanceInputQueue')
      expect(advance).not.toHaveBeenCalled()
    })

    it('does nothing when the focused tab is a terminal', () => {
      const advance = setup({ type: TabType.TERMINAL, id: 't1', workspaceId: 'ws-1' })
      executeCommand('chat.advanceInputQueue')
      expect(advance).not.toHaveBeenCalled()
    })
  })

  describe('chatInputEmpty', () => {
    it('is true when the current composer has nothing to submit', () => {
      renderShortcuts()
      mountChatPanel({
        hasPendingInput: () => false,
      })
      expect(evaluateWhen('chatInputEmpty')).toBe(true)
    })

    // Text, an attachment, or a control request awaiting approval all count as
    // something to submit -- that is what leaves the chord to the composer.
    it('is false while the current composer has something to submit', () => {
      renderShortcuts()
      mountChatPanel({
        hasPendingInput: () => true,
      })
      expect(evaluateWhen('chatInputEmpty')).toBe(false)
    })

    // Focus is deliberately NOT consulted: the action is about the current tab,
    // so it works from the transcript too.
    it('answers for the current composer even when focus is elsewhere', () => {
      renderShortcuts()
      mountChatPanel({
        hasPendingInput: () => false,
      })
      const outside = document.createElement('input')
      document.body.appendChild(outside)
      outside.focus()
      expect(evaluateWhen('chatInputEmpty')).toBe(true)
    })

    // `!undefined?.hasPendingInput()` is true, so without the explicit check a
    // missing composer would read as an empty one and claim the chord where
    // there is no chat at all.
    it('is false when no chat panel is mounted', () => {
      renderShortcuts()
      expect(evaluateWhen('chatInputEmpty')).toBe(false)
    })

    it('stops answering once the hook tears down', () => {
      renderShortcuts()
      mountChatPanel({
        hasPendingInput: () => false,
      })
      cleanup()
      expect(getContext('chatInputEmpty')).toBeUndefined()
    })
  })

  describe('the quake terminal commands', () => {
    function quakeProps(tab: Tab | null) {
      return {
        ...makeProps(),
        resolveFocusedTab: () => tab,
        quakePanel: {
          open: vi.fn(),
          close: vi.fn(),
          toggle: vi.fn(),
        },
      }
    }

    function run(props: ReturnType<typeof quakeProps>, command: string) {
      renderShortcuts(props)
      executeCommand(command)
      return props.quakePanel
    }

    const agentTab: Tab = {
      type: TabType.AGENT,
      id: 'a1',
      workspaceId: 'ws-1',
      workerId: 'w1',
      workingDir: '/repo',
    }
    const QUAKE_KEY = { workerId: 'w1', workingDir: '/repo' }

    it('toggles the panel of the focused agent tab', () => {
      const panel = run(quakeProps(agentTab), 'terminal.toggleQuake')
      expect(panel.toggle).toHaveBeenCalledWith(agentTab)
    })

    it('opens and closes through their own commands', () => {
      const opened = run(quakeProps(agentTab), 'terminal.openQuake')
      expect(opened.open).toHaveBeenCalledWith(agentTab)
      cleanup()
      const closed = run(quakeProps(agentTab), 'terminal.closeQuake')
      expect(closed.close).toHaveBeenCalledWith(QUAKE_KEY)
    })

    /**
     * EVERY tab kind, and this is the invariant the commands exist to hold: a
     * quake terminal belongs to a working DIRECTORY, and a terminal tab, a file
     * viewer and an image viewer all carry one. Over a terminal tab the chord
     * reaches the same shell the agent tab beside it shows.
     *
     * These used to be a single "does nothing when the focused tab is not an
     * agent" case, which was a restatement of an addressing rule that no longer
     * exists.
     */
    it.each<[string, Tab]>([
      [
        'a terminal tab',
        {
          type: TabType.TERMINAL,
          id: 't1',
          workspaceId: 'ws-1',
          workerId: 'w1',
          workingDir: '/repo',
        },
      ],
      [
        'a file viewer',
        {
          type: TabType.FILE,
          id: 'f1',
          workspaceId: 'ws-1',
          workerId: 'w1',
          workingDir: '/repo',
        },
      ],
      [
        'an image viewer',
        {
          type: TabType.IMAGE,
          id: 'i1',
          workspaceId: 'ws-1',
          workerId: 'w1',
          workingDir: '/repo',
        },
      ],
    ])('toggles the panel from %s too', (_label, tab) => {
      const panel = run(quakeProps(tab), 'terminal.toggleQuake')
      expect(panel.toggle).toHaveBeenCalledWith(tab)
    })

    // A subagent inherits its root's working directory, so its panel IS the
    // root's panel. That is the right answer rather than a special case, and it
    // replaces the refusal this used to carry.
    it('toggles the root panel from a subagent tab', () => {
      const child: Tab = {
        type: TabType.AGENT,
        id: 'c1',
        workspaceId: 'ws-1',
        parentAgentId: 'a1',
        workerId: 'w1',
        workingDir: '/repo',
      }
      const panel = run(quakeProps(child), 'terminal.toggleQuake')
      expect(panel.toggle).toHaveBeenCalledWith(child)
    })

    it('does nothing when no tab is focused', () => {
      const panel = run(quakeProps(null), 'terminal.toggleQuake')
      expect(panel.toggle).not.toHaveBeenCalled()
    })

    // The one refusal left, and it is about the DIRECTORY rather than the tab
    // kind: a tab with no worker or no working directory has no panel.
    it.each<[string, Tab]>([
      [
        'no worker',
        {
          type: TabType.AGENT,
          id: 'a1',
          workspaceId: 'ws-1',
          workingDir: '/repo',
        },
      ],
      [
        'no working directory',
        {
          type: TabType.AGENT,
          id: 'a1',
          workspaceId: 'ws-1',
          workerId: 'w1',
        },
      ],
    ])('does nothing for a tab with %s', (_label, tab) => {
      const panel = run(quakeProps(tab), 'terminal.toggleQuake')
      expect(panel.toggle).not.toHaveBeenCalled()
    })

    // The archived-workspace refusal is NOT here. It belongs to the opening
    // direction alone and lives in the store, which the Control CLI reaches
    // too -- a refusal at this level also refused the CLOSE half of the toggle.
    // `quakeTerminal.store.test.ts` drives that refusal against a real store;
    // a copy here could only re-assert this same fake's `toggle` call.
  })

  describe('app.openInExternalApp', () => {
    function makeExternalAppProps(workingDir: string | undefined) {
      const props = makeProps()
      props.getLocalActiveWorkingDir = () => workingDir
      return props
    }

    it('does nothing when there is no active working dir', async () => {
      const props = makeExternalAppProps(undefined)
      loadExternalAppsMock.mockResolvedValue([
        { id: 'vscode', displayName: 'VS Code' },
      ])

      renderShortcuts(props)

      await getCommand('app.openInExternalApp')!.handler()
      expect(openInExternalAppMock).not.toHaveBeenCalled()
    })

    it('does not launch an application for a remote tab in solo mode', async () => {
      const props = {
        ...makeExternalAppProps('/same/path'),
        getCurrentTabContext: () => ({
          workerId: 'remote-worker',
          workingDir: '/same/path',
          homeDir: '',
          gitToplevel: '',
        }),
        getLocalActiveWorkingDir: () => undefined,
      }
      loadExternalAppsMock.mockResolvedValue([
        editorApp('vscode', 'VS Code'),
      ])
      renderShortcuts(props)

      await getCommand('app.openInExternalApp')!.handler()
      expect(openInExternalAppMock).not.toHaveBeenCalled()
    })

    it('does nothing when no applications are detected', async () => {
      const props = makeExternalAppProps('/p')
      loadExternalAppsMock.mockResolvedValue([])

      renderShortcuts(props)

      await getCommand('app.openInExternalApp')!.handler()
      expect(openInExternalAppMock).not.toHaveBeenCalled()
    })

    it('opens the remembered application when set', async () => {
      const props = makeExternalAppProps('/p')
      loadExternalAppsMock.mockResolvedValue([
        { id: 'vscode', displayName: 'VS Code' },
        { id: 'zed', displayName: 'Zed' },
      ])
      props.preferredExternalAppId = () => 'zed'

      renderShortcuts(props)

      await getCommand('app.openInExternalApp')!.handler()
      expect(openInExternalAppMock).toHaveBeenCalledWith('zed', '/p')
      expect(props.setPreferredExternalAppId).not.toHaveBeenCalled()
    })

    it('falls back to first detected application when MRU is unset', async () => {
      const props = makeExternalAppProps('/p')
      loadExternalAppsMock.mockResolvedValue([
        { id: 'vscode', displayName: 'VS Code' },
        { id: 'zed', displayName: 'Zed' },
      ])
      props.preferredExternalAppId = () => undefined

      renderShortcuts(props)

      await getCommand('app.openInExternalApp')!.handler()
      expect(openInExternalAppMock).toHaveBeenCalledWith('vscode', '/p')
      // The fallback persists through the REACTIVE preference the props
      // carry, so the app menu and the settings row see it too.
      expect(props.setPreferredExternalAppId).toHaveBeenCalledWith('vscode')
    })

    it('falls back to first detected when MRU points at an uninstalled application', async () => {
      const props = makeExternalAppProps('/p')
      loadExternalAppsMock.mockResolvedValue([
        { id: 'vscode', displayName: 'VS Code' },
      ])
      props.preferredExternalAppId = () => 'zed'

      renderShortcuts(props)

      await getCommand('app.openInExternalApp')!.handler()
      expect(openInExternalAppMock).toHaveBeenCalledWith('vscode', '/p')
      expect(props.setPreferredExternalAppId).toHaveBeenCalledWith('vscode')
    })

    // The file manager is a first-class choice, so the shortcut opens it like
    // any other application rather than treating it as a target it must skip.
    it('opens the file manager when that is the remembered application', async () => {
      const props = makeExternalAppProps('/p')
      loadExternalAppsMock.mockResolvedValue([
        fileManagerApp('Finder'),
        editorApp('vscode', 'VS Code'),
      ])
      props.preferredExternalAppId = () => 'file-manager'

      renderShortcuts(props)

      await getCommand('app.openInExternalApp')!.handler()
      expect(openInExternalAppMock).toHaveBeenCalledWith('file-manager', '/p')
      expect(props.setPreferredExternalAppId).not.toHaveBeenCalled()
    })

    // ...but it is NOT the implicit default. It leads the detected list on
    // every platform and is always present, so an unset pin that took the
    // first entry would open Finder on a machine with an editor installed.
    it('prefers an editor over the file manager when nothing is remembered', async () => {
      const props = makeExternalAppProps('/p')
      loadExternalAppsMock.mockResolvedValue([
        fileManagerApp('Finder'),
        editorApp('vscode', 'VS Code'),
      ])
      props.preferredExternalAppId = () => undefined

      renderShortcuts(props)

      await getCommand('app.openInExternalApp')!.handler()
      expect(openInExternalAppMock).toHaveBeenCalledWith('vscode', '/p')
      expect(props.setPreferredExternalAppId).toHaveBeenCalledWith('vscode')
    })

    // A refused launch is indistinguishable from an application opening behind
    // this window, so it is reported rather than only logged.
    it('reports a refused launch, naming the application', async () => {
      const props = makeExternalAppProps('/p')
      loadExternalAppsMock.mockResolvedValue([
        editorApp('vscode', 'VS Code'),
      ])
      const refused = new Error('launch Visual Studio Code: exit status 1')
      openInExternalAppMock.mockRejectedValue(refused)

      renderShortcuts(props)

      await getCommand('app.openInExternalApp')!.handler()
      await vi.waitFor(() => expect(showWarnToastMock).toHaveBeenCalledTimes(1))
      expect(showWarnToastMock.mock.calls[0]![0]).toContain('VS Code')
      expect(showWarnToastMock.mock.calls[0]![1]).toBe(refused)
    })

    // Tauri rejects with the `Err(String)` the Rust command returned, NOT with
    // an Error, and that string is the only place the sidecar's reason lives.
    // A toast built from `formatErrorMessage` dropped it and showed the
    // caller's sentence alone.
    it('puts the sidecar reason in the toast when the rejection is a plain string', async () => {
      const props = makeExternalAppProps('/p')
      loadExternalAppsMock.mockResolvedValue([
        editorApp('zed', 'Zed'),
      ])
      openInExternalAppMock.mockRejectedValue('launch Zed: exit status 1: bundle is missing')

      renderShortcuts(props)

      await getCommand('app.openInExternalApp')!.handler()
      await vi.waitFor(() => expect(showWarnToastMock).toHaveBeenCalledTimes(1))
      expect(showWarnToastMock.mock.calls[0]![0]).toBe(
        'Could not open Zed: launch Zed: exit status 1: bundle is missing',
      )
    })
  })

  it('registers Locate Active Tab without requiring a default chord', () => {
    const onLocateActiveTab = vi.fn()
    renderShortcuts({
      ...makeProps(),
      onLocateActiveTab,
    })
    expect(getCommand('app.locateActiveTab')?.title).toBe('Locate Active Tab')
    void executeCommand('app.locateActiveTab')
    expect(onLocateActiveTab).toHaveBeenCalledOnce()
  })

  it('registers app.nextAttentionTab and invokes onNextAttentionTab', () => {
    const onNextAttentionTab = vi.fn()
    const props = {
      ...makeProps(),
      onNextAttentionTab,
    }
    render(() => {
      useShortcuts(props)
      return null
    })

    expect(getCommand('app.nextAttentionTab')?.title).toBe('Jump to Next Tab Needing Attention')
    void executeCommand('app.nextAttentionTab')
    expect(onNextAttentionTab).toHaveBeenCalledTimes(1)
  })

  describe('the command palette', () => {
    function mount(doubleTap = true) {
      const onOpenCommandPalette = vi.fn()
      const [doubleTapShift, setDoubleTapShift] = createSignal(doubleTap)
      render(() => {
        useShortcuts({ ...makeProps(), onOpenCommandPalette, doubleTapShift })
        return null
      })
      return { onOpenCommandPalette, setDoubleTapShift }
    }
    const tapTwice = () => {
      for (let i = 0; i < 2; i++) {
        fireEvent.keyDown(document.body, { key: 'Shift', code: 'ShiftLeft' })
        fireEvent.keyUp(document.body, { key: 'Shift', code: 'ShiftLeft' })
      }
    }

    it('opens with its key and with two taps of Shift', () => {
      const { onOpenCommandPalette } = mount()
      expect(getCommand('app.commandPalette')?.title).toBe('Command Palette')
      fireEvent.keyDown(document.body, { key: 'P', code: 'KeyP', shiftKey: true, ctrlKey: !isMac(), metaKey: isMac() })
      expect(onOpenCommandPalette).not.toHaveBeenCalled()
      fireEvent.keyDown(document.body, { key: 'k', code: 'KeyK', ctrlKey: !isMac(), metaKey: isMac() })
      expect(onOpenCommandPalette).toHaveBeenCalledOnce()
      tapTwice()
      expect(onOpenCommandPalette).toHaveBeenCalledTimes(2)
    })

    it('ignores the taps while the setting is off, and follows a change of it', () => {
      const { onOpenCommandPalette, setDoubleTapShift } = mount(false)
      tapTwice()
      expect(onOpenCommandPalette).not.toHaveBeenCalled()
      setDoubleTapShift(true)
      tapTwice()
      expect(onOpenCommandPalette).toHaveBeenCalledOnce()
      setDoubleTapShift(false)
      tapTwice()
      expect(onOpenCommandPalette).toHaveBeenCalledOnce()
    })

    it('ignores the taps while the shortcuts are suspended', () => {
      const { onOpenCommandPalette } = mount()
      const resume = suspendBindings()
      tapTwice()
      expect(onOpenCommandPalette).not.toHaveBeenCalled()
      resume()
      tapTwice()
      expect(onOpenCommandPalette).toHaveBeenCalledOnce()
    })

    it.each([
      ['a dialog is open', () => {
        const dialog = document.createElement('dialog')
        dialog.setAttribute('open', '')
        return dialog
      }],
      ['a browser tab has the focus', () => {
        const page = document.createElement('div')
        page.dataset.browserViewport = ''
        page.tabIndex = 0
        return page
      }],
    ])('keeps double Shift local while %s', (_, element) => {
      const { onOpenCommandPalette } = mount()
      const blocker = document.body.appendChild(element())
      blocker.focus()
      tapTwice()
      expect(onOpenCommandPalette).not.toHaveBeenCalled()
      fireEvent.keyDown(blocker, { key: 'k', code: 'KeyK', ctrlKey: !isMac(), metaKey: isMac() })
      expect(onOpenCommandPalette).toHaveBeenCalledTimes(blocker instanceof HTMLDialogElement ? 0 : 1)
      onOpenCommandPalette.mockClear()
      blocker.remove()
      tapTwice()
      expect(onOpenCommandPalette).toHaveBeenCalledOnce()
    })
  })

  it('evaluates dialogOpen synchronously when a dialog opens and closes', () => {
    const props = makeProps()
    render(() => {
      useShortcuts(props)
      return null
    })

    expect(getContext('dialogOpen')).toBe(false)

    const dialog = document.createElement('dialog')
    dialog.setAttribute('open', '')
    document.body.appendChild(dialog)
    expect(getContext('dialogOpen')).toBe(true)

    dialog.removeAttribute('open')
    expect(getContext('dialogOpen')).toBe(false)
    dialog.remove()
  })

  it('binds $mod+Shift+t and $mod+Shift+n to app.reopenClosedTab across focus states when !dialogOpen and does not register hasUndoableDraftDiscard', () => {
    const onReopenClosedTab = vi.fn()
    const props = {
      ...makeProps(),
      onReopenClosedTab,
    }
    renderShortcuts(props)

    expect(getContext('hasUndoableDraftDiscard')).toBeUndefined()

    const mod = /mac/i.test(navigator.platform)
      ? { metaKey: true }
      : { ctrlKey: true }

    const dispatchReopen = (key: 'T' | 'N' = 'T') => {
      window.dispatchEvent(new KeyboardEvent('keydown', {
        key,
        code: `Key${key}`,
        shiftKey: true,
        ...mod,
        bubbles: true,
        cancelable: true,
      }))
    }

    // Works from document body for both $mod+Shift+t and $mod+Shift+n.
    dispatchReopen('T')
    expect(onReopenClosedTab).toHaveBeenCalledTimes(1)
    dispatchReopen('N')
    expect(onReopenClosedTab).toHaveBeenCalledTimes(2)

    // Works from inside a text input / ProseMirror editor.
    const editor = document.createElement('div')
    editor.className = 'ProseMirror'
    editor.contentEditable = 'true'
    document.body.appendChild(editor)
    editor.focus()
    dispatchReopen('T')
    dispatchReopen('N')
    expect(onReopenClosedTab).toHaveBeenCalledTimes(4)
    editor.remove()

    // Works from inside a focused terminal.
    const term = document.createElement('div')
    term.className = 'xterm'
    term.tabIndex = 0
    document.body.appendChild(term)
    term.focus()
    dispatchReopen('T')
    dispatchReopen('N')
    expect(onReopenClosedTab).toHaveBeenCalledTimes(6)
    term.remove()

    // Blocked while a modal dialog is open.
    const dialog = document.createElement('dialog')
    dialog.setAttribute('open', '')
    document.body.appendChild(dialog)
    dispatchReopen('T')
    dispatchReopen('N')
    expect(onReopenClosedTab).toHaveBeenCalledTimes(6)
    dialog.remove()
  })

  it('reuses an implicit empty-tile draft on $mod+n, $mod+t, and $mod+Shift+b without opening a second draft', () => {
    const props = makeProps()
    const drafts = createDraftTabStore()
    const implicit = drafts.empty({ workspaceId: 'ws-1', tileId: 'tile-empty' })
    const changeMode = vi.fn((d, mode) => drafts.update(d.id, { mode }))
    const close = vi.fn()
    props.layoutStore.focusedTileId = () => 'tile-empty'
    props.view.forTile = () => []
    props.selection.activeKeyForTile = () => null
    renderShortcuts({
      ...props,
      launcher: { drafts, changeMode, close } as unknown as Launcher,
    })

    const mod = /mac/i.test(navigator.platform)
      ? { metaKey: true }
      : { ctrlKey: true }
    window.dispatchEvent(new KeyboardEvent('keydown', {
      key: 'n',
      code: 'KeyN',
      ...mod,
      bubbles: true,
      cancelable: true,
    }))
    expect(changeMode).toHaveBeenCalledWith(implicit, 'agent')
    expect(props.openAgentDraft).not.toHaveBeenCalled()

    window.dispatchEvent(new KeyboardEvent('keydown', {
      key: 't',
      code: 'KeyT',
      ...mod,
      bubbles: true,
      cancelable: true,
    }))
    expect(changeMode).toHaveBeenCalledWith(implicit, 'terminal')
    expect(props.openTerminalDraft).not.toHaveBeenCalled()

    // $mod+Shift+b switches the implicit draft to browser mode without opening a second draft.
    window.dispatchEvent(new KeyboardEvent('keydown', {
      key: 'B',
      code: 'KeyB',
      ...mod,
      shiftKey: true,
      bubbles: true,
      cancelable: true,
    }))
    expect(changeMode).toHaveBeenCalledWith(implicit, 'browser')
    expect(props.openBrowserDraft).not.toHaveBeenCalled()

    // $mod+w keeps using explicit-only currentDraft() on an empty tile.
    window.dispatchEvent(new KeyboardEvent('keydown', {
      key: 'w',
      code: 'KeyW',
      ...mod,
      bubbles: true,
      cancelable: true,
    }))
    expect(close).not.toHaveBeenCalled()
  })

  it('registers $mod+Shift+b (openBrowserDraft) and $mod+Shift+f (toggleLauncherFullView scoped to draftTabActive)', () => {
    const props = makeProps()
    const drafts = createDraftTabStore()
    const realTab = makeTab(TabType.AGENT, { id: 'agent-1', tileId: 'tile-1' })
    let tabs: Tab[] = [realTab]
    let expandedId: string | null = null
    props.layoutStore.focusedTileId = () => 'tile-1'
    props.view.forTile = () => tabs
    props.selection.activeKeyForTile = () => (tabs.length
      ? tabKey(realTab)
      : null)

    const launcher = {
      drafts,
      changeMode: vi.fn(),
      canExpand: vi.fn(() => true),
      isExpanded: (id: string) => expandedId === id,
      expand: vi.fn((id: string) => { expandedId = id }),
      collapse: vi.fn(() => { expandedId = null }),
    } as unknown as Launcher

    const onOpenGlobalSearch = vi.fn()
    renderShortcuts({ ...props, launcher, onOpenGlobalSearch })
    const mod = /mac/i.test(navigator.platform)
      ? { metaKey: true }
      : { ctrlKey: true }

    // On a real tab, draftTabActive is false so $mod+Shift+f opens Global Search instead of launcher Full View.
    expect(getContext('draftTabActive')).toBe(false)
    const onRealTab = new KeyboardEvent('keydown', {
      key: 'F',
      code: 'KeyF',
      ...mod,
      shiftKey: true,
      bubbles: true,
      cancelable: true,
    })
    window.dispatchEvent(onRealTab)
    expect(onRealTab.defaultPrevented).toBe(true)
    expect(onOpenGlobalSearch).toHaveBeenCalledOnce()
    expect(launcher.expand).not.toHaveBeenCalled()

    // $mod+Shift+b opens a new Browser draft when on a real tab.
    window.dispatchEvent(new KeyboardEvent('keydown', {
      key: 'B',
      code: 'KeyB',
      ...mod,
      shiftKey: true,
      bubbles: true,
      cancelable: true,
    }))
    expect(props.openBrowserDraft).toHaveBeenCalledOnce()

    // On an explicit draft, draftTabActive is true and $mod+Shift+f toggles Full View.
    const draft = drafts.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1' }, tabs, realTab.id)
    expect(getContext('draftTabActive')).toBe(true)
    window.dispatchEvent(new KeyboardEvent('keydown', {
      key: 'F',
      code: 'KeyF',
      ...mod,
      shiftKey: true,
      bubbles: true,
      cancelable: true,
    }))
    expect(launcher.expand).toHaveBeenCalledWith(draft.id)
    window.dispatchEvent(new KeyboardEvent('keydown', {
      key: 'F',
      code: 'KeyF',
      ...mod,
      shiftKey: true,
      bubbles: true,
      cancelable: true,
    }))
    expect(launcher.collapse).toHaveBeenCalledWith(draft.id)

    // On a welcome draft (canExpand === false), $mod+Shift+f yields launcher full-view
    // and falls through to Global Search (app.openGlobalSearch).
    ;(launcher.canExpand as ReturnType<typeof vi.fn>).mockReturnValue(false)
    expect(getContext('launcherExpandable')).toBe(false)
    const expandBefore = (launcher.expand as ReturnType<typeof vi.fn>).mock.calls.length
    const onNonExpandable = new KeyboardEvent('keydown', {
      key: 'F',
      code: 'KeyF',
      ...mod,
      shiftKey: true,
      bubbles: true,
      cancelable: true,
    })
    window.dispatchEvent(onNonExpandable)
    expect(launcher.expand).toHaveBeenCalledTimes(expandBefore)
    expect(onNonExpandable.defaultPrevented).toBe(true)

    tabs = []
    cleanup()
    expect(getContext('draftTabActive')).toBeUndefined()
    expect(getContext('launcherExpandable')).toBeUndefined()
  })

  it('routes $mod+r and F5 to app.refreshNewTab on draft and welcome tabs, falls back to app.refreshDirectoryTree on real tabs, and yields to focused terminals', () => {
    const props = makeProps()
    const drafts = createDraftTabStore()
    const realTab = makeTab(TabType.AGENT, { id: 'agent-1', tileId: 'tile-1' })
    let tabs: Tab[] = [realTab]
    let hasWorkspace = true
    props.hasActiveWorkspace = () => hasWorkspace
    props.layoutStore.focusedTileId = () => (hasWorkspace ? 'tile-1' : '')
    props.view.forTile = () => tabs
    props.selection.activeKeyForTile = () => (tabs.length
      ? tabKey(realTab)
      : null)

    const refresh = vi.fn()
    const launcher = {
      drafts,
      refresh,
    } as unknown as Launcher

    renderShortcuts({ ...props, launcher })
    const mod = /mac/i.test(navigator.platform)
      ? { metaKey: true }
      : { ctrlKey: true }

    const pressModR = () => {
      const event = new KeyboardEvent('keydown', {
        key: 'r',
        code: 'KeyR',
        ...mod,
        bubbles: true,
        cancelable: true,
      })
      window.dispatchEvent(event)
      return event
    }
    const pressF5 = () => {
      const event = new KeyboardEvent('keydown', {
        key: 'F5',
        code: 'F5',
        bubbles: true,
        cancelable: true,
      })
      window.dispatchEvent(event)
      return event
    }

    // Real tab: falls through to app.refreshDirectoryTree.
    expect(getContext('draftTabActive')).toBe(false)
    expect(pressModR().defaultPrevented).toBe(true)
    expect(refresh).not.toHaveBeenCalled()
    expect(refreshFileTree).toHaveBeenCalledTimes(1)

    // Explicit draft tab: routes both $mod+r and F5 to app.refreshNewTab.
    const explicit = drafts.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1' }, tabs, realTab.id)
    expect(getContext('draftTabActive')).toBe(true)
    expect(pressModR().defaultPrevented).toBe(true)
    expect(refresh).toHaveBeenCalledWith(explicit.id)
    expect(refreshFileTree).toHaveBeenCalledTimes(2)
    expect(pressF5().defaultPrevented).toBe(true)
    expect(refresh).toHaveBeenCalledTimes(2)
    expect(refreshFileTree).toHaveBeenCalledTimes(3)

    // Focused terminal (e.g. Quake terminal over New Tab):
    // on non-macOS, Ctrl+R yields to shell reverse-history search; on macOS,
    // Cmd+R stays active so it does not trigger a browser page reload.
    const xterm = document.createElement('div')
    xterm.className = 'xterm'
    const termInput = document.createElement('textarea')
    xterm.appendChild(termInput)
    document.body.appendChild(xterm)
    termInput.focus()
    try {
      setContext('platform', 'linux')
      expect(pressModR().defaultPrevented).toBe(false)
      expect(pressF5().defaultPrevented).toBe(false)
      expect(refresh).toHaveBeenCalledTimes(2)
      expect(refreshFileTree).toHaveBeenCalledTimes(3)

      setContext('platform', 'mac')
      expect(pressModR().defaultPrevented).toBe(true)
      expect(refresh).toHaveBeenCalledTimes(3)
      expect(refreshFileTree).toHaveBeenCalledTimes(4)
      expect(pressF5().defaultPrevented).toBe(false)
    }
    finally {
      setContext('platform', undefined)
      xterm.remove()
    }

    // Implicit empty-tile draft: routes $mod+r to app.refreshNewTab.
    drafts.remove(explicit.id)
    tabs = []
    const implicit = drafts.empty({ workspaceId: 'ws-1', tileId: 'tile-1' })
    expect(getContext('draftTabActive')).toBe(true)
    expect(pressModR().defaultPrevented).toBe(true)
    expect(refresh).toHaveBeenLastCalledWith(implicit.id)

    // No-workspace welcome screen draft: draftTabActive is true and routes $mod+r to welcome draft.
    hasWorkspace = false
    const welcome = drafts.empty({ workspaceId: '', tileId: NO_WORKSPACE_TILE_ID })
    expect(getContext('draftTabActive')).toBe(true)
    expect(pressModR().defaultPrevented).toBe(true)
    expect(refresh).toHaveBeenLastCalledWith(welcome.id)

    // Open modal dialog: app.refreshNewTab does not run; app.refreshDirectoryTree blocks browser reload
    // and refreshes only dialog-scoped file trees rather than the background sidebar.
    const dialog = document.createElement('dialog')
    dialog.setAttribute('open', '')
    document.body.appendChild(dialog)
    const refreshCallsBeforeDialog = refresh.mock.calls.length
    const treeCallsBeforeDialog = refreshFileTree.mock.calls.length
    const dialogTreeCallsBeforeDialog = refreshDialogFileTree.mock.calls.length
    try {
      expect(pressModR().defaultPrevented).toBe(true)
      expect(refresh).toHaveBeenCalledTimes(refreshCallsBeforeDialog)
      expect(refreshFileTree).toHaveBeenCalledTimes(treeCallsBeforeDialog)
      expect(refreshDialogFileTree).toHaveBeenCalledTimes(dialogTreeCallsBeforeDialog + 1)
    }
    finally {
      dialog.remove()
    }

    // Focused browser viewport: neither app.refreshNewTab nor app.refreshDirectoryTree claims the chord.
    const viewport = document.createElement('div')
    viewport.setAttribute('data-browser-viewport', '')
    const browserInput = document.createElement('input')
    viewport.appendChild(browserInput)
    document.body.appendChild(viewport)
    browserInput.focus()
    const refreshCallsBeforeBrowser = refresh.mock.calls.length
    const treeCallsBeforeBrowser = refreshFileTree.mock.calls.length
    try {
      expect(pressModR().defaultPrevented).toBe(false)
      expect(pressF5().defaultPrevented).toBe(false)
      expect(refresh).toHaveBeenCalledTimes(refreshCallsBeforeBrowser)
      expect(refreshFileTree).toHaveBeenCalledTimes(treeCallsBeforeBrowser)
    }
    finally {
      viewport.remove()
    }
  })

  it('registers app.openSideChats under App without a default shortcut', () => {
    const onOpenSideChatsTab = vi.fn()
    renderShortcuts({ ...makeProps(), onOpenSideChatsTab })
    expect(getCommand('app.openSideChats')).toMatchObject({ title: 'Open Side Chats', category: 'App' })
    expect([...CORE_KEYBINDINGS, ...WORKSPACE_KEYBINDINGS].some(binding => binding.command === 'app.openSideChats')).toBe(false)
    executeCommand('app.openSideChats')
    expect(onOpenSideChatsTab).toHaveBeenCalledOnce()
  })

  describe('app.openUsage', () => {
    function pressModU(target: EventTarget = window) {
      const mod = navigator.platform.includes('Mac')
        ? { metaKey: true }
        : { ctrlKey: true }
      const event = new KeyboardEvent('keydown', {
        key: 'u',
        code: 'KeyU',
        bubbles: true,
        cancelable: true,
        ...mod,
      })
      target.dispatchEvent(event)
      return event
    }

    it('registers app.openUsage under App and invokes onOpenUsageTab on $mod+u', () => {
      const onOpenUsageTab = vi.fn()
      const props: UseShortcutsProps = {
        ...makeProps(),
        onOpenUsageTab,
      }
      renderShortcuts(props)

      expect(getCommand('app.openUsage')).toMatchObject({ title: 'Open Usage', category: 'App' })

      const event = pressModU()
      expect(event.defaultPrevented).toBe(true)
      expect(onOpenUsageTab).toHaveBeenCalledOnce()

      executeCommand('app.openUsage')
      expect(onOpenUsageTab).toHaveBeenCalledTimes(2)
    })

    it('respects dialogOpen and terminalFocused platform restrictions on $mod+u', () => {
      const onOpenUsageTab = vi.fn()
      renderShortcuts({
        ...makeProps(),
        onOpenUsageTab,
      })

      const dialog = document.createElement('dialog')
      dialog.setAttribute('open', '')
      document.body.appendChild(dialog)
      try {
        expect(pressModU(dialog).defaultPrevented).toBe(false)
        expect(onOpenUsageTab).not.toHaveBeenCalled()
      }
      finally {
        dialog.remove()
      }

      const xterm = document.createElement('div')
      xterm.className = 'xterm'
      const termInput = document.createElement('textarea')
      xterm.appendChild(termInput)
      document.body.appendChild(xterm)
      termInput.focus()
      try {
        setContext('platform', 'linux')
        expect(pressModU(termInput).defaultPrevented).toBe(false)
        expect(onOpenUsageTab).not.toHaveBeenCalled()

        setContext('platform', 'mac')
        expect(pressModU(termInput).defaultPrevented).toBe(true)
        expect(onOpenUsageTab).toHaveBeenCalledOnce()
      }
      finally {
        setContext('platform', undefined)
        xterm.remove()
      }
    })

    it('publishes "usage" as activeTabType when a Usage tab is active', () => {
      const props = makeProps()
      props.activeTabType = () => TabType.USAGE
      renderShortcuts(props)

      expect(getContext('activeTabType')).toBe('usage')
    })

    it('publishes "computer" as activeTabType when a Computer tab is active and wires app.configureComputerTab to $mod+Shift+u', () => {
      const props = makeProps()
      props.activeTabType = () => TabType.COMPUTER
      renderShortcuts(props)

      expect(getContext('activeTabType')).toBe('computer')
      expect(getCommand('app.configureComputerTab')).toMatchObject({ title: 'Configure Computer Tab', category: 'App' })

      const mod = isMac() ? { metaKey: true } : { ctrlKey: true }
      window.dispatchEvent(new KeyboardEvent('keydown', {
        key: 'U',
        code: 'KeyU',
        shiftKey: true,
        ...mod,
        bubbles: true,
        cancelable: true,
      }))
      expect(props.openComputerDraft).toHaveBeenCalledOnce()
    })

    it('stops the app shortcuts and the two taps of Shift while a pane captures the shortcuts', () => {
      const props = { ...makeProps(), onOpenCommandPalette: vi.fn(), doubleTapShift: () => true }
      renderShortcuts(props)
      let capturing = true
      onTestFinished(suspendBindings(() => capturing))
      const pressBoth = () => {
        fireEvent.keyDown(document.body, { key: 'U', code: 'KeyU', shiftKey: true, ctrlKey: !isMac(), metaKey: isMac() })
        for (let tap = 0; tap < 2; tap++) {
          fireEvent.keyDown(document.body, { key: 'Shift', code: 'ShiftLeft' })
          fireEvent.keyUp(document.body, { key: 'Shift', code: 'ShiftLeft' })
        }
      }

      pressBoth()
      expect(props.openComputerDraft).not.toHaveBeenCalled()
      expect(props.onOpenCommandPalette).not.toHaveBeenCalled()

      capturing = false
      pressBoth()
      expect(props.openComputerDraft).toHaveBeenCalledOnce()
      expect(props.onOpenCommandPalette).toHaveBeenCalledOnce()
    })
  })

  describe('app.togglePinTab and pinned app.closeActiveTab', () => {
    it('registers app.togglePinTab under Tab and toggles the focused tab when writable', () => {
      const focusedTab: Tab = {
        type: TabType.AGENT,
        id: 'a-1',
        workspaceId: 'ws-1',
        pinned: false,
      }
      let archived = false
      const props: UseShortcutsProps = {
        ...makeProps(),
        resolveFocusedTab: () => focusedTab,
        isActiveWorkspaceArchived: () => archived,
      }
      renderShortcuts(props)

      expect(getCommand('app.togglePinTab')).toMatchObject({ title: 'Toggle Pin Tab', category: 'Tab' })

      executeCommand('app.togglePinTab')
      expect(props.tabOps.handleTogglePin).toHaveBeenCalledExactlyOnceWith(focusedTab)

      archived = true
      executeCommand('app.togglePinTab')
      expect(props.tabOps.handleTogglePin).toHaveBeenCalledOnce()
    })

    it('ignores app.togglePinTab when no tab has the focus', () => {
      const props: UseShortcutsProps = { ...makeProps(), resolveFocusedTab: () => null }
      renderShortcuts(props)

      executeCommand('app.togglePinTab')
      expect(props.tabOps.handleTogglePin).not.toHaveBeenCalled()
    })

    it('ignores app.togglePinTab when a local draft tab is active', () => {
      const focusedTab: Tab = {
        type: TabType.AGENT,
        id: 'a-1',
        workspaceId: 'ws-1',
        pinned: false,
      }
      const draft = {
        id: 'draft-1',
        tileId: 'tile-1',
        workspaceId: 'ws-1',
        mode: 'agent',
      }
      const props: UseShortcutsProps = {
        ...makeProps(),
        layoutStore: { focusedTileId: () => 'tile-1' },
        resolveFocusedTab: () => focusedTab,
        launcher: {
          drafts: {
            displayedItem: () => ({ kind: 'draft', draft }),
          },
        } as unknown as NonNullable<UseShortcutsProps['launcher']>,
      }
      renderShortcuts(props)

      executeCommand('app.togglePinTab')
      expect(props.tabOps.handleTogglePin).not.toHaveBeenCalled()
    })

    it('delegates closing a pinned active tab to handleTabClose in active workspaces but blocks when archived', () => {
      const pinnedTab: Tab = {
        type: TabType.AGENT,
        id: 'a-pin',
        workspaceId: 'ws-1',
        pinned: true,
      }
      let archived = false
      const props: UseShortcutsProps = {
        ...makeProps(),
        resolveFocusedTab: () => pinnedTab,
        isActiveWorkspaceArchived: () => archived,
      }
      renderShortcuts(props)

      executeCommand('app.closeActiveTab')
      expect(props.tabOps.handleTabClose).toHaveBeenCalledExactlyOnceWith(pinnedTab)

      archived = true
      executeCommand('app.closeActiveTab')
      expect(props.tabOps.handleTabClose).toHaveBeenCalledOnce()
    })

    it('dispatches realigned tab, sidebar, and navigation history chords and passes Ctrl+[ through in a Linux terminal', () => {
      const goBack = vi.fn(() => true)
      const goForward = vi.fn(() => true)
      const requestOpenHistoryPopover = vi.fn()
      const withCause = <T,>(_c: unknown, fn: () => T): T => fn()
      const props: UseShortcutsProps = {
        ...makeProps(),
        navigationHistory: {
          goBack,
          goForward,
          requestOpenHistoryPopover,
          withCause,
        },
      }
      setContext('platform', 'linux')
      setContext('isFirefoxWeb', false)
      renderShortcuts(props)

      // Sidebar toggles moved to $mod+Alt+BracketLeft/Right.
      const mod = isMac() ? { metaKey: true } : { ctrlKey: true }
      window.dispatchEvent(new KeyboardEvent('keydown', { key: '[', code: 'BracketLeft', ...mod, altKey: true, cancelable: true }))
      window.dispatchEvent(new KeyboardEvent('keydown', { key: ']', code: 'BracketRight', ...mod, altKey: true, cancelable: true }))
      expect(props.toggleLeftSidebar).toHaveBeenCalledTimes(1)
      expect(props.toggleRightSidebar).toHaveBeenCalledTimes(1)

      // Alt+ArrowLeft / Alt+ArrowRight / BrowserBack dispatch navigation history with keyboard invocation.
      const altLeft = new KeyboardEvent('keydown', { key: 'ArrowLeft', code: 'ArrowLeft', altKey: true, cancelable: true })
      window.dispatchEvent(altLeft)
      expect(goBack).toHaveBeenCalledWith('keyboard', altLeft)

      const altRight = new KeyboardEvent('keydown', { key: 'ArrowRight', code: 'ArrowRight', altKey: true, cancelable: true })
      window.dispatchEvent(altRight)
      expect(goForward).toHaveBeenCalledWith('keyboard', altRight)

      const browserBack = new KeyboardEvent('keydown', { key: 'BrowserBack', code: 'BrowserBack', cancelable: true })
      window.dispatchEvent(browserBack)
      expect(goBack).toHaveBeenCalledWith('keyboard', browserBack)

      // Ctrl+[ in a focused Linux terminal is NOT swallowed (VIM Esc passthrough).
      const xterm = document.createElement('div')
      xterm.className = 'xterm'
      const termInput = document.createElement('textarea')
      xterm.appendChild(termInput)
      document.body.appendChild(xterm)
      termInput.focus()

      const ctrlBracket = new KeyboardEvent('keydown', { key: '[', code: 'BracketLeft', ctrlKey: true, bubbles: true, cancelable: true })
      termInput.dispatchEvent(ctrlBracket)
      expect(ctrlBracket.defaultPrevented).toBe(false)

      executeCommand('app.showNavigationHistory')
      expect(requestOpenHistoryPopover).toHaveBeenCalledTimes(1)
    })

    it('leaves Alt+Left and Alt+Right to the focused completion picker until it closes', () => {
      const goBack = vi.fn(() => true)
      const goForward = vi.fn(() => true)
      setContext('platform', 'linux')
      renderShortcuts({
        ...makeProps(),
        navigationHistory: {
          goBack,
          goForward,
          requestOpenHistoryPopover: vi.fn(),
          withCause: (_cause, run) => run(),
        },
      })

      const field = document.body.appendChild(document.createElement('textarea'))
      const list = document.body.appendChild(document.createElement('div'))
      onTestFinished(() => {
        field.remove()
        list.remove()
      })
      field.setAttribute('role', 'combobox')
      field.setAttribute('aria-expanded', 'true')
      field.setAttribute('aria-controls', 'completions')
      list.id = 'completions'
      list.setAttribute('role', 'listbox')
      const picker = list.appendChild(document.createElement('div'))
      picker.setAttribute('aria-keyshortcuts', 'Alt+ArrowLeft Alt+ArrowRight')
      const local = vi.fn()
      field.addEventListener('keydown', local)
      field.focus()
      const press = (key: string) => fireEvent.keyDown(field, { key, code: key, altKey: true })
      press('ArrowRight')
      press('ArrowLeft')
      expect(local).toHaveBeenCalledTimes(2)
      expect(goBack).not.toHaveBeenCalled()
      expect(goForward).not.toHaveBeenCalled()

      // A scoped mention can keep the list open without a category picker.
      picker.remove()
      press('ArrowLeft')
      expect(goBack).toHaveBeenCalledOnce()
      list.appendChild(picker)
      field.removeAttribute('aria-controls')
      press('ArrowRight')
      expect(goForward).toHaveBeenCalledOnce()
    })

    it('dispatches macOS $mod+BracketLeft and $mod+BracketRight navigation history chords with keyboard invocation', () => {
      const goBack = vi.fn(() => true)
      const goForward = vi.fn(() => true)
      const props: UseShortcutsProps = {
        ...makeProps(),
        navigationHistory: {
          goBack,
          goForward,
          requestOpenHistoryPopover: vi.fn(),
          withCause: <T,>(_c: unknown, fn: () => T): T => fn(),
        },
      }
      setContext('platform', 'mac')
      renderShortcuts(props)

      const mod = /mac/i.test(navigator.platform)
        ? { metaKey: true }
        : { ctrlKey: true }

      const backEv = new KeyboardEvent('keydown', { key: '[', code: 'BracketLeft', ...mod, cancelable: true })
      window.dispatchEvent(backEv)
      expect(backEv.defaultPrevented).toBe(true)
      expect(goBack).toHaveBeenCalledExactlyOnceWith('keyboard', backEv)

      const forwardEv = new KeyboardEvent('keydown', { key: ']', code: 'BracketRight', ...mod, cancelable: true })
      window.dispatchEvent(forwardEv)
      expect(forwardEv.defaultPrevented).toBe(true)
      expect(goForward).toHaveBeenCalledExactlyOnceWith('keyboard', forwardEv)

      // Outside macOS, $mod+BracketLeft/Right are not bound to navigation history.
      setContext('platform', 'linux')
      const linuxBackEv = new KeyboardEvent('keydown', { key: '[', code: 'BracketLeft', ...mod, cancelable: true })
      window.dispatchEvent(linuxBackEv)
      expect(linuxBackEv.defaultPrevented).toBe(false)
      expect(goBack).toHaveBeenCalledTimes(1)
    })

    it('routes menu-triggered app.goBack and app.goForward through the host guard and passes palette invocations directly', async () => {
      const goBack = vi.fn(() => true)
      const goForward = vi.fn(() => true)
      const props: UseShortcutsProps = {
        ...makeProps(),
        navigationHistory: {
          goBack,
          goForward,
          requestOpenHistoryPopover: vi.fn(),
          withCause: <T,>(_c: unknown, fn: () => T): T => fn(),
        },
      }

      const history = createMemoryHistory()
      render(() => (
        <MemoryRouter history={history}>
          <Route path="/" component={PreferencesAddress} />
        </MemoryRouter>
      ))
      renderShortcuts(props)

      // 1. With no dialog open -> calls goBack('menu') and goForward('menu').
      executeCommand('app.goBack', { source: 'menu' })
      expect(goBack).toHaveBeenCalledExactlyOnceWith('menu')
      executeCommand('app.goForward', { source: 'menu' })
      expect(goForward).toHaveBeenCalledExactlyOnceWith('menu')

      // Mount Preferences as topmost open dialog.
      openPreferences('appearance')
      await waitFor(() => expect(showPreferencesDialog()).toBe('appearance'))
      const prefsDialog = document.createElement('dialog')
      prefsDialog.setAttribute('open', '')
      prefsDialog.setAttribute('data-testid', 'preferences-dialog')
      document.body.appendChild(prefsDialog)

      // 3. Open menu popover over topmost Preferences -> app.goBack neither closes Preferences nor navigates.
      const menu = document.createElement('menu')
      menu.setAttribute('popover', 'auto')
      document.body.appendChild(menu)
      menu.showPopover()

      executeCommand('app.goBack', { source: 'menu' })
      executeCommand('app.goForward', { source: 'menu' })
      await flush()
      expect(showPreferencesDialog()).toBe('appearance')
      expect(goBack).toHaveBeenCalledTimes(1)
      expect(goForward).toHaveBeenCalledTimes(1)
      menu.remove()

      // 2. Topmost Preferences without popover -> app.goForward does not navigate, app.goBack closes Preferences without calling goBack.
      executeCommand('app.goForward', { source: 'menu' })
      await flush()
      expect(showPreferencesDialog()).toBe('appearance')
      expect(goForward).toHaveBeenCalledTimes(1)

      executeCommand('app.goBack', { source: 'menu' })
      await waitFor(() => expect(showPreferencesDialog()).toBeNull())
      expect(goBack).toHaveBeenCalledTimes(1)
      prefsDialog.remove()

      // 4. Another open modal dialog -> neither app.goBack nor app.goForward navigates.
      const otherDialog = document.createElement('dialog')
      otherDialog.setAttribute('open', '')
      document.body.appendChild(otherDialog)

      executeCommand('app.goBack', { source: 'menu' })
      executeCommand('app.goForward', { source: 'menu' })
      expect(goBack).toHaveBeenCalledTimes(1)
      expect(goForward).toHaveBeenCalledTimes(1)
      otherDialog.remove()

      // 5. Palette invocation -> calls goBack('palette') and goForward('palette').
      executeCommand('app.goBack', { source: 'palette' })
      executeCommand('app.goForward', { source: 'palette' })
      expect(goBack).toHaveBeenNthCalledWith(2, 'palette')
      expect(goForward).toHaveBeenNthCalledWith(2, 'palette')
    })

    it('disables menu, palette availability, and keyboard chords when OverviewOverlay blocks navigation while keeping preventDefault active', () => {
      let blocked = true
      const goBack = vi.fn(() => !blocked)
      const goForward = vi.fn(() => !blocked)
      renderShortcuts({
        ...makeProps(),
        navigationHistory: {
          goBack,
          goForward,
          requestOpenHistoryPopover: vi.fn(),
          withCause: (_cause, fn) => fn(),
          isNavigationBlocked: () => blocked,
        },
      })

      // Palette availability is false while Overview blocks navigation.
      expect(isCommandAvailable('app.goBack')).toBe(false)
      expect(isCommandAvailable('app.goForward')).toBe(false)
      expect(isCommandAvailable('app.showNavigationHistory')).toBe(false)

      // Menu invocation is blocked by dispatchHostHistoryStep without calling goBack.
      executeCommand('app.goBack', { source: 'menu' })
      executeCommand('app.goForward', { source: 'menu' })
      expect(goBack).not.toHaveBeenCalled()
      expect(goForward).not.toHaveBeenCalled()

      // Keyboard chord still prevents default (preventing browser escape from '/').
      const ev = new KeyboardEvent('keydown', {
        key: isMac() ? '[' : 'ArrowLeft',
        code: isMac() ? 'BracketLeft' : 'ArrowLeft',
        metaKey: isMac(),
        altKey: !isMac(),
        bubbles: true,
        cancelable: true,
      })
      window.dispatchEvent(ev)
      expect(ev.defaultPrevented).toBe(true)

      // Unblocking restores palette availability and menu dispatch.
      blocked = false
      expect(isCommandAvailable('app.goBack')).toBe(true)
      executeCommand('app.goBack', { source: 'menu' })
      expect(goBack).toHaveBeenCalledWith('menu')
    })
  })
})
