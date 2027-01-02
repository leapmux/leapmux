import type { Component } from 'solid-js'
import type { MemoryTarget } from './memoryShell'
import type { MemoryStore } from '~/stores/memory.store'
import { useViewerWidth } from '~/hooks/useViewerWidth'
import * as styles from './memory.css'
import { MemoryContent } from './MemoryDialog'

export interface MemoryTabViewProps {
  store: MemoryStore
  target: MemoryTarget
  visible: boolean
  registerCloseGuard: (guard: () => Promise<boolean>) => () => void
}

/** The workspace owns the tab. The account supplies the entries and roles. */
export const MemoryTabView: Component<MemoryTabViewProps> = (props) => {
  let root!: HTMLDivElement
  const width = useViewerWidth(() => root)
  return (
    <div class={styles.tab} ref={root} data-testid="memory-tab">
      <MemoryContent
        store={props.store}
        target={props.target}
        tab={{
          width,
          visible: () => props.visible,
          registerCloseGuard: guard => props.registerCloseGuard(guard),
        }}
      />
    </div>
  )
}
