/** The calls of a form to the machine of its Automation. */

import type { AutomationPreview, AutomationSave, AutomationSaveResult, AutomationTest, PresentAutomation } from './AutomationDialog'
import type { AutomationCommandOutcome, PreviewAutomationTimeResponse } from '~/generated/proto/leapmux/v1/automation_pb'
import { Code } from '@connectrpc/connect'
import { workerAutomation } from '~/api/workerRpc'
import { refusalCode } from '~/lib/channelError'

/** The complete Automation as its machine has it now. A level of the store has no instruction. */
export async function readAutomation(workerId: string, automationId: string, signal?: AbortSignal): Promise<PresentAutomation> {
  const { automation, spec } = await workerAutomation.getAutomation(workerId, { automationId }, signal && { signal })
  return { spec: spec!, revision: automation!.revision }
}

/** An error means that nobody knows whether the machine saved it. The next save can have the same ID. */
export async function saveAutomation({ automationId, workerId, spec, expectedRevision }: AutomationSave): Promise<AutomationSaveResult> {
  const store = async (revision: bigint): Promise<AutomationSaveResult> => {
    const { faults } = await workerAutomation.saveAutomation(workerId, { automationId, expectedRevision: revision, spec })
    return faults.length > 0 ? { kind: 'refused', faults } : { kind: 'saved' }
  }
  try {
    return await store(expectedRevision)
  }
  catch (err) {
    switch (refusalCode(err)) {
      case Code.Aborted:
        return { kind: 'conflict', present: await readAutomation(workerId, automationId) }
      case Code.AlreadyExists:
        // The form chose the ID of a new Automation. So the machine has it from an earlier save whose answer did not arrive,
        // and the user changed the values since then.
        return store((await readAutomation(workerId, automationId)).revision)
      default:
        throw err
    }
  }
}

/** Run a command once. The Worker ends one that takes too long, so its answer always comes. */
export async function testAutomationCommand({ workerId, request, signal }: AutomationTest): Promise<AutomationCommandOutcome> {
  const { outcome } = await workerAutomation.testAutomationCommand(workerId, request, { signal, waitWhileConnected: true, retryUnavailable: false })
  return outcome!
}

export function previewAutomationTime({ workerId, time, signal }: AutomationPreview): Promise<PreviewAutomationTimeResponse> {
  return workerAutomation.previewAutomationTime(workerId, { time }, { signal })
}
