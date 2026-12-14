export interface FileTreeOps {
  refresh: () => void
  toggleHiddenFiles: () => void
}

const dialogOpsStack: FileTreeOps[] = []
const sidebarOpsStack: FileTreeOps[] = []
const inlinePickers: { ops: FileTreeOps, active: () => boolean }[] = []

function unregister<T>(stack: T[], ops: T): void {
  const idx = stack.lastIndexOf(ops)
  if (idx >= 0)
    stack.splice(idx, 1)
}

function activeOps(): FileTreeOps | undefined {
  return dialogOpsStack.at(-1) ?? inlinePickers.findLast(picker => picker.active())?.ops ?? sidebarOpsStack.at(-1)
}

export function registerDialogFileTreeOps(ops: FileTreeOps): () => void {
  dialogOpsStack.push(ops)
  return () => unregister(dialogOpsStack, ops)
}

export function registerInlineFileTreeOps(ops: FileTreeOps, active: () => boolean): () => void {
  const picker = { ops, active }
  inlinePickers.push(picker)
  return () => unregister(inlinePickers, picker)
}

export function registerSidebarFileTreeOps(ops: FileTreeOps): () => void {
  sidebarOpsStack.push(ops)
  return () => unregister(sidebarOpsStack, ops)
}

export function refreshFileTree(): void {
  activeOps()?.refresh()
}

export function refreshDialogFileTree(): void {
  dialogOpsStack.at(-1)?.refresh()
}

export function toggleHiddenFiles(): void {
  activeOps()?.toggleHiddenFiles()
}
