import { messageSpanKey } from '~/lib/messageSpan'
import { createChatStore } from '~/stores/chat.store'
import { createMessageContextResolver } from './messageContextResolver'
import { readWorkerImage, readWorkerImageSize } from './readWorkerImage'

/**
 * The messages of a transcript without a live agent, such as a previous attempt or the steps of a side chat.
 * Related rows come only from the messages that the caller loaded, because no agent answers for the others.
 */
export function createDetachedTranscript(opts: {
  /** It identifies the transcript, and is never sent as the ID of an agent by this function. */
  transcriptId: string
  /** The Worker that holds the files of the transcript. */
  workerId: string
  workingDir: () => string | undefined
  /** See MessageContextSources. */
  holdsOldest: () => boolean
  holdsNewest: () => boolean
}) {
  const { transcriptId, workerId } = opts
  const history = createChatStore()
  const messages = () => history.getMessages(transcriptId)
  const messageContext = createMessageContextResolver({
    scopeKey: transcriptId,
    messages,
    messageVersion: () => history.getMessageVersion(transcriptId),
    contentVersion: history.getMessageContentVersion,
    spanMessage: (identity, side) => history.getSpanMessage(transcriptId, identity, side),
    messageBySeq: seq => history.getLoadedMessageBySeq(transcriptId, seq),
    fetchSpan: async (identity) => {
      const key = messageSpanKey(identity)
      return messages().filter(message => messageSpanKey(message) === key)
    },
    fetchMessage: async seq => history.getLoadedMessageBySeq(transcriptId, seq),
    fetchFileImage: (path, signal) => readWorkerImage(workerId, path, opts.workingDir(), signal),
    fetchFileImageSize: (path, signal) => readWorkerImageSize(workerId, path, opts.workingDir(), signal),
    subscribe: observer => history.subscribeMessages(transcriptId, observer),
    subscribeWindowChanges: observer => history.subscribeWindowChanges(transcriptId, observer),
    retainContentVersion: id => history.retainMessageContentVersion(transcriptId, id),
    backgroundTask: () => undefined,
    progress: () => undefined,
    holdsOldest: opts.holdsOldest,
    holdsNewest: opts.holdsNewest,
  })
  return { history, messages, messageContext }
}
