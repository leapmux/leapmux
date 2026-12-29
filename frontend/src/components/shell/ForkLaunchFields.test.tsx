import type { ComponentProps } from 'solid-js'
import type { AgentLaunchFields } from './AgentLaunchFields'
import type { AgentTab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createEffect, createSignal, onCleanup } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { AgentActivityState, AgentInfoSchema, AgentProvider, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { deferred } from '~/test-support/async'
import { testLaunch } from '~/test-support/launch'
import { ForkLaunchFields } from './ForkLaunchFields'

const listAgents = vi.fn()
const innerRefresh = vi.fn(async () => {})
const validateLocation = () => undefined

vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    listAgents: (...args: unknown[]) => listAgents(...args),
  },
}))

/** The properties of the last launcher. */
let launcherProps!: ComponentProps<typeof AgentLaunchFields>
vi.mock('./AgentLaunchFields', () => ({
  AgentLaunchFields: (props: ComponentProps<typeof AgentLaunchFields>) => {
    // oxlint-disable-next-line solid/reactivity -- A test reads the properties of the launcher at each moment.
    launcherProps = props
    createEffect(() => {
      const register = props.refreshRef
      if (!register)
        return
      register(() => innerRefresh())
      onCleanup(() => register(undefined))
    })
    return (
      <>
        {props.header}
        <output aria-label="Fixed Worker">{props.fixedWorkerId?.()}</output>
        <output aria-label="Default Parent">{props.parentOptions?.defaultParentId ?? ''}</output>
        <p role="status" aria-label="Reason">{props.blockedReason?.()}</p>
        <button
          type="button"
          disabled={Boolean(props.blockedReason?.())}
          onClick={() => void props.onCreate({
            workerId: props.fixedWorkerId?.() ?? 'destination-worker',
            request: { launch: { workingDir: '/destination' } },
            onError: () => {},
          }, validateLocation)}
        >
          Submit
        </button>
      </>
    )
  },
}))

