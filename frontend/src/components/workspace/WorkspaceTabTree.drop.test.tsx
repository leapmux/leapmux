import type { Component } from 'solid-js'
import type { Tab } from '~/stores/tab.types'
import { render, screen } from '@solidjs/testing-library'
import { DragDropProvider, useDragDropContext } from '@thisbeyond/solid-dnd'
import { createSignal } from 'solid-js'
import { expect, it, vi } from 'vitest'
import { SIDEBAR_TOP_LEVEL_PREFIX } from '~/components/shell/sectionDragUtils'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { CheckoutPinsContext, createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { withPreferences } from '~/test-support/preferencesProvider'
import { TestWorkspaceTabTree } from '~/test-support/TestWorkspaceTabTree'
import { directoryPlaceKey } from './branchKeys'

it('registers a populated place with the drag provider until its last tab leaves', async () => {
  const workspaceId = 'workspace'
  const workerId = 'worker'
  const path = '/docs'
  const tab: Tab = {
    id: 'tab',
    type: TabType.TERMINAL,
    workspaceId,
    workerId,
    workingDir: path,
  }
  const [tabs, setTabs] = createSignal<Tab[]>([tab])
  const dropId = `${SIDEBAR_TOP_LEVEL_PREFIX}${workspaceId}:${directoryPlaceKey(workerId, path)}`
  let registered = () => undefined as HTMLElement | undefined
  const ObserveDrop: Component = () => {
    const [state] = useDragDropContext()!
    registered = () => state.droppables[dropId]?.node
    return null
  }
  render(withPreferences(() => {
    const repoGitStore = createRepoGitStore()
    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: () => false,
      repoGit: repoGitStore,
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    pins.forWorkspace = () => [
      {
        pinId: 'pin',
        workerId,
        path,
        state: 'ready',
      },
    ]
    return (
      <DragDropProvider>
        <ObserveDrop />
        <CheckoutPinsContext.Provider value={pins}>
          <TestWorkspaceTabTree
            tabs={tabs()}
            workspaceId={workspaceId}
            activeTabKey={null}
            onTabClick={vi.fn()}
            repoGitStore={repoGitStore}
            isLocalWorkerFn={() => false}
            isWorkerStreamOnline={() => true}
          />
        </CheckoutPinsContext.Provider>
      </DragDropProvider>
    )
  }))

  const row = screen.getByTestId('tab-tree-directory-group')
  expect(registered()).toBe(row)
  setTabs([])
  // The drag provider removes registrations in a microtask.
  await Promise.resolve()
  expect(screen.getByTestId('tab-tree-directory-group')).toBe(row)
  expect(registered()).toBeUndefined()
  setTabs([tab])
  expect(screen.getByTestId('tab-tree-directory-group')).toBe(row)
  expect(registered()).toBe(row)
})
