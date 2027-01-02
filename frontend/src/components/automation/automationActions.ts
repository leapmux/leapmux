/**
 * What the user does with an Automation outside of its form: from its row, from Needs Attention, and from a dialog.
 *
 * Only the machine of an Automation has it, so each call goes there. A function here reports its own failure in a toast and
 * says whether it worked, except where its comment says that it throws.
 */

import type { AutomationRef } from './automationShell'
import type { AutomationFault, AutomationRun, AutomationRunFolder, AutomationSpec } from '~/generated/proto/leapmux/v1/automation_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { KnownAutomation } from '~/stores/automations.store'
import { clone } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { Code } from '@connectrpc/connect'
import { createSignal } from 'solid-js'
import { workerAutomation } from '~/api/workerRpc'
import { showInfoToast, showWarningNotificationToast, showWarnToast, showWarnToastWithLoggedCause } from '~/components/common/Toast'
import { machineName } from '~/components/memory/memoryNames'
import { AutomationChangeKind, AutomationRunStatus, AutomationSpecSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import { ChannelError, refusalCode } from '~/lib/channelError'
import { copyTextToClipboard } from '~/lib/clipboard'
import { formatErrorMessage } from '~/lib/errors'
import { saveBytesFile } from '~/lib/fileDownload'
import { pluralize } from '~/lib/plural'
import { generateId } from '~/lib/sync/id'
import { automationsStore } from '~/stores/automations.store'
import { readAutomation, saveAutomation } from './automationCalls'
import { faultSentence } from './automationForm'
import { automationShell, openAutomationDialog } from './automationShell'

/** The answer comes when the work is done, which can take minutes, and the same call must not go out twice. */
const WAIT_FOR_WORK = { waitWhileConnected: true, retryUnavailable: false }

/** Why a call to a machine failed, as a sentence. A lost connection has only words about the connection itself. */
export function failureText(err: unknown, workerId: string): string {
  return err instanceof ChannelError && refusalCode(err) === undefined
    ? `${machineName(workerId)} did not answer. Try again.`
    : formatErrorMessage(err, `${machineName(workerId)} did not answer. Try again.`)
}

/** What a button says while the machine of the Automation is offline. */
export function offlineText(workerId: string): string {
  return `${machineName(workerId)} is offline.`
}

async function reported(workerId: string, call: () => Promise<unknown>): Promise<boolean> {
  try {
    await call()
    return true
  }
  catch (err) {
    showWarnToastWithLoggedCause(failureText(err, workerId), err)
    return false
  }
}

// ---- The runs ----

/** What stands in the way of a new run by hand. */
export interface RunsInTheWay {
  /** A run that the user started by hand works. It gets a text as a message, and no second run starts beside it. */
  byHand: boolean
  /** Another run works in the folder that every run of this Automation shares. */
  inFolder: boolean
}

export const NO_RUN_IN_THE_WAY: RunsInTheWay = { byHand: false, inFolder: false }

const isWorking = ({ status }: AutomationRun) => status === AutomationRunStatus.STARTING || status === AutomationRunStatus.WORKING

export interface AutomationRunsContext {
  inTheWay: RunsInTheWay
  /** Whether the Automation launches each run in its own new worktree. */
  ownWorktree: boolean
}

export const MAX_RUN_PAGE_SIZE = 200

/** Use the same run list for the rows and the availability of a manual start. */
export function runsContext(runs: readonly AutomationRun[], spec: AutomationSpec): AutomationRunsContext {
  const working = runs.filter(isWorking)
  const ownWorktree = spec.launch?.gitSetup?.mode.case === 'createWorktree'
  const sharesFolder = !spec.launch?.scratch && !ownWorktree
  return {
    inTheWay: {
      byHand: working.some(({ eventId }) => eventId === ''),
      inFolder: sharesFolder && working.some(({ eventId }) => eventId !== ''),
    },
    ownWorktree,
  }
}

/** Look which runs work. A level only counts them, so this reads the list and the folder. It throws. */
export async function readRunsInTheWay({ workerId, automationId }: AutomationRef, signal?: AbortSignal): Promise<RunsInTheWay> {
  const options = signal && { signal }
  const [{ runs }, { spec }] = await Promise.all([
    workerAutomation.listAutomationRuns(workerId, { automationId, pageSize: MAX_RUN_PAGE_SIZE }, options),
    readAutomation(workerId, automationId, signal),
  ])
  return runsContext(runs, spec).inTheWay
}

/** Why **Run Now** is off, or `undefined`. */
export function runNowRefusal({ byHand, inFolder }: RunsInTheWay): string | undefined {
  return byHand ? 'A run that you started still works.' : folderRefusal({ byHand, inFolder })
}

/** Why **Run Now with Text…** is off, or `undefined`. The agent of a run by hand gets the text as a message. */
export function folderRefusal({ byHand, inFolder }: RunsInTheWay): string | undefined {
  return !byHand && inFolder ? 'Another run works in this folder.' : undefined
}

/**
 * Start a run by hand, or give the text to the one that works. A repeated call with the same `requestId` does nothing twice.
 * It throws.
 */
export async function startRun({ workerId, automationId }: AutomationRef, { requestId, text }: { requestId: string, text: string }): Promise<void> {
  await workerAutomation.runAutomation(workerId, { automationId, requestId, text })
}

export function runNow(automation: AutomationRef): Promise<boolean> {
  return reported(automation.workerId, () => startRun(automation, { requestId: generateId(), text: '' }))
}

export function stopRun(workerId: string, runId: string): Promise<boolean> {
  return reported(workerId, () => workerAutomation.stopAutomationRun(workerId, { runId }))
}

/** Handle an event at once: **Resume** of a paused one, and **Try Again**. An empty ID means the condition. */
export function retryEvent({ workerId, automationId }: AutomationRef, eventId: string): Promise<boolean> {
  return reported(workerId, () => workerAutomation.retryAutomationEvent(workerId, { automationId, eventId }, WAIT_FOR_WORK))
}

// ---- The family ----

/** Which members of a family a change reaches. */
export interface FamilyReach {
  /** The members on the machines that are online, without the Automation itself. */
  members: readonly KnownAutomation[]
  /** Each machine that does not get the change. Without its list, nobody knows whether it has a member. */
  offline: readonly { workerId: string, hasMember: boolean | undefined }[]
}

/** Whether the runs of an Automation created another one. Reactive. */
export function hasFamily(automationId: string): boolean {
  return automationsStore.familyOf(automationId).length > 0
}

/** Reactive. */
export function familyReach(automationId: string, workers: readonly Worker[]): FamilyReach {
  const family = automationsStore.familyOf(automationId)
  const isOnline = new Map(workers.map(({ id, online }) => [id, online]))
  return {
    members: family.filter(({ workerId }) => isOnline.get(workerId)),
    offline: workers.filter(({ online }) => !online).flatMap(({ id }) => {
      const hasMember = automationsStore.knowsListOf(id)
        ? family.some(({ workerId }) => workerId === id)
        : undefined
      return hasMember === false ? [] : [{ workerId: id, hasMember }]
    }),
  }
}

/** What the user has to know about each machine that does not get the change of a family. */
export function offlineNotes({ offline }: FamilyReach): string[] {
  return offline.map(({ workerId, hasMember }) => `${offlineText(workerId)} ${hasMember
    ? 'Its Automations do not change.'
    : 'LeapMux does not know whether it has Automations of this family.'}`)
}

type StateChange = AutomationChangeKind.PAUSE | AutomationChangeKind.RESUME | AutomationChangeKind.DELETE

interface StateOptions {
  /** The members of the family that change also. */
  members?: readonly KnownAutomation[] | undefined
  deleteScratch?: boolean | undefined
}

/**
 * Pause, resume, or delete an Automation, with the given members of its family. Each machine finds its members alone. It throws
 * after every machine answered.
 *
 * A deletion goes to the other machines first, and the machine of the Automation deletes it last. So when a step fails, the
 * Automation still identifies its family, and a repeated call finds the rest.
 */
export async function changeState({ workerId, automationId }: AutomationRef, kind: StateChange, { members = [], deleteScratch = false }: StateOptions = {}): Promise<AutomationRunFolder[]> {
  const family = members.length > 0
  const others = [...new Set(members.map(member => member.workerId))].filter(id => id !== workerId)
  const results = await Promise.allSettled(others.map(async (other) => {
    try {
      await workerAutomation.changeAutomationState(other, { automationId, kind, family }, WAIT_FOR_WORK)
    }
    catch (err) {
      throw new Error(failureText(err, other), { cause: err })
    }
  }))
  const failed = results.find(result => result.status === 'rejected')
  if (failed && kind === AutomationChangeKind.DELETE)
    throw failed.reason
  const { keptFolders } = await workerAutomation.changeAutomationState(workerId, { automationId, kind, family, deleteScratch }, WAIT_FOR_WORK)
  if (failed)
    throw failed.reason
  return keptFolders
}

/** Pause an Automation. With a family, a dialog asks about it first. */
export async function pauseAutomation(automation: AutomationRef): Promise<boolean> {
  if (hasFamily(automation.automationId)) {
    openAutomationDialog({ kind: 'pause', automation })
    return false
  }
  return reported(automation.workerId, () => changeState(automation, AutomationChangeKind.PAUSE))
}

/** As `pauseAutomation`. */
export async function resumeAutomation(automation: AutomationRef): Promise<boolean> {
  if (hasFamily(automation.automationId)) {
    openAutomationDialog({ kind: 'resume', automation })
    return false
  }
  return reported(automation.workerId, () => changeState(automation, AutomationChangeKind.RESUME))
}

// ---- The deletion ----

const [deleting, setDeleting] = createSignal<ReadonlySet<string>>(new Set())

/** Whether this browser deletes an Automation now. Its machine waits for each program, and its level does not say so. Reactive. */
export function isAutomationDeleting(automationId: string): boolean {
  return deleting().has(automationId)
}

/** Delete an Automation at its machine, with the given members of its family. The row of each one shows it meanwhile. It throws. */
export async function deleteOnMachines(automation: AutomationRef, options: StateOptions = {}): Promise<AutomationRunFolder[]> {
  const ids = [automation.automationId, ...(options.members ?? []).map(member => member.automation.automationId)]
  setDeleting(prev => new Set([...prev, ...ids]))
  try {
    return await changeState(automation, AutomationChangeKind.DELETE, options)
  }
  catch (err) {
    // Somebody deleted it meanwhile, or an earlier call did.
    if (refusalCode(err) === Code.NotFound)
      return []
    throw err
  }
  finally {
    setDeleting(prev => new Set([...prev].filter(id => !ids.includes(id))))
  }
}

/** Say which scratch folders of a deleted Automation are still there. Another tab uses such a folder. */
export function reportKeptFolders(folders: readonly AutomationRunFolder[]): void {
  if (folders.length === 0)
    return
  showWarningNotificationToast({
    title: folders.length === 1 ? 'A scratch folder stays.' : `${pluralize(folders.length, 'scratch folder')} stay.`,
    body: folders.map(({ path, reason }) => `${path}: ${reason}`).join('\n'),
    sourceTabTitle: undefined,
    destination: {
      label: folders.length === 1 ? 'Copy Path' : 'Copy Paths',
      run: () => void copyTextToClipboard(folders.map(({ path }) => path).join('\n')),
    },
  })
}

/** Ask the user, and delete an Automation. */
export async function deleteAutomation(automation: AutomationRef): Promise<boolean> {
  return await automationShell()?.deleteAutomation(automation) ?? false
}

// ---- The entries of Needs Attention ----

export type AutomationRestore = { kind: 'restored' | 'failed' } | { kind: 'refused', reason: string }

/**
 * Give back an earlier version of an Automation, also of a deleted one. 1 is the oldest version. It is a normal save, so a fault
 * can refuse it, such as a role that is gone. It ends the entry, as `dismissEntry` does.
 */
export async function restoreAutomation({ workerId, automation: { automationId, revision } }: Pick<KnownAutomation, 'automation' | 'workerId'>, version: number): Promise<AutomationRestore> {
  let faults: readonly AutomationFault[] = []
  const isAnswered = await reported(workerId, async () => {
    ({ faults } = await workerAutomation.restoreAutomation(workerId, { automationId, version, expectedRevision: revision }))
  })
  if (!isAnswered)
    return { kind: 'failed' }
  return faults.length > 0
    ? { kind: 'refused', reason: faults.map(({ text }) => faultSentence(text)).join(' ') }
    : { kind: 'restored' }
}

/**
 * End an entry of an Automation: `news`, `condition`, or `runs/<run>`, or only the one of a run (`run/<run>`). It ends only what
 * the user saw, so a newer change keeps its entry.
 */
export function dismissEntry({ workerId, automation: { automationId, revision } }: Pick<KnownAutomation, 'automation' | 'workerId'>, entry: string): Promise<boolean> {
  return reported(workerId, () => workerAutomation.setAutomationNotice(workerId, { automationId, change: { case: 'dismiss', value: entry }, expectedRevision: revision }))
}

/** Hide an entry until a time. It throws, because the button of the entry reports a failure. */
export async function snoozeEntry({ workerId, automation: { automationId, revision } }: KnownAutomation, entry: string, until: Date): Promise<void> {
  try {
    await workerAutomation.setAutomationNotice(workerId, { automationId, change: { case: 'snooze', value: { entry, until: timestampFromDate(until) } }, expectedRevision: revision })
  }
  catch (err) {
    throw new Error(failureText(err, workerId), { cause: err })
  }
}

// ---- The name, and the file ----

export type AutomationRename = { kind: 'renamed' } | { kind: 'conflict', name: string }

/**
 * Give an Automation another name, unless somebody else changed the one that the user saw. Every other value stays as its
 * machine has it now. It throws.
 */
export async function renameAutomation({ workerId, automationId }: Pick<AutomationRef, 'automationId' | 'workerId'>, name: string, seenName: string): Promise<AutomationRename> {
  let present = await readAutomation(workerId, automationId)
  for (let tries = 0; tries < 3; tries++) {
    if (present.spec.name !== seenName && present.spec.name !== name)
      return { kind: 'conflict', name: present.spec.name }
    const spec = clone(AutomationSpecSchema, present.spec)
    spec.name = name
    const result = await saveAutomation({ automationId, workerId, spec, expectedRevision: present.revision })
    if (result.kind === 'saved')
      return { kind: 'renamed' }
    if (result.kind === 'refused')
      throw new Error(result.faults.map(({ text }) => text).join(' '))
    // Somebody changed another value at this moment.
    present = result.present
  }
  throw new Error('This Automation changed at the same moment, so it has its old name. Try again.')
}

/** Save the file of `leapmux automation apply` for an Automation. */
export async function exportAutomation({ workerId, automationId, name }: AutomationRef): Promise<void> {
  let file: string
  try {
    ({ file } = await workerAutomation.getAutomation(workerId, { automationId }))
  }
  catch (err) {
    showWarnToastWithLoggedCause(failureText(err, workerId), err)
    return
  }
  try {
    const path = await saveBytesFile(new TextEncoder().encode(file), `${fileNameOf(name)}.yaml`, 'application/yaml', 'dialog')
    if (path)
      showInfoToast(`Saved to ${path}.`)
  }
  catch (err) {
    showWarnToast('LeapMux could not save the file.', err)
  }
}

/** The name of an Automation as the name of a file. A name can have letters of every script. */
function fileNameOf(name: string): string {
  return name.replace(/[^\p{L}\p{N}]+/gu, '-').replace(/^-+|-+$/g, '').toLowerCase() || 'automation'
}
