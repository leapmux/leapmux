import type { SetupMachine } from '~/api/devtools'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { CommandTerminalContext } from '~/context/CommandTerminalContext'
import {
  SetupCapability,
  SetupCapabilityState,
  SetupNoteKind,
  SetupNoteSeverity,
  SetupShell,
  SetupSkillDiffSchema,
} from '~/generated/proto/leapmux/v1/setup_pb'
import { deferred } from '~/test-support/async'
import { setupHost } from '~/test-support/devtools'
import { MachineDetailPanel } from './MachineDetailPanel'

describe('MachineDetailPanel', () => {
  it.each(['worker', 'different'])('runs setup only for a verified destination (%s)', (reported) => {
    const open = vi.fn()
    const refresh = vi.fn()
    render(() => (
      <CommandTerminalContext.Provider value={{ canOpen: () => true, open }}>
        <MachineDetailPanel
          machine={{
            workerId: 'worker',
            route: 'worker',
            label: 'Worker',
            loading: false,
            online: true,
            os: 'linux',
            status: setupHost('dest', { workerId: reported }),
          }}
          isNoteResolving={() => false}
          onRefresh={refresh}
          onResolveNotes={vi.fn()}
          onLoadDiff={vi.fn()}
          onClose={vi.fn()}
        />
      </CommandTerminalContext.Provider>
    ))
    const button = screen.queryByRole('button', { name: 'Run in Terminal' })
    if (reported === 'worker') {
      expect(screen.getByText('leapmux setup')).toBeVisible()
      fireEvent.click(button!)
      expect(open).toHaveBeenCalledWith({ workerId: 'worker', title: 'Developer Tools' }, 'leapmux setup', expect.objectContaining({ onSettled: expect.any(Function) }))
      // Preferences stays beside a floating terminal, so the terminal tells the panel to check.
      open.mock.calls[0]![2].onSettled()
      expect(refresh).toHaveBeenCalledOnce()
    }
    else {
      expect(button).toBeNull()
    }
  })

  it('shows leapmux setup with Run in Terminal for the Desktop Solo row via its local Worker alias, and Copy only when no local Worker exists', () => {
    const open = vi.fn()
    const refresh = vi.fn()
    render(() => (
      <CommandTerminalContext.Provider value={{ canOpen: () => true, open }}>
        <MachineDetailPanel
          machine={{
            route: 'desktop',
            label: 'This computer',
            localWorkerAliasIds: ['solo-worker'],
            loading: false,
            online: true,
            os: 'windows',
            status: setupHost('dest', { workerId: '' }),
          }}
          isNoteResolving={() => false}
          onRefresh={refresh}
          onResolveNotes={vi.fn()}
          onLoadDiff={vi.fn()}
          onClose={vi.fn()}
        />
      </CommandTerminalContext.Provider>
    ))
    expect(screen.getByText('leapmux setup')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Run in Terminal' }))
    expect(open).toHaveBeenCalledWith(
      { workerId: 'solo-worker', title: 'Developer Tools' },
      'leapmux setup',
      expect.objectContaining({ onSettled: expect.any(Function) }),
    )
    open.mock.calls[0]![2].onSettled()
    expect(refresh).toHaveBeenCalledOnce()

    cleanup()
    render(() => (
      <CommandTerminalContext.Provider value={{ canOpen: () => true, open }}>
        <MachineDetailPanel
          machine={{
            route: 'desktop',
            label: 'This computer',
            localWorkerAliasIds: [],
            loading: false,
            online: true,
            os: 'windows',
            status: setupHost('dest', { workerId: '' }),
          }}
          isNoteResolving={() => false}
          onRefresh={vi.fn()}
          onResolveNotes={vi.fn()}
          onLoadDiff={vi.fn()}
          onClose={vi.fn()}
        />
      </CommandTerminalContext.Provider>
    ))
    expect(screen.getByText('leapmux setup')).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Run in Terminal' })).toBeNull()
  })

  afterEach(cleanup)

  it('renders cli_bin_dir, shells with expandable include line, and inline note actions including diff and ConfirmButton', async () => {
    const onResolveNote = vi.fn()
    const onLoadDiff = vi.fn().mockResolvedValue([
      create(SetupSkillDiffSchema, {
        target: 'agents',
        name: 'leapmux',
        path: '/home/dev/.agents/skills/leapmux/SKILL.md',
        state: 'modified',
        files: [
          {
            relativeFile: 'SKILL.md',
            unifiedDiff: '--- a/SKILL.md\n+++ b/SKILL.md\n@@ -1 +1 @@\n-old\n+new\n',
            truncated: true,
          },
        ],
      }),
    ])

    const machine: SetupMachine = {
      route: 'desktop',
      label: 'This computer · dev@mbp',
      os: 'darwin',
      online: true,
      loading: false,
      status: setupHost('dest-local', {
        terminal: {
          capability: SetupCapability.TERMINAL,
          state: SetupCapabilityState.ON,
          cliBinDir: '/Users/dev/.local/bin',
          shells: [
            {
              shell: SetupShell.ZSH,
              label: 'zsh',
              profilePath: '/Users/dev/.zshrc',
              includeLine: `[ -f '/Users/dev/.local/share/leapmux/shell/init.zsh' ] && . '/Users/dev/.local/share/leapmux/shell/init.zsh'`,
              configured: true,
              lineManaged: true,
            },
          ],
          notes: [
            {
              id: 'shell:zsh:1',
              capability: SetupCapability.TERMINAL,
              severity: SetupNoteSeverity.WARNING,
              kind: SetupNoteKind.LINE_REMOVED,
              title: 'Shell line removed',
              message: 'You removed the LeapMux line from ~/.zshrc.',
              path: '/Users/dev/.zshrc',
              canResolve: true,
            },
            {
              id: 'shell:nu:1',
              capability: SetupCapability.TERMINAL,
              severity: SetupNoteSeverity.WARNING,
              kind: SetupNoteKind.PROFILE_MANUAL,
              title: 'Read-only config.nu',
              message: 'Add this line manually:',
              manualLine: `source '/Users/dev/.local/share/leapmux/shell/init.nu'`,
              canResolve: false,
            },
            {
              id: 'cli:leapmux',
              capability: SetupCapability.TERMINAL,
              severity: SetupNoteSeverity.WARNING,
              kind: SetupNoteKind.CONFLICT_CLI,
              title: 'Existing leapmux file',
              message: 'Another file exists at ~/.local/bin/leapmux.',
              path: '/Users/dev/.local/bin/leapmux',
              canResolve: true,
            },
          ],
        },
        agents: {
          capability: SetupCapability.AGENTS,
          state: SetupCapabilityState.ON,
          totalSkills: 7,
          skillTargets: ['agents'],
          notes: [
            {
              id: 'skill:agents:leapmux',
              capability: SetupCapability.AGENTS,
              severity: SetupNoteSeverity.WARNING,
              kind: SetupNoteKind.SKILL_EDITED,
              title: 'Locally edited skill',
              message: 'leapmux has local edits.',
              skillName: 'leapmux',
              skillTarget: 'agents',
              canDiff: true,
              path: '/home/dev/.agents/skills/leapmux/SKILL.md',
              canResolve: true,
            },
          ],
        },
      }),
    }

    render(() => (
      <MachineDetailPanel
        machine={machine}
        isNoteResolving={() => false}
        onRefresh={vi.fn()}
        onResolveNotes={onResolveNote}
        onLoadDiff={onLoadDiff}
        onClose={vi.fn()}
      />
    ))

    expect(screen.getByText('/Users/dev/.local/bin')).toBeInTheDocument()
    expect(screen.getAllByText('/Users/dev/.zshrc').length).toBeGreaterThanOrEqual(1)
    expect(screen.getByText(`source '/Users/dev/.local/share/leapmux/shell/init.nu'`)).toBeInTheDocument()

    // Toggle [ Show startup line ] to reveal include line.
    fireEvent.click(screen.getByRole('button', { name: 'Show Startup Line' }))
    expect(screen.getByText(/init\.zsh/)).toBeInTheDocument()

    // Click [ Add it back ] on LINE_REMOVED note.
    fireEvent.click(screen.getByRole('button', { name: 'Add It Back' }))
    expect(onResolveNote).toHaveBeenCalledWith([
      expect.objectContaining({ id: 'shell:zsh:1' }),
    ], expect.any(HTMLButtonElement))

    // Click [ View diff ] on SKILL_EDITED note -> loads and renders SetupDiffView inline with file header.
    fireEvent.click(screen.getByRole('button', { name: 'View Diff' }))
    const diffRegion = await screen.findByRole('region', { name: 'File diff for SKILL.md' })
    expect(diffRegion).toHaveTextContent('SKILL.md')
    expect(screen.getByText('This comparison was truncated.')).toBeInTheDocument()
    expect(diffRegion).toHaveTextContent('old')
    expect(diffRegion).toHaveTextContent('new')
    expect(onLoadDiff).toHaveBeenCalledOnce()

    // ConfirmButton requires two clicks for Reset to bundled.
    const restoreBtn = screen.getByRole('button', { name: 'Reset to Bundled' })
    fireEvent.click(restoreBtn)
    expect(onResolveNote).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByRole('button', { name: 'Confirm Reset (Saves Backup)' }))
    expect(onResolveNote).toHaveBeenCalledWith([
      expect.objectContaining({ id: 'skill:agents:leapmux' }),
    ], expect.any(HTMLButtonElement))

    // ConfirmButton for CLI conflict.
    fireEvent.click(screen.getByRole('button', { name: 'Replace with Bundled' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm Replace (Saves Backup)' }))
    expect(onResolveNote).toHaveBeenCalledWith([
      expect.objectContaining({ id: 'cli:leapmux' }),
    ], expect.any(HTMLButtonElement))
  })

  it('shows inline error when diffSkills fails and omits Reset to bundled when canResolve is false', async () => {
    const onLoadDiff = vi.fn().mockRejectedValue(new Error('diff RPC timed out'))
    const machine: SetupMachine = {
      route: 'desktop',
      label: 'This computer',
      os: 'linux',
      online: true,
      loading: false,
      status: setupHost('dest-local', {
        agents: {
          capability: SetupCapability.AGENTS,
          state: SetupCapabilityState.OFF,
          totalSkills: 7,
          skillTargets: ['agents'],
          notes: [
            {
              id: 'skill:agents:leapmux',
              capability: SetupCapability.AGENTS,
              severity: SetupNoteSeverity.WARNING,
              kind: SetupNoteKind.SKILL_EDITED,
              title: 'Kept edited skill',
              message: 'Kept locally edited skill when turning off.',
              skillName: 'leapmux',
              skillTarget: 'agents',
              canDiff: true,
              path: '/home/dev/.agents/skills/leapmux/SKILL.md',
              canResolve: false,
            },
          ],
        },
      }),
    }

    render(() => (
      <MachineDetailPanel
        machine={machine}
        isNoteResolving={() => false}
        onRefresh={vi.fn()}
        onResolveNotes={vi.fn()}
        onLoadDiff={onLoadDiff}
        onClose={vi.fn()}
      />
    ))

    expect(screen.queryByRole('button', { name: 'Reset to Bundled' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'View Diff' }))
    await waitFor(() => expect(screen.getByText('diff RPC timed out')).toBeInTheDocument())
  })

  it('renders informational EXTERNAL_CLI notes without action buttons and invokes onClose', () => {
    const onClose = vi.fn()
    const machine: SetupMachine = {
      route: 'desktop',
      label: 'This computer',
      os: 'darwin',
      online: true,
      loading: false,
      status: setupHost('dest-local', {
        terminal: {
          capability: SetupCapability.TERMINAL,
          state: SetupCapabilityState.ON,
          notes: [
            {
              id: 'cli:external:leapmux',
              capability: SetupCapability.TERMINAL,
              severity: SetupNoteSeverity.INFO,
              kind: SetupNoteKind.EXTERNAL_CLI,
              title: 'Using existing leapmux',
              message: 'Found leapmux at /opt/homebrew/bin/leapmux, so LeapMux left it in place.',
              path: '/opt/homebrew/bin/leapmux',
              canResolve: false,
            },
          ],
        },
      }),
    }

    render(() => (
      <MachineDetailPanel
        machine={machine}
        isNoteResolving={() => false}
        onRefresh={vi.fn()}
        onResolveNotes={vi.fn()}
        onLoadDiff={vi.fn()}
        onClose={onClose}
      />
    ))

    expect(screen.getByText('Using existing leapmux')).toBeInTheDocument()
    expect(screen.getByText('/opt/homebrew/bin/leapmux')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Replace/ })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Restore/ })).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('reports a missing diff and aborts an outstanding retry on unmount', async () => {
    const aborted = vi.fn()
    const onLoadDiff = vi.fn().mockResolvedValueOnce([]).mockImplementationOnce((_note, signal: AbortSignal) => new Promise((_resolve, reject) => {
      signal.addEventListener('abort', () => {
        aborted()
        reject(signal.reason)
      }, { once: true })
    }))
    const note = {
      id: 'skill:agents:leapmux',
      capability: SetupCapability.AGENTS,
      severity: SetupNoteSeverity.WARNING,
      kind: SetupNoteKind.SKILL_EDITED,
      title: 'Edited skill',
      message: 'Local edits exist.',
      skillName: 'leapmux',
      skillTarget: 'agents',
      canDiff: true,
      path: '/home/dev/.agents/skills/leapmux/SKILL.md',
      canResolve: true,
    }
    const machine: SetupMachine = {
      route: 'desktop',
      label: 'This computer',
      os: 'darwin',
      online: true,
      loading: false,
      status: setupHost('dest-local', {
        terminal: {
          capability: SetupCapability.TERMINAL,
          state: SetupCapabilityState.ON,
          unavailableReason: 'No persistent CLI binary in this session.',
          notes: [],
        },
        agents: {
          capability: SetupCapability.AGENTS,
          state: SetupCapabilityState.ON,
          notes: [
            note,
            { ...note, id: 'missing-target', skillTarget: '' },
            { ...note, id: 'missing-name', skillName: '' },
          ],
        },
      }),
    }

    const { unmount } = render(() => (
      <MachineDetailPanel
        machine={machine}
        isNoteResolving={() => false}
        onRefresh={vi.fn()}
        onResolveNotes={vi.fn()}
        onLoadDiff={onLoadDiff}
        onClose={vi.fn()}
      />
    ))

    expect(screen.getByText('No persistent CLI binary in this session.')).toBeInTheDocument()
    for (const id of ['missing-target', 'missing-name']) {
      expect(within(screen.getByTestId(`setup-note-${id}`)).queryByRole('button', { name: 'View Diff' })).not.toBeInTheDocument()
    }
    expect(onLoadDiff).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'View Diff' }))
    await screen.findByText(/Refresh to check again/)
    fireEvent.click(screen.getByRole('button', { name: 'View Diff' }))
    expect(onLoadDiff).toHaveBeenCalledTimes(2)
    expect(aborted).not.toHaveBeenCalled()
    unmount()
    expect(aborted).toHaveBeenCalledOnce()
  })

  it('presents unavailable reasons quietly when an open panel receives an unavailable result', () => {
    const original = setupHost('studio')
    const unavailable = setupHost('studio', {
      terminal: { state: SetupCapabilityState.UNAVAILABLE, unavailableReason: 'Couldn’t read settings. Refresh to check again.' },
      agents: { state: SetupCapabilityState.UNAVAILABLE, unavailableReason: 'Couldn’t read settings. Refresh to check again.' },
    })
    const [status, setStatus] = createSignal(original)
    render(() => (
      <MachineDetailPanel
        machine={{
          route: 'desktop',
          label: 'Studio',
          online: true,
          loading: false,
          os: 'linux',
          status: status(),
        }}
        isNoteResolving={() => false}
        onRefresh={vi.fn()}
        onResolveNotes={vi.fn()}
        onLoadDiff={vi.fn()}
        onClose={vi.fn()}
      />
    ))

    const panel = screen.getByRole('region', { name: 'Details for Studio' })
    setStatus(unavailable)
    expect(screen.getByRole('region', { name: 'Details for Studio' })).toBe(panel)
    expect(within(panel).getByText('Terminal unavailable:')).toBeInTheDocument()
    expect(within(panel).getByText('Coding agents unavailable:')).toBeInTheDocument()
    expect(within(panel).getAllByText(unavailable.terminal!.unavailableReason)).toHaveLength(2)
    expect(within(panel).queryAllByRole('alert')).toHaveLength(0)
  })

  it.each([
    { canDiff: false },
    { skillName: '' },
    { skillTarget: '' },
    { path: '' },
    { skillTarget: 'other' },
  ])('cancels a pending diff when the same note changes its diff fields (%o)', async (changes) => {
    const note = {
      id: 'skill:agents:leapmux',
      path: '/home/dev/.agents/skills/leapmux/SKILL.md',
      skillName: 'leapmux',
      skillTarget: 'agents',
      severity: SetupNoteSeverity.WARNING,
      kind: SetupNoteKind.SKILL_EDITED,
      canResolve: true,
      canDiff: true,
    }
    const hostWithNote = (current: typeof note) => setupHost('studio', {
      agents: {
        state: SetupCapabilityState.ON,
        notes: [current],
      },
    })
    const [status, setStatus] = createSignal(hostWithNote(note))
    const pending = deferred<ReturnType<typeof create<typeof SetupSkillDiffSchema>>[]>()
    const onLoadDiff = vi.fn((_note, _signal: AbortSignal) => pending.promise)
    render(() => (
      <MachineDetailPanel
        machine={{
          route: 'desktop',
          label: 'Studio',
          os: 'linux',
          online: true,
          loading: false,
          status: status(),
        }}
        isNoteResolving={() => false}
        onRefresh={vi.fn()}
        onResolveNotes={vi.fn()}
        onLoadDiff={onLoadDiff}
        onClose={vi.fn()}
      />
    ))

    fireEvent.click(screen.getByRole('button', { name: 'View Diff' }))
    const signal = onLoadDiff.mock.calls[0]?.[1]
    expect(signal?.aborted).toBe(false)
    setStatus(hostWithNote({
      ...note,
      ...changes,
    }))
    pending.resolve([
      create(SetupSkillDiffSchema, {
        target: note.skillTarget,
        name: note.skillName,
        path: note.path,
        state: 'modified',
        files: [
          { relativeFile: 'SKILL.md', unifiedDiff: '--- a/SKILL.md\n+++ b/SKILL.md\n@@ -1 +1 @@\n-old\n+new\n' },
        ],
      }),
    ])
    await pending.promise
    expect(screen.queryByRole('region', { name: 'File diff for SKILL.md' })).not.toBeInTheDocument()
    expect(signal?.aborted).toBe(true)

    setStatus(hostWithNote(note))
    expect(screen.getByRole('button', { name: 'View Diff' })).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByRole('region', { name: 'File diff for SKILL.md' })).not.toBeInTheDocument()
  })

  it('keeps focus on a second note after an independent repair updates the same panel', async () => {
    const note = (id: string, title = id) => ({
      id,
      title,
      severity: SetupNoteSeverity.WARNING,
      kind: SetupNoteKind.CLI_MISSING,
      canResolve: true,
    })
    const hostWithNotes = (current: ReturnType<typeof note>[]) => setupHost('studio', {
      terminal: { state: SetupCapabilityState.ON, notes: current },
    })
    const [status, setStatus] = createSignal(hostWithNotes([
      note('first'),
      note('second'),
    ]))
    const pending = deferred<ReturnType<typeof note>[]>()
    const onResolveNotes = vi.fn().mockImplementationOnce(async () => setStatus(hostWithNotes(await pending.promise)))
    render(() => (
      <MachineDetailPanel
        machine={{
          route: 'desktop',
          label: 'Studio',
          os: 'linux',
          online: true,
          loading: false,
          status: status(),
        }}
        isNoteResolving={() => false}
        onRefresh={vi.fn()}
        onResolveNotes={onResolveNotes}
        onLoadDiff={vi.fn()}
        onClose={vi.fn()}
      />
    ))

    const first = within(screen.getByTestId('setup-note-first')).getByRole('button', { name: 'Fix' })
    const second = within(screen.getByTestId('setup-note-second')).getByRole('button', { name: 'Fix' })
    first.focus()
    fireEvent.click(first)
    expect(onResolveNotes).toHaveBeenCalledWith([
      expect.objectContaining({ id: 'first' }),
    ], first)
    second.focus()
    expect(second).toHaveFocus()

    pending.resolve([
      note('second', 'Still missing after repair'),
    ])
    await screen.findByText('Still missing after repair')
    expect(first).not.toBeInTheDocument()
    expect(second).toHaveFocus()
    fireEvent.click(second)
    expect(onResolveNotes).toHaveBeenLastCalledWith([
      expect.objectContaining({ id: 'second', title: 'Still missing after repair' }),
    ], second)
  })

  it('verifies the exact unmanaged copy before explaining an empty diff', async () => {
    const path = 'C:\\Users\\dev\\skills\\leapmux\\SKILL.md'
    const note = {
      id: 'a',
      path,
      skillTarget: 'agents',
      skillName: 'leapmux',
      severity: SetupNoteSeverity.WARNING,
      kind: SetupNoteKind.SKILL_UNMANAGED,
      canResolve: true,
      canDiff: true,
    }
    const machine = {
      route: 'desktop',
      label: 'Studio',
      loading: false,
      online: true,
      os: 'windows',
      status: setupHost('here', {
        home: 'C:\\Users\\dev',
        agents: {
          state: SetupCapabilityState.ON,
          notes: [note],
        },
      }),
    }
    const entry = {
      name: 'leapmux',
      target: 'agents',
      state: 'unmanaged',
      path,
    }
    const onLoadDiff = vi.fn().mockResolvedValueOnce([
      create(SetupSkillDiffSchema, { ...entry, path: 'elsewhere' }),
    ]).mockResolvedValueOnce([
      create(SetupSkillDiffSchema, entry),
    ])
    const resolve = vi.fn()
    render(() => <MachineDetailPanel machine={machine} isNoteResolving={() => false} onRefresh={vi.fn()} onResolveNotes={resolve} onLoadDiff={onLoadDiff} onClose={vi.fn()} />)
    expect(screen.getByText('~\\skills\\leapmux\\SKILL.md')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'View Diff' }))
    await screen.findByText(/Refresh to check again/)
    fireEvent.click(screen.getByRole('button', { name: 'View Diff' }))
    await screen.findByText(/File contents match/)
    fireEvent.click(screen.getByRole('button', { name: 'Replace All Skills (1)' }))
    expect(resolve).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: /Confirm Fix/ }))
    expect(resolve).toHaveBeenCalledOnce()
  })

  it('explains an empty modified skill diff instead of reporting that the copy changed', async () => {
    const path = '/home/dev/.agents/skills/leapmux/SKILL.md'
    const machine: SetupMachine = {
      route: 'desktop',
      label: 'Studio',
      loading: false,
      online: true,
      os: 'linux',
      status: setupHost('here', {
        agents: {
          state: SetupCapabilityState.ON,
          notes: [
            {
              id: 'skill:agents:leapmux',
              path,
              skillTarget: 'agents',
              skillName: 'leapmux',
              severity: SetupNoteSeverity.WARNING,
              kind: SetupNoteKind.SKILL_EDITED,
              canResolve: true,
              canDiff: true,
            },
          ],
        },
      }),
    }
    const onLoadDiff = vi.fn().mockResolvedValueOnce([
      create(SetupSkillDiffSchema, {
        name: 'leapmux',
        target: 'agents',
        state: 'modified',
        path,
        files: [],
      }),
    ])
    render(() => <MachineDetailPanel machine={machine} isNoteResolving={() => false} onRefresh={vi.fn()} onResolveNotes={vi.fn()} onLoadDiff={onLoadDiff} onClose={vi.fn()} />)
    fireEvent.click(screen.getByRole('button', { name: 'View Diff' }))
    await screen.findByText(/File contents match the bundled skill/)
    expect(screen.queryByText(/Refresh to check again/)).not.toBeInTheDocument()
  })

  it('uses a whitespace-free id and aria-controls when shell profilePath contains spaces', () => {
    const machine: SetupMachine = {
      route: 'desktop',
      label: 'Studio',
      loading: false,
      online: true,
      os: 'windows',
      status: setupHost('here', {
        terminal: {
          state: SetupCapabilityState.ON,
          shells: [
            {
              shell: SetupShell.POWERSHELL,
              label: 'PowerShell',
              profilePath: 'C:\\Users\\Jane Doe\\Documents\\PowerShell\\profile.ps1',
              includeLine: '. "C:\\Users\\Jane Doe\\AppData\\Local\\LeapMux\\shell\\init.ps1"',
              configured: true,
              lineManaged: true,
            },
          ],
        },
      }),
    }
    render(() => <MachineDetailPanel machine={machine} isNoteResolving={() => false} onRefresh={vi.fn()} onResolveNotes={vi.fn()} onLoadDiff={vi.fn()} onClose={vi.fn()} />)
    const button = screen.getByRole('button', { name: 'Show Startup Line' })
    const controlsId = button.getAttribute('aria-controls')
    expect(controlsId).toBeTruthy()
    expect(controlsId).not.toMatch(/\s/)
    fireEvent.click(button)
    expect(document.getElementById(controlsId!)).toBeInTheDocument()
  })
})
