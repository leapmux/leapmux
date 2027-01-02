import { createStableContext } from '~/lib/createStableContext'

export interface SideChatWorker {
  workerId: string
  name: string
  online: boolean
}

/** What a side chat needs from the shell. */
export interface SideChatHost {
  /** Shows a saved chat in the Side Chats tab. Resolves to false when the tab cannot open. */
  openInTab: (workerId: string, chatId: string) => Promise<boolean>
  /** Goes to the place that a chat is about, and shows its card between the lines of a file. */
  showSource: (chatId: string) => void
  /** Every Worker of the account, with the name that the user sees. */
  workers: () => readonly SideChatWorker[]
  isWorkspaceArchived: (workspaceId: string) => boolean
  /** Whether a workspace exists and takes changes. It is false for an archived one also. */
  isWorkspaceWritable: (workspaceId: string) => boolean
}

export const SideChatHostContext = createStableContext<SideChatHost>('sidechat/host')
