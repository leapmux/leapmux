import type { Accessor } from 'solid-js'
import type { AgentTab } from '~/stores/tab.types'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { sharedTabMenuActions, TabContextMenu } from '~/components/common/TabContextMenu'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { roleStore, roleView } from '~/test-support/roles'
import { closeMemory, memoryTarget } from './memoryShell'
import { isRoleGone, manageRoles, offersRoles, repositoryRoleName, roleMenuOf } from './roleMenu'

const ON_CALL = roleView('on-call', { name: 'On call' })
const REVIEWER = roleView('reviewer', { name: 'Reviewer' })
const agentTab = (init: Partial<AgentTab> = {}): AgentTab => ({ id: 'a1', type: TabType.AGENT, workspaceId: 'w1', parentTabId: '', ...init })

beforeEach(() => closeMemory())

function open(tab: Accessor<AgentTab>, given = roleStore([ON_CALL, REVIEWER]), more: { archived?: boolean, isClosing?: boolean } = {}) {
  const onSelect = vi.fn()
  render(() => (
    <TabContextMenu
      trigger={trigger => <button type="button" data-testid="open" {...trigger}>Open</button>}
      onRename={() => {}}
      isClosing={more.isClosing === true}
      {...sharedTabMenuActions(tab(), { roleMenu: shown => roleMenuOf(given.store, shown, onSelect), onFork: () => {} }, more.archived)}
    />
  ))
  fireEvent.click(screen.getByTestId('open'))
  return { onSelect }
}
const row = () => screen.queryByTestId('tab-menu-role')
function openRoles() {
  fireEvent.click(row()!)
  return within(screen.getByTestId('tab-menu-roles'))
}

