import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import type { PrivateWorkerNativeContext } from '../helpers/unsetEffortWorker'
import { rmSync } from 'node:fs'
import { join } from 'node:path'
import { withCleanup } from '../helpers/cleanup'
import { createHermesHome, readHermesConfiguration } from '../helpers/hermesEnvironment'
import { stopHermesGateway } from '../helpers/hermesInstall'
import { withNativeWorker } from '../helpers/nativeWorker'
import { createTestDirectory } from '../helpers/runDirectory'
import { hermesHome } from './scenarios'

export interface PrivateHermesProfile {
  /** The name of the profile in the name of its Worker and of its directory, such as `smart`. */
  name: string
  /** Return the configuration of the profile from the one that the suite uses. */
  configure: (configuration: Record<string, unknown>) => Record<string, unknown>
  /** More variables for the Worker and the gateway. */
  env?: Record<string, string>
}

/**
 * Run `use` with a Hermes profile, a gateway and a Worker of its own.
 *
 * Some settings of Hermes belong to the whole profile, and each agent of the suite shares one profile. A test that
 * needs another value must not change it there.
 */
export async function withPrivateHermesProfile(
  native: ManagedNativeScenarioContext,
  profile: PrivateHermesProfile,
  use: (context: PrivateWorkerNativeContext, home: string) => Promise<void>,
): Promise<void> {
  const suiteHome = hermesHome(native)
  const directory = createTestDirectory(`hermes-${profile.name}-`)
  const home = join(directory, '.hermes')
  createHermesHome(home, profile.configure(readHermesConfiguration(suiteHome)))
  // The gateway outlives the Worker, and it reads its home until it ends.
  await withCleanup(
    () => withNativeWorker(native.leapmuxServer, {
      dataDirPrefix: `hermes-${profile.name}-worker`,
      workerName: `Hermes ${profile.name} Worker`,
      env: { ...profile.env, HERMES_HOME: home },
    }, ({ server }) => use({ ...native, leapmuxServer: server }, home)),
    async () => {
      await stopHermesGateway(home)
      rmSync(directory, { recursive: true, force: true })
    },
  )
}
