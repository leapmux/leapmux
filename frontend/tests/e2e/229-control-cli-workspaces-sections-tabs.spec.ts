/**
 * End-to-end coverage for tree, section, workspace, tab, notify, and
 * notification CLI commands against a live Hub, Worker, and browser UI:
 *
 *   tree, show,
 *   section list|move,
 *   workspace list|get|create|rename|archive|unarchive|move|delete|export|apply,
 *   tab list|get|close|rename|move|reveal|status set|status list|status clear,
 *   notify, notification send|list|clear.
 */

import type { Page } from '@playwright/test'
import { existsSync, readFileSync, realpathSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { CLIError, mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { boxCenter, mouseDragOnto } from './helpers/drag'
import { withExtraClients } from './helpers/multiClient'
import { nativeAgentById } from './helpers/nativeScenario'
import { createTestDirectory } from './helpers/runDirectory'
import { expectToastRecorded } from './helpers/toast'
import { loginViaToken, openWorkspace, reopenEmptyWorkspace, sidebarSectionHeader, tabById, workspaceRow, workspaceRowTitle } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'

test.describe('control CLI workspaces, sections, tabs, and notifications', () => {
  test('applies ordered agent directories and fresh Scratch from JSON and YAML templates', async ({ leapmuxServer: server }) => {
    const cli = await mintCLITokenForAdmin(server)
    const primary = createTestDirectory('template-primary-')
    const firstExtra = createTestDirectory('template-first-extra-')
    const secondExtra = createTestDirectory('template-second-extra-')
    const dir = createTestDirectory('workspace-apply-')
    const paths = [firstExtra, secondExtra]
    const tabs = [
      {
        type: 'agent',
        provider: 'claude',
        worker_id: 'worker-to-override',
        title: 'Project',
        working_dir: primary,
        additional_dirs: paths,
      },
      {
        type: 'agent',
        provider: 'claude',
        worker_id: 'worker-to-override',
        title: 'Scratch',
        scratch: true,
      },
    ]
    const json = join(dir, 'template.json')
    const yaml = join(dir, 'template.yaml')
    writeFileSync(json, JSON.stringify({ tabs }))
    writeFileSync(yaml, [
      'tabs:',
      ...tabs.map(tab => `  - ${JSON.stringify(tab)}`),
      '',
    ].join('\n'))
    const scratchPaths: string[] = []

    for (const template of [json, yaml]) {
      const applied = await runCLI(cli, [
        'workspace',
        'apply',
        template,
        '--worker',
        `id:${server.workerId}`,
      ]) as { workspace_id: string, tabs: { id: string, worker_id: string }[] }
      expect(applied.tabs.map(tab => tab.worker_id)).toEqual([server.workerId, server.workerId])
      await waitForAgentStartupViaAPI(server.hubUrl, server.adminToken, server.workerId, applied.workspace_id, 2)
      const project = await nativeAgentById({ leapmuxServer: server }, applied.tabs[0]!.id)
      const scratch = await nativeAgentById({ leapmuxServer: server }, applied.tabs[1]!.id)
      expect(project?.workingDir).toBe(realpathSync(primary))
      expect(project?.additionalDirs).toEqual(paths.map(path => realpathSync(path)))
      expect(scratch?.scratchId).toMatch(/^[a-z0-9]{48}$/i)
      expect(scratch?.workingDir).toBeTruthy()
      const scratchPath = scratch!.workingDir
      writeFileSync(join(scratchPath, 'retained.txt'), template)
      scratchPaths.push(scratchPath)
      const exported = join(dir, `export-${scratchPaths.length}.json`)
      await runCLI(cli, [
        'workspace',
        'export',
        applied.workspace_id,
        '--style',
        'json',
        '--output',
        exported,
      ])
      const content = readFileSync(exported, 'utf8')
      expect(JSON.parse(content).tabs).toContainEqual(expect.objectContaining({ type: 'agent', scratch: true }))
      expect(content).not.toContain(scratchPath)
      expect(content).not.toContain(scratch!.scratchId)
      await runCLI(cli, ['workspace', 'delete', applied.workspace_id])
      expect(readFileSync(join(scratchPath, 'retained.txt'), 'utf8')).toBe(template)
    }
    expect(new Set(scratchPaths).size).toBe(2)
  })

  test('rejects invalid second tabs before applying a workspace and reports later Worker refusal', async ({ leapmuxServer: server }) => {
    const cli = await mintCLITokenForAdmin(server)
    const file = join(createTestDirectory('invalid-workspace-apply-'), 'template.json')
    const primary = createTestDirectory('template-working-dir-')
    const extra = createTestDirectory('template-extra-dir-')
    const title = 'CLI partial directory template'
    const first = {
      type: 'agent',
      provider: 'claude',
      title: 'Earlier agent',
      scratch: true,
    }
    const second = { type: 'agent', provider: 'claude', working_dir: primary }
    const workspaceIDs = async () => (await runCLI(cli, ['workspace', 'list']) as {
      workspaces: { id: string, title: string }[]
    }).workspaces
    const before = await workspaceIDs()
    writeFileSync(file, JSON.stringify({
      title,
      tabs: [
        first,
        {
          ...second,
          additional_dirs: [extra, `${extra}/.`],
        },
      ],
    }))
    await expect(runCLI(cli, [
      'workspace',
      'apply',
      file,
      '--worker',
      server.workerId,
    ])).rejects.toMatchObject({
      code: 'usage',
      message: expect.stringContaining('tabs[1]'),
    })
    expect(await workspaceIDs()).toEqual(before)

    writeFileSync(file, JSON.stringify({
      title,
      tabs: [
        first,
        { ...second, permission_mode: 'invalid-mode' },
      ],
    }))
    const partial: unknown = await runCLI(cli, [
      'workspace',
      'apply',
      file,
      '--worker',
      server.workerId,
    ]).then(() => undefined, (error: unknown) => error)
    expect(partial).toBeInstanceOf(CLIError)
    expect((partial as CLIError).message).toContain('opened 1/2 tab(s), but tabs[1] failed')
    expect((partial as CLIError).message).toContain('invalid-mode')
    const created = (await workspaceIDs()).find(workspace => workspace.title === title)
    expect(created).toBeDefined()
    expect((partial as CLIError).hints).toContain(`inspect workspace with "leapmux tab list --workspace ${created!.id}"`)
    const agents = await waitForAgentStartupViaAPI(server.hubUrl, server.adminToken, server.workerId, created!.id)
    expect(agents.map(agent => agent.title)).toEqual(['Earlier agent'])
    await runCLI(cli, ['workspace', 'delete', created!.id])
  })

  test('syncs the order of explicit and implicit Workspaces rows across clients', async ({ browser, page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const create = async (title: string) => (await runCLI(cli, ['workspace', 'create', title]) as { id: string }).id
    const first = await create('Unassigned first')
    const second = await create('Unassigned second')
    const grouped = await create('Grouped row')
    await runCLI(cli, [
      'workspace',
      'move',
      grouped,
      '--section',
      'Workspaces',
    ])
    const titles = (client: Page) => sidebarSectionHeader(client, 'workspaces_in_progress').getByTestId('workspace-title').filter({ hasText: /^(?:Unassigned first|Unassigned second|Grouped row)$/ })
    const counts = async () => {
      const result = await runCLI(cli, ['section', 'list']) as { sections: { id: string, workspaces: number }[] }
      return result.sections.map(({ id, workspaces }) => [id, workspaces])
    }
    const before = await counts()
    const drag = async (source: string, target: string) => {
      const from = await boxCenter(workspaceRowTitle(page, source))
      const to = await boxCenter(workspaceRow(page, target))
      const [response] = await Promise.all([
        page.waitForResponse(resp => resp.url().endsWith('.WorkspaceService/MoveWorkspace')),
        mouseDragOnto(page, { from, to }),
      ])
      expect(response.ok()).toBe(true)
    }
    await withExtraClients(browser, leapmuxServer, 1, async ([peer]) => {
      await loginViaToken(peer, leapmuxServer.adminToken)
      await openWorkspace(peer, authenticatedWorkspace.workspaceId)
      const order = async (expected: string[]) => {
        await expect(titles(page)).toHaveText(expected)
        await expect(titles(peer)).toHaveText(expected)
      }
      await order(['Unassigned first', 'Unassigned second', 'Grouped row'])
      await drag(grouped, second)
      await order(['Unassigned first', 'Grouped row', 'Unassigned second'])
      expect(await counts()).toEqual(before)
      await drag(first, grouped)
      const finalOrder = ['Grouped row', 'Unassigned first', 'Unassigned second']
      await order(finalOrder)
      await page.reload()
      await expect(titles(page)).toHaveText(finalOrder)
      expect(await counts()).toEqual(before)
      await runCLI(cli, [
        'workspace',
        'move',
        second,
        '--section',
        'Workspaces',
        '--before',
        grouped,
      ])
      await order(['Unassigned second', 'Grouped row', 'Unassigned first'])
    })
    for (const id of [first, second, grouped])
      await runCLI(cli, ['workspace', 'delete', id])
  })

  test('manages sections and workspaces through full lifecycle including export and apply', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)

    // Only built-in sections remain.
    const initialSections = await runCLI(cli, ['section', 'list']) as {
      sections: Array<{ id: string, type: string, name: string }>
    }
    expect(initialSections.sections).toHaveLength(8)
    expect(initialSections.sections).toContainEqual(expect.objectContaining({ type: 'artifacts' }))
    expect(initialSections.sections).toContainEqual(expect.objectContaining({ type: 'usage' }))
    expect(initialSections.sections).not.toContainEqual(expect.objectContaining({ type: 'needs_attention' }))

    await expect(runCLI(cli, [
      'section',
      'move',
      'Needs attention',
      '--last',
    ])).rejects.toMatchObject({ code: 'not_found' })

    for (const command of ['create', 'rename', 'delete']) {
      await expect(runCLI(cli, ['section', command, 'Example'])).rejects.toMatchObject({
        code: 'usage',
        message: expect.stringContaining('unknown command'),
      })
    }
    const active = initialSections.sections.find(s => s.type === 'workspaces_in_progress')!
    const workers = initialSections.sections.find(s => s.type === 'workers')!
    const archived = initialSections.sections.find(s => s.type === 'workspaces_archived')!
    const order = async () => {
      const result = await runCLI(cli, ['section', 'list']) as typeof initialSections
      return result.sections.filter(s => [active.id, workers.id, archived.id].includes(s.id)).map(s => s.id)
    }
    try {
      await runCLI(cli, [
        'section',
        'move',
        workers.id,
        '--before',
        active.id,
      ])
      expect(await order()).toEqual([workers.id, active.id, archived.id])
    }
    finally {
      await runCLI(cli, [
        'section',
        'move',
        workers.id,
        '--after',
        archived.id,
      ])
    }
    expect(await order()).toEqual([active.id, archived.id, workers.id])

    // --- Workspaces: create, list, get, rename, move, archive, unarchive ---
    const ws = await runCLI(cli, ['workspace', 'create', 'CLI Lifecycle WS']) as { id: string }
    expect(ws.id).toBeTruthy()
    await openWorkspace(page, ws.id)
    await reopenEmptyWorkspace(page, ws.id)

    const listed = await runCLI(cli, ['workspace', 'list']) as {
      workspaces: Array<{ id: string, title: string }>
    }
    expect(listed.workspaces.some(w => w.id === ws.id)).toBe(true)

    const got = await runCLI(cli, ['workspace', 'get', ws.id]) as { id: string, title: string }
    expect(got.id).toBe(ws.id)

    await runCLI(cli, [
      'workspace',
      'rename',
      ws.id,
      'CLI Lifecycle Renamed',
    ])
    await expect(workspaceRowTitle(page, ws.id)).toHaveText('CLI Lifecycle Renamed')

    await runCLI(cli, [
      'workspace',
      'move',
      ws.id,
      '--section',
      active.id,
      '--first',
    ])
    await runCLI(cli, ['workspace', 'archive', ws.id])
    const activeOnly = await runCLI(cli, ['workspace', 'list']) as { workspaces: Array<{ id: string }> }
    expect(activeOnly.workspaces.some(w => w.id === ws.id)).toBe(false)
    const withArchived = await runCLI(cli, ['workspace', 'list', '--archived']) as { workspaces: Array<{ id: string }> }
    expect(withArchived.workspaces.some(w => w.id === ws.id)).toBe(true)

    await runCLI(cli, [
      'workspace',
      'unarchive',
      ws.id,
      '--section',
      active.id,
    ])
    const unarchived = await runCLI(cli, ['workspace', 'list']) as { workspaces: Array<{ id: string }> }
    expect(unarchived.workspaces.some(w => w.id === ws.id)).toBe(true)

    const workspaces = sidebarSectionHeader(page, 'workspaces_in_progress')
    await expect(workspaces.getByTestId(`workspace-item-${ws.id}`)).toBeVisible()

    // --- Export and apply workspace template ---
    const exportDir = createTestDirectory('leapmux-ws-export-')
    const exportFile = join(exportDir, 'workspace.json')
    await runCLI(cli, [
      'workspace',
      'export',
      ws.id,
      '--output',
      exportFile,
    ])
    expect(existsSync(exportFile)).toBe(true)
    expect(readFileSync(exportFile, 'utf8')).toContain('CLI Lifecycle Renamed')

    const dryRun = await runCLI(cli, [
      'workspace',
      'apply',
      exportFile,
      '--title',
      'CLI Applied Dry',
      '--worker',
      leapmuxServer.workerId,
      '--dry-run',
    ])
    expect(dryRun).toBeTruthy()

    const applied = await runCLI(cli, [
      'workspace',
      'apply',
      exportFile,
      '--title',
      'CLI Applied Real',
      '--worker',
      leapmuxServer.workerId,
    ]) as { workspace_id?: string, id?: string }
    const appliedId = applied.workspace_id ?? applied.id
    expect(appliedId).toBeTruthy()
    await openWorkspace(page, appliedId!)
    await reopenEmptyWorkspace(page, appliedId!)

    // --- Tree command (hierarchical + flat) ---
    const tree = await runCLI(cli, ['tree', '--workspace', authenticatedWorkspace.workspaceId])
    expect(tree).toBeTruthy()
    const flatTree = await runCLI(cli, ['tree', '--flat', '--archived']) as {
      tabs?: Array<{ id: string }>
    }
    expect(Array.isArray(flatTree.tabs)).toBe(true)

    // Clean up created workspaces.
    await runCLI(cli, [
      'workspace',
      'delete',
      appliedId!,
      '--allow-busy',
    ])
    await runCLI(cli, [
      'workspace',
      'delete',
      ws.id,
      '--allow-busy',
    ])
  })

  test('lists, inspects, renames, moves, reveals, sets status, and closes tabs plus sends notifications', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId, agentId } = authenticatedWorkspace

    const t1 = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--title',
      'Tab Alpha',
    ]) as { id: string, tile_id: string }
    const t2 = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--title',
      'Tab Beta',
    ]) as { id: string, tile_id: string }

    await expect(tabById(page, t1.id)).toBeVisible()
    await expect(tabById(page, t2.id)).toBeVisible()

    const tabs = await runCLI(cli, [
      'tab',
      'list',
      '--workspace',
      workspaceId,
    ]) as {
      tabs: Array<{ id: string, title?: string }>
    }
    expect(tabs.tabs.map(t => t.id)).toEqual(expect.arrayContaining([agentId, t1.id, t2.id]))

    const gotTab = await runCLI(cli, ['tab', 'get', t1.id]) as { id: string, title?: string }
    expect(gotTab.id).toBe(t1.id)

    // `show` resolves a mention address through the Hub, and answers for a file from the address alone.
    const shownTab = await runCLI(cli, ['show', `leapmux:terminal/${t1.id}`])
    expect(shownTab).toMatchObject({
      kind: 'terminal',
      id: t1.id,
      title: 'Tab Alpha',
      worker_id: leapmuxServer.workerId,
      suggested_commands: [`leapmux terminal read ${t1.id}`, `leapmux tab get ${t1.id}`],
    })
    const shownFile = await runCLI(cli, ['show', 'leapmux:file/src/app.ts,dir=/repo'])
    expect(shownFile).toMatchObject({
      kind: 'file',
      id: 'src/app.ts',
      suggested_commands: ['leapmux file read /repo/src/app.ts'],
    })
    await expect(runCLI(cli, ['show', 'not-an-address'])).rejects.toBeInstanceOf(CLIError)

    await runCLI(cli, [
      'tab',
      'rename',
      t1.id,
      'Tab Alpha Renamed',
    ])
    await expect(tabById(page, t1.id)).toContainText('Tab Alpha Renamed')

    await runCLI(cli, [
      'tab',
      'move',
      t2.id,
      '--before',
      t1.id,
    ])
    const placed = await runCLI(cli, ['tab', 'list', '--workspace', workspaceId]) as {
      tabs: { id: string, tile_id: string, position: string }[]
    }
    const reordered = placed.tabs.filter(row => row.id === t1.id || row.id === t2.id)
    expect(reordered.map(row => row.id)).toEqual([t2.id, t1.id])
    expect(reordered.map(row => row.tile_id)).toEqual([t2.tile_id, t1.tile_id])
    expect(reordered[0]!.position < reordered[1]!.position).toBe(true)
    await runCLI(cli, ['tab', 'reveal', t1.id])
    await expect(tabById(page, t1.id)).toHaveAttribute('aria-selected', 'true')

    await runCLI(cli, [
      'tab',
      'status',
      'set',
      t1.id,
      'Building',
      '--key',
      'ci',
      '--tone',
      'warning',
      '--progress',
      '50',
    ])
    const statuses = await runCLI(cli, ['tab', 'status', 'list', t1.id]) as {
      statuses: Array<{ key: string, text: string }>
    }
    expect(statuses.statuses).toContainEqual(expect.objectContaining({ key: 'ci', text: 'Building' }))
    await runCLI(cli, [
      'tab',
      'status',
      'clear',
      t1.id,
      '--all',
    ])
    const cleared = await runCLI(cli, ['tab', 'status', 'list', t1.id]) as { statuses: unknown[] }
    expect(cleared.statuses).toEqual([])

    // --- Notifications: notify, notification send|list|clear ---
    const n1 = await runCLI(cli, [
      'notify',
      'CLI Notify Smoke',
      '--body',
      'Top-level notify alias',
      '--worker',
      leapmuxServer.workerId,
    ]) as { id: string }
    await expectToastRecorded(page, 'CLI Notify Smoke')

    const n2 = await runCLI(cli, [
      'notification',
      'send',
      'CLI Notification Send',
      '--body',
      'Full notification subcommand',
      '--worker',
      leapmuxServer.workerId,
    ]) as { id: string }
    await expectToastRecorded(page, 'CLI Notification Send')

    const listedNotifs = await runCLI(cli, [
      'notification',
      'list',
      '--worker',
      leapmuxServer.workerId,
    ]) as { notifications: Array<{ id: string }> }
    expect(listedNotifs.notifications.map(n => n.id)).toEqual(expect.arrayContaining([n1.id, n2.id]))

    await runCLI(cli, [
      'notification',
      'clear',
      n1.id,
      n2.id,
      '--worker',
      leapmuxServer.workerId,
    ])
    const afterClear = await runCLI(cli, [
      'notification',
      'list',
      '--worker',
      leapmuxServer.workerId,
    ]) as { notifications: Array<{ id: string }> }
    expect(afterClear.notifications.some(n => n.id === n1.id || n.id === n2.id)).toBe(false)

    // Close both opened terminal tabs via `tab close`.
    await runCLI(cli, [
      'tab',
      'close',
      t1.id,
      t2.id,
      '--allow-busy',
      '--worktree',
      'keep',
    ])
    await expect(tabById(page, t1.id)).toHaveCount(0)
    await expect(tabById(page, t2.id)).toHaveCount(0)
  })
})
