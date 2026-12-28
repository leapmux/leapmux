import type { Accessor, JSX, ParentComponent } from 'solid-js'
import { children, createSignal, onCleanup, useContext } from 'solid-js'
import { createStableContext } from '~/lib/createStableContext'

type ActionContent = Accessor<JSX.Element>

const ViewerActionContext = createStableContext<(content: ActionContent) => void>('common/viewerActions')

/**
 * Each viewer owns one place in its header for the active document's actions.
 * The document keeps the controls alive only while it owns their image or SVG.
 */
export function createViewerActions() {
  const [current, setCurrent] = createSignal<ActionContent>()
  const register = (content: ActionContent) => {
    setCurrent(() => content)
    onCleanup(() => setCurrent(active => active === content ? undefined : active))
  }
  const Provider: ParentComponent = props => (
    <ViewerActionContext.Provider value={register}>{props.children}</ViewerActionContext.Provider>
  )
  return { Provider, actions: () => current()?.() }
}

export const ViewerActions: ParentComponent = (props) => {
  const register = useContext(ViewerActionContext)
  const content = children(() => props.children)
  register?.(content)
  return <>{!register && content()}</>
}
