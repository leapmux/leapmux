// @vitest-environment jsdom
import type { TabCreationOrigin } from './useTabCreation'
import type { DraftTab, LaunchMode } from '~/stores/draftTabs.store'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { withTestBridge } from '~/test-support/crdtBridge'
import { menuOptionLabels, pickMenuValue } from '~/test-support/menu'
import { withPreferences } from '~/test-support/preferencesProvider'
import { createTestTabCreation } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { launchShortcut, TabLauncher } from './TabLauncher'
import { useLauncher } from './useLauncher'

describe('TabLauncher', () => {
  it('respects Enter preferences and ignores IME, repeats, blank input and open pickers', () => {
    const send = (keys: KeyboardEventInit, plain = false, text = 'task', popup = false) => launchShortcut(new KeyboardEvent('keydown', { key: 'Enter', ...keys }), plain, text, popup)
    expect(send({})).toBe(false)
    expect(send({ ctrlKey: true })).toBe(true)
    expect(send({ metaKey: true })).toBe(true)
    expect(send({}, true)).toBe(true)
    expect(send({ shiftKey: true }, true)).toBe(false)
    expect(send({ ctrlKey: true, isComposing: true })).toBe(false)
    expect(send({ repeat: true }, true)).toBe(false)
    expect(send({}, true, '  ')).toBe(false)
    expect(send({}, true, 'task', true)).toBe(false)
  })
})

vi.mock('./AgentLaunchFields', () => ({
  AgentLaunchFields: () => <button type="button" data-testid="launch-agent">Send</button>,
}))
vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    fetchWorkerInfo: vi.fn(),
    getName: (id: string) => id,
  },
  shouldPrefetchOnline: () => false,
}))

afterEach(cleanup)

function setup(mode: LaunchMode, registry = true) {
  const [ready, setReady] = createSignal(true)
  const stores = createTestTabStores('ws-test')
  const repoGitStore = createRepoGitStore()
  const drafts = createDraftTabStore()
  const browser = vi.fn(async (_draft: DraftTab, _origin: TabCreationOrigin) => true)
  const launcher = useLauncher({
    drafts,
    view: stores.view,
    selection: stores.selection,
    layout: stores.layoutStore,
    activeWorkspace: () => 'ws-test',
    writable: () => true,
    ready,
    retry: vi.fn(),
    creation: createTestTabCreation(stores),
    browser,
    selectWorkspace: vi.fn(),
    selectTab: vi.fn(),
    openChildFile: vi.fn(),
    pins: createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      repoGit: repoGitStore,
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    }),
  })
  const tileId = stores.layoutStore.firstLeafIdFor('ws-test')!
  const seed = {
    mode,
    tileId,
    workspaceId: 'ws-test',
    workerId: 'host',
    workingDir: '/checkout',
  }
  const draft = mode === 'agent'
    ? drafts.empty(seed)
    : drafts.openDraft(seed)
  const workers = ['host', 'network', 'offline'].map(id => create(WorkerSchema, { id, online: id !== 'offline' }))
  const target = {
    workers: () => workers,
    sshGatewayWorkers: () => [],
    loaded: () => true,
    error: () => null,
    refetch: vi.fn(),
    openRegisterWorker: vi.fn(),
    openConnectSsh: vi.fn(),
  }
  const panel = () => <TabLauncher draft={draft} launcher={launcher} view={stores.view} repoGitStore={repoGitStore} activity={() => undefined} />
  render(withPreferences(() => registry
    ? <WorkerRegistryProvider registry={target}>{panel()}</WorkerRegistryProvider>
    : panel()))
  return {
    draft,
    setReady,
    drafts,
    browser,
    launcher,
    tileId,
  }
}

describe('launcher lifetime', () => {
  it('checks workspace access before retrying a frozen launch', () => withTestBridge(async () => {
    const { draft, drafts, setReady } = setup('agent')
    setReady(false)
    const send = vi.fn(async () => true)
    drafts.originFor(draft).onPrepared('pending', TabType.AGENT, 'host', send)
    drafts.fail(draft.id, 'retry', false)
    const retry = await screen.findByRole('button', { name: 'Retry same launch' })
    expect(retry).toBeDisabled()
    fireEvent.click(retry)
    expect(send).not.toHaveBeenCalled()
    setReady(true)
    fireEvent.click(retry)
    expect(send).toHaveBeenCalledOnce()
    expect(retry).toBeDisabled()
  }))

  it('consumes the Escape that opens a confirmation so it cannot dismiss that dialog', () => withTestBridge(() => {
    const { launcher } = setup('agent')
    const input = screen.getByTestId('launcher-prompt')
    fireEvent.input(input, {
      target: { value: 'keep this' },
    })
    const escape = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    input.dispatchEvent(escape)
    expect(launcher.confirmation()?.message).toContain('Discard')
    expect(escape.defaultPrevented).toBe(true)
  }))

  it('promotes a composing implicit draft without remounting the prompt or dispatching Enter', () => withTestBridge(() => {
    const { draft, drafts, tileId } = setup('agent')
    const input = screen.getByTestId('launcher-prompt')
    const submit = vi.fn()
    screen.getByTestId('launch-agent').addEventListener('click', submit)
    expect(drafts.stripForTile(tileId, [])).toHaveLength(0)
    fireEvent.compositionStart(input)
    fireEvent.input(input, {
      target: { value: '한글' },
    })
    fireEvent.keyDown(input, { key: 'Enter', ctrlKey: true })
    expect(submit).not.toHaveBeenCalled()
    fireEvent.compositionEnd(input)
    expect(screen.getByTestId('launcher-prompt')).toBe(input)
    expect(drafts.selected(tileId)).toBe(draft)
    expect(draft.forms.agent.prompt).toBe('한글')
    fireEvent.keyDown(input, { key: 'Enter', ctrlKey: true })
    expect(submit).toHaveBeenCalledOnce()
  }))

  it('keeps an offline Browser unsubmitted without a registry', () => withTestBridge(() => {
    const { browser } = setup('browser', false)
    const open = screen.getByRole('button', { name: 'Open' })
    expect(open).toBeDisabled()
    fireEvent.click(open)
    expect(browser).not.toHaveBeenCalled()
  }))

  it('uses only online endpoints and leaves a newer draft selected on late observation', () => withTestBridge(async () => {
    const { draft, drafts, launcher, browser, tileId } = setup('browser')
    await waitFor(() => expect(menuOptionLabels('new-browser-tab-network')).toEqual(['host', 'network']))
    pickMenuValue('new-browser-tab-network', 'network')
    fireEvent.input(screen.getByLabelText('URL'), {
      target: { value: 'https://example.org/path' },
    })
    expect(browser).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Open' }))
    expect(browser).toHaveBeenCalledOnce()
    const [submitted, origin] = browser.mock.calls[0]!
    expect(submitted.forms.browser).toMatchObject({
      workerId: 'host',
      networkWorkerId: 'network',
      workingDir: '/checkout',
      url: 'https://example.org/path',
    })
    expect(origin.draftOrigin?.tileId).toBe(tileId)
    origin.draftOrigin!.onPrepared('pending', TabType.BROWSER, 'host', vi.fn())
    launcher.close(draft)
    expect(drafts.pending()).toHaveLength(1)
    const next = launcher.open('browser', { workerId: 'network', workingDir: '/new' }, tileId)!
    expect(origin.draftOrigin?.isCurrent()).toBe(false)
    origin.onObserved?.()
    expect(drafts.pending()).toEqual([])
    expect(drafts.selected(tileId)).toBe(next)
    expect(next.forms.browser.workingDir).toBe('/new')
  }))
})
