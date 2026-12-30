import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AutomationSpecSchema } from '../../../src/generated/proto/leapmux/v1/automation_pb'
import type { ServerInfo } from '../fixtures'
import { AutomationChangeKind, AutomationNews, WorkerAutomationService } from '../../../src/generated/proto/leapmux/v1/automation_pb'
import { generateId } from '../../../src/lib/sync/id'
import { getTestChannel } from './api'

type AutomationServer = Pick<ServerInfo, 'hubUrl' | 'adminToken' | 'workerId'>

/** List every Automation on the Worker (including deleted ones waiting for dismissal). */
export async function listAutomationsViaAPI(server: AutomationServer) {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const resp = await channel.callWorker(server.workerId, WorkerAutomationService.method.listAutomations, {})
  return resp.automations
}

/** Create or update an Automation on the Worker. */
export async function saveAutomationViaAPI(
  server: AutomationServer,
  spec: MessageInitShape<typeof AutomationSpecSchema>,
  opts: { automationId?: string, expectedRevision?: bigint } = {},
) {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const automationId = opts.automationId ?? generateId()
  const resp = await channel.callWorker(server.workerId, WorkerAutomationService.method.saveAutomation, {
    automationId,
    expectedRevision: opts.expectedRevision ?? 0n,
    spec,
  })
  return { automationId, response: resp }
}

/** Read one Automation with its spec, differences, and earlier versions. */
export async function getAutomationViaAPI(server: AutomationServer, automationId: string) {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  return channel.callWorker(server.workerId, WorkerAutomationService.method.getAutomation, { automationId })
}

/** Pause, resume, or delete an Automation on the Worker. */
export async function changeAutomationStateViaAPI(
  server: AutomationServer,
  automationId: string,
  kind: AutomationChangeKind,
) {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  return channel.callWorker(server.workerId, WorkerAutomationService.method.changeAutomationState, {
    automationId,
    kind,
  })
}

/** Start a manual run of an Automation on the Worker. */
export async function runAutomationViaAPI(
  server: AutomationServer,
  automationId: string,
  text = '',
  requestId = generateId(),
) {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  return channel.callWorker(server.workerId, WorkerAutomationService.method.runAutomation, {
    automationId,
    requestId,
    text,
  })
}

/** List the runs of an Automation on the Worker. */
export async function listAutomationRunsViaAPI(server: AutomationServer, automationId: string, pageSize = 50) {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  return channel.callWorker(server.workerId, WorkerAutomationService.method.listAutomationRuns, {
    automationId,
    pageSize,
  })
}

/** Stop an active Automation run. */
export async function stopAutomationRunViaAPI(server: AutomationServer, runId: string) {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  return channel.callWorker(server.workerId, WorkerAutomationService.method.stopAutomationRun, {
    runId,
  })
}

/** Dismiss an Automation notice (or clear a snooze). */
export async function dismissAutomationNoticeViaAPI(server: AutomationServer, automationId: string, dismiss: string, expectedRevision = 0n) {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  return channel.callWorker(server.workerId, WorkerAutomationService.method.setAutomationNotice, {
    automationId,
    change: { case: 'dismiss', value: dismiss },
    expectedRevision,
  })
}

/** Set how many finished Automation runs the Worker keeps (0 = keep all). */
export async function setAutomationSettingsViaAPI(server: AutomationServer, keepRuns: number) {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  return channel.callWorker(server.workerId, WorkerAutomationService.method.setAutomationSettings, {
    settings: { keepRuns },
  })
}

/** Delete every Automation on the Worker and dismiss any deleted-Automation notices. */
export async function deleteAllAutomationsViaAPI(server: AutomationServer): Promise<void> {
  const automations = await listAutomationsViaAPI(server)
  for (const auto of automations) {
    try {
      if (auto.news !== AutomationNews.DELETED)
        await changeAutomationStateViaAPI(server, auto.automationId, AutomationChangeKind.DELETE)
    }
    catch {
      // Ignore already-deleted or concurrent deletions during reset.
    }
    try {
      await dismissAutomationNoticeViaAPI(server, auto.automationId, 'news', auto.revision)
    }
    catch {
      // Ignore if there was no news entry to dismiss.
    }
  }
}
