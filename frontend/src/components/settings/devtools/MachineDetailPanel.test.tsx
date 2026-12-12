import type { SetupMachine } from '~/api/devtools'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  SetupCapability,
  SetupCapabilityState,
  SetupNoteKind,
  SetupNoteSeverity,
  SetupShell,
  SetupSkillDiffSchema,
} from '~/generated/proto/leapmux/v1/setup_pb'
import { setupHost } from '~/test-support/devtools'
import { MachineDetailPanel } from './MachineDetailPanel'

describe('MachineDetailPanel', () => {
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
          installedSkills: 6,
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
    fireEvent.click(screen.getByRole('button', { name: 'Show startup line' }))
    expect(screen.getByText(/init\.zsh/)).toBeInTheDocument()

    // Click [ Add it back ] on LINE_REMOVED note.
    fireEvent.click(screen.getByRole('button', { name: 'Add it back' }))
    expect(onResolveNote).toHaveBeenCalledWith([
      expect.objectContaining({ id: 'shell:zsh:1' }),
    ])

    // Click [ View diff ] on SKILL_EDITED note -> loads and renders SetupDiffView inline with file header.
    fireEvent.click(screen.getByRole('button', { name: 'View diff' }))
    const diffRegion = await screen.findByRole('region', { name: 'File diff for SKILL.md' })
    expect(diffRegion).toHaveTextContent('SKILL.md')
    expect(screen.getByText('This comparison was truncated.')).toBeInTheDocument()
    expect(diffRegion).toHaveTextContent('old')
    expect(diffRegion).toHaveTextContent('new')
    expect(onLoadDiff).toHaveBeenCalledOnce()

    // ConfirmButton requires two clicks for Reset to bundled.
    const restoreBtn = screen.getByRole('button', { name: 'Reset to bundled' })
    fireEvent.click(restoreBtn)
    expect(onResolveNote).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByRole('button', { name: 'Confirm reset (saves backup)' }))
    expect(onResolveNote).toHaveBeenCalledWith([
      expect.objectContaining({ id: 'skill:agents:leapmux' }),
    ])

    // ConfirmButton for CLI conflict.
    fireEvent.click(screen.getByRole('button', { name: 'Replace with bundled' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm replace (saves backup)' }))
    expect(onResolveNote).toHaveBeenCalledWith([
      expect.objectContaining({ id: 'cli:leapmux' }),
    ])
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
          installedSkills: 0,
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

    expect(screen.queryByRole('button', { name: 'Reset to bundled' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'View diff' }))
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

  it('aborts in-flight diff on unmount, renders empty-diff message, and shows unavailableReason when state is ON', async () => {
    let capturedSignal: AbortSignal | undefined
    const onLoadDiff = vi.fn().mockImplementation((_note, signal: AbortSignal) => {
      capturedSignal = signal
      return Promise.resolve([])
    })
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
            {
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
            },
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
    fireEvent.click(screen.getByRole('button', { name: 'View diff' }))
    await screen.findByText(/Refresh to check again/)
    expect(capturedSignal).toBeInstanceOf(AbortSignal)
    expect(capturedSignal?.aborted).toBe(false)
    fireEvent.click(screen.getByRole('button', { name: 'View diff' }))
    unmount()
    expect(capturedSignal?.aborted).toBe(true)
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
    fireEvent.click(screen.getByRole('button', { name: 'View diff' }))
    await screen.findByText(/Refresh to check again/)
    fireEvent.click(screen.getByRole('button', { name: 'View diff' }))
    await screen.findByText(/File contents match/)
    fireEvent.click(screen.getByRole('button', { name: 'Replace all skills (1)' }))
    expect(resolve).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: /Confirm fix/ }))
    expect(resolve).toHaveBeenCalledOnce()
  })
})
