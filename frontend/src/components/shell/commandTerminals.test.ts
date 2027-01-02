import type { Tab } from '~/stores/tab.types'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { deferred } from '~/test-support/async'
import { COMMAND_CHECK_INTERVAL_MS, COMMAND_QUIET_MS, createCommandTerminals, floatingTerminalGeometry } from './commandTerminals'

function fixture(shell: { workspace?: string | null, focusedTile?: string | null } = {}) {
  const source: Tab = { type: TabType.BROWSER, id: 'tab', workspaceId: 'workspace', workerId: 'worker', tileId: 'tile' }
  const terminal: Tab = { ...source, type: TabType.TERMINAL, id: 'created', status: TerminalStatus.READY }
  const select = vi.fn()
  const available = vi.fn<(workerId: string, userId: string) => boolean>(() => true)
  const writable = vi.fn(() => true)
  const closePreferences = vi.fn()
  const openTerminal = vi.fn<Parameters<typeof createCommandTerminals>[0]['openTerminal']>().mockResolvedValue(false)
  const commands = createCommandTerminals({
    tabs: { getById: (type, id) => [source, terminal].find(tab => tab.type === type && tab.id === id) },
    account: () => 'user',
    workspace: () => shell.workspace === undefined ? 'workspace' : shell.workspace,
    focusedTile: () => shell.focusedTile === undefined ? 'focused' : shell.focusedTile,
    writable,
    available,
    openTerminal,
    select,
    closePreferences,
    failed: vi.fn(),
  })
  return { commands, select, terminal, openTerminal, available, writable, closePreferences }
}

describe('command terminals', () => {
  const target = { workerId: 'worker', tabId: 'tab', title: 'Browser Setup' }
  const command = 'leapmux daemon worker browser setup'

  it('opens next to the source once, selects the live terminal, and permits a retry after exit', async () => {
    const { commands, openTerminal, terminal, select } = fixture()
    const done = deferred<boolean>()
    openTerminal.mockReturnValueOnce(done.promise)
    commands.open(target, command)
    commands.open(target, command)
    expect(openTerminal).toHaveBeenCalledTimes(1)
    const input = openTerminal.mock.calls[0]![0]
    expect(input).toMatchObject({
      tileId: 'tile',
      workspaceId: 'workspace',
      workerId: 'worker',
      afterTabId: 'tab',
      seedGitFromActiveTab: false,
      request: { title: target.title, initialCommand: command },
    })
    expect(input.request.workingDir).toBeUndefined()
    input.onObserved?.(terminal)
    done.resolve(true)
    await done.promise
    commands.open(target, command)
    expect(select).toHaveBeenCalledExactlyOnceWith(terminal)
    expect(openTerminal).toHaveBeenCalledOnce()
    if (terminal.type === TabType.TERMINAL)
      terminal.status = TerminalStatus.EXITED
    commands.open(target, command)
    expect(openTerminal).toHaveBeenCalledTimes(2)
  })

  it('rechecks permissions, origin and reachability on click', () => {
    const { commands, writable, available, openTerminal } = fixture()
    expect(commands.canOpen(target)).toBe(true)
    expect(commands.canOpen({ ...target, tabId: 'gone' })).toBe(false)
    commands.open({ ...target, workerId: 'other' }, command)
    writable.mockReturnValue(false)
    commands.open(target, command)
    writable.mockReturnValue(true)
    available.mockReturnValue(false)
    expect(commands.canOpen(target)).toBe(false)
    commands.open(target, command)
    expect(openTerminal).not.toHaveBeenCalled()
  })

  it('respects the workspace and tile of a draft without dismissing Preferences', () => {
    const { commands, closePreferences, openTerminal } = fixture()
    const launcher = { workspaceId: 'workspace', tileId: 'second' }
    const launch = { launcher, workerId: 'worker', title: 'Computer Setup' }
    expect(commands.canOpen({ ...launch, launcher: { ...launcher, workspaceId: 'old' } })).toBe(false)
    commands.open(launch, 'leapmux daemon worker computer enable --mode control')
    expect(openTerminal.mock.calls[0]?.[0]).toMatchObject({ workerId: 'worker', tileId: 'second' })
    expect(closePreferences).not.toHaveBeenCalled()
  })

  it('opens from Preferences in the focused tile and allows retry after a refused creation', async () => {
    const { commands, closePreferences, openTerminal } = fixture()
    const settings = { workerId: 'other', title: 'Developer Tools' }
    commands.open(settings, 'leapmux setup')
    expect(closePreferences).toHaveBeenCalledOnce()
    expect(openTerminal.mock.calls[0]?.[0]).toMatchObject({ workspaceId: 'workspace', workerId: 'other', tileId: 'focused' })
    await openTerminal.mock.results[0]?.value
    await Promise.resolve()
    commands.open(settings, 'leapmux setup')
    expect(openTerminal).toHaveBeenCalledTimes(2)
  })

  it('offers only Copy in Preferences without a workspace or a focused tile to hold the terminal', () => {
    // Preferences is a tab of the window, so it can be open while no workspace is.
    const settings = { workerId: 'worker', title: 'Developer Tools' }
    for (const shell of [{ workspace: null }, { workspace: '' }, { focusedTile: null }, { focusedTile: '' }]) {
      const { commands, closePreferences, openTerminal } = fixture(shell)
      expect(commands.canOpen(settings)).toBe(false)
      commands.open(settings, 'leapmux setup')
      expect(openTerminal).not.toHaveBeenCalled()
      expect(closePreferences).not.toHaveBeenCalled()
    }
  })

  it('offers only Copy in Preferences for a Worker of another account or an unavailable one', () => {
    const { commands, available, openTerminal } = fixture()
    available.mockImplementation(workerId => workerId === 'worker')
    expect(commands.canOpen({ workerId: 'worker', title: 'Developer Tools' })).toBe(true)
    expect(commands.canOpen({ workerId: 'other', title: 'Developer Tools' })).toBe(false)
    expect(commands.canOpen({ workerId: '', title: 'Developer Tools' })).toBe(false)
    commands.open({ workerId: 'other', title: 'Developer Tools' }, 'leapmux setup')
    expect(openTerminal).not.toHaveBeenCalled()
  })
})

