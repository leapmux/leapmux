/**
 * The Automations of every machine of the user.
 *
 * Only the Worker of an Automation has it. A new private stream of a Worker sends one level for each of its Automations, and
 * then the level of each one that changes. This store keeps the last list of each Worker, so a row and an entry of Needs
 * Attention stay while their machine is offline. A level has neither the instruction nor the options, so a form reads
 * `GetAutomation` and never saves from here.
 */

import type { Automation, AutomationEventState, AutomationRunAlert } from '~/generated/proto/leapmux/v1/automation_pb'
import { equals } from '@bufbuild/protobuf'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { batch, createMemo, createRoot, createSignal, onCleanup } from 'solid-js'
import { AutomationNews, AutomationRunAlertKind, AutomationSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'

/** An Automation, and the machine that has it. */
export interface KnownAutomation {
  readonly workerId: string
  /** Whether its Worker sends each change now. Otherwise this is the last state that this browser saw. */
  readonly online: boolean
  readonly automation: Automation
}

/** The Automations of one Worker by their IDs. */
type WorkerList = ReadonlyMap<string, KnownAutomation>

export function createAutomationsStore() {
  const [lists, setLists] = createSignal<ReadonlyMap<string, WorkerList>>(new Map())
  /** How often the runs of an Automation changed, and how often a Worker sent its whole list. */
  const [versions, setVersions] = createSignal<ReadonlyMap<string, number>>(new Map())
  /** The levels of each stream that did not send its whole list yet. */
  const arriving = new Map<string, Map<string, Automation>>()

  const runsKey = (workerId: string, automationId: string) => `${workerId}\n${automationId}`
  const countUp = (key: string) => setVersions(prev => new Map(prev).set(key, (prev.get(key) ?? 0) + 1))

  /** Keep the object of an Automation that did not change, so its row does not render again. */
  function entryOf(prev: KnownAutomation | undefined, workerId: string, online: boolean, automation: Automation): KnownAutomation {
    return prev?.online === online && equals(AutomationSchema, prev.automation, automation)
      ? prev
      : { workerId, online, automation }
  }

  function setList(workerId: string, change: (list: WorkerList) => WorkerList | undefined): void {
    setLists((prev) => {
      const next = change(prev.get(workerId) ?? new Map())
      return next ? new Map(prev).set(workerId, next) : prev
    })
  }

  // The Automations of one account never show to the next one.
  onCleanup(onStorageAccountChange(() => batch(() => {
    arriving.clear()
    setLists(new Map())
    setVersions(new Map())
  })))

  const all = createMemo<readonly KnownAutomation[]>(() => [...lists().values()].flatMap(list => [...list.values()]))

  return {
    /**
     * Every Automation, also one that an agent deleted (`AUTOMATION_NEWS_DELETED`). Only Needs Attention shows such a one.
     * Reactive.
     */
    all,
    /** Reactive. */
    find: (automationId: string): KnownAutomation | undefined => {
      for (const list of lists().values()) {
        const known = list.get(automationId)
        if (known)
          return known
      }
      return undefined
    },
    /** The Automations that the runs of this one created, directly or through others, on every machine. Reactive. */
    familyOf: (automationId: string): readonly KnownAutomation[] => all().filter(({ automation }) =>
      automation.news !== AutomationNews.DELETED && automation.ancestors.some(ancestor => ancestor.automationId === automationId)),
    /**
     * Whether this browser saw the whole list of a Worker, now or before the machine went offline. Without it, nobody knows
     * whether the machine has an Automation. Reactive.
     */
    knowsListOf: (workerId: string): boolean => lists().has(workerId),
    /** Another number means that the runs of this Automation must be read again. Reactive. */
    runsVersion: (workerId: string, automationId: string): number =>
      (versions().get(workerId) ?? 0) + (versions().get(runsKey(workerId, automationId)) ?? 0),

    // ---- What the streams say ----

    /** A new stream opened. Its levels replace the whole list, but only once all of them are here. */
    beginList: (workerId: string): void => {
      arriving.set(workerId, new Map())
    },
    completeList: (workerId: string): void => {
      const levels = arriving.get(workerId)
      if (!levels)
        return
      arriving.delete(workerId)
      batch(() => {
        setList(workerId, list => new Map([...levels].map(([id, automation]) => [id, entryOf(list.get(id), workerId, true, automation)])))
        // No signal about the runs comes again.
        countUp(workerId)
      })
    },
    applyLevel: (workerId: string, automation: Automation): void => {
      const id = automation.automationId
      const levels = arriving.get(workerId)
      if (levels) {
        levels.set(id, automation)
        return
      }
      setList(workerId, (list) => {
        const known = list.get(id)
        const next = entryOf(known, workerId, true, automation)
        return next === known ? undefined : new Map(list).set(id, next)
      })
    },
    remove: (workerId: string, automationId: string): void => {
      const levels = arriving.get(workerId)
      if (levels) {
        levels.delete(automationId)
        return
      }
      setList(workerId, list => list.has(automationId) ? new Map([...list].filter(([id]) => id !== automationId)) : undefined)
    },
    runsChanged: (workerId: string, automationId: string): void => void countUp(runsKey(workerId, automationId)),
    /** The Worker sends nothing any more. Its last list stays. */
    markOffline: (workerId: string): void => {
      arriving.delete(workerId)
      setList(workerId, list => [...list.values()].some(({ online }) => online)
        ? new Map([...list].map(([id, known]) => [id, { ...known, online: false }]))
        : undefined)
    },
    /** Forget each Worker that the account does not have any more. */
    keepWorkers: (workerIds: ReadonlySet<string>): void => {
      setLists(prev => [...prev.keys()].every(id => workerIds.has(id)) ? prev : new Map([...prev].filter(([id]) => workerIds.has(id))))
    },
  }
}

export type AutomationsStore = ReturnType<typeof createAutomationsStore>

/** The one store of the app. */
export const automationsStore: AutomationsStore = createRoot(createAutomationsStore)

/**
 * When an event is due next, or undefined when nothing brings it up now. A look of a check that changes nothing sends no
 * level, so the next look after a moment that is over is this moment plus whole intervals.
 */
export function nextDueAt(event: AutomationEventState, now: Date): Date | undefined {
  if (!event.nextDueAt)
    return undefined
  const due = timestampDate(event.nextDueAt)
  const late = now.getTime() - due.getTime()
  if (event.kind.case !== 'check' || late < 0)
    return due
  const interval = event.kind.value.intervalSeconds * 1000
  return new Date(due.getTime() + (Math.floor(late / interval) + 1) * interval)
}

/** The main tab of the newest run that failed or reached its time limit, when the level before did not have this run yet. */
export function newFailedRunTab(before: Automation | undefined, { runAlerts }: Automation): string | undefined {
  const failed = (alerts: readonly AutomationRunAlert[]) =>
    alerts.filter(({ kind }) => kind === AutomationRunAlertKind.FAILED || kind === AutomationRunAlertKind.TIME_LIMIT)
  // The newest one stands first. An older one can come into the list when the user dismisses another one.
  const [newest] = failed(runAlerts)
  return failed(before?.runAlerts ?? []).some(({ runId }) => runId === newest?.runId)
    ? undefined
    : newest?.terminalId || newest?.agentIds[0]
}
