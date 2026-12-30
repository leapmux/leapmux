import type { Component, JSX } from 'solid-js'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { WorkerDialogContext } from '~/hooks/createWorkerDialogContext'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import Settings from 'lucide-solid/icons/settings'
import { createMemo, Show } from 'solid-js'
import { getCapabilities } from '~/api/platformBridge'
import { Icon } from '~/components/common/Icon'
import { openPreferences } from '~/components/shell/UserMenuState'
import { WorkerSetupPanel } from '~/components/workers/WorkerSetupPanel'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import * as css from './TabLauncher.css'
import * as styles from './WorkerLaunchPanel.css'

export interface WorkerSetupFallbackProps {
  workers: Worker[]
  workersLoaded: boolean
  gatewayWorkers: SshGatewayWorker[]
  onRefreshWorkers: () => void | Promise<void>
  notice?: JSX.Element
}

export const WorkerSetupFallback: Component<WorkerSetupFallbackProps> = (props) => {
  const registry = useWorkerRegistry()
  const settings = () => openPreferences('desktop')
  return (
    <>
      {props.notice}
      <WorkerSetupPanel
        purpose="workspace"
        workers={props.workers}
        workersLoaded={props.workersLoaded}
        gatewayWorkers={props.gatewayWorkers}
        onRefreshWorkers={props.onRefreshWorkers}
        {...(registry
          ? {
              onRegisterWorker: () => registry.openRegisterWorker(),
            }
          : {})}
        onOpenDesktopSettings={settings}
      />
      <Show when={getCapabilities().localWorker}>
        <button type="button" class={`outline ${styles.setupSettingsButton}`} data-testid="worker-setup-desktop-settings" onClick={settings}>
          <Icon icon={Settings} size="xs" />
          {' '}
          Desktop Settings
        </button>
      </Show>
    </>
  )
}

export interface WorkerLaunchPanelProps {
  title: string
  worker: WorkerDialogContext
  submitting: boolean
  error: string | null | undefined
  onSubmit: (e: Event) => void
  setupNotice?: JSX.Element
  /** Keep the fields while no Worker is online, for a host that says it by itself. */
  hideSetup?: boolean | undefined
  footer?: JSX.Element
  afterFooter?: JSX.Element
  children: JSX.Element
}

export const WorkerLaunchPanel: Component<WorkerLaunchPanelProps> = (props) => {
  const setup = createMemo(() => !props.hideSetup && props.worker.workersLoaded() && props.worker.workers().length === 0)
  return (
    <section
      data-testid="worker-launch-panel"
      classList={{
        [styles.setupPanel]: setup(),
      }}
    >
      <Show when={props.error}><p class={css.alertBanner} role="alert">{props.error}</p></Show>
      <Show
        when={!setup()}
        fallback={(
          <WorkerSetupFallback
            notice={props.setupNotice}
            workers={props.worker.allWorkers()}
            workersLoaded={props.worker.workersLoaded()}
            gatewayWorkers={props.worker.sshGatewayWorkers()}
            onRefreshWorkers={() => props.worker.refreshWorkers()}
          />
        )}
      >
        <form aria-label={props.title} class={css.form} onSubmit={e => props.onSubmit(e)} aria-busy={props.submitting}>
          {props.children}
          <Show when={props.footer}>
            <footer class={css.actions}>{props.footer}</footer>
          </Show>
          {props.afterFooter}
        </form>
      </Show>
    </section>
  )
}
