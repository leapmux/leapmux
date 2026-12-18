import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { HERMES_OPTION } from '../../../src/generated/contracts/hermes-protocol'
import { withCleanup } from '../helpers/cleanup'
import { readHermesConfiguration } from '../helpers/hermesEnvironment'
import { startHostTunnel } from '../helpers/hostTunnel'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { exerciseNativeOption } from '../helpers/nativeSettings'
import { createTestDirectory } from '../helpers/runDirectory'
import { startTlsProxy } from '../helpers/tlsProxy'
import { expectMissingSetting } from '../helpers/unsupportedConfiguration'
import { hermesTest } from '../hermes-fixtures'
import { withPrivateHermesProfile } from './privateProfile'
import { nativeContext, relatedNativeProof } from './scenarios'

/** A model whose service sells a fast serving tier, and the only host that Hermes sends the tier to. */
const FAST_MODEL = { provider: 'openai-api', id: 'gpt-5.5', host: 'api.openai.com' }

/** The address of the mock model server, which the profile of the suite states. */
function mockModelOrigin(home: string): string {
  const { model } = readHermesConfiguration(home) as { model: { base_url: string } }
  return new URL(model.base_url).origin
}

// Hermes sends the tier only to the own host of the model service. The private gateway reaches the mock model server
// under that name, through a proxy and a certificate of the test.
hermesTest('sends the selected fast tier with each native request before and after reload', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  const certificates = join(createTestDirectory('hermes-fast-tls-'), 'certificates')
  mkdirSync(certificates)
  const tls = await startTlsProxy(`${mockModelOrigin(leapmuxServer.agentEnv.HERMES_HOME!)}/healthz`, certificates, [FAST_MODEL.host])
  await withCleanup(async () => {
    const tunnel = await startHostTunnel({
      [`${FAST_MODEL.host}:443`]: Number(new URL(tls.url).port),
    })
    await withCleanup(() => withPrivateHermesProfile(native, {
      name: 'fast',
      configure: configuration => ({
        ...configuration,
        model: { provider: FAST_MODEL.provider, default: FAST_MODEL.id },
        // The verifier of macOS refuses the certificate of the test. This entry makes OpenSSL verify it for this host.
        custom_providers: [
          { name: 'fast-host', base_url: `https://${FAST_MODEL.host}/v1`, ssl_ca_cert: tls.certificatePath },
        ],
      }),
      env: {
        // The suite points this address at the mock server, and Hermes then sends no tier.
        OPENAI_BASE_URL: '',
        HTTPS_PROXY: tunnel.url,
        https_proxy: tunnel.url,
      },
    }, async (context) => {
      await openNativeAgent(context, {
        overrides: { model: `${FAST_MODEL.provider}/${FAST_MODEL.id}` },
      })
      await exerciseNativeOption(context, {
        groupId: HERMES_OPTION.FastMode,
        value: 'on',
        nativeProof: request => expect(request.body).toMatchObject({ model: FAST_MODEL.id, service_tier: 'priority' }),
      })
      await exerciseNativeOption(context, {
        groupId: HERMES_OPTION.FastMode,
        value: 'off',
        nativeProof: request => expect(request.body).not.toHaveProperty('service_tier'),
      })
      expect(tunnel.opened()).toContain(`${FAST_MODEL.host}:443`)
    }), tunnel.close)
  }, tls.close)
})

hermesTest('offers no fast mode for a model whose service has no fast tier', async ({ native }) => {
  await expectMissingSetting(native, {
    feature: 'fast-mode',
    relatedProof: () => relatedNativeProof(native),
  })
})
