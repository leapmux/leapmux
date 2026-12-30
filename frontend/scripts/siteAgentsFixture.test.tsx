import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { render, screen, waitFor, within } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { AgentsControl } from '~/components/settings/agents/AgentsControl'
import { LaunchDefaults, providersWithoutSmartSentence } from '~/components/settings/LaunchDefaults'
import { AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { accountStore, memory, workerAgent } from './siteAgentsFixture'

vi.mock('~/api/workerRpc', async () => await import('./siteAgentsFixture'))
vi.mock('~/components/shell/UserMenuState', async () => await import('./siteAgentsFixture'))
vi.mock('~/context/AuthContext', async () => await import('./siteAgentsFixture'))
vi.mock('~/lib/listAllWorkers', async () => await import('./siteAgentsFixture'))
vi.mock('~/stores/accountStore.store', async () => await import('./siteAgentsFixture'))
vi.mock('~/stores/memory.store', async () => await import('./siteAgentsFixture'))
vi.mock('~/stores/workerInfo.store', async () => await import('./siteAgentsFixture'))

const VIEW_B10_FOOTER = 'Command Code, Hermes, Oh My Pi, OpenCode, and ZCode have no Smart permissions, so they start with their own default. Pi always works without asking.'

describe('siteAgentsFixture', () => {
  it('exposes a ready build-box level, undefined memory store, and View B10 provider catalog', async () => {
    expect(accountStore.levels().get('build-box')?.status).toBe(AccountStoreStatus.READY)
    expect(memory()).toBeUndefined()

    const resp = await workerAgent.listAvailableProviders()
    expect(resp.providers.length).toBeGreaterThan(0)
    expect(providersWithoutSmartSentence()).toBe(VIEW_B10_FOOTER)
  })

  it('aliases ~/stores/memory.store in generate-site-media.ts captureAgentsViews', () => {
    const generatorSrc = readFileSync(resolve(import.meta.dirname, 'generate-site-media.ts'), 'utf8')
    const captureAgentsBlock = generatorSrc.slice(
      generatorSrc.indexOf('async function captureAgentsViews'),
      generatorSrc.indexOf('async function captureDevtoolsViews'),
    )
    expect(captureAgentsBlock).toContain('\'~/stores/memory.store\'')
  })

  it('renders LaunchDefaults with enabled selections and the View B10 catalog footer', async () => {
    render(() => <LaunchDefaults />)

    const newTabsRow = screen.getByTestId('launch-defaults-newTabs')
    expect(within(newTabsRow).getByRole('radio', { name: 'Smart' })).toBeEnabled()
    expect(within(newTabsRow).getByRole('radio', { name: 'Smart' })).toHaveAttribute('aria-checked', 'true')

    const openedByAgentsRow = screen.getByTestId('launch-defaults-openedByAgents')
    expect(within(openedByAgentsRow).getByRole('radio', { name: 'Smart' })).toHaveAttribute('aria-checked', 'true')
    expect(within(openedByAgentsRow).getByTestId('launch-defaults-openedByAgents-effort-trigger')).toBeDisabled()

    const newAutomationsRow = screen.getByTestId('launch-defaults-newAutomations')
    expect(within(newAutomationsRow).getByRole('radio', { name: 'Bypass' })).toHaveAttribute('aria-checked', 'true')

    expect(screen.queryByRole('status')).toBeNull()
    expect(screen.getByText(VIEW_B10_FOOTER)).toBeInTheDocument()
  })

  it('renders AgentsControl diagnostics for build-box and offline lab-win', async () => {
    render(() => <AgentsControl />)

    const panel = await screen.findByTestId('agent-diagnostic-panel')
    await waitFor(() => {
      expect(within(panel).getAllByText('Signed out', { exact: true }).length).toBeGreaterThan(0)
      expect(within(panel).getAllByText('Not installed', { exact: true }).length).toBeGreaterThan(0)
    })

    const buildBoxRow = screen.getByTestId('agents-worker-row-build-box')
    expect(within(buildBoxRow).getByText('1 ready')).toBeInTheDocument()
    expect(within(buildBoxRow).getByText('1 problem')).toBeInTheDocument()

    const labWinRow = screen.getByTestId('agents-worker-row-lab-win')
    expect(within(labWinRow).getByText('Bring this Worker online to check its agents.')).toBeInTheDocument()
  })
})
