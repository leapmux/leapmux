import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import type { NativeChildProfile } from '../helpers/runningChildProof'
import { childTaskAtStart } from '../helpers/runningChildProof'
import { applyPermissionPreset } from '../helpers/ui'

/** Devin asks before each subagent. The specs of a subagent prove its run, so they let the parent start it. */
export async function allowDevinSubagents(context: Pick<ManagedNativeScenarioContext, 'page'>): Promise<void> {
  await applyPermissionPreset(context.page, 'bypass')
}

/** The facts of a held Devin subagent. Its first user message is the task, and the spawn title is the title of its row. */
export const DEVIN_CHILD: NativeChildProfile = {
  childTask: childTaskAtStart,
  rowTitleHoldsDescription: true,
  prepare: allowDevinSubagents,
}
