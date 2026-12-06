import { createSignal, onCleanup, onMount } from 'solid-js'

const [documentVisible, setDocumentVisible] = createSignal(true)
let subscribers = 0

function updateVisibility() {
  setDocumentVisible(document.visibilityState !== 'hidden')
}

export function useDocumentVisibility() {
  onMount(() => {
    if (++subscribers === 1) {
      updateVisibility()
      document.addEventListener('visibilitychange', updateVisibility)
    }
    onCleanup(() => {
      if (--subscribers === 0)
        document.removeEventListener('visibilitychange', updateVisibility)
    })
  })
  return documentVisible
}
