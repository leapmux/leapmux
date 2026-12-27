import { create } from '@bufbuild/protobuf'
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
  DiagnoseAgentProviderResponseSchema,
  ListAvailableProvidersResponseSchema,
} from '../src/generated/proto/leapmux/v1/agent_pb'
import { WorkerSchema } from '../src/generated/proto/leapmux/v1/worker_pb'

const workers = [
  create(WorkerSchema, { id: 'build-box', online: true }),
  create(WorkerSchema, { id: 'lab-win', online: false }),
]

const workerMeta: Record<string, { name: string, os: string, version: string }> = {
  'build-box': { name: 'build-box', os: 'linux', version: '0.9.1' },
  'lab-win': { name: 'lab-win', os: 'windows', version: '0.9.1' },
}

const buildBoxEnv = create(AgentLaunchEnvironmentSchema, {
  shell: '/usr/bin/zsh',
  loginShell: true,
  path: ['~/.local/bin', '/usr/local/bin', '/usr/bin', '/bin'],
})

const claudeDiag = create(AgentProviderDiagnosticSchema, {
  provider: AgentProvider.CLAUDE_CODE,
  readiness: AgentProviderReadiness.READY,
  commands: ['claude'],
  executables: [
    create(AgentExecutableSchema, { path: '/usr/local/bin/claude', selected: true }),
  ],
  version: '2.1.357',
  signIn: AgentSignInState.SIGNED_IN,
  variables: [
    create(AgentEnvironmentVariableSchema, { name: 'ANTHROPIC_API_KEY', set: false }),
    create(AgentEnvironmentVariableSchema, { name: 'ANTHROPIC_AUTH_TOKEN', set: false }),
    create(AgentEnvironmentVariableSchema, { name: 'CLAUDE_CODE_OAUTH_TOKEN', set: false }),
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
          create(AvailableOptionSchema, { id: 'haiku', name: 'Haiku' }),
        ],
      }),
    ],
  }),
})

const codexDiag = create(AgentProviderDiagnosticSchema, {
  provider: AgentProvider.CODEX,
  readiness: AgentProviderReadiness.SIGNED_OUT,
  commands: ['codex'],
  executables: [
    create(AgentExecutableSchema, { path: '~/.local/bin/codex', selected: true }),
    create(AgentExecutableSchema, { path: '/usr/local/bin/codex', selected: false }),
  ],
  version: '0.180.0',
  signIn: AgentSignInState.SIGNED_OUT,
  variables: [
    create(AgentEnvironmentVariableSchema, { name: 'OPENAI_API_KEY', set: false }),
    create(AgentEnvironmentVariableSchema, { name: 'CODEX_API_KEY', set: false }),
  ],
  hint: 'Open a terminal on this Worker, run `codex`, and sign in. Then check again.',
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

export async function listAllWorkers() {
  return workers
}

export const workerInfoStore = {
  workerInfo(workerId: string) {
    return workerMeta[workerId] ?? null
  },
  getName(workerId: string) {
    return workerMeta[workerId]?.name ?? ''
  },
  getOs(workerId: string) {
    return workerMeta[workerId]?.os ?? ''
  },
  getAppearance() {
    return null
  },
  async fetchWorkerInfo(workerId: string) {
    return workerMeta[workerId] ?? null
  },
}

export const workerAgent = {
  async listAvailableProviders() {
    return create(ListAvailableProvidersResponseSchema, {
      providers: [
        create(AvailableAgentProviderSchema, { provider: AgentProvider.CLAUDE_CODE }),
        create(AvailableAgentProviderSchema, { provider: AgentProvider.CODEX }),
      ],
    })
  },
  async diagnoseAgentProvider(_workerId: string, req: { provider: AgentProvider }) {
    if (req.provider === AgentProvider.CLAUDE_CODE) {
      return create(DiagnoseAgentProviderResponseSchema, {
        environment: buildBoxEnv,
        diagnostic: claudeDiag,
      })
    }
    if (req.provider === AgentProvider.CODEX) {
      return create(DiagnoseAgentProviderResponseSchema, {
        environment: buildBoxEnv,
        diagnostic: codexDiag,
      })
    }
    return create(DiagnoseAgentProviderResponseSchema, {
      environment: buildBoxEnv,
      diagnostic: create(AgentProviderDiagnosticSchema, {
        provider: req.provider,
        readiness: AgentProviderReadiness.NOT_FOUND,
      }),
    })
  },
}

const signal = new AbortController().signal

export function useAuth() {
  return {
    workerTrustScope: () => ({ userId: 'documentation', signal }),
  }
}

export function preferencesTarget(category: string): string | null {
  return category === 'agents'
    ? 'build-box'
    : null
}

export function clearPreferencesTarget(): void {}
