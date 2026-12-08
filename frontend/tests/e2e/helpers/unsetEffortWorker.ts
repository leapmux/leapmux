import type { ManagedNativeScenarioContext } from './nativeScenario'
import type { NativeWorker } from './nativeWorker'
import { withNativeWorker } from './nativeWorker'

/** The environment key of a provider's operator default effort, such as `LEAPMUX_CODEX_DEFAULT_EFFORT`. */
export type DefaultEffortEnvKey = `LEAPMUX_${string}_DEFAULT_EFFORT`

/** A native scenario context on a private Worker. Its server states the agent environment of that Worker. */
export type PrivateWorkerNativeContext = Omit<ManagedNativeScenarioContext, 'leapmuxServer'> & {
  leapmuxServer: NativeWorker<ManagedNativeScenarioContext['leapmuxServer']>['server']
}

/**
 * Run `use` against a private Worker that has no operator default effort for the provider of `native`.
 *
 * The suite Workers of some providers set the operator default effort (`envKey`):
 * - Claude Code, Codex and Copilot, through `agentDefaultsEnv` (`../agentSettings.ts`).
 * - Command Code, through `createCommandCodeEnvironment` (`./commandCodeEnvironment.ts`).
 * - DeepSeek Harness, through `createDeepseekHarnessEnvironment` (`./deepseekHarnessEnvironment.ts`).
 *
 * That default gives every new agent of the provider a pinned effort, and the Worker fills a cleared effort from it
 * again. The private Worker inherits the agent environment of `native`, and an empty `envKey` reads as unset. So an
 * agent of this Worker opens with no effort, and an effort that the Worker clears stays absent.
 *
 * A provider whose suite Worker sets no such default needs no private Worker. Open its agent with
 * `optionValues: { effort: '' }` instead.
 */
export async function withUnsetEffortWorker(
  native: ManagedNativeScenarioContext,
  envKey: DefaultEffortEnvKey,
  use: (context: PrivateWorkerNativeContext) => Promise<void>,
): Promise<void> {
  const { prefix } = native.providerAgent
  await withNativeWorker(native.leapmuxServer, {
    dataDirPrefix: `${prefix}-unset-effort-worker`,
    workerName: `${prefix} unset effort Worker`,
    env: { [envKey]: '' },
  }, async ({ server }) => {
    await use({ ...native, leapmuxServer: server })
  })
}
