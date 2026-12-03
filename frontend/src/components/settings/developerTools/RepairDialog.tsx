import type { SetupDestination } from '~/api/developerTools'
import type { SetupResource } from '~/generated/proto/leapmux/v1/setup_pb'
import { create } from '@bufbuild/protobuf'
import { createSignal, onCleanup, onMount, Show } from 'solid-js'
import { setupClient } from '~/api/developerTools'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Dialog } from '~/components/common/Dialog'
import { SetupEditDecision, SetupIntentSchema, SetupMode } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage } from '~/lib/errors'
import * as styles from './DeveloperTools.css'

export function RepairDialog(props: { destination: SetupDestination, resource: SetupResource, onClose: () => void, decide: (decision: SetupEditDecision) => void }) {
  const [diff, setDiff] = createSignal('')
  const [error, setError] = createSignal('')
  const [ready, setReady] = createSignal(false)
  const controller = new AbortController()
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
      const intent = create(SetupIntentSchema, {
        destinationId: destination.inventory!.destinationId,
        mode: SetupMode.CONFIGURE,
        ...(resource.key?.option.case === 'startupProfileId' || resource.key?.option.case === 'startupFile'
          ? {
              repairs: [
                { resourceId: resource.id, revision: resource.revision, decision: SetupEditDecision.BACK_UP_AND_REPLACE },
              ],
            }
          : {
              compareResourceIds: [resource.id],
            }),
      })
      const response = await setupClient(destination.workerId).previewSetup({ intent }, { signal: controller.signal })
      controller.signal.throwIfAborted()
      if (response.destinationId !== intent.destinationId)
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
      <div class={styles.panel}>
        <strong>{props.destination.label}</strong>
        <code>{props.resource.path}</code>
        <p>Keep the installed file, or save a backup before replacing it. Review the resulting change before Apply.</p>
        <Show when={diff()}><pre class={styles.pre}>{diff()}</pre></Show>
        <Show when={error()}><p role="alert">{error()}</p></Show>
        <div class={styles.actions}>
          <button ref={safe} type="button" class="outline" onClick={() => props.decide(SetupEditDecision.KEEP)}>Keep my copy</button>
          <ConfirmButton disabled={!ready()} class="outline" confirmLabel="Confirm backup and replacement" onClick={() => props.decide(SetupEditDecision.BACK_UP_AND_REPLACE)}>Back up and replace…</ConfirmButton>
          <button type="button" class="ghost" onClick={() => props.onClose()}>Cancel</button>
        </div>
      </div>
    </Dialog>
  )
}
