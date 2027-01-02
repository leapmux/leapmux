import type { LocalStopIntent } from './LocalStopConfirmDialog'
import type { LocalBusyWork } from '~/api/platformBridge'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { LocalStopConfirmDialog } from './LocalStopConfirmDialog'

afterEach(cleanup)

const sampleBusyWork: LocalBusyWork = {
  agents: [
    {
      tabId: 'agent-1',
      title: 'Refactor auth',
      activeBackgroundTasks: ['Run unit tests'],
      activeChildAgents: ['Codebase reviewer'],
    },
  ],
  terminals: [
    {
      tabId: 'term-1',
      title: 'Dev server',
      processes: [
        { pid: 51234, name: 'node' },
        { pid: 51240, name: 'esbuild' },
      ],
      totalCount: 2,
    },
  ],
  computers: [],
  sideChats: [],
}

describe('LocalStopConfirmDialog', () => {
  it('renders quit intent title, lead, and details for busy agents and terminals', () => {
    render(() => (
      <LocalStopConfirmDialog
        intent="quit"
        busyWork={sampleBusyWork}
        onConfirm={vi.fn()}
        onCancel={vi.fn()}
      />
    ))

    expect(screen.getByText('Quit LeapMux')).toBeInTheDocument()
    expect(screen.getByText('Quitting stops work in 2 tabs:')).toBeInTheDocument()
    expect(screen.getByText('Refactor auth')).toBeInTheDocument()
    expect(screen.getByText('This agent is still working. Quitting stops it.')).toBeInTheDocument()
    expect(within(screen.getByTestId('busy-background-tasks')).getByText('Run unit tests')).toBeInTheDocument()
    expect(within(screen.getByTestId('busy-child-activities')).getByText('Codebase reviewer')).toBeInTheDocument()
    expect(screen.getByText('Dev server')).toBeInTheDocument()
    expect(screen.getByText('2 processes still run in this terminal. Quitting stops them.')).toBeInTheDocument()
    expect(screen.getByText('node (pid 51234)')).toBeInTheDocument()
    expect(screen.getByText('esbuild (pid 51240)')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Quit Anyway' })).toBeInTheDocument()
  })

  it('renders switch-mode intent wording and falls back to Agent and Terminal for empty titles', () => {
    render(() => (
      <LocalStopConfirmDialog
        intent="switch-mode"
        busyWork={{
          agents: [
            {
              tabId: 'agent-empty',
              title: '',
              activeBackgroundTasks: [],
              activeChildAgents: [],
            },
          ],
          terminals: [
            {
              tabId: 'term-empty',
              title: '',
              processes: [
                { pid: 41200, name: 'vite' },
              ],
              totalCount: 1,
            },
          ],
          computers: [],
          sideChats: [],
        }}
        onConfirm={vi.fn()}
        onCancel={vi.fn()}
      />
    ))

    expect(screen.getByText('Switch Mode')).toBeInTheDocument()
    expect(screen.getByText('Switching mode stops work in 2 tabs:')).toBeInTheDocument()
    expect(screen.getByText('Agent')).toBeInTheDocument()
    expect(screen.getByText('Terminal')).toBeInTheDocument()
    expect(screen.getByText('This agent is still working. Switching mode stops it.')).toBeInTheDocument()
    expect(screen.getByText('1 process still runs in this terminal. Switching mode stops it.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Switch Mode Anyway' })).toBeInTheDocument()
  })

  it('renders the stop-worker intent title, lead, and confirm label', () => {
    const singleAgent: LocalBusyWork = {
      agents: [
        {
          tabId: 'agent-build',
          title: 'Build agent',
          activeBackgroundTasks: [],
          activeChildAgents: [],
        },
      ],
      terminals: [],
      computers: [],
      sideChats: [],
    }

    render(() => (
      <LocalStopConfirmDialog
        intent="stop-worker"
        busyWork={singleAgent}
        onConfirm={vi.fn()}
        onCancel={vi.fn()}
      />
    ))
    expect(screen.getByRole('heading', { name: 'Stop Local Worker' })).toBeInTheDocument()
    expect(screen.getByText('Stopping the local Worker stops work in 1 tab:')).toBeInTheDocument()
    expect(screen.getByText('This agent is still working. Stopping the local Worker stops it.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Stop Local Worker Anyway' })).toBeInTheDocument()
  })

  it.each<[LocalStopIntent, string, string]>([
    ['quit', 'Quitting stops work in 1 side chat:', 'Quitting stops the answer.'],
    ['switch-mode', 'Switching mode stops work in 1 side chat:', 'Switching mode stops the answer.'],
    ['stop-worker', 'Stopping the local Worker stops work in 1 side chat:', 'Stopping the local Worker stops the answer.'],
  ])('lists a side chat as its own kind for %s', (intent, lead, consequence) => {
    render(() => (
      <LocalStopConfirmDialog
        intent={intent}
        busyWork={{
          agents: [],
          terminals: [],
          computers: [],
          sideChats: [
            { chatId: 'chat-1', title: 'Why does the retry wait twice?' },
          ],
        }}
        onConfirm={vi.fn()}
        onCancel={vi.fn()}
      />
    ))
    expect(screen.getByText(lead)).toBeInTheDocument()
    expect(screen.getByText('Why does the retry wait twice?')).toBeInTheDocument()
    expect(screen.getByText(`This side chat is still answering. ${consequence}`)).toBeInTheDocument()
  })

  it('counts a recorded virtual desktop once and keeps saved recordings on quit', () => {
    render(() => (
      <LocalStopConfirmDialog
        intent="quit"
        busyWork={{
          agents: [],
          terminals: [],
          sideChats: [],
          computers: [{ tabId: 'v', title: 'Virtual 2', applications: true, recording: true }],
        }}
        onConfirm={vi.fn()}
        onCancel={vi.fn()}
      />
    ))
    expect(screen.getByText('Quitting stops work in 1 tab:')).toBeInTheDocument()
    const list = screen.getByTestId('local-stop-busy-list')
    expect(list).toHaveTextContent('Virtual 2')
    expect(list).toHaveTextContent('unsaved work is lost. The recording stops.')
    expect(list).not.toHaveTextContent('deletes')
  })

  it('counts the tabs and the side chats separately, and lists the side chats last', () => {
    render(() => (
      <LocalStopConfirmDialog
        intent="quit"
        busyWork={{
          ...sampleBusyWork,
          computers: [],
          sideChats: [
            { chatId: 'chat-1', title: 'Why does the retry wait twice?' },
            { chatId: 'chat-2', title: '' },
          ],
        }}
        onConfirm={vi.fn()}
        onCancel={vi.fn()}
      />
    ))
    expect(screen.getByText('Quitting stops work in 2 tabs and 2 side chats:')).toBeInTheDocument()
    const titles = screen.getByTestId('local-stop-busy-list').querySelectorAll('strong')
    expect([...titles].map(title => title.textContent)).toEqual([
      'Refactor auth',
      'Dev server',
      'Why does the retry wait twice?',
      'Side Chat',
    ])
  })

  it('requires two clicks to confirm and calls onCancel on cancel', () => {
    const onConfirm = vi.fn()
    const onCancel = vi.fn()
    render(() => (
      <LocalStopConfirmDialog
        intent="quit"
        busyWork={sampleBusyWork}
        onConfirm={onConfirm}
        onCancel={onCancel}
      />
    ))

    fireEvent.click(screen.getByRole('button', { name: 'Quit Anyway' }))
    expect(onConfirm).not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Confirm?' })).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Confirm?' }))
    expect(onConfirm).toHaveBeenCalledOnce()
    expect(onCancel).not.toHaveBeenCalled()

    cleanup()

    const onConfirmSecond = vi.fn()
    const onCancelSecond = vi.fn()
    render(() => (
      <LocalStopConfirmDialog
        intent="quit"
        busyWork={sampleBusyWork}
        onConfirm={onConfirmSecond}
        onCancel={onCancelSecond}
      />
    ))

    fireEvent.click(screen.getByTestId('local-stop-confirm-cancel'))
    expect(onCancelSecond).toHaveBeenCalledOnce()
    expect(onConfirmSecond).not.toHaveBeenCalled()
  })
})