const AREA = { left: 0, top: 0, width: 1600, height: 1000 }

/** A desktop window with a floating layer, reactive tabs and terminal output. */
function floatingFixture(options: { beside?: boolean, area?: typeof AREA | undefined } = {}) {
  return createRoot((dispose) => {
    const source: Tab = { type: TabType.COMPUTER, id: 'tab', workspaceId: 'workspace', workerId: 'worker', tileId: 'tile' }
    const [tabs, setTabs] = createSignal<Tab[]>([source])
    const [offset, setOffset] = createSignal(0)
    const openTerminal = vi.fn<Parameters<typeof createCommandTerminals>[0]['openTerminal']>().mockResolvedValue(false)
    const openWindow = vi.fn(() => ({ windowId: 'window', tileId: 'window-tile' }))
    const closeEmptyWindow = vi.fn()
    const closePreferences = vi.fn()
    const select = vi.fn()
    const raise = vi.fn()
    const failed = vi.fn()
    const commands = createCommandTerminals({
      tabs: { getById: (type, id) => tabs().find(tab => tab.type === type && tab.id === id) },
      account: () => 'user',
      workspace: () => 'workspace',
      focusedTile: () => 'focused',
      writable: () => true,
      available: () => true,
      openTerminal,
      select,
      closePreferences,
      failed,
      floatingArea: () => 'area' in options ? options.area : AREA,
      openWindow,
      closeEmptyWindow,
      raise,
      preferencesBesideWorkspace: () => options.beside ?? true,
      outputOffset: id => tabs().some(tab => tab.id === id) ? offset() : undefined,
    })
    const terminal = (status = TerminalStatus.READY): Tab => ({ type: TabType.TERMINAL, id: 'term', workspaceId: 'workspace', workerId: 'worker', tileId: 'window-tile', status })
    /** The Worker creates the terminal and the window shows it. */
    const arrive = () => {
      openTerminal.mockImplementationOnce(async (input) => {
        const tab = terminal()
        setTabs(all => [...all, tab])
        input.onObserved?.(tab)
        return true
      })
    }
    return { commands, dispose, openTerminal, openWindow, closeEmptyWindow, closePreferences, select, raise, failed, arrive, setTabs, setOffset, terminal }
  })
}

