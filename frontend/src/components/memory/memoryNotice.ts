import type { AccountStoreMachine } from '~/generated/proto/leapmux/v1/account_store_pb'
import type { MemoryStatus } from '~/stores/memory.store'
import { formatLocalDateTime } from '~/lib/dateFormat'
import { anyOf, machineName } from './memoryNames'

/** Why the view shows less than the user has, or why it cannot save. */
export interface MemoryNotice {
  text: string
  /** The read failed, so the user can start it again. */
  retry?: boolean
}

export const NO_MACHINE = 'No machine is online.'

/** "14:02" on the same day, and the whole date otherwise. */
function clockTime(date: Date, now: Date): string {
  return date.toDateString() === now.toDateString()
    ? date.toLocaleTimeString('en-US', { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
    : formatLocalDateTime(date)
}

/** The machines that can give a copy to `workerId`. */
function sourcesFor(workerId: string, machines: readonly AccountStoreMachine[]): string[] {
  return machines.filter(machine => machine.hasCopy && !machine.keyChanged && machine.workerId !== workerId).map(machine => machineName(machine.workerId))
}

/** What the view says above the entries. Nothing while everything is right, and while it loads. */
export function noticeOf(status: MemoryStatus, machines: readonly AccountStoreMachine[], now = new Date()): MemoryNotice | undefined {
  switch (status.kind) {
    case 'loading':
    case 'loaded':
      return undefined
    case 'failed':
      return { text: `LeapMux could not load the memory from ${machineName(status.workerId)}. ${status.reason}`, retry: true }
    case 'offline':
      return {
        text: status.since
          ? `No machine is online, so you can only read. The entries below are from ${clockTime(status.since, now)}. Start one of your machines to change them.`
          : 'No machine is online. Your machines keep the memory, so start one of them to read it.',
      }
    case 'waiting': {
      const name = machineName(status.workerId)
      const sources = sourcesFor(status.workerId, machines)
      const online = sources.length === 1
        ? 'it is online'
        : 'one of them is online'
      if (status.first) {
        return {
          text: [
            `${name} waits for its first copy.`,
            sources.length > 0 && `It comes from ${anyOf(sources)} as soon as ${online}.`,
            `What you add now is saved on ${name} until then.`,
          ].filter(Boolean).join(' '),
        }
      }
      return {
        text: `${name} gets the last changes as soon as ${sources.length > 0
          ? `${anyOf(sources)} is online`
          : 'another machine is online'}. The entries below can be out of date.`,
      }
    }
  }
}

/** Why no entry can change now. `add` asks for a new entry, which a machine without a copy can keep. */
export function blockOf(status: MemoryStatus, add = false): string | undefined {
  switch (status.kind) {
    case 'loaded':
    case 'failed':
      return undefined
    case 'loading':
      return 'The memory did not load yet.'
    case 'offline':
      return NO_MACHINE
    case 'waiting':
      return add
        ? undefined
        : `${machineName(status.workerId)} waits for ${status.first
          ? 'its first copy'
          : 'the last changes'}.`
  }
}

/** The only machine that has the memory. Undefined when a second one has it, or when nobody knows. */
export function onlyMachine(machines: readonly AccountStoreMachine[]): string | undefined {
  const holders = machines.filter(machine => machine.hasCopy)
  return holders.length === 1
    ? machineName(holders[0]!.workerId)
    : undefined
}
