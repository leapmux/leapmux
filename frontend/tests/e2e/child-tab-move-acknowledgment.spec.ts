import type { Page, Route } from '@playwright/test'
import type { LayoutCommandEnvelope } from '../../src/generated/proto/leapmux/v1/layout_pb'
import { Buffer } from 'node:buffer'
import { create, fromBinary, fromJsonString, toBinary, toJsonString } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { deferred } from '~/test-support/async'
import {
  ExecuteLayoutCommandsRequestSchema,
  ExecuteLayoutCommandsResponseSchema,
  LayoutCommandRejectionReason,
  LayoutCommandResultSchema,
} from '../../src/generated/proto/leapmux/v1/layout_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { dragSidebarLeafTo } from './helpers/drag'
import { openLocalDraft } from './helpers/localDraft'
import { tabIdSelector } from './helpers/tabSelectors'
import { archiveWorkspaceViaUI, clickWorkspaceMenuItem, expandWorkspaceRow, loginViaToken, openWorkspace, sidebarLeaves, sidebarSectionHeader, tabById, workspaceRow } from './helpers/ui'
import { createGitRepo } from './helpers/worktree'

const moveTest = test.extend<{
  tabs: {
    workspace: string
    destination: string
    parent: string
    firstChild: string
    secondChild: string
  }
}>({
  tabs: async ({ page, leapmuxServer }, use) => {
    const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const workspace = await createWorkspaceViaAPI(hubUrl, adminToken, 'Child move source')
    const directory = createGitRepo(dataDir, `child-move-${workspace}`)
    const destination = await createWorkspaceViaAPI(hubUrl, adminToken, 'Child move destination')
    const openTerminal = async (title: string, args: string[]) => (await runCLI(cli, [
      'terminal',
      'open',
      '--worker',
      workerId,
      '--dir',
      directory,
      '--title',
      title,
      ...args,
    ]) as { id: string }).id
    const parent = await openTerminal('Moveable parent', ['--workspace', workspace])
    const firstChild = await openTerminal('First linked shell', ['--parent', parent])
    const secondChild = await openTerminal('Second linked shell', ['--parent', parent])
    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspace)
    await expandWorkspaceRow(page, workspace)
    await use({
      workspace,
      destination,
      parent,
      firstChild,
      secondChild,
    })
  },
})

function row(page: Page, workspace: string, tabId: string) {
  return sidebarLeaves(page, workspace).and(page.locator(tabIdSelector(tabId))).first()
}

function isDetachingWorkspaceMove(env: LayoutCommandEnvelope, tabId: string): boolean {
  const kind = env.command?.kind
  return kind?.case === 'moveTab'
    && kind.value.tab?.tabId === tabId
    && kind.value.clearSeparatedParents === true
}

function isParentWrite(env: LayoutCommandEnvelope, tabId: string, parentId: string): boolean {
  const kind = env.command?.kind
  return kind?.case === 'setTabParent'
    && kind.value.tab?.tabId === tabId
    && kind.value.parentTabId === parentId
}

async function holdTabMove(
  page: Page,
  match: (env: LayoutCommandEnvelope) => boolean,
  respond: (route: Route, commands: LayoutCommandEnvelope[]) => Promise<void>,
) {
  const submitted = deferred<void>()
  const release = deferred<void>()
  await page.route('**/leapmux.v1.LayoutService/ExecuteLayoutCommands', async (route) => {
    const request = route.request()
    const body = request.postDataBuffer()
    if (!body)
      throw new Error('The layout request has no body.')
    const message = request.headers()['content-type']?.includes('json')
      ? fromJsonString(ExecuteLayoutCommandsRequestSchema, body.toString('utf8'))
      : fromBinary(ExecuteLayoutCommandsRequestSchema, new Uint8Array(body))
    if (!message.commands.some(match)) {
      await route.continue()
      return
    }
    submitted.resolve()
    await release.promise
    await respond(route, message.commands)
  })
  return {
    submitted: submitted.promise,
    release: () => release.resolve(),
  }
}

moveTest('announces the two detached links only after the workspace move commits', async ({ page, tabs }) => {
  const { workspace, destination, parent, firstChild, secondChild } = tabs
  const local = await openLocalDraft(page, 'Keep text while the real parent moves')
  const firstRow = row(page, workspace, firstChild)
  const secondRow = row(page, workspace, secondChild)
  await expect(firstRow).toHaveAttribute('data-parent-tab-id', parent)
  await expect(secondRow).toHaveAttribute('data-parent-tab-id', parent)
  const notice = page.getByRole('status').filter({ hasText: 'Moving the tab detached 2 parent links.' })
  const move = await holdTabMove(
    page,
    env => isDetachingWorkspaceMove(env, parent),
    route => route.continue(),
  )
  try {
    await dragSidebarLeafTo(sidebarLeaves(page, workspace).and(page.locator(tabIdSelector(parent))), workspaceRow(page, destination))
    await expect(firstRow).not.toHaveAttribute('data-parent-tab-id', /./)
    await expect(secondRow).not.toHaveAttribute('data-parent-tab-id', /./)
    await move.submitted
    await expect(notice).toHaveCount(0)
    move.release()
    await expect(notice).toHaveCount(1)
    await expect(local).toHaveCount(1)
    await expect(tabById(page, parent)).toHaveCount(0)
  }
  finally {
    move.release()
  }
})