describe('floating command terminals', () => {
  const target = { workerId: 'worker', tabId: 'tab', title: 'Computer Setup' }
  const command = 'leapmux daemon worker computer enable --mode control'
  afterEach(() => vi.useRealTimers())

  it('opens the terminal in a floating window that keeps the page and its tile visible', async () => {
    const f = floatingFixture()
    f.arrive()
    f.commands.open(target, command)
    expect(f.openWindow).toHaveBeenCalledExactlyOnceWith('workspace', floatingTerminalGeometry(AREA))
    const input = f.openTerminal.mock.calls[0]![0]
    expect(input).toMatchObject({ workspaceId: 'workspace', workerId: 'worker', tileId: 'window-tile', request: { initialCommand: command } })
    // The terminal joins the window. It is not inserted beside the page.
    expect(input.afterTabId).toBeUndefined()
    expect(input.select).toBeUndefined()
    await Promise.resolve()
    await Promise.resolve()
    expect(f.closeEmptyWindow).not.toHaveBeenCalled()
    f.dispose()
  })

  it('keeps the tile of the page on a phone, which has no floating windows', () => {
    const f = floatingFixture({ area: undefined })
    f.commands.open(target, command)
    expect(f.openWindow).not.toHaveBeenCalled()
    expect(f.openTerminal.mock.calls[0]?.[0]).toMatchObject({ tileId: 'tile', afterTabId: 'tab' })
    f.dispose()
  })

  it('brings the same terminal to the front on a second click and starts nothing again', async () => {
    const f = floatingFixture()
    f.arrive()
    f.commands.open(target, command)
    await Promise.resolve()
    await Promise.resolve()
    // The user moved the terminal into a tile of the workspace.
    f.setTabs(all => all.map(tab => tab.id === 'term' ? { ...tab, tileId: 'moved' } : tab))
    f.commands.open(target, command)
    expect(f.openTerminal).toHaveBeenCalledOnce()
    expect(f.openWindow).toHaveBeenCalledOnce()
    expect(f.select).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'term', tileId: 'moved' }))
    expect(f.raise).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'term' }))
    expect(f.raise.mock.invocationCallOrder[0]!).toBeLessThan(f.select.mock.invocationCallOrder[0]!)
    f.dispose()
  })

  it.each([
    ['refuses the terminal', () => Promise.resolve(false)],
    ['fails', () => Promise.reject(new Error('the Worker is gone'))],
  ])('leaves no empty window behind when the Worker %s', async (_, result) => {
    const f = floatingFixture()
    f.openTerminal.mockImplementationOnce(result)
    f.commands.open(target, command)
    await vi.waitFor(() => expect(f.closeEmptyWindow).toHaveBeenCalledExactlyOnceWith('window-tile', 'workspace'))
    // A retry opens a new window.
    f.commands.open(target, command)
    expect(f.openWindow).toHaveBeenCalledTimes(2)
    f.dispose()
  })

  it('keeps Preferences open beside the workspace and closes it only where it covers the window', () => {
    const settings = { workerId: 'worker', title: 'Developer Tools' }
    const beside = floatingFixture({ beside: true })
    beside.commands.open(settings, 'leapmux setup')
    expect(beside.closePreferences).not.toHaveBeenCalled()
    expect(beside.openWindow).toHaveBeenCalledOnce()
    beside.dispose()
    const covering = floatingFixture({ beside: false })
    covering.commands.open(settings, 'leapmux setup')
    expect(covering.closePreferences).toHaveBeenCalledOnce()
    covering.dispose()
    const phone = floatingFixture({ area: undefined })
    phone.commands.open(settings, 'leapmux setup')
    expect(phone.closePreferences).toHaveBeenCalledOnce()
    phone.dispose()
  })

  it('checks the page once the command is quiet, at most once per interval, and when the terminal ends', async () => {
    vi.useFakeTimers()
    const f = floatingFixture()
    const onSettled = vi.fn()
    f.arrive()
    f.commands.open(target, command, { onSettled })
    await vi.advanceTimersByTimeAsync(0)
    // The output of the command keeps the check back.
    f.setOffset(10)
    await vi.advanceTimersByTimeAsync(COMMAND_QUIET_MS - 1)
    f.setOffset(20)
    await vi.advanceTimersByTimeAsync(COMMAND_QUIET_MS - 1)
    expect(onSettled).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1)
    expect(onSettled).toHaveBeenCalledOnce()
    // The next pause comes soon after, so its check waits for the interval.
    f.setOffset(30)
    await vi.advanceTimersByTimeAsync(COMMAND_QUIET_MS)
    expect(onSettled).toHaveBeenCalledOnce()
    await vi.advanceTimersByTimeAsync(COMMAND_CHECK_INTERVAL_MS)
    expect(onSettled).toHaveBeenCalledTimes(2)
    // Without new output there is no further check.
    await vi.advanceTimersByTimeAsync(COMMAND_CHECK_INTERVAL_MS * 3)
    expect(onSettled).toHaveBeenCalledTimes(2)
    // The end of the terminal checks at once.
    f.setTabs(all => all.map(tab => tab.id === 'term' ? f.terminal(TerminalStatus.EXITED) : tab))
    expect(onSettled).toHaveBeenCalledTimes(3)
    f.setOffset(40)
    await vi.advanceTimersByTimeAsync(COMMAND_CHECK_INTERVAL_MS)
    expect(onSettled).toHaveBeenCalledTimes(3)
    f.dispose()
  })

  it('checks when the terminal closes, tells a page that appears again, and forgets a page that left', async () => {
    vi.useFakeTimers()
    const f = floatingFixture()
    const first = vi.fn()
    const second = vi.fn()
    f.arrive()
    f.commands.open(target, command, { onSettled: first })
    await vi.advanceTimersByTimeAsync(0)
    expect(f.commands.follow(target, command, second)).toBe(true)
    expect(f.commands.follow(target, 'another command', second)).toBe(false)
    f.commands.forget(first)
    f.setTabs(all => all.filter(tab => tab.id !== 'term'))
    expect(first).not.toHaveBeenCalled()
    expect(second).toHaveBeenCalledOnce()
    f.dispose()
  })
})

