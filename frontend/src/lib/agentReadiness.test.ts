import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AgentCheckEntry } from './agentReadiness'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import {
  AgentExecutableSchema,
  AgentProvider,
  AgentProviderDiagnosticSchema,
  AgentProviderReadiness,
  AgentSignInState,
  AvailableAgentProviderSchema,
  AvailableOptionGroupSchema,
  AvailableOptionSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import {
  agentAlertVariant,
  agentReadinessBadge,
  agentSignInLabel,
  checkFailedBadge,
  describeAgentModels,
  formatLaunchPath,
  isAgentFault,
  isNotInstalledAgent,
  orderedDiagnosticProviders,
  parseBacktickSegments,
  selectedExecutablePath,
  summarizeAgentModels,
} from './agentReadiness'

function diag(overrides: MessageInitShape<typeof AgentProviderDiagnosticSchema> = {}) {
  return create(AgentProviderDiagnosticSchema, {
    provider: AgentProvider.CODEX,
    ...overrides,
  })
}

describe('agentReadiness', () => {
  it('maps each readiness enum to the expected badge label and variant', () => {
    expect(agentReadinessBadge(diag({ readiness: AgentProviderReadiness.READY }))).toEqual({ label: 'Ready', variant: 'success' })
    expect(agentReadinessBadge(diag({ readiness: AgentProviderReadiness.SIGNED_OUT }))).toEqual({ label: 'Signed out', variant: 'warning' })
    expect(agentReadinessBadge(diag({ readiness: AgentProviderReadiness.NEEDS_APPROVAL }))).toEqual({ label: 'Needs approval', variant: 'warning' })
    expect(agentReadinessBadge(diag({ readiness: AgentProviderReadiness.NOT_FOUND }))).toEqual({ label: 'Not found', variant: 'warning' })
    expect(agentReadinessBadge(diag({ readiness: AgentProviderReadiness.TIMED_OUT }))).toEqual({ label: 'Timed out', variant: 'danger' })
    expect(agentReadinessBadge(diag({ readiness: AgentProviderReadiness.START_FAILED }))).toEqual({ label: 'Cannot start', variant: 'danger' })
    expect(agentReadinessBadge(diag({ readiness: AgentProviderReadiness.UNDETERMINED }))).toEqual({ label: 'Unknown', variant: 'secondary' })
    expect(agentReadinessBadge(diag({ readiness: AgentProviderReadiness.UNSPECIFIED }))).toEqual({ label: 'Unknown', variant: 'secondary' })
    expect(checkFailedBadge()).toEqual({ label: 'Check failed', variant: 'danger' })
  })

  it('distinguishes not installed agents from NOT_FOUND agents with an executable', () => {
    const absent = diag({ readiness: AgentProviderReadiness.NOT_FOUND })
    const shadowed = diag({
      readiness: AgentProviderReadiness.NOT_FOUND,
      executables: [create(AgentExecutableSchema, { path: '/usr/local/bin/codex', selected: false })],
    })
    expect(isNotInstalledAgent(absent)).toBe(true)
    expect(isAgentFault({ status: 'done', diagnostic: absent })).toBe(false)

    expect(isNotInstalledAgent(shadowed)).toBe(false)
    expect(isAgentFault({ status: 'done', diagnostic: shadowed })).toBe(true)
    expect(agentAlertVariant({ status: 'done', diagnostic: shadowed })).toBe('warning')

    const brokenOverride = diag({
      readiness: AgentProviderReadiness.NOT_FOUND,
      commandOverride: 'LEAPMUX_ZCODE_SCRIPT=/missing/zcode.cjs',
    })
    expect(isNotInstalledAgent(brokenOverride)).toBe(false)
    expect(isAgentFault({ status: 'done', diagnostic: brokenOverride })).toBe(true)
  })

  it('classifies faults, alert variants, sign-in labels, paths, and model summaries', () => {
    expect(isAgentFault({ status: 'checking' })).toBe(false)
    expect(isAgentFault({ status: 'error', error: 'rpc failed' })).toBe(true)
    expect(agentAlertVariant({ status: 'error', error: 'rpc failed' })).toBe('danger')
    expect(agentAlertVariant({ status: 'done', diagnostic: diag({ readiness: AgentProviderReadiness.START_FAILED }) })).toBe('danger')
    expect(agentAlertVariant({ status: 'done', diagnostic: diag({ readiness: AgentProviderReadiness.SIGNED_OUT }) })).toBe('warning')

    expect(agentSignInLabel(AgentSignInState.SIGNED_IN)).toBe('Signed in')
    expect(agentSignInLabel(AgentSignInState.SIGNED_OUT)).toBe('Signed out')
    expect(agentSignInLabel(AgentSignInState.UNSPECIFIED)).toBe('Unknown')

    const withExecs = diag({
      executables: [
        create(AgentExecutableSchema, { path: '/usr/bin/codex', selected: false }),
        create(AgentExecutableSchema, { path: '~/.local/bin/codex', selected: true }),
      ],
    })
    expect(selectedExecutablePath(withExecs)).toBe('~/.local/bin/codex')
    expect(selectedExecutablePath(diag())).toBe('')

    const withModels = diag({
      available: create(AvailableAgentProviderSchema, {
        provider: AgentProvider.CODEX,
        optionGroups: [
          create(AvailableOptionGroupSchema, {
            id: 'model',
            defaultValue: 'gpt-6.2-sol',
            options: [
              create(AvailableOptionSchema, { id: 'gpt-6.2-sol', name: 'GPT-6.2 Sol' }),
              create(AvailableOptionSchema, { id: 'gpt-6.2-mini', name: 'GPT-6.2 Mini' }),
            ],
          }),
        ],
      }),
    })
    expect(summarizeAgentModels(withModels)).toBe('2 models. Default: gpt-6.2-sol')
    expect(summarizeAgentModels(diag())).toBeNull()

    const oneModelNoDefault = diag({
      available: create(AvailableAgentProviderSchema, {
        provider: AgentProvider.CODEX,
        optionGroups: [
          create(AvailableOptionGroupSchema, {
            id: 'model',
            options: [create(AvailableOptionSchema, { id: 'gpt-6.2-sol', name: 'GPT-6.2 Sol' })],
          }),
        ],
      }),
    })
    expect(summarizeAgentModels(oneModelNoDefault)).toBe('1 model')

    const currentValueFallback = diag({
      available: create(AvailableAgentProviderSchema, {
        provider: AgentProvider.CODEX,
        optionGroups: [
          create(AvailableOptionGroupSchema, {
            id: 'model',
            currentValue: 'gpt-6.2-mini',
            options: [create(AvailableOptionSchema, { id: 'gpt-6.2-mini', name: 'GPT-6.2 Mini' })],
          }),
        ],
      }),
    })
    expect(summarizeAgentModels(currentValueFallback)).toBe('1 model. Default: gpt-6.2-mini')
  })

  it('parses backtick code spans without altering surrounding text', () => {
    expect(parseBacktickSegments('Open a terminal on this Worker, run `codex`, and sign in.')).toEqual([
      { text: 'Open a terminal on this Worker, run ', code: false },
      { text: 'codex', code: true },
      { text: ', and sign in.', code: false },
    ])
    expect(parseBacktickSegments('Run `a` then `b`')).toEqual([
      { text: 'Run ', code: false },
      { text: 'a', code: true },
      { text: ' then ', code: false },
      { text: 'b', code: true },
    ])
    expect(parseBacktickSegments('Plain text with no ticks')).toEqual([
      { text: 'Plain text with no ticks', code: false },
    ])
    expect(parseBacktickSegments('Unclosed `tick stays literal')).toEqual([
      { text: 'Unclosed `tick stays literal', code: false },
    ])
    expect(parseBacktickSegments('')).toEqual([])
  })

  it('formats launch PATH using OS or Windows path detection, orders providers, and describes models', () => {
    expect(formatLaunchPath(['/usr/local/bin', '/usr/bin'], 'linux')).toBe('/usr/local/bin:/usr/bin')
    expect(formatLaunchPath(['C:\\Users\\dev\\bin', 'C:\\Windows\\System32'], 'windows')).toBe('C:\\Users\\dev\\bin;C:\\Windows\\System32')
    expect(formatLaunchPath(['C:\\Users\\dev\\bin', 'C:\\Windows\\System32'], 'Windows')).toBe('C:\\Users\\dev\\bin;C:\\Windows\\System32')
    expect(formatLaunchPath(['C:\\Users\\dev\\bin', 'D:\\Tools'])).toBe('C:\\Users\\dev\\bin;D:\\Tools')
    expect(formatLaunchPath(['\\\\server\\share\\bin', 'C:\\Tools'])).toBe('\\\\server\\share\\bin;C:\\Tools')
    expect(formatLaunchPath(['~\\AppData\\Roaming\\npm', '~\\.local\\bin'])).toBe('~\\AppData\\Roaming\\npm;~\\.local\\bin')
    expect(formatLaunchPath(['~/AppData/Roaming/npm', '~/.local/bin'], undefined, ';')).toBe('~/AppData/Roaming/npm;~/.local/bin')
    expect(formatLaunchPath(['/opt/bin', '/usr/bin'])).toBe('/opt/bin:/usr/bin')
    expect(formatLaunchPath([], 'windows')).toBe('')

    const unknownProvider = 999 as AgentProvider
    const diagMap = new Map<AgentProvider, AgentCheckEntry>([
      [unknownProvider, { status: 'checking' }],
      [AgentProvider.CODEX, { status: 'checking' }],
      [AgentProvider.CLAUDE_CODE, { status: 'checking' }],
    ])
    expect(orderedDiagnosticProviders(diagMap)).toEqual([
      AgentProvider.CLAUDE_CODE,
      AgentProvider.CODEX,
      unknownProvider,
    ])

    expect(describeAgentModels(diag())).toBeNull()
    const single = diag({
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
    })
    expect(describeAgentModels(single)).toEqual({ countText: '1 model', defaultModel: 'gpt-6.2-sol' })
  })
})
