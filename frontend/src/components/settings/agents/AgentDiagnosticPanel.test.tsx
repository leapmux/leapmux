import type { AgentCheckEntry } from '~/lib/agentReadiness'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { CommandTerminalContext } from '~/context/CommandTerminalContext'
import {
  AgentEnvironmentVariableSchema,
  AgentExecutableSchema,
  AgentLaunchEnvironmentSchema,
  AgentProvider,
  AgentProviderDiagnosticSchema,
  AgentProviderReadiness,
  AgentSignInState,
  AvailableAgentProviderSchema,
  AvailableOptionGroupSchema,
  AvailableOptionSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { AgentDiagnosticPanel } from './AgentDiagnosticPanel'
import * as styles from './Agents.css'

const clipboardMocks = vi.hoisted(() => ({
  copyTextToClipboard: vi.fn(),
}))

vi.mock('~/lib/clipboard', () => ({
  copyTextToClipboard: (...args: unknown[]) => clipboardMocks.copyTextToClipboard(...args),
}))

describe('AgentDiagnosticPanel', () => {
  beforeEach(() => {
    clipboardMocks.copyTextToClipboard.mockReset()
    clipboardMocks.copyTextToClipboard.mockResolvedValue(true)
  })

  afterEach(() => {
    cleanup()
  })

  it('renders every readiness badge and places plain NOT_FOUND agents in Not installed', () => {
    const diagnostics = new Map<AgentProvider, AgentCheckEntry>([
      [AgentProvider.CLAUDE_CODE, {
        status: 'done',
        diagnostic: create(AgentProviderDiagnosticSchema, {
          provider: AgentProvider.CLAUDE_CODE,
          readiness: AgentProviderReadiness.READY,
          version: '2.1.357',
        }),
      }],
      [AgentProvider.CODEX, {
        status: 'done',
        diagnostic: create(AgentProviderDiagnosticSchema, {
          provider: AgentProvider.CODEX,
          readiness: AgentProviderReadiness.SIGNED_OUT,
          commands: ['codex'],
          hint: 'Open a terminal, run `codex`, and sign in.',
        }),
      }],
      [AgentProvider.PI, {
        status: 'done',
        diagnostic: create(AgentProviderDiagnosticSchema, {
          provider: AgentProvider.PI,
          readiness: AgentProviderReadiness.NEEDS_APPROVAL,
          hint: 'Run `pi` once in a terminal.',
        }),
      }],
      [AgentProvider.OPENCODE, {
        status: 'done',
        diagnostic: create(AgentProviderDiagnosticSchema, {
          provider: AgentProvider.OPENCODE,
          readiness: AgentProviderReadiness.TIMED_OUT,
          error: 'startup deadline exceeded',
        }),
      }],
      [AgentProvider.HERMES, {
        status: 'done',
        diagnostic: create(AgentProviderDiagnosticSchema, {
          provider: AgentProvider.HERMES,
          readiness: AgentProviderReadiness.START_FAILED,
          error: 'missing dependency',
          hint: 'Open a terminal on this Worker, and run `hermes` to see the full error.',
        }),
      }],
      [AgentProvider.ZCODE, {
        status: 'done',
        diagnostic: create(AgentProviderDiagnosticSchema, {
          provider: AgentProvider.ZCODE,
          readiness: AgentProviderReadiness.UNDETERMINED,
        }),
      }],
      [AgentProvider.MUSE_CODE, {
        status: 'done',
        diagnostic: create(AgentProviderDiagnosticSchema, {
          provider: AgentProvider.MUSE_CODE,
          readiness: AgentProviderReadiness.NOT_FOUND,
          executables: [create(AgentExecutableSchema, { path: '/usr/local/bin/muse', selected: false })],
        }),
      }],
      [AgentProvider.DEVIN, {
        status: 'error',
        error: 'channel closed',
      }],
      [AgentProvider.GROK_BUILD, {
        status: 'done',
        diagnostic: create(AgentProviderDiagnosticSchema, {
          provider: AgentProvider.GROK_BUILD,
          readiness: AgentProviderReadiness.NOT_FOUND,
        }),
      }],
      [AgentProvider.QODER, {
        status: 'checking',
      }],
    ])

    const checkAgent = vi.fn()
    const open = vi.fn()
    render(() => (
      <CommandTerminalContext.Provider value={{ canOpen: () => true, open }}>
        <AgentDiagnosticPanel
          workerId="worker"
          workerName="build-box"
          workerVersion="0.9.1"
          workerOs="linux"
          environment={create(AgentLaunchEnvironmentSchema, {
            shell: '/usr/bin/zsh',
            loginShell: true,
            path: ['~/.local/bin', '/usr/bin'],
          })}
          diagnostics={diagnostics}
          checking={false}
          onCheckWorker={() => {}}
          onCheckAgent={checkAgent}
        />
      </CommandTerminalContext.Provider>
    ))

    expect(screen.getByText('Ready')).toBeTruthy()
    expect(screen.getByText('Signed out')).toBeTruthy()
    expect(screen.getByText('Needs approval')).toBeTruthy()
    expect(screen.getByText('Timed out')).toBeTruthy()
    expect(screen.getByText('Cannot start')).toBeTruthy()
    const zcodeRow = screen.getByTestId(`agent-diagnostic-row-${AgentProvider.ZCODE}`)
    expect(within(zcodeRow).getByText('Unknown', { selector: 'span.badge' })).toBeTruthy()
    expect(screen.getByText('Not found')).toBeTruthy()
    expect(screen.getByText('Check failed')).toBeTruthy()

    // While checking, row shows only name and "Checking…".
    const qoderRow = screen.getByTestId(`agent-diagnostic-row-${AgentProvider.QODER}`)
    expect(qoderRow.textContent).toContain('Qoder CLI')
    expect(qoderRow.textContent).toContain('Checking…')
    expect(within(qoderRow).queryByRole('button')).toBeNull()

    // Backticked command in hint renders as <code> without backticks, and fault alerts override Oat's flex layout so label, error, and stacked hint render inline/block as in the mockup.
    const codexRow = screen.getByTestId(`agent-diagnostic-row-${AgentProvider.CODEX}`)
    fireEvent.click(within(codexRow).getByRole('button', { name: 'Run in Terminal' }))
    expect(open).toHaveBeenCalledWith(expect.objectContaining({ workerId: 'worker' }), 'codex', expect.objectContaining({ onSettled: expect.any(Function) }))
    // The sign-in beside a floating terminal checks this agent again once the terminal is done.
    open.mock.calls[0]![2].onSettled()
    expect(checkAgent).toHaveBeenCalledExactlyOnceWith(AgentProvider.CODEX)
    const codexAlert = within(codexRow).getByRole('alert')
    const codeEl = codexAlert.querySelector('code')
    expect(codeEl?.textContent).toBe('codex')
    expect(codexAlert.textContent).not.toContain('`')
    expect(codexAlert.classList.contains(styles.alertBlock)).toBe(true)

    const hermesRow = screen.getByTestId(`agent-diagnostic-row-${AgentProvider.HERMES}`)
    const hermesAlert = within(hermesRow).getByRole('alert')
    expect(hermesAlert.classList.contains(styles.alertBlock)).toBe(true)
    expect(hermesAlert.textContent).toContain('missing dependency')
    expect(hermesAlert.querySelector('code')?.textContent).toBe('hermes')
    expect(hermesAlert.querySelector(`.${styles.alertLine}`)?.textContent).toContain('hermes')

    const devinRow = screen.getByTestId(`agent-diagnostic-row-${AgentProvider.DEVIN}`)
    const devinAlert = within(devinRow).getByRole('alert')
    expect(devinAlert.classList.contains(styles.alertBlock)).toBe(true)

    // Plain NOT_FOUND agent appears in Not installed, not as a card.
    expect(screen.queryByTestId(`agent-diagnostic-row-${AgentProvider.GROK_BUILD}`)).toBeNull()
    expect(screen.getByText('Not installed')).toBeTruthy()
    expect(screen.getByText('Grok Build')).toBeTruthy()
  })

  it('renders every field row when populated and when empty', () => {
    const diagnostics = new Map<AgentProvider, AgentCheckEntry>([
      [AgentProvider.CLAUDE_CODE, {
        status: 'done',
        diagnostic: create(AgentProviderDiagnosticSchema, {
          provider: AgentProvider.CLAUDE_CODE,
          readiness: AgentProviderReadiness.READY,
          commands: ['claude', 'claude-code'],
          commandOverride: '/opt/claude/bin/claude',
          shellFunction: true,
          executables: [
            create(AgentExecutableSchema, { path: '/usr/local/bin/claude', selected: true }),
            create(AgentExecutableSchema, { path: '/usr/bin/claude', selected: false }),
          ],
          version: '2.1.357',
          signIn: AgentSignInState.SIGNED_IN,
          variables: [
            create(AgentEnvironmentVariableSchema, { name: 'ANTHROPIC_API_KEY', set: true }),
            create(AgentEnvironmentVariableSchema, { name: 'ANTHROPIC_AUTH_TOKEN', set: false }),
          ],
          available: create(AvailableAgentProviderSchema, {
            provider: AgentProvider.CLAUDE_CODE,
            optionGroups: [
              create(AvailableOptionGroupSchema, {
                id: 'model',
                defaultValue: 'opus',
                options: [
                  create(AvailableOptionSchema, { id: 'opus', name: 'Opus' }),
                  create(AvailableOptionSchema, { id: 'sonnet', name: 'Sonnet' }),
                ],
              }),
            ],
          }),
        }),
      }],
      [AgentProvider.OPENCODE, {
        status: 'done',
        diagnostic: create(AgentProviderDiagnosticSchema, {
          provider: AgentProvider.OPENCODE,
          readiness: AgentProviderReadiness.START_FAILED,
          versionError: 'version probe timed out',
          signIn: AgentSignInState.UNSPECIFIED,
        }),
      }],
      [AgentProvider.PI, {
        status: 'done',
        diagnostic: create(AgentProviderDiagnosticSchema, {
          provider: AgentProvider.PI,
          readiness: AgentProviderReadiness.UNDETERMINED,
          signIn: AgentSignInState.SIGNED_OUT,
        }),
      }],
    ])

    render(() => (
      <AgentDiagnosticPanel
        workerName="secret-worker-name"
        workerVersion="0.9.1"
        workerOs="linux"
        environment={create(AgentLaunchEnvironmentSchema, {
          shell: '/usr/bin/zsh',
          loginShell: true,
          error: 'login shell exited with status 1',
        })}
        diagnostics={diagnostics}
        checking={false}
        onCheckWorker={() => {}}
        onCheckAgent={() => {}}
      />
    ))

    // Environment error replaces PATH with an alert.
    expect(screen.getByText('login shell exited with status 1')).toBeTruthy()
    expect(screen.queryByText('PATH')).toBeNull()

    // Ready agent starts collapsed; click to expand and inspect every populated row.
    const claudeRow = screen.getByTestId(`agent-diagnostic-row-${AgentProvider.CLAUDE_CODE}`)
    expect(within(claudeRow).getByText('Alias or function of the shell')).toBeTruthy()
    expect(within(claudeRow).queryByText('Commands')).toBeNull()

    fireEvent.click(within(claudeRow).getByRole('button', { name: /Claude Code/i }))
    expect(within(claudeRow).getByText('Commands')).toBeTruthy()
    expect(within(claudeRow).getByText('Set on this Worker')).toBeTruthy()
    expect(within(claudeRow).getByText('/opt/claude/bin/claude')).toBeTruthy()
    expect(within(claudeRow).getByText('Runs through')).toBeTruthy()
    expect(within(claudeRow).getByText('An alias or a function of the shell')).toBeTruthy()
    expect(within(claudeRow).getByText('Programs')).toBeTruthy()
    const usedBadge = within(claudeRow).getByText('Used')
    const claudeExecPath = within(claudeRow).getByText('/usr/local/bin/claude')
    expect(claudeExecPath.classList.contains(styles.mono)).toBe(true)
    expect(usedBadge.closest(`.${styles.mono}`)).toBeNull()
    expect(within(claudeRow).getByText('Signed in')).toBeTruthy()
    expect(within(claudeRow).getByText('Variables')).toBeTruthy()
    const setBadge = within(claudeRow).getByText('Set')
    const notSetBadge = within(claudeRow).getByText('Not set')
    expect(within(claudeRow).getByText('ANTHROPIC_API_KEY').classList.contains(styles.mono)).toBe(true)
    expect(within(claudeRow).getByText('ANTHROPIC_AUTH_TOKEN').classList.contains(styles.mono)).toBe(true)
    expect(setBadge.closest(`.${styles.mono}`)).toBeNull()
    expect(notSetBadge.closest(`.${styles.mono}`)).toBeNull()
    expect(claudeRow.textContent).toContain('2 models. Default: opus')

    const headerEl = screen.getByRole('heading', { name: 'secret-worker-name' }).parentElement
    expect(headerEl?.className.split(/\s+/)).toEqual(expect.arrayContaining(styles.agentDetailHeader.split(/\s+/)))

    // Faulted OpenCode row auto-expands and shows empty/fallback values.
    const opencodeRow = screen.getByTestId(`agent-diagnostic-row-${AgentProvider.OPENCODE}`)
    expect(within(opencodeRow).queryByText('Commands')).toBeNull()
    expect(within(opencodeRow).queryByText('Set on this Worker')).toBeNull()
    expect(within(opencodeRow).queryByText('Runs through')).toBeNull()
    expect(within(opencodeRow).queryByText('Variables')).toBeNull()
    expect(within(opencodeRow).getByText('None')).toBeTruthy()
    expect(within(opencodeRow).getByText('version probe timed out')).toBeTruthy()
    expect(within(opencodeRow).getByText('Not available')).toBeTruthy()

    // Faulted Pi row shows Unknown version and Signed out sign-in.
    const piRow = screen.getByTestId(`agent-diagnostic-row-${AgentProvider.PI}`)
    expect(within(piRow).getByText('Signed out')).toBeTruthy()
    expect(within(piRow).getAllByText('Unknown').length).toBeGreaterThanOrEqual(2)
  })

  it('copies a sanitized report without the Worker name and invokes check callbacks', async () => {
    const onCheckWorker = vi.fn()
    const onCheckAgent = vi.fn()
    const diagnostics = new Map<AgentProvider, AgentCheckEntry>([
      [AgentProvider.CODEX, {
        status: 'done',
        diagnostic: create(AgentProviderDiagnosticSchema, {
          provider: AgentProvider.CODEX,
          readiness: AgentProviderReadiness.READY,
          version: '0.180.0',
        }),
      }],
    ])

    render(() => (
      <AgentDiagnosticPanel
        workerName="private-laptop-name"
        workerVersion="0.9.1"
        workerOs="darwin"
        environment={create(AgentLaunchEnvironmentSchema, {
          shell: '/bin/zsh',
          loginShell: true,
          path: ['/usr/bin'],
        })}
        diagnostics={diagnostics}
        checking={false}
        onCheckWorker={onCheckWorker}
        onCheckAgent={onCheckAgent}
      />
    ))

    fireEvent.click(screen.getByRole('button', { name: 'Copy Report' }))
    expect(clipboardMocks.copyTextToClipboard).toHaveBeenCalledTimes(1)
    const report = clipboardMocks.copyTextToClipboard.mock.calls[0]?.[0] as string
    expect(report).toContain('Codex: Ready')
    expect(report).not.toContain('private-laptop-name')

    const [workerCheckButton] = screen.getAllByRole('button', { name: 'Check Again' })
    fireEvent.click(workerCheckButton!)
    expect(onCheckWorker).toHaveBeenCalledTimes(1)

    const codexRow = screen.getByTestId(`agent-diagnostic-row-${AgentProvider.CODEX}`)
    fireEvent.click(within(codexRow).getByRole('button', { name: 'Check Again' }))
    expect(onCheckAgent).toHaveBeenCalledWith(AgentProvider.CODEX)
  })

  it('joins PATH entries with semicolons on Windows Workers', () => {
    render(() => (
      <AgentDiagnosticPanel
        workerName="win-box"
        workerVersion="0.9.1"
        workerOs="windows"
        environment={create(AgentLaunchEnvironmentSchema, {
          shell: 'C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe',
          loginShell: false,
          path: ['C:\\Users\\dev\\AppData\\Local\\bin', 'C:\\Program Files\\nodejs'],
        })}
        diagnostics={new Map()}
        checking={false}
        onCheckWorker={() => {}}
        onCheckAgent={() => {}}
      />
    ))

    expect(screen.getByText('C:\\Users\\dev\\AppData\\Local\\bin;C:\\Program Files\\nodejs')).toBeTruthy()
  })
})