describe('floatingTerminalGeometry', () => {
  it('fills the lower right corner with about 80 columns', () => {
    const geometry = floatingTerminalGeometry(AREA)
    expect(geometry.x + geometry.width).toBeCloseTo((AREA.width - 16) / AREA.width)
    expect(geometry.y + geometry.height).toBeCloseTo((AREA.height - 16) / AREA.height)
    expect(geometry.width * AREA.width).toBe(760)
    expect(geometry.height * AREA.height).toBe(500)
  })

  it('moves beside the problem and the command when the corner covers them', () => {
    const avoid = { left: 300, top: 300, width: 600, height: 400 }
    const geometry = floatingTerminalGeometry(AREA, avoid)
    const left = geometry.x * AREA.width
    expect(left).toBeGreaterThanOrEqual(avoid.left + avoid.width)
    expect((geometry.x + geometry.width) * AREA.width).toBeCloseTo(AREA.width - 16)
  })

  it('uses the space below the command when neither side is wide enough', () => {
    const avoid = { left: 200, top: 40, width: 1200, height: 500 }
    const geometry = floatingTerminalGeometry(AREA, avoid)
    expect(geometry.y * AREA.height).toBeGreaterThanOrEqual(avoid.top + avoid.height)
  })

  it('falls back to the corner in a workspace too small to avoid the command', () => {
    const small = { left: 100, top: 50, width: 700, height: 500 }
    const geometry = floatingTerminalGeometry(small, { left: 150, top: 100, width: 600, height: 400 })
    expect(geometry.width).toBeCloseTo((700 - 32) / 700)
    expect(geometry.x).toBeCloseTo(16 / 700)
    expect(geometry.y + geometry.height).toBeCloseTo((500 - 16) / 500)
  })

  it('shrinks below a centered launcher command on a 1280x720 viewport rather than covering it', () => {
    const viewport = { left: 0, top: 0, width: 1280, height: 720 }
    const avoid = { left: 280, top: 380, width: 710, height: 110 }
    const geometry = floatingTerminalGeometry(viewport, avoid)
    const top = geometry.y * viewport.height
    const height = geometry.height * viewport.height
    expect(top).toBeGreaterThanOrEqual(avoid.top + avoid.height)
    expect(height).toBeGreaterThanOrEqual(180)
  })

  it('places the window above the command when neither side nor below has useful space', () => {
    const viewport = { left: 0, top: 0, width: 1280, height: 720 }
    const avoid = { left: 280, top: 480, width: 710, height: 140 }
    const geometry = floatingTerminalGeometry(viewport, avoid)
    const bottom = (geometry.y + geometry.height) * viewport.height
    expect(bottom).toBeLessThanOrEqual(avoid.top)
    expect(geometry.height * viewport.height).toBeGreaterThanOrEqual(180)
  })
})
