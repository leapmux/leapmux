import type { Accessor, JSX } from 'solid-js'
import type { DirectoryTreeState } from '~/hooks/createDirectoryTreeState'
import type { WorkerDialogContext } from '~/hooks/createWorkerDialogContext'
import type { GitModeState } from '~/hooks/useGitModeState'
import type { GitPathInfo } from '~/hooks/useGitPathInfo'
import { Show } from 'solid-js'
import { Spinner } from '~/components/common/Spinner'
import { GitOptions } from './GitOptions'
import * as styles from './GitOptions.css'
import * as contextCss from './LauncherContextBar.css'

interface GitOptionsLoaderProps {
  gitInfo: GitPathInfo
  /** Render the loading and error states inside a framed card matching `<GitOptions variant="card">`. */
  framed?: boolean
  /** Render compact inline chip loading/error states matching `<GitOptions variant="chip">`. */
  chip?: boolean
  /** Rendered while the initial probe is in flight. */
  children: () => JSX.Element
}

/**
 * Render-prop gate that wires `useGitPathInfo` to the standard dialog
 * spinner / GitOptions render. Renders the spinner during the probe and
 * the children only when `showGitOptions()` flips true, matching the
 * pattern that was duplicated across the three worker dialogs.
 */
export function GitOptionsLoader(props: GitOptionsLoaderProps): JSX.Element {
  return (
    <>
      <Show when={props.gitInfo.loading()}>
        <div
          class={props.chip
            ? contextCss.inlineStatusChip
            : props.framed
              ? styles.loaderCard
              : styles.loaderInline}
        >
          <Spinner {...(props.chip
            ? { size: 'xs' as const }
            : {})}
          />
          <span>{props.chip ? 'Git…' : 'Loading branch info'}</span>
        </div>
      </Show>
      <Show when={!props.gitInfo.loading() && !props.gitInfo.showGitOptions() && props.gitInfo.info().errorHint}>
        <p
          role="alert"
          class={props.chip
            ? `${styles.errorCard} ${contextCss.attachedBanner} ${contextCss.attachedGit}`
            : props.framed
              ? styles.errorCard
              : styles.errorInline}
        >
          Git probe failed:
          {' '}
          {props.gitInfo.info().errorHint}
        </p>
      </Show>
      <Show when={!props.gitInfo.loading() && props.gitInfo.showGitOptions()}>
        {props.children()}
      </Show>
    </>
  )
}

interface WorkerGitOptionsSectionProps {
  worker: WorkerDialogContext
  pathInfo: GitPathInfo
  gitMode: GitModeState
  tree: DirectoryTreeState
  variant?: 'card' | 'chip'
  onClose?: () => void
  branchResetNonce?: Accessor<number>
}

/**
 * Standard worker-scoped `<GitOptionsLoader><GitOptions /></GitOptionsLoader>`
 * block shared by the Agent and Terminal launch fields.
 */
export function WorkerGitOptionsSection(props: WorkerGitOptionsSectionProps): JSX.Element {
  const isChip = () => props.variant === 'chip'
  return (
    <Show when={props.worker.workerId()}>
      <GitOptionsLoader gitInfo={props.pathInfo} framed={!isChip()} chip={isChip()}>
        {() => (
          <GitOptions
            workerId={props.worker.workerId()}
            selectedPath={props.worker.workingDir()}
            homeDir={props.worker.getHomeDir()}
            gitInfo={props.pathInfo}
            gitMode={props.gitMode.gitMode}
            refreshKey={props.tree.treeKey()}
            onGitModeChange={props.gitMode.handleGitModeChange}
            variant={props.variant ?? 'card'}
            {...(props.onClose
              ? { onClose: props.onClose }
              : {})}
            {...(props.branchResetNonce
              ? { branchResetNonce: props.branchResetNonce }
              : {})}
          />
        )}
      </GitOptionsLoader>
    </Show>
  )
}
