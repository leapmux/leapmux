import { createStableContext } from '~/lib/createStableContext'

export interface SideChatWorker {
  workerId: string
  name: string
  online: boolean
}

/** What a side chat needs from the shell. */
export interface SideChatHost {
  /** Shows a saved chat in the Side Chats tab. */
  openInTab: (workerId: string, chatId: string) => void
  /** Goes to the place that a chat is about, and shows its card between the lines of a file. */
  showSource: (chatId: string) => void
  /** Every Worker of the account, with the name that the user sees. */
  workers: () => readonly SideChatWorker[]
  isWorkspaceArchived: (workspaceId: string) => boolean
  isActiveWorkspaceArchived: () => boolean
}

export const SideChatHostContext = createStableContext<SideChatHost>('sidechat/host')