moveTest('announces consecutive identical reorders with distinct status children', async ({ page, tabs }) => {
  const { workspace, firstChild, secondChild } = tabs
  const first = row(page, workspace, firstChild)
  const second = row(page, workspace, secondChild)
  await expect(second).toHaveAccessibleName('Second linked shell')
  const notice = page.getByRole('status').filter({ hasText: 'Tab moved.' })
  await second.press('Alt+ArrowUp')
  await expect(notice).toBeVisible()
  const previous = await notice.locator('span').elementHandle()
  await first.press('Alt+ArrowUp')
  await expect.poll(() => previous!.evaluate(el => el.isConnected)).toBe(false)
  await expect(notice).toBeVisible()
  await expect(first).toBeFocused()
})

moveTest('reports no success when a repeated speculative reparent is refused', async ({ page, tabs }) => {
  const { workspace, parent, firstChild, secondChild } = tabs
  const moved = row(page, workspace, firstChild)
  const newParent = row(page, workspace, secondChild)
  await expect(moved).toHaveAttribute('data-parent-tab-id', parent)
  await expect(moved).toHaveAccessibleName('First linked shell')
  await expect(newParent).toHaveAccessibleName('Second linked shell')
  const dragToParent = async () => {
    await moved.scrollIntoViewIfNeeded()
    await newParent.scrollIntoViewIfNeeded()
    await expect(moved).toBeInViewport()
    await expect(newParent).toBeInViewport()
    await dragSidebarLeafTo(moved, newParent)
  }
  const notice = page.getByRole('status').filter({ hasText: 'First linked shell moved under Second linked shell.' })
  const move = await holdTabMove(
    page,
    env => isParentWrite(env, firstChild, secondChild),
    async (route, commands) => {
      const response = create(ExecuteLayoutCommandsResponseSchema, {
        results: commands.map(env => create(LayoutCommandResultSchema, {
          clientSeq: env.clientSeq,
          idempotencyKey: env.idempotencyKey,
          outcome: {
            case: 'rejected',
            value: { reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE },
          },
        })),
      })
      const contentType = route.request().headers()['content-type'] ?? 'application/proto'
      await route.fulfill({
        status: 200,
        contentType,
        body: contentType.includes('json')
          ? toJsonString(ExecuteLayoutCommandsResponseSchema, response)
          : Buffer.from(toBinary(ExecuteLayoutCommandsResponseSchema, response)),
      })
    },
  )
  try {
    await dragToParent()
    await expect(moved).toHaveAttribute('data-parent-tab-id', secondChild)
    await move.submitted
    await dragToParent()
    await expect(notice).toHaveCount(0)
    move.release()
    await expect(moved).toHaveAttribute('data-parent-tab-id', parent)
    await expect(notice).toHaveCount(0)
  }
  finally {
    move.release()
  }
})

moveTest('refuses sidebar reparent while the workspace is archived', async ({ page, leapmuxServer, tabs }) => {
  const { workspace, parent, firstChild, secondChild } = tabs
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const canonicalParents = async () => {
    const { tabs } = await runCLI(cli, [
      'tab',
      'list',
      '--workspace',
      workspace,
    ]) as {
      tabs: { id: string, parent_tab_id: string }[]
    }
    return tabs.map(tab => [tab.id, tab.parent_tab_id]).sort()
  }
  const original = await canonicalParents()
  expect(original).toEqual(expect.arrayContaining([
    [firstChild, parent],
    [secondChild, parent],
  ]))
  const moved = row(page, workspace, firstChild)
  const sibling = row(page, workspace, secondChild)
  const dragOntoSibling = async (whileHeld: () => Promise<void>) => {
    await moved.scrollIntoViewIfNeeded()
    await sibling.scrollIntoViewIfNeeded()
    await expect(moved).toBeInViewport()
    await expect(sibling).toBeInViewport()
    await dragSidebarLeafTo(moved, sibling, false, whileHeld)
  }

  // An archived workspace lists its tabs, and its rows offer no destination to a drag.
  await archiveWorkspaceViaUI(page, workspace)
  await expect(sidebarSectionHeader(page, 'workspaces_archived').getByTestId(`workspace-item-${workspace}`)).toBeVisible()
  await expandWorkspaceRow(page, workspace)
  await expect(moved).toHaveAttribute('data-parent-tab-id', parent)
  await dragOntoSibling(async () => {
    await expect(sibling).not.toHaveAttribute('data-parent-drop', /./)
  })
  await expect(moved).toHaveAttribute('data-parent-tab-id', parent)
  expect(await canonicalParents()).toEqual(original)

  // The same drop moves the tab once the workspace is mutable again.
  await clickWorkspaceMenuItem(page, workspace, 'Unarchive')
  await expect(sidebarSectionHeader(page, 'workspaces_in_progress').getByTestId(`workspace-item-${workspace}`)).toBeVisible()
  await expandWorkspaceRow(page, workspace)
  await dragOntoSibling(async () => {
    await expect(sibling).toHaveAttribute('data-parent-drop', 'true')
  })
  await expect(page.getByRole('status').filter({ hasText: 'First linked shell moved under Second linked shell.' })).toBeVisible()
  await expect(moved).toHaveAttribute('data-parent-tab-id', secondChild)
  expect(await canonicalParents()).toEqual([
    ...original.filter(([id]) => id !== firstChild),
    [firstChild, secondChild],
  ].sort())
})
