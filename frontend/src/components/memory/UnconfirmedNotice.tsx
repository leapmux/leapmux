import type { Component } from 'solid-js'
import { Show } from 'solid-js'
import { NoticeBox } from '~/components/common/NoticeBox'
import { useMemoryView } from './memoryView'

/** Says that nobody knows whether the last one-click change is saved, and sends it again. */
export const UnconfirmedNotice: Component = () => {
  const { writer } = useMemoryView()
  return (
    <Show when={writer.unconfirmed()}>
      {missing => (
        <NoticeBox warning actions={<button type="button" class="outline small" disabled={writer.busy()} onClick={() => missing().retry()}>Retry</button>}>
          {missing().text}
        </NoticeBox>
      )}
    </Show>
  )
}
