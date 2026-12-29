import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { Tab } from '~/stores/tab.types'
import { render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { resetStorageAccountForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { CheckoutRef, CheckoutRefIcons, TabRef, WorkerDisplayScope, WorkerRef } from './EntityRef'

function makeRegistry(workerIds: string[]): WorkerRegistry {
  const workers = workerIds.map(id => ({ id, online: true }) as unknown as Worker)
  return {
    workers: () => workers,
    sshGatewayWorkers: () => [],
    loaded: () => true,
    error: () => null,
    refetch: async () => {},
    openRegisterWorker: () => {},
    openConnectSsh: () => {},
  }
}

function terminalTab(id: string, workerId: string): Tab {
  return {
    id,
    type: TabType.TERMINAL,
    title: 'zsh',
    workerId,
  } as Tab
}

describe('EntityRef components', () => {
  beforeEach(() => {
    resetStorageAccountForTests()
    setStorageAccountForTests('entity-ref-test')
    workerInfoStore.applyIdentity('w1', { name: 'GPU Box', icon: 'os:linux', color: WorkerColor.ORANGE })
    workerInfoStore.applyIdentity('w2', { name: 'Studio Mac', icon: 'os:macos', color: WorkerColor.TEAL })
  })

  afterEach(() => {
    resetStorageAccountForTests()
  })

  it('always shows WorkerIcon on WorkerRef even in single-Worker setups', () => {
    const { container } = render(() => (
      <WorkerRegistryProvider registry={makeRegistry(['w1'])}>
        <WorkerRef workerId="w1" />
      </WorkerRegistryProvider>
    ))
    expect(container.querySelector('[data-testid="worker-icon"]')).toBeTruthy()
    expect(container.textContent).toContain('GPU Box')
  })

  it('suppresses WorkerIcon on CheckoutRef and TabRef in single-Worker setups', () => {
    const { container } = render(() => (
      <WorkerRegistryProvider registry={makeRegistry(['w1'])}>
        <CheckoutRef kind="worktree" workerId="w1" label="feature/auth" />
        <TabRef tab={terminalTab('t1', 'w1')} label="zsh" />
      </WorkerRegistryProvider>
    ))
    expect(container.querySelector('[data-testid="worker-icon"]')).toBeNull()
    expect(container.querySelector('[data-testid="worktree-icon"]')).toBeTruthy()
  })

  it('shows WorkerIcon on CheckoutRef and TabRef in multi-Worker setups in [TypeIcon] [WorkerIcon] Label order', () => {
    const { container } = render(() => (
      <WorkerRegistryProvider registry={makeRegistry(['w1', 'w2'])}>
        <CheckoutRef kind="worktree" workerId="w1" label="feature/auth" data-testid="checkout" />
        <TabRef tab={terminalTab('t1', 'w2')} label="zsh" data-testid="tab" />
      </WorkerRegistryProvider>
    ))

    const checkoutSvgs = container.querySelectorAll('[data-testid="checkout"] svg')
    expect(checkoutSvgs).toHaveLength(2)
    expect(checkoutSvgs[0]!.getAttribute('data-testid')).toBe('worktree-icon')
    expect(checkoutSvgs[1]!.getAttribute('data-testid')).toBe('worker-icon')
    expect(checkoutSvgs[1]!.getAttribute('data-worker-icon')).toBe('os:linux')

    const tabSvgs = container.querySelectorAll('[data-testid="tab"] svg')
    expect(tabSvgs).toHaveLength(2)
    expect(tabSvgs[0]!.getAttribute('data-testid')).toBeNull() // Terminal TabTypeIcon first
    expect(tabSvgs[1]!.getAttribute('data-testid')).toBe('worker-icon') // WorkerIcon second
    expect(tabSvgs[1]!.getAttribute('data-worker-icon')).toBe('os:macos')
  })

  it.each([
    [TabType.USAGE, 'lucide-chart-column'],
    [TabType.ARTIFACTS, 'lucide-library'],
  ] as const)('keeps only the view icon for tab type %s even with a Worker override', (type, glyph) => {
    const tab: Tab = { type, id: 'view', workspaceId: 'ws', workerId: 'w1' }
    const { getByTestId } = render(() => (
      <WorkerRegistryProvider registry={makeRegistry(['w1', 'w2'])}>
        <TabRef tab={tab} data-testid="default" />
        <TabRef tab={tab} workerId="w2" showWorker data-testid="override" />
      </WorkerRegistryProvider>
    ))
    for (const row of [getByTestId('default'), getByTestId('override')]) {
      expect(row.querySelectorAll('svg')).toHaveLength(1)
      expect(row.querySelector('svg')).toHaveClass(glyph)
    }
  })

  it('updates the Worker icon when a mounted reference switches between an artifact and the Library', () => {
    const artifact: Tab = { type: TabType.ARTIFACT, id: 'item', workspaceId: 'ws' }
    const [tab, setTab] = createSignal<Tab>(artifact)
    const { getByTestId, queryByTestId } = render(() => (
      <WorkerRegistryProvider registry={makeRegistry(['w1', 'w2'])}>
        <TabRef tab={tab()} />
      </WorkerRegistryProvider>
    ))

    expect(queryByTestId('worker-icon')).toBeNull()
    setTab({ ...artifact, workerId: 'w1' })
    expect(getByTestId('worker-icon')).toHaveAttribute('data-worker-icon', 'os:linux')
    setTab({ type: TabType.ARTIFACTS, id: 'library', workspaceId: 'ws', workerId: 'w1' })
    expect(queryByTestId('worker-icon')).toBeNull()
    setTab({ ...artifact, workerId: 'w2' })
    expect(getByTestId('worker-icon')).toHaveAttribute('data-worker-icon', 'os:macos')
  })

  it.each([TabType.ARTIFACT, TabType.ARTIFACT_GROUP] as const)('keeps the source Worker on an artifact viewer of type %s', (type) => {
    const tab: Tab = { type, id: 'viewer', workspaceId: 'ws', workerId: 'w2' }
    const { getByTestId } = render(() => (
      <WorkerRegistryProvider registry={makeRegistry(['w1', 'w2'])}>
        <TabRef tab={tab} />
      </WorkerRegistryProvider>
    ))
    expect(getByTestId('worker-icon')).toHaveAttribute('data-worker-icon', 'os:macos')
  })

  it('deduplicates same-Worker child tabs inside WorkerDisplayScope while showing cross-Worker tabs', () => {
    const { container } = render(() => (
      <WorkerRegistryProvider registry={makeRegistry(['w1', 'w2'])}>
        <WorkerDisplayScope workerId="w1">
          <TabRef tab={terminalTab('t-same', 'w1')} label="Same Worker" data-testid="same-tab" />
          <TabRef tab={terminalTab('t-other', 'w2')} label="Other Worker" data-testid="other-tab" />
        </WorkerDisplayScope>
      </WorkerRegistryProvider>
    ))

    expect(container.querySelector('[data-testid="same-tab"] [data-testid="worker-icon"]')).toBeNull()
    const otherIcon = container.querySelector('[data-testid="other-tab"] [data-testid="worker-icon"]')
    expect(otherIcon).toBeTruthy()
    expect(otherIcon!.getAttribute('data-worker-icon')).toBe('os:macos')
  })

  it('omits role="img" and empty aria-label when CheckoutRefIcons receives an empty iconLabel', () => {
    const { container } = render(() => (
      <CheckoutRefIcons kind="folder" iconLabel="" size="sm" />
    ))
    const svg = container.querySelector('svg')!
    expect(svg.getAttribute('role')).toBeNull()
    expect(svg.getAttribute('aria-label')).toBeNull()
  })

  it('forwards closing to TabTypeIcon while keeping WorkerIcon visible on multi-Worker tabs', () => {
    const { container } = render(() => (
      <WorkerRegistryProvider registry={makeRegistry(['w1', 'w2'])}>
        <TabRef tab={terminalTab('t-closing', 'w2')} label="zsh" closing={true} data-testid="closing-tab" />
      </WorkerRegistryProvider>
    ))
    const svgs = container.querySelectorAll('[data-testid="closing-tab"] svg')
    expect(svgs).toHaveLength(2)
    expect(svgs[0]!.getAttribute('data-testid')).toBe('tab-closing-spinner')
    expect(svgs[1]!.getAttribute('data-testid')).toBe('worker-icon')
  })
})
