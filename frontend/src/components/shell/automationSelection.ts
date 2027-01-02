import type { AutomationRef } from '~/components/automation/automationShell'
import type { WorkspaceTitlesStore } from '~/stores/workspaceTitles.store'
import { createEffect, createSignal, untrack } from 'solid-js'
import { workspaceTitleText } from '~/lib/workspaceTitle'

/** The Hub can show a workspace row before a Worker tells us that an Automation owns it.
 * Consume one click once, so closing the tab cannot reopen it. */
export function createAutomationSelection(
  titles: Pick<WorkspaceTitlesStore, 'titleOf' | 'automationOf'>,
  stillEmpty: (id: string) => boolean,
  open: (ref: AutomationRef) => void,
) {
  const [pending, setPending] = createSignal<string>()
  createEffect(() => {
    const id = pending()
    if (!id)
      return
    if (!stillEmpty(id)) {
      setPending(undefined)
      return
    }
    const title = titles.titleOf({ id })
    if (title.kind === 'loading')
      return
    const owner = titles.automationOf({ id })
    setPending(undefined)
    if (owner)
      untrack(() => open({ ...owner, workspaceId: id, name: workspaceTitleText(title) }))
  })
  return (id: string) => setPending(id)
}
