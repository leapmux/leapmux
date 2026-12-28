import type { AgentCheckEntry } from '~/lib/agentReadiness'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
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
import { formatAgentReport } from './agentReport'

describe('formatAgentReport', () => {
  it('formats version, OS, environment, installed agents, and not installed agents without any Worker name', () => {
    const env = create(AgentLaunchEnvironmentSchema, {
      shell: '/usr/bin/zsh',
      loginShell: true,
      path: ['~/.local/bin', '/usr/bin'],
    })
    const diagnostics = new Map<AgentProvider, AgentCheckEntry>([
      [
        AgentProvider.CODEX,
        {
          status: 'done',
          diagnostic: create(AgentProviderDiagnosticSchema, {
            provider: AgentProvider.CODEX,
            readiness: AgentProviderReadiness.SIGNED_OUT,
            commands: ['codex'],
            executables: [create(AgentExecutableSchema, { path: '~/.local/bin/codex', selected: true })],
            version: '0.180.0',
            signIn: AgentSignInState.SIGNED_OUT,
            variables: [create(AgentEnvironmentVariableSchema, { name: 'OPENAI_API_KEY', set: false })],
            available: create(AvailableAgentProviderSchema, {
              provider: AgentProvider.CODEX,
              optionGroups: [
                create(AvailableOptionGroupSchema, {
                  id: 'model',
                  defaultValue: 'gpt-6.2-sol',
                  options: [create(AvailableOptionSchema, { id: 'gpt-6.2-sol', name: 'GPT-6.2 Sol' })],
                }),
              ],
            }),
            hint: 'Open a terminal on this Worker, run `codex`, and sign in.',
          }),
        },
      ],
      [
        AgentProvider.PI,
        {
          status: 'done',
          diagnostic: create(AgentProviderDiagnosticSchema, {
            provider: AgentProvider.PI,
            readiness: AgentProviderReadiness.NOT_FOUND,
          }),
        },
      ],
      [
        AgentProvider.OPENCODE,
        {
          status: 'error',
          error: 'channel closed',
        },
      ],
    ])

    const report = formatAgentReport(
      { version: '0.9.0', os: 'Linux', name: 'build-box', id: 'worker-1' } as unknown as { version: string, os: string },
      env,
      diagnostics,
    )
    expect(report.split('\n').slice(0, 3)).toEqual([
      'LeapMux Agent Diagnostics',
      'LeapMux: 0.9.0',
      'OS: Linux',
    ])
    expect(report).toContain('Shell: /usr/bin/zsh (login shell)')
    expect(report).toContain('PATH: ~/.local/bin:/usr/bin')
    expect(report).toContain('Codex: Signed out')
    expect(report).toContain('~/.local/bin/codex (Used)')
    expect(report).toContain('OPENAI_API_KEY (Not set)')
    expect(report).toContain('1 model. Default: gpt-6.2-sol')
    expect(report).toContain('OpenCode: Check failed')
    expect(report).toContain('Error: channel closed')
    expect(report).toContain('Not installed: Pi')
    // Worker identity must never appear in the report.
    expect(report).not.toContain('build-box')
    expect(report).not.toContain('worker-1')
  })

  it('prints environment error in place of PATH when environment read failed', () => {
    const env = create(AgentLaunchEnvironmentSchema, {
      shell: '/bin/zsh',
      error: 'The shell of this Worker did not answer.',
    })
    const report = formatAgentReport({}, env, new Map())
    expect(report).toContain('LeapMux: Unknown')
    expect(report).toContain('OS: Unknown')
    expect(report).toContain('Error: The shell of this Worker did not answer.')
    expect(report).not.toContain('PATH:')
  })

  it('formats absent environment, checking entries, command override, shell function, and version error fallback', () => {
    const diagnostics = new Map<AgentProvider, AgentCheckEntry>([
      [AgentProvider.PI, { status: 'checking' }],
      [
        AgentProvider.ZCODE,
        {
          status: 'done',
          diagnostic: create(AgentProviderDiagnosticSchema, {
            provider: AgentProvider.ZCODE,
            readiness: AgentProviderReadiness.START_FAILED,
            commandOverride: '/opt/zcode.cjs',
            shellFunction: true,
            versionError: 'version timed out',
            error: 'exit status 1',
          }),
        },
      ],
    ])

    const report = formatAgentReport({ version: '0.9.0', os: 'Linux' }, undefined, diagnostics)
    expect(report).toContain('Environment\n  Not available')
    expect(report).toContain('Pi: Checking…')
    expect(report).toContain('ZCode: Cannot start')
    expect(report).toContain('Set on this Worker: /opt/zcode.cjs')
    expect(report).toContain('Runs through: An alias or a function of the shell')
    expect(report).toContain('Programs: None')
    expect(report).toContain('Version: version timed out')
    expect(report).toContain('Error: exit status 1')
  })

  it('joins PATH entries with semicolons on Windows Workers and honors explicit pathSeparator', () => {
    const env = create(AgentLaunchEnvironmentSchema, {
      shell: 'pwsh.exe',
      loginShell: false,
      path: ['C:\\Users\\dev\\bin', 'C:\\Program Files\\Git\\cmd'],
    })
    const report = formatAgentReport({ version: '0.9.0', os: 'Windows' }, env, new Map())
    expect(report).toContain('PATH: C:\\Users\\dev\\bin;C:\\Program Files\\Git\\cmd')

    const sepEnv = create(AgentLaunchEnvironmentSchema, {
      shell: 'pwsh.exe',
      loginShell: false,
      path: ['~/AppData/Roaming/npm', '~/.local/bin'],
      pathSeparator: ';',
    })
    const sepReport = formatAgentReport({}, sepEnv, new Map())
    expect(sepReport).toContain('PATH: ~/AppData/Roaming/npm;~/.local/bin')
  })
})
