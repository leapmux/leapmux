/** Renders the form of an Automation over the machines of `automationWorker.ts`. The test mocks `~/api/workerRpc` itself. */

import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AutomationDialog, AutomationDialogProps, AutomationPreview, AutomationSave, AutomationSaveResult, AutomationTest } from '~/components/automation/AutomationDialog'
import type { MemoryRoleView } from '~/generated/proto/leapmux/v1/memory_pb'
import type { GitMode } from '~/hooks/useGitModeState'
import type { EnterKeyMode } from '~/lib/browserPreferences'
import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { expect, vi } from 'vitest'
import { usePreferences } from '~/context/PreferencesContext'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { AgentProvider, DefaultPermission, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { AutomationAnswer, AutomationCommandOutcomeSchema, AutomationSpecSchema, PreviewAutomationTimeResponseSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { provideMemory } from '~/stores/memory.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { settle } from './async'
import { REPOSITORY } from './automationWorker'
import { withPreferences } from './preferencesProvider'
import { roleStore, roleView } from './roles'

export const checkEvent = (value: Record<string, unknown> = {}, title = 'The disk is full', eventId = 'e-check') => ({ eventId, title, kind: { case: 'check' as const, value: { command: 'df -Pk /', intervalSeconds: 300, ...value } } })
export const timeEvent = (value: Record<string, unknown> = {}, title = '', eventId = 'e-time') => ({ eventId, title, kind: { case: 'time' as const, value: { expression: 'weekdays 09:00', timeZone: 'Asia/Seoul', runAfterAbsence: true, ...value } } })

export function automationSpec(init: MessageInitShape<typeof AutomationSpecSchema> = {}) {
  return create(AutomationSpecSchema, {
    name: 'Watch payments-api',
    instruction: 'Find the cause.',
    runLimitMs: 7_200_000n,
    launch: {
      agentProvider: AgentProvider.CLAUDE_CODE,
      workingDir: REPOSITORY,
      permissionPreset: PermissionPresetKind.SMART,
      gitSetup: { mode: { case: 'createWorktree', value: { branch: 'automation/watch', baseBranch: 'origin/main' } } },
    },
    events: [checkEvent()],
    ...init,
  } as MessageInitShape<typeof AutomationSpecSchema>)
}

/** The answer of a machine about the next run: a time or a range. */
export const nextRun = (planned: string, latest = planned) => create(PreviewAutomationTimeResponseSchema, { plannedAt: timestampFromDate(new Date(planned)), latestAt: timestampFromDate(new Date(latest)) })

export const outcome = (init: MessageInitShape<typeof AutomationCommandOutcomeSchema>) => create(AutomationCommandOutcomeSchema, init)

const MACHINES = [{ id: 'w-1', name: 'mac-mini', online: true }, { id: 'w-2', name: 'build-server', online: true }]
const ROLES = [
  roleView('on-call', { name: 'On call', agents: [{ provider: AgentProvider.CLAUDE_CODE, model: 'haiku', effort: 'high', permissions: { case: 'permissionPreset', value: PermissionPresetKind.BYPASS } }] }),
  roleView('reviewer', { name: 'Reviewer', agents: [{ provider: AgentProvider.CODEX }] }),
]

/** Run everything that is ready, and wait for the editor and for the choices of the launcher. */
export async function idle(): Promise<void> {
  await settle()
  await waitFor(() => {
    for (const editor of document.querySelectorAll('[data-testid="automation-text-editor"]'))
      expect(editor.querySelector('.ProseMirror')).not.toBeNull()
  })
  await settle()
  await settle()
}

export interface AutomationFormSetup extends Partial<AutomationDialogProps> {
  /** Edit a stored Automation with this spec. Without it, the form is for a new one. */
  spec?: ReturnType<typeof automationSpec>
  enterKeyMode?: EnterKeyMode
  sharedMemoryEnabled?: boolean
  roles?: readonly MemoryRoleView[]
}

export async function renderAutomationForm(Dialog: typeof AutomationDialog, { spec, enterKeyMode, sharedMemoryEnabled = true, roles = ROLES, ...overrides }: AutomationFormSetup = {}) {
  const onSave = vi.fn<(save: AutomationSave) => Promise<AutomationSaveResult>>(async () => ({ kind: 'saved' }))
  const onTest = vi.fn(async (_test: AutomationTest) => outcome({ answer: AutomationAnswer.NO_RUN, exitCode: 0, durationMs: 200 }))
  const onPreview = vi.fn(async (_preview: AutomationPreview) => nextRun('2026-12-28T00:00:00Z'))
  const onClose = vi.fn()
  const [props, setProps] = createSignal<AutomationDialogProps>({
    machines: MACHINES,
    launchDefault: {
      provider: AgentProvider.UNSPECIFIED,
      model: '',
      effort: '',
      permission: DefaultPermission.SMART,
    },
    repoGitStore: createRepoGitStore(),
    onSave,
    onTest,
    onPreview,
    onClose,
    ...(spec
      ? { edited: { automationId: 'a-1', name: spec.name, workerId: 'w-1', workspaceId: 'ws-1', stored: { kind: 'loaded', spec, revision: 3n } } }
      : { start: { workerId: 'w-1', workingDir: REPOSITORY } }),
    ...overrides,
  })
  const workers = () => props().machines.map(({ id, online }) => create(WorkerSchema, { id, online }))
  const mem = roleStore(roles, sharedMemoryEnabled)
  const view = render(withPreferences(() => {
    provideMemory(mem.store)
    if (enterKeyMode)
      usePreferences().setEnterKeyMode(enterKeyMode)
    return (
      <WorkerRegistryProvider
        registry={{ workers, sshGatewayWorkers: () => [], loaded: () => true, error: () => null, refetch: async () => {}, openRegisterWorker: () => {}, openConnectSsh: () => {} }}
      >
        <Dialog {...props()} />
      </WorkerRegistryProvider>
    )
  }))
  await idle()
  return {
    ...view,
    onSave,
    onTest,
    onPreview,
    onClose,
    setSharedMemoryEnabled: mem.setEnabled,
    change: async (patch: Partial<AutomationDialogProps>) => {
      setProps(prev => ({ ...prev, ...patch }))
      await idle()
    },
    /** The spec of the last save. */
    saved: () => onSave.mock.calls.at(-1)![0].spec,
  }
}

export const form = () => screen.getByTestId('automation-dialog')
export const saveButton = () => screen.getByTestId('automation-save')

export async function press(name: string | RegExp, within_: HTMLElement = form()): Promise<void> {
  fireEvent.click(within(within_).getByRole('button', { name }))
  await idle()
}

export async function type(field: HTMLElement, value: string): Promise<void> {
  fireEvent.input(field, { target: { value } })
  await idle()
}

export async function pickGitMode(mode: GitMode): Promise<void> {
  // The chip has an ID of its own.
  fireEvent.click(screen.getByTestId('git-mode-trigger'))
  fireEvent.click(within(screen.getByTestId('git-mode-menu')).getByTestId(`loading-menu-option-${mode}`))
  await idle()
}

export async function addEvent(kind: 'Time' | 'Check'): Promise<void> {
  fireEvent.click(screen.getByTestId('automation-add-event'))
  fireEvent.click(screen.getByRole('menuitem', { name: new RegExp(`^${kind}`), hidden: true }))
  await idle()
}
