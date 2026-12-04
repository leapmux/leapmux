import type { SetupDestination } from '~/api/developerTools'
import type { SetupIntent, SetupResource } from '~/generated/proto/leapmux/v1/setup_pb'
import { create } from '@bufbuild/protobuf'
import { createSignal, onCleanup, onMount, Show } from 'solid-js'
import { setupClient } from '~/api/developerTools'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Dialog } from '~/components/common/Dialog'
import { SetupEditDecision, SetupIntentSchema, SetupMode, SetupRepairSchema } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage } from '~/lib/errors'
import * as styles from './DeveloperTools.css'

export function RepairDialog(props: { destination: SetupDestination, resource: SetupResource, intent?: SetupIntent | undefined, onClose: () => void, decide: (decision: SetupEditDecision) => void }) {
  const [diff, setDiff] = createSignal('')
  const [error, setError] = createSignal('')
  const [ready, setReady] = createSignal(false)
  const controller = new AbortController()
  const removing = () => props.intent?.mode === SetupMode.UNINSTALL_SKILLS || props.intent?.mode === SetupMode.UNINSTALL_COMPLETION
  let safe!: HTMLButtonElement
  onCleanup(() => controller.abort())
  onMount(async () => {
    queueMicrotask(() => safe.focus())
    const { resource, destination } = props
    // Command files can be binaries. The reviewed link and prospective backup identify the replacement.
    if (resource.key?.option.case === 'cliDirectory') {
      setReady(true)
      return
    }
    try {
      const base = props.intent ?? create(SetupIntentSchema, {
        destinationId: destination.inventory!.destinationId,
        mode: SetupMode.CONFIGURE,
      })
      const intent = removing() || resource.key?.option.case === 'startupProfileId'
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
      setDiff(change.diff + (change.diffTruncated ? '\nComparison truncated.' : ''))
      setReady(true)
    }
    catch (err) {
      if (!controller.signal.aborted)
        setError(formatErrorMessage(err))
    }
  })
  return (
    <Dialog title="Review local file" wide onClose={props.onClose}>
      <section class={styles.panel}>
        <strong>{props.destination.label}</strong>
        <code>{props.resource.path}</code>
        <p>
          {removing()
            ? 'Keep the installed file, or save a backup before removing it. Review the removal before Apply.'
            : 'Keep the installed file, or save a backup before replacing it. Review the resulting change before Apply.'}
        </p>
        <Show when={diff()}><pre class={styles.pre}>{diff()}</pre></Show>
        <Show when={error()}><p role="alert">{error()}</p></Show>
      </section>
      <footer class={actionsFooter}>
        <button type="button" class="outline" onClick={() => props.onClose()}>Cancel</button>
        <ConfirmButton
          disabled={!ready()}
          class="outline"
          confirmLabel={removing()
            ? 'Confirm backup and removal'
            : 'Confirm backup and replacement'}
          onClick={() => props.decide(SetupEditDecision.BACK_UP_AND_REPLACE)}
        >
          {removing()
            ? 'Back up and remove…'
            : 'Back up and replace…'}
        </ConfirmButton>
        <button ref={safe} type="button" onClick={() => props.decide(SetupEditDecision.KEEP)}>Keep my copy</button>
      </footer>
    </Dialog>
  )
}
