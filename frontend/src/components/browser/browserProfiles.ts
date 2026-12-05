import { workerBrowser } from '~/api/workerRpc'
import { BROWSER_PROFILE_NAME_PATTERN, BROWSER_PROFILE_NAME_RULE } from '~/generated/contracts/browser-profile'

/** The named browser profiles of a Worker, sorted, as it lists them. */
export async function listBrowserProfiles(workerId: string): Promise<string[]> {
  const response = await workerBrowser.listBrowserProfiles(workerId, {})
  return response.profiles
}

/**
 * Why `name` is no profile name, or undefined when it is one. The Worker
 * checks the same rule, from the same contract.
 */
export function profileNameError(name: string): string | undefined {
  if (BROWSER_PROFILE_NAME_PATTERN.test(name))
    return undefined
  return `${BROWSER_PROFILE_NAME_RULE.charAt(0).toUpperCase()}${BROWSER_PROFILE_NAME_RULE.slice(1)}.`
}
