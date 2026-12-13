import type { Component, JSX } from 'solid-js'
import type { WorkerDialogContext } from '~/hooks/createWorkerDialogContext'
import Settings from 'lucide-solid/icons/settings'
import { createMemo, Show } from 'solid-js'
import { getCapabilities } from '~/api/platformBridge'
import { Icon } from '~/components/common/Icon'
import { openPreferences } from '~/components/shell/UserMenuState'
import { WorkerSetupPanel } from '~/components/workers/WorkerSetupPanel'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import * as css from './TabLauncher.css'
import * as styles from './WorkerLaunchPanel.css'

export interface WorkerLaunchPanelProps {
  title: string
  worker: WorkerDialogContext
  submitting: boolean
  error: string | null | undefined
  onSubmit: (e: Event) => void
  setupNotice?: JSX.Element
  footer?: JSX.Element
  children: JSX.Element
}

export const WorkerLaunchPanel: Component<WorkerLaunchPanelProps> = (props) => {
  const registry = useWorkerRegistry()
  const setup = createMemo(() => props.worker.workersLoaded() && props.worker.workers().length === 0)
  const settings = () => openPreferences('desktop')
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
                    onRegisterWorker: () => registry.openRegisterWorker(),
                  }
                : {})}
              onOpenDesktopSettings={settings}
            />
            <Show when={getCapabilities().localWorker}>
              <button type="button" class={`outline ${styles.setupSettingsButton}`} data-testid="worker-setup-desktop-settings" onClick={settings}>
                <Icon icon={Settings} size="xs" />
                {' '}
                Desktop settings
              </button>
            </Show>
          </>
        )}
      >
        <form aria-label={props.title} class={css.form} onSubmit={e => props.onSubmit(e)} aria-busy={props.submitting}>
          {props.children}
          <Show when={props.footer}>
            <footer class={css.actions}>{props.footer}</footer>
          </Show>
        </form>
      </Show>
    </section>
  )
}