describe('Role in the menu of a tab', () => {
  it('stands after Fork Agent, with the present role', () => {
    open(() => agentTab({ roleId: 'on-call' }))
    expect(row()).toHaveTextContent('RoleOn call')
    const labels = screen.getAllByRole('menuitem').map(item => item.textContent)
    expect(labels.indexOf('RoleOn call')).toBe(labels.indexOf('Fork Agent…') + 1)
    const roles = openRoles()
    expect(roles.getAllByRole('menuitemradio').map(item => [item.textContent, item.getAttribute('aria-checked')])).toEqual([['No Role', 'false'], ['On call', 'true'], ['Reviewer', 'false']])
  })

  it('gives another role or none, and does nothing for the present one', () => {
    const { onSelect } = open(() => agentTab({ roleId: 'on-call' }))
    for (const name of ['On call', 'Reviewer', 'No Role'])
      fireEvent.click(openRoles().getByRole('menuitemradio', { name }))
    expect(onSelect.mock.calls).toEqual([['reviewer'], ['']])
  })

  it('opens the roles', () => {
    open(() => agentTab({ roleId: 'reviewer' }))
    fireEvent.click(openRoles().getByRole('menuitem', { name: 'Manage Roles…' }))
    expect(memoryTarget()).toEqual({ level: 'role:reviewer' })
  })

  it('follows a change on another device', () => {
    const [tab, setTab] = createSignal(agentTab())
    // oxlint-disable-next-line solid/reactivity -- `open` reads it in the props of the menu.
    open(tab)
    expect(row()).toHaveTextContent('RoleNo Role')
    setTab(agentTab({ roleId: 'reviewer' }))
    expect(row()).toHaveTextContent('RoleReviewer')
    // Somebody deleted the role, and the agent did not get another one yet.
    setTab(agentTab({ roleId: 'gone' }))
    expect(row()).toHaveTextContent('RoleNo Role')
  })

  it('is absent for a subagent', () => {
    open(() => agentTab({ parentAgentId: 'parent' }))
    expect(row()).toBeNull()
  })

  it.each<[string, Parameters<typeof open>[1], Parameters<typeof open>[2]]>([
    ['in an archived workspace', undefined, { archived: true }],
    ['without a role while the memory is off', roleStore([], false), {}],
  ])('is absent %s', (_, store, more) => {
    open(() => agentTab(), store, more)
    expect(row()).toBeNull()
  })

  it('changes nothing while the tab closes', () => {
    const { onSelect } = open(() => agentTab(), undefined, { isClosing: true })
    const reviewer = openRoles().getByRole('menuitemradio', { name: 'Reviewer' })
    expect(reviewer).toBeDisabled()
    expect(onSelect).not.toHaveBeenCalled()
  })

  it('loads the repository roles group when the submenu opens and keeps the name when the file lacks it', async () => {
    const repoRole = roleView('repository:Release notes', { name: 'Release notes' })
    const store = roleStore([ON_CALL], true, {
      folderRoles: {
        '/repo/payments-api': {
          file: { path: '/repo/payments-api/.leapmux/conf/roles.yaml', repository: 'github.com/acme/payments-api' },
          roles: [repoRole],
        },
      },
    })
    const { onSelect } = open(() => agentTab({ workerId: 'w-1', workingDir: '/repo/payments-api', roleId: 'repository:Gone role' }), store)
    expect(row()).toHaveTextContent('RoleGone role')
    const roles = openRoles()
    await waitFor(() => expect(roles.getByText('Roles in payments-api')).toBeVisible())
    fireEvent.click(roles.getByRole('menuitemradio', { name: 'Release notes' }))
    expect(onSelect).toHaveBeenCalledWith('repository:Release notes')
  })

  it('keeps the repository roles group visible when the tab updates reactively while open', async () => {
    const repoRole = roleView('repository:Release notes', { name: 'Release notes' })
    const store = roleStore([ON_CALL], true, {
      folderRoles: {
        '/repo/payments-api': {
          file: { path: '/repo/payments-api/.leapmux/conf/roles.yaml', repository: 'github.com/acme/payments-api' },
          roles: [repoRole],
        },
      },
    })
    const [tab, setTab] = createSignal(agentTab({ workerId: 'w-1', workingDir: '/repo/payments-api', roleId: 'on-call' }))
    // oxlint-disable-next-line solid/reactivity -- `open` reads it in the props of the menu.
    open(tab, store)
    const roles = openRoles()
    await waitFor(() => expect(roles.getByText('Roles in payments-api')).toBeVisible())
    // Reactive update to the tab re-evaluates sharedTabMenuActions / roleMenuOf.
    setTab(prev => ({ ...prev, title: 'Updated tab title' }))
    expect(roles.getByText('Roles in payments-api')).toBeVisible()
    expect(roles.getByRole('menuitemradio', { name: 'Release notes' })).toBeInTheDocument()
  })

  it('resets and reloads repository roles when the tab folder changes and passes loaded roles to Manage Roles', async () => {
    const repoA = roleView('repository:Release notes', { name: 'Release notes' })
    const repoB = roleView('repository:Security audit', { name: 'Security audit' })
    const store = roleStore([ON_CALL], true, {
      folderRoles: {
        '/repo/payments-api': {
          file: { path: '/repo/payments-api/.leapmux/conf/roles.yaml', repository: 'github.com/acme/payments-api' },
          roles: [repoA],
        },
        '/repo/billing-web': {
          file: { path: '/repo/billing-web/.leapmux/conf/roles.yaml', repository: 'github.com/acme/billing-web' },
          roles: [repoB],
        },
      },
    })
    const [tab, setTab] = createSignal(agentTab({ workerId: 'w-1', workingDir: '/repo/payments-api', roleId: 'repository:Release notes' }))
    // oxlint-disable-next-line solid/reactivity -- `open` reads it in the props of the menu.
    open(tab, store)
    const roles = openRoles()
    await waitFor(() => expect(roles.getByText('Roles in payments-api')).toBeVisible())

    setTab(prev => ({ ...prev, workingDir: '/repo/billing-web', roleId: 'repository:Security audit' }))
    await waitFor(() => expect(roles.getByText('Roles in billing-web')).toBeVisible())
    expect(roles.queryByText('Roles in payments-api')).toBeNull()

    fireEvent.click(roles.getByRole('menuitem', { name: 'Manage Roles…' }))
    expect(memoryTarget()).toEqual({
      level: 'role:repository:Security audit',
      folder: { workerId: 'w-1', directory: '/repo/billing-web' },
    })
  })
})

describe('the roles of a menu', () => {
  it('stand there while one exists or while the memory is on', () => {
    expect(offersRoles(undefined)).toBe(false)
    expect(offersRoles(roleStore([], false).store)).toBe(false)
    expect(offersRoles(roleStore([], true).store)).toBe(true)
    expect(offersRoles(roleStore([ON_CALL], false).store)).toBe(true)
  })

  it('open at the selected role, or at the first one', () => {
    manageRoles([ON_CALL, REVIEWER], 'gone')
    expect(memoryTarget()).toEqual({ level: 'role:on-call' })
  })

  it('are gone only when the store knows it, and never for a repository role', () => {
    const { store } = roleStore([ON_CALL])
    expect(isRoleGone(store, 'on-call')).toBe(false)
    expect(isRoleGone(store, 'gone')).toBe(true)
    expect(isRoleGone(store, 'repository:Release notes')).toBe(false)
    expect(repositoryRoleName('repository:Release notes')).toBe('Release notes')
    expect(repositoryRoleName('on-call')).toBe('')
    expect(isRoleGone({ ...store, status: () => ({ kind: 'loading' }) }, 'gone')).toBe(false)
    expect(isRoleGone(undefined, 'gone')).toBe(false)
  })
})