describe('ForkLaunchFields', () => {
  it('uses exact Worker activity and refreshes it before allowing a history fork after a live change', async () => {
    listAgents.mockReset()
    const first = deferred<unknown>()
    const second = deferred<unknown>()
    const third = deferred<unknown>()
    const fourth = deferred<unknown>()
    listAgents
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise)
      .mockReturnValueOnce(third.promise)
      .mockReturnValueOnce(fourth.promise)
    const reply = (activityState: AgentActivityState) => ({
      agents: [
        create(AgentInfoSchema, {
          id: 'source',
          workerId: 'source-worker',
          status: AgentStatus.ACTIVE,
          supportsFork: true,
          workingDir: '/source',
          forkCapabilities: { activeSource: true, storedSource: true },
          activityState,
          agentProvider: AgentProvider.CLAUDE_CODE,
        }),
      ],
    })
    const [activity, setActivity] = createSignal(AgentActivityState.IDLE)
    const source: AgentTab = {
      id: 'source',
      type: TabType.AGENT,
      workerId: 'source-worker',
      workspaceId: 'ws',
      tileId: 'tile',
      position: 'a',
      supportsFork: true,
      workingDir: '/source',
      agentStatus: AgentStatus.ACTIVE,
    }
    const onCreate = vi.fn(async () => true)
    const launch = testLaunch('agent', 'source-worker', '/source', 'source')
    render(() => (
      <ForkLaunchFields
        launch={launch}
        source={source}
        sourceActivity={activity()}
        tabs={() => [source]}
        repoGitStore={createRepoGitStore()}
        onCreate={onCreate}
      />
    ))
    const submit = screen.getByRole('button', { name: 'Submit' })
    expect(submit).toBeDisabled()
    first.resolve(reply(AgentActivityState.WAITING_FOR_USER))
    await waitFor(() => expect(screen.getByRole('status', { name: 'Reason' })).toHaveTextContent(/finish its work/))
    expect(submit).toBeDisabled()

    // The published WORKING level can outlive a completed turn.
    setActivity(AgentActivityState.WORKING)
    expect(submit).toBeDisabled()
    second.resolve(reply(AgentActivityState.IDLE))
    await waitFor(() => expect(submit).toBeEnabled())
    expect(screen.getByLabelText('Fixed Worker')).toHaveTextContent('source-worker')

    launch.edit({ workingDir: '/another' })
    await waitFor(() => expect(submit).toBeDisabled())
    expect(screen.getByRole('status', { name: 'Reason' })).toHaveTextContent(/source directory/)
    launch.edit({ workingDir: '/source/.' })
    await waitFor(() => expect(submit).toBeEnabled())

    // An older exact IDLE reply must not resolve the latest observation.
    setActivity(AgentActivityState.IDLE)
    setActivity(AgentActivityState.WAITING_FOR_USER)
    third.resolve(reply(AgentActivityState.IDLE))
    await waitFor(() => expect(listAgents).toHaveBeenCalledTimes(4))
    expect(submit).toBeDisabled()
    fourth.resolve(reply(AgentActivityState.WORKING))
    await waitFor(() => expect(screen.getByRole('status', { name: 'Reason' })).toHaveTextContent(/finish its work/))
    expect(submit).toBeDisabled()

    await fireEvent.click(screen.getByRole('radio', { name: 'Settings only' }))
    expect(submit).toBeEnabled()
    expect(screen.getByLabelText('Fixed Worker')).toBeEmptyDOMElement()
    await fireEvent.click(submit)
    expect(onCreate).toHaveBeenCalledWith(expect.objectContaining({
      workerId: 'destination-worker',
      request: expect.objectContaining({
        launch: expect.objectContaining({
          workingDir: '/destination',
        }),
        sessionSource: { case: undefined },
      }),
    }), validateLocation)
  })

  it('defaults parent to focusedTabId when eligible and falls back to source when focusedTabId is a viewer', () => {
    listAgents.mockReset()
    listAgents.mockResolvedValue({ agents: [] })
    const source: AgentTab = {
      type: TabType.AGENT,
      id: 'source-agent',
      workspaceId: 'ws-1',
      workerId: 'w-1',
      title: 'Source',
      parentTabId: '',
    }
    const otherShell = {
      type: TabType.TERMINAL,
      id: 'other-shell',
      workspaceId: 'ws-1',
      workerId: 'w-1',
      title: 'Other shell',
      parentTabId: '',
    } as const
    const imageViewer = {
      type: TabType.IMAGE,
      id: 'image-viewer',
      workspaceId: 'ws-1',
      workerId: 'w-1',
      title: 'Shot',
      parentTabId: '',
    } as const
    const [focusedId, setFocusedId] = createSignal<string | undefined>('other-shell')

    const launch = testLaunch('agent', 'source-worker', '/source', 'source')
    render(() => (
      <ForkLaunchFields
        launch={launch}
        source={source}
        sourceActivity={AgentActivityState.IDLE}
        tabs={() => [source, otherShell, imageViewer]}
        focusedTabId={focusedId()}
        repoGitStore={createRepoGitStore()}
        onCreate={() => Promise.resolve(true)}
      />
    ))

    expect(screen.getByLabelText('Default Parent')).toHaveTextContent('other-shell')
    setFocusedId('image-viewer')
    expect(screen.getByLabelText('Default Parent')).toHaveTextContent('source-agent')
  })

  it('does not re-fetch listAgents when an unrelated source tab field like title changes', async () => {
    listAgents.mockResolvedValue({
      agents: [
        create(AgentInfoSchema, {
          id: 'source',
          workerId: 'source-worker',
          status: AgentStatus.ACTIVE,
          supportsFork: true,
          activityState: AgentActivityState.IDLE,
          agentProvider: AgentProvider.CLAUDE_CODE,
        }),
      ],
    })
    const [title, setTitle] = createSignal('Initial title')
    const source = (): AgentTab => ({
      id: 'source',
      type: TabType.AGENT,
      workerId: 'source-worker',
      workspaceId: 'ws',
      tileId: 'tile',
      position: 'a',
      title: title(),
      supportsFork: true,
      workingDir: '/source',
      agentStatus: AgentStatus.ACTIVE,
    })

    const launch = testLaunch('agent', 'source-worker', '/source', 'source')
    render(() => (
      <ForkLaunchFields
        launch={launch}
        source={source()}
        sourceActivity={AgentActivityState.IDLE}
        tabs={() => [
          source(),
        ]}
        repoGitStore={createRepoGitStore()}
        onCreate={() => Promise.resolve(true)}
      />
    ))

    await waitFor(() => expect(listAgents).toHaveBeenCalledTimes(1))
    setTitle('Renamed title')
    await Promise.resolve()
    expect(listAgents).toHaveBeenCalledTimes(1)
  })

  it('refreshes both the source agent snapshot and inner agent fields via refreshRef', async () => {
    listAgents.mockReset()
    innerRefresh.mockReset()
    listAgents.mockResolvedValue({
      agents: [
        create(AgentInfoSchema, {
          id: 'source',
          workerId: 'source-worker',
          status: AgentStatus.ACTIVE,
          supportsFork: true,
          activityState: AgentActivityState.IDLE,
          agentProvider: AgentProvider.CLAUDE_CODE,
        }),
      ],
    })
    const source: AgentTab = {
      id: 'source',
      type: TabType.AGENT,
      workerId: 'source-worker',
      workspaceId: 'ws',
      tileId: 'tile',
      position: 'a',
      supportsFork: true,
      workingDir: '/source',
      agentStatus: AgentStatus.ACTIVE,
    }
    const launch = testLaunch('agent', 'source-worker', '/source', 'source')
    let refresh: (() => Promise<void>) | undefined
    render(() => (
      <ForkLaunchFields
        launch={launch}
        source={source}
        sourceActivity={AgentActivityState.IDLE}
        tabs={() => [source]}
        repoGitStore={createRepoGitStore()}
        refreshRef={(fn) => { refresh = fn }}
        onCreate={() => Promise.resolve(true)}
      />
    ))

    await waitFor(() => expect(listAgents).toHaveBeenCalledTimes(1))
    listAgents.mockClear()

    await refresh?.()

    expect(listAgents).toHaveBeenCalledTimes(1)
    expect(innerRefresh).toHaveBeenCalledTimes(1)
  })
})

