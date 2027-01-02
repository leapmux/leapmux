import type { LogOutAnswer, LogOutPrompter } from './logOutPrompt'
import type { LocalBusyWork } from '~/api/platformBridge'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { promptForLogOut, setLogOutPrompter } from './logOutPrompt'

const inspectBusyWork = vi.hoisted(() => vi.fn<(action: string) => Promise<LocalBusyWork | null>>())
vi.mock('~/lib/localStopConfirm', () => ({
  inspectBusyWorkOfLocalWorker: inspectBusyWork,
}))

const busyWork: LocalBusyWork = {
  agents: [
    {
      tabId: 'agent-1',
      title: 'Refactor auth',
      activeBackgroundTasks: [],
      activeChildAgents: [],
    },
  ],
  terminals: [],
  computers: [],
  sideChats: [],
}

const DELETE_ONCE: LogOutAnswer = { deleteData: true, remember: false }
const KEEP_ONCE: LogOutAnswer = { deleteData: false, remember: false }

let live = new AbortController()

function registerPrompter(answer: LogOutAnswer | null) {
  const prompter = vi.fn<LogOutPrompter>(async () => answer)
  setLogOutPrompter(prompter)
  return prompter
}

beforeEach(() => {
  live = new AbortController()
  inspectBusyWork.mockReset().mockResolvedValue(null)
})

afterEach(() => setLogOutPrompter(null))

describe('promptForLogOut', () => {
  it('asks about the data while no choice is stored, and passes the answer through', async () => {
    const answer: LogOutAnswer = { deleteData: true, remember: true }
    const prompter = registerPrompter(answer)

    await expect(promptForLogOut('ask', live.signal)).resolves.toEqual(answer)
    expect(prompter).toHaveBeenCalledExactlyOnceWith({ busyWork: null, asksAboutData: true }, live.signal)
  })

  it('applies a stored choice without a dialog', async () => {
    const prompter = registerPrompter(null)

    await expect(promptForLogOut('delete', live.signal)).resolves.toEqual(DELETE_ONCE)
    await expect(promptForLogOut('keep', live.signal)).resolves.toEqual(KEEP_ONCE)
    expect(prompter).not.toHaveBeenCalled()
  })

  it('still warns about running work when a choice is stored, and then applies that choice', async () => {
    inspectBusyWork.mockResolvedValue(busyWork)
    // The dialog shows no checkbox then, so it cannot state the stored choice.
    const prompter = registerPrompter(KEEP_ONCE)

    await expect(promptForLogOut('delete', live.signal)).resolves.toEqual(DELETE_ONCE)
    expect(prompter).toHaveBeenCalledExactlyOnceWith({ busyWork, asksAboutData: false }, live.signal)
    expect(inspectBusyWork).toHaveBeenCalledWith('logout')
  })

  it('answers null when the user cancels', async () => {
    registerPrompter(null)
    await expect(promptForLogOut('ask', live.signal)).resolves.toBeNull()

    inspectBusyWork.mockResolvedValue(busyWork)
    await expect(promptForLogOut('delete', live.signal)).resolves.toBeNull()
  })

  it('signs out and keeps the data when no dialog can open', async () => {
    await expect(promptForLogOut('ask', live.signal)).resolves.toEqual(KEEP_ONCE)

    setLogOutPrompter(async () => {
      throw new Error('render failed')
    })
    await expect(promptForLogOut('ask', live.signal)).resolves.toEqual(KEEP_ONCE)
    setLogOutPrompter(() => {
      throw new Error('render failed at once')
    })
    await expect(promptForLogOut('ask', live.signal)).resolves.toEqual(KEEP_ONCE)
  })

  it('asks nothing when the session ends during the inspection', async () => {
    const inspection = deferred<LocalBusyWork | null>()
    inspectBusyWork.mockReturnValueOnce(inspection.promise)
    const prompter = registerPrompter(DELETE_ONCE)

    const answer = promptForLogOut('ask', live.signal)
    live.abort()
    inspection.resolve(busyWork)

    await expect(answer).resolves.toBeNull()
    expect(prompter).not.toHaveBeenCalled()
  })
})
