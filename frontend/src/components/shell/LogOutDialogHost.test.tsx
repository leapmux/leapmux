import type { LocalBusyWork } from '~/api/platformBridge'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { promptForLogOut } from '~/lib/logOutPrompt'
import { settle } from '~/test-support/async'
import { LogOutDialogHost } from './LogOutDialogHost'

const mocks = vi.hoisted(() => ({
  busyWork: null as LocalBusyWork | null,
  desktop: false,
}))
vi.mock('~/lib/localStopConfirm', () => ({
  inspectBusyWorkOfLocalWorker: async () => mocks.busyWork,
}))
vi.mock('~/lib/systemInfo', async importOriginal => ({
  ...await importOriginal<typeof import('~/lib/systemInfo')>(),
  isDesktopApp: () => mocks.desktop,
}))

const BUSY_WORK: LocalBusyWork = {
  agents: [
    {
      tabId: 'agent-1',
      title: 'Refactor auth',
      activeBackgroundTasks: [],
      activeChildAgents: [],
    },
  ],
  terminals: [
    {
      tabId: 'term-1',
      title: 'Dev server',
      processes: [
        { pid: 51234, name: 'node' },
      ],
      totalCount: 1,
    },
  ],
  computers: [],
  sideChats: [],
}

let live = new AbortController()

/** Open the dialog as a Log Out control does. */
async function open(dataAtLogOut: 'ask' | 'keep' | 'delete' = 'ask') {
  render(() => <LogOutDialogHost />)
  const answer = promptForLogOut(dataAtLogOut, live.signal)
  const dialog = await screen.findByRole('dialog', { name: 'Log Out' })
  return {
    answer,
    dialog: within(dialog),
  }
}

beforeEach(() => {
  live = new AbortController()
  mocks.busyWork = null
  mocks.desktop = false
})

describe('LogOutDialogHost', () => {
  it('says what stays in this browser, and offers the deletion turned off', async () => {
    const { dialog } = await open()

    expect(dialog.getByRole('heading', { name: 'Log Out' })).toBeInTheDocument()
    expect(dialog.getByText('LeapMux keeps some data of your account in this browser, so that you find it when you sign in again:')).toBeInTheDocument()
    expect(dialog.getAllByRole('listitem').map(item => item.textContent)).toEqual([
      'Messages that you wrote but did not send',
      'Closed tabs, and drafts of new tabs',
      'Titles of tabs, names of Workers, and usage numbers',
    ])
    const deleteData = dialog.getByRole('checkbox', { name: 'Also delete this data from this browser' })
    expect(deleteData).not.toBeChecked()
    expect(deleteData).toHaveAccessibleDescription(/You cannot get an unsent message back\./)
    expect(dialog.getByRole('checkbox', { name: 'Don\'t ask again' })).not.toBeChecked()
    expect(dialog.getByRole('button', { name: 'Cancel' })).toBeInTheDocument()
    expect(dialog.queryByTestId('local-stop-busy-list')).toBeNull()
  })

  it('answers with both checkboxes, and closes', async () => {
    const { answer, dialog } = await open()
    fireEvent.click(dialog.getByRole('checkbox', { name: 'Also delete this data from this browser' }))
    fireEvent.click(dialog.getByRole('checkbox', { name: 'Don\'t ask again' }))
    fireEvent.click(dialog.getByRole('button', { name: 'Log Out' }))

    await expect(answer).resolves.toEqual({ deleteData: true, remember: true })
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('keeps the data and asks again when the user only confirms, also with Enter', async () => {
    const { answer, dialog } = await open()
    fireEvent.keyDown(dialog.getByRole('checkbox', { name: 'Don\'t ask again' }), { key: 'Enter' })
    await expect(answer).resolves.toEqual({ deleteData: false, remember: false })
  })

  it('forgets the checkboxes of a cancelled dialog', async () => {
    const { answer, dialog } = await open()
    fireEvent.click(dialog.getByRole('checkbox', { name: 'Also delete this data from this browser' }))
    fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }))
    await expect(answer).resolves.toBeNull()

    const again = promptForLogOut('ask', live.signal)
    expect(await screen.findByRole('checkbox', { name: 'Also delete this data from this browser' })).not.toBeChecked()
    fireEvent.click(screen.getByRole('button', { name: 'Log Out' }))
    await expect(again).resolves.toEqual({ deleteData: false, remember: false })
  })

  it('names the app in LeapMux Desktop', async () => {
    mocks.desktop = true
    const { dialog } = await open()
    expect(dialog.getByRole('checkbox', { name: 'Also delete this data from this app' })).toBeInTheDocument()
    expect(dialog.queryByText(/this browser/)).toBeNull()
  })

  it('lists the work that stops in the same dialog, and then needs a second click', async () => {
    mocks.busyWork = BUSY_WORK
    const { answer, dialog } = await open()
    expect(dialog.getByText('Logging out stops work in 2 tabs:')).toBeInTheDocument()
    expect(dialog.getByText('This agent is still working. Logging out stops it.')).toBeInTheDocument()
    expect(dialog.getByTestId('log-out-data-question')).toBeInTheDocument()

    fireEvent.click(dialog.getByRole('checkbox', { name: 'Also delete this data from this browser' }))
    const confirm = dialog.getByRole('button', { name: 'Log Out Anyway' })
    fireEvent.click(confirm)
    expect(confirm).toHaveAccessibleName('Confirm?')
    fireEvent.click(confirm)
    await expect(answer).resolves.toEqual({ deleteData: true, remember: false })
  })

  it('asks when only a side chat still answers', async () => {
    mocks.busyWork = { agents: [], terminals: [], computers: [], sideChats: [
      { chatId: 'chat-1', title: 'Why does the retry wait twice?' },
    ] }
    const { dialog } = await open('keep')
    expect(dialog.getByText('Logging out stops work in 1 side chat:')).toBeInTheDocument()
    expect(dialog.getByText('Why does the retry wait twice?')).toBeInTheDocument()
    expect(dialog.getByText('This side chat is still answering. Logging out stops the answer.')).toBeInTheDocument()
    expect(dialog.getByRole('button', { name: 'Log Out Anyway' })).toBeInTheDocument()
  })

  it('asks only about the work when a choice is stored', async () => {
    mocks.busyWork = BUSY_WORK
    const { dialog } = await open('keep')
    expect(dialog.getByTestId('local-stop-busy-list')).toBeInTheDocument()
    expect(dialog.queryByTestId('log-out-data-question')).toBeNull()
    expect(dialog.queryByRole('checkbox')).toBeNull()
  })

  it('closes without an answer when the session ends', async () => {
    const { answer } = await open()
    live.abort()
    await expect(answer).resolves.toBeNull()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('settles the open question when it unmounts, and leaves no dialog to later sign-outs', async () => {
    const { answer } = await open()
    cleanup()
    await expect(answer).resolves.toBeNull()

    await expect(promptForLogOut('ask', live.signal)).resolves.toEqual({ deleteData: false, remember: false })
    await settle()
    expect(screen.queryByRole('dialog')).toBeNull()
  })
})
