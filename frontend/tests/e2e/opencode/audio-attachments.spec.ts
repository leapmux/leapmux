import { OPTION_ID_EFFORT } from '../../../src/components/chat/settingsGroups'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { proveNativeAudioAttachments, proveNativeAudioModelRetry } from '../helpers/nativeAudioAttachments'
import { OPENCODE_MEDIA_MODEL_ID, withOpenCodeMediaCatalog } from '../helpers/openCodeMediaConfiguration'
import { opencodeTest } from '../opencode-fixtures'
import { nativeContext } from './scenarios'

// OpenCode 2.5.1 sends an audio attachment as inline media to a model that lists audio input on a Gemini API
// (packages/core/src/session/model-request.ts). The fixture model is a Google model with audio input.
opencodeTest('delivers WAV and FLAC bytes with and without prompts and retains the recordings after reload', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  await withOpenCodeMediaCatalog(leapmuxServer, ['audio'], async () => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await openNativeAgent(context, {
      directoryPrefix: 'opencode-audio-',
      overrides: {
        model: OPENCODE_MEDIA_MODEL_ID,
        optionValues: { [OPTION_ID_EFFORT]: 'auto' },
      },
    })
    await proveNativeAudioAttachments(context, 'google-generative-language')
  })
})

// The Worker refuses a recording for a model whose catalog lists no audio input, and keeps it in the queue.
opencodeTest('retains unsupported audio input and retries it after a native model switch', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  await withOpenCodeMediaCatalog(leapmuxServer, ['audio'], async (textModelID) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await openNativeAgent(context, {
      directoryPrefix: 'opencode-audio-refusal-',
      overrides: { model: textModelID },
    })
    await proveNativeAudioModelRetry(context, OPENCODE_MEDIA_MODEL_ID)
  })
})

// Track the native route and its LeapMux integration: https://github.com/leapmux/leapmux/issues/498.
