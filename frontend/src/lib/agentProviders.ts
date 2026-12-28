import { PROVIDER_DISPLAY_NAME } from '~/generated/contracts/providers'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'

// The labels are generated from contracts/providers.json -- the same file the
// Go side's agentlabels.DisplayName reads -- so the CLI envelope, the log
// lines, and the UI render one vocabulary.
export function agentProviderLabel(provider?: AgentProvider): string {
  return PROVIDER_DISPLAY_NAME[provider ?? AgentProvider.UNSPECIFIED] ?? 'Unknown'
}

export function sortAgentProvidersByName(providers: readonly AgentProvider[]): readonly AgentProvider[] {
  return providers.toSorted((a, b) => agentProviderLabel(a).localeCompare(agentProviderLabel(b)))
}