describe('what a fork takes from the launcher', () => {
  const source: AgentTab = { type: TabType.AGENT, id: 'source', workspaceId: 'ws', workerId: 'source-worker', title: 'Source', parentTabId: '', supportsFork: true, workingDir: '/source', agentStatus: AgentStatus.ACTIVE }
  const answer = { agents: [create(AgentInfoSchema, { id: 'source', workerId: 'source-worker', status: AgentStatus.ACTIVE, supportsFork: true, workingDir: '/source', activityState: AgentActivityState.IDLE, agentProvider: AgentProvider.CLAUDE_CODE })] }
  async function open() {
    listAgents.mockReset()
    listAgents.mockResolvedValue(answer)
    const launch = testLaunch('agent', 'source-worker', '/source', 'source')
    render(() => <ForkLaunchFields launch={launch} source={source} sourceActivity={AgentActivityState.IDLE} tabs={() => [source]} repoGitStore={createRepoGitStore()} onCreate={() => Promise.resolve(true)} />)
    await waitFor(() => expect(screen.getByLabelText('Reason')).toBeEmptyDOMElement())
    return launch
  }

  it('states each difference with a property of its own', async () => {
    const launch = await open()
    expect(launcherProps).toMatchObject({ formTitle: 'Fork Agent', directorySupport: 'fork', providerLocked: true, resumable: false })
    const refreshSelected = vi.fn(async () => {})
    launcherProps.onRefreshProviders!(refreshSelected)
    expect(refreshSelected).toHaveBeenCalledOnce()
    fireEvent.click(screen.getByRole('radio', { name: 'Settings only' }))
    expect(launch.form.history).toBe(false)
    expect(launcherProps.directorySupport, 'a new session').toBeUndefined()
  })

  it('refuses a scratch folder with a copy of the history, and allows it without one', async () => {
    const launch = await open()
    launch.setScratch(true)
    expect(screen.getByLabelText('Reason')).toHaveTextContent('A copy of the conversation history cannot start in a scratch folder.')
    fireEvent.click(screen.getByRole('radio', { name: 'Settings only' }))
    launch.setScratch(true)
    expect(screen.getByLabelText('Reason')).toBeEmptyDOMElement()
  })
})
