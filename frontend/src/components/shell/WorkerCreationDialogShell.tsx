import type { Component, JSX } from 'solid-js'
import type { WorkerDialogContext } from '~/hooks/createWorkerDialogContext'
import Settings from 'lucide-solid/icons/settings'
import { createMemo, Show } from 'solid-js'
import { getCapabilities } from '~/api/platformBridge'
import { Icon } from '~/components/common/Icon'
import { openPreferences } from '~/components/shell/UserMenuState'
import { WorkerDialogShell } from '~/components/shell/WorkerDialogShell'
import { WorkerSetupPanel } from '~/components/workers/WorkerSetupPanel'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import * as styles from './WorkerCreationDialogShell.css'

export interface WorkerCreationDialogShellProps {
  title: string
  worker: WorkerDialogContext
  submitting: boolean
  error: string | null | undefined
  onSubmit: (e: Event) => void
  onClose: () => void
  /**
   * Optional notice rendered above {@link WorkerSetupPanel} in the compact
   * zero-Worker state (e.g. `BlockedReasonNotice` for New Agent / New Terminal).
   */
  setupNotice?: JSX.Element
  /** Standard creation form footer (`DialogFormFooter`). */
  footer: JSX.Element
  /** Standard creation form body, shown once at least one online Worker exists. */
  children: JSX.Element
}

/**
 * Creation-dialog wrapper over {@link WorkerDialogShell} shared by
 * `NewWorkspaceDialog`, `NewAgentDialog`, and `NewTerminalDialog`.
 *
 * When the worker list has loaded and no Worker is online, shrinks the dialog
 * to compact content height/width and renders {@link WorkerSetupPanel} with a
 * clean close/settings footer; expands back into the full 2-column creation
 * form automatically as soon as a Worker comes online.
 */
export const WorkerCreationDialogShell: Component<WorkerCreationDialogShellProps> = (props) => {
  const registry = useWorkerRegistry()
  const needsWorkerSetup = createMemo(() => props.worker.workersLoaded() && props.worker.workers().length === 0)

  const handleOpenDesktopSettings = () => {
    props.onClose()
    openPreferences('desktop')
  }

  return (
    <WorkerDialogShell
      title={props.title}
      submitting={props.submitting}
      error={props.error}
      compact={needsWorkerSetup()}
      {...(needsWorkerSetup()
        ? { class: styles.setupDialog }
        : { onSubmit: props.onSubmit })}
      onClose={() => props.onClose()}
      footer={(
        <Show
          when={!needsWorkerSetup()}
          fallback={(
            <>
              <Show when={getCapabilities().localWorker}>
                <button
                  type="button"
                  class={`outline ${styles.setupSettingsButton}`}
                  data-testid="worker-setup-desktop-settings"
                  onClick={handleOpenDesktopSettings}
                >
                  <Icon icon={Settings} size="xs" />
                  <span>Desktop settings</span>
                </button>
              </Show>
              <button type="button" class="outline" onClick={() => props.onClose()}>
                Close
              </button>
            </>
          )}
        >
          {props.footer}
        </Show>
      )}
    >
      <Show
        when={!needsWorkerSetup()}
        fallback={(
          <>
            {props.setupNotice}
            <WorkerSetupPanel
              purpose="workspace"
              workers={props.worker.allWorkers()}
              workersLoaded={props.worker.workersLoaded()}
              gatewayWorkers={props.worker.sshGatewayWorkers()}
              onRefreshWorkers={() => props.worker.refreshWorkers()}
              {...(registry
                ? {
                    onRegisterWorker: () => {
                      props.onClose()
                      registry.openRegisterWorker()
                    },
                  }
                : {})}
              onOpenDesktopSettings={handleOpenDesktopSettings}
            />
          </>
        )}
      >
        {props.children}
      </Show>
    </WorkerDialogShell>
  )
}
