import type { SetupDestination } from '~/api/developerTools'
import type { SetupIntent, SetupResource } from '~/generated/proto/leapmux/v1/setup_pb'
import { create } from '@bufbuild/protobuf'
import Laptop from 'lucide-solid/icons/laptop'
import Server from 'lucide-solid/icons/server'
import { createEffect, createSignal, onCleanup, onMount, Show } from 'solid-js'
import { setupClient } from '~/api/developerTools'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Alert } from '~/components/common/Alert'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Dialog } from '~/components/common/Dialog'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { SetupEditDecision, SetupIntentSchema, SetupMode, SetupRepairSchema } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage } from '~/lib/errors'
import * as styles from './DeveloperTools.css'
import { SetupDiffView } from './SetupDiffView'
import { isUninstallMode } from './setupPresentation'

export function RepairDialog(props: {
  destination: SetupDestination
  resource: SetupResource
  intent?: SetupIntent | undefined
  onClose: () => void
  decide: (decision: SetupEditDecision) => void
}) {
  const [diff, setDiff] = createSignal('')
  const [diffTruncated, setDiffTruncated] = createSignal(false)
  const [error, setError] = createSignal('')
  const [ready, setReady] = createSignal(false)
  const removing = () => isUninstallMode(props.intent?.mode)
  const skillUnitRecovery = () => props.intent?.mode === SetupMode.RECOVER_SKILL_UNIT
  const keepOnlyRecovery = () => props.intent?.mode === SetupMode.UNINSTALL_COMPLETION
    && (props.intent.predecessors?.length ?? 0) > 0
  let safe!: HTMLButtonElement

  onMount(() => {
    queueMicrotask(() => safe.focus())
  })

  createEffect(() => {
    const { resource, destination, intent: baseIntent } = props
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    setDiff('')
    setDiffTruncated(false)
    setError('')
    setReady(false)

    // Command files can be binaries, and fresh completion uninstall recovery only accepts Keep.
    if (resource.key?.option.case === 'cliDirectory' || keepOnlyRecovery()) {
      setReady(true)
      return
    }

    void (async () => {
      try {
        const base = baseIntent ?? create(SetupIntentSchema, {
          destinationId: destination.inventory!.destinationId,
          mode: SetupMode.CONFIGURE,
        })
        const intent = removing() || skillUnitRecovery() || resource.key?.option.case === 'startupProfileId'
          ? {
              ...base,
              repairs: [
                ...base.repairs.filter(repair => repair.resourceId !== resource.id),
                create(SetupRepairSchema, { resourceId: resource.id, revision: resource.revision, decision: SetupEditDecision.BACK_UP_AND_REPLACE }),
              ],
            }
          : {
              ...base,
              compareResourceIds: [resource.id],
            }
        const response = await setupClient(destination.workerId).previewSetup({ intent }, { signal: controller.signal })
        controller.signal.throwIfAborted()
        if (response.destinationId !== intent.destinationId || response.recoveryScopeId !== destination.inventory?.recoveryScopeId)
          throw new Error('The comparison belongs to another destination.')
        const change = response.changes.find(c => c.resourceId === resource.id)
        if (!change)
          throw new Error('The destination could not compare this file.')
        setDiff(change.diff)
        setDiffTruncated(change.diffTruncated)
        setReady(true)
      }
      catch (err) {
        if (!controller.signal.aborted)
          setError(formatErrorMessage(err))
      }
    })()
  })

  return (
    <Dialog title="Resolve file conflict" wide onClose={props.onClose}>
      <section class={styles.dialogBody}>
        <div class={styles.machineIdentity}>
          <Icon icon={props.destination.workerId ? Server : Laptop} size="sm" aria-hidden="true" />
          <strong>{props.destination.label}</strong>
        </div>
        <code class={styles.monoPath}>{props.resource.path}</code>
        <p class={styles.sectionHelp}>
          {keepOnlyRecovery()
            ? 'Fresh uninstall recovery accepts only keeping this locally edited completion file.'
            : removing()
              ? 'Keep your local file, or save a backup before removing it. Review the removal before Apply.'
              : 'Keep your local file, or save a backup before replacing it. Review the resulting change before Apply.'}
        </p>
        <Show when={!ready() && !error()}>
          <p role="status" class={styles.metadata}>
            <Spinner size="xs" />
            {' Comparing file…'}
          </p>
        </Show>
        <Show when={diff()}>
          <SetupDiffView diff={diff()} truncated={diffTruncated()} />
        </Show>
        <Show when={error()}>
          {message => <Alert variant="error">{message()}</Alert>}
        </Show>
      </section>
      <footer class={actionsFooter}>
        <button type="button" class="outline" onClick={() => props.onClose()}>Cancel</button>
        <Show when={!keepOnlyRecovery()}>
          <ConfirmButton
            disabled={!ready()}
            class="outline"
            data-variant="danger"
            confirmLabel={removing()
              ? 'Confirm backup and removal'
              : 'Confirm backup and replacement'}
            onClick={() => props.decide(SetupEditDecision.BACK_UP_AND_REPLACE)}
          >
            {removing()
              ? 'Back up and remove…'
              : 'Back up and replace…'}
          </ConfirmButton>
        </Show>
        <button ref={safe} type="button" onClick={() => props.decide(SetupEditDecision.KEEP)}>Keep my copy</button>
      </footer>
    </Dialog>
  )
}
