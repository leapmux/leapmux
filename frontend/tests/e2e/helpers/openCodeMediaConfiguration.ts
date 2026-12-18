import type { NativeContextFixtures } from './nativeScenario'
import { join } from 'node:path'
import { isObject } from '../../../src/lib/jsonPick'
import { requireLoopbackHttpURL } from './agentEnvironmentInputs'
import { GEMINI_MODEL_ID, MOCK_PROVIDER_IDS } from './mockAgentEnvironment'
import { withNativeConfigurationFile } from './nativeConfigurationFile'
import { getGlobalState } from './server'

export const OPENCODE_MEDIA_MODEL_ALIAS = 'leapmux-media-fixture'
export const OPENCODE_MEDIA_MODEL_ID = `${MOCK_PROVIDER_IDS.openCode}/${OPENCODE_MEDIA_MODEL_ALIAS}`

function requireMediaFixtureEndpoint(baseURL: unknown): URL {
  if (typeof baseURL !== 'string')
    throw new TypeError('The OpenCode media fixture requires its private mock endpoint.')
  const endpoint = requireLoopbackHttpURL(baseURL, 'The OpenCode media fixture endpoint')
  if (endpoint.pathname !== '/v1')
    throw new Error('The OpenCode media fixture requires the private OpenAI /v1 endpoint.')
  return endpoint
}

/** The native inputs that the media model alias adds to the input of the private text model. */
export type OpenCodeMediaInput = 'audio' | 'video'

/** Add a native Google model that also takes `input`, while keeping the private provider's credentials and text models. */
export function openCodeMediaConfiguration(value: unknown, input: readonly OpenCodeMediaInput[]): { configuration: Record<string, unknown>, textModelID: string } {
  if (!isObject(value) || !isObject(value.model) || value.model.providerID !== MOCK_PROVIDER_IDS.openCode
    || typeof value.model.model !== 'string' || value.model.model === '') {
    throw new Error('The OpenCode media fixture requires its private mock model.')
  }
  const modelID = value.model.model
  const provider = isObject(value.providers)
    ? value.providers[MOCK_PROVIDER_IDS.openCode]
    : undefined
  const models = isObject(provider) && isObject(provider.models)
    ? provider.models
    : undefined
  const model = models?.[modelID]
  if (!models || !isObject(model) || !isObject(model.capabilities) || !Array.isArray(model.capabilities.input)
    || !model.capabilities.input.every(part => typeof part === 'string')) {
    throw new Error('The OpenCode media fixture requires a private mock model with native input capabilities.')
  }
  if (model.modelID !== undefined && model.modelID !== modelID)
    throw new Error('The OpenCode media fixture requires the existing private wire model.')
  if (Object.hasOwn(models, OPENCODE_MEDIA_MODEL_ALIAS))
    throw new Error('The private OpenCode media model alias already exists.')
  const settings = isObject(provider) && isObject(provider.settings)
    ? provider.settings
    : undefined
  const endpoint = requireMediaFixtureEndpoint(settings?.baseURL)
  return {
    textModelID: `${MOCK_PROVIDER_IDS.openCode}/${modelID}`,
    configuration: {
      providers: {
        [MOCK_PROVIDER_IDS.openCode]: {
          models: {
            [OPENCODE_MEDIA_MODEL_ALIAS]: {
              ...structuredClone(model),
              modelID: GEMINI_MODEL_ID,
              name: 'LeapMux media fixture',
              package: '@opencode/ai/providers/google',
              settings: {
                ...(isObject(model.settings)
                  ? structuredClone(model.settings)
                  : {}),
                baseURL: `${endpoint.origin}/v1beta`,
              },
              capabilities: {
                ...structuredClone(model.capabilities),
                input: [
                  ...new Set([
                    ...model.capabilities.input,
                    ...input,
                  ]),
                ],
              },
              variants: [],
            },
          },
        },
      },
    },
  }
}

/** Apply the private global model alias, which also takes `input`, while project configuration remains disabled. */
export async function withOpenCodeMediaCatalog(
  server: NativeContextFixtures['leapmuxServer'],
  input: readonly OpenCodeMediaInput[],
  use: (textModelID: string) => Promise<void>,
): Promise<void> {
  const root = server.agentEnv?.XDG_CONFIG_HOME
  const inline = server.agentEnv?.OPENCODE_CONFIG_CONTENT
  if (!root || !inline)
    throw new Error('The OpenCode media proof requires its private native configuration.')
  const value: unknown = JSON.parse(inline)
  const fixture = openCodeMediaConfiguration(value, input)
  await withNativeConfigurationFile({
    path: join(root, 'opencode', 'opencode.json'),
    content: JSON.stringify(fixture.configuration),
    runDir: getGlobalState().tmpDir,
  }, async () => { await use(fixture.textModelID) })
}
