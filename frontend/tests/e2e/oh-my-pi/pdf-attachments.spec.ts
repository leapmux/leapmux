import type { PDFScenario } from '../helpers/pdfPathScenario'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { isObject } from '../../../src/lib/jsonPick'
import { withCleanup } from '../helpers/cleanup'
import { systemText } from '../helpers/mockModelScript'
import { withNativeConfigurationFile } from '../helpers/nativeConfigurationFile'
import { selectedAgentTabId } from '../helpers/nativeScenario'
import { ohMyPiAgentDirectory } from '../helpers/ohMyPiEnvironment'
import { createOutputGate } from '../helpers/outputGate'
import { exercisePDFChild, exercisePDFPathSend, exercisePDFPathSteer, openPDFWorkspace, pdfApprovalButton, pdfRouteTitle, withPDFChildApprovals } from '../helpers/pdfPathScenario'
import { backgroundBashToolCall, bashToolCall, ohMyPiYieldToolCall } from '../helpers/providerToolCalls'
import { getGlobalState } from '../helpers/server'
import { HELD_CHILD_NAME, HELD_CHILD_TITLE, openHeldChildTab } from '../helpers/subagentRegistry'
import { assistantBubbles } from '../helpers/ui'
import { ohMyPiTest } from '../ohmypi-fixtures'
import { ohMyPiHeldChild } from './childScenario'
import { nativeContext } from './scenarios'

for (const route of ['ordinary', 'nested', 'before']) {
  ohMyPiTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested')
    const options: PDFScenario = { directory, wrapOutput: true }
    if (route === 'before')
      await exercisePDFPathSteer(context, options, 'before')
    else
      await exercisePDFPathSend(context, options)
  })
}

const childInstruction = 'You are operating on a piece of work assigned to you by the main agent.'

for (const active of [false, true]) {
  ohMyPiTest(`delivers a PDF to the addressed child on ${active ? 'active child steer' : 'idle child send'}`, async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const run = async () => {
      const directory = await openPDFWorkspace(context, false)
      const parentId = await selectedAgentTabId(page)
      const job = createOutputGate(directory)
      const readyCommand = 'printf child-ready'
      const waiting = 'The child is waiting for its background job.'
      const output = 'OMP_IDLE_CHILD_JOB_OUTPUT'
      if (!active) {
        await modelScript.rule({
          name: 'the child waits for its job',
          when: {
            system: childInstruction,
            lastMessage: { role: 'tool', text: 'backgrounded as ' },
          },
          respond: { text: waiting },
          once: true,
        }, {
          name: 'the child yields after the job',
          when: {
            system: childInstruction,
            lastMessage: { text: output },
          },
          respond: {
            toolCalls: [
              ohMyPiYieldToolCall('idle-yield', 'Background job completed'),
            ],
          },
          once: true,
        })
      }
      const held = ohMyPiHeldChild()
      const child = await withPDFChildApprovals(context, () => openHeldChildTab(context, {
        ...held,
        childTurn: {
          system: childInstruction,
          ...held.childTurn,
          lastMessage: { role: 'user' },
        },
        ...(!active
          ? {
              rootTurnsAfterSpawn: [
                { text: 'Waiting for the child.' },
                { text: 'The child completed the job.' },
              ],
            }
          : {}),
        heldAnswer: {
          toolCalls: [
            active
              ? bashToolCall(context.provider, 'child-ready', readyCommand)
              : backgroundBashToolCall(context.provider, 'idle-job', job.hold(`printf %s ${output}`)),
          ],
        },
      }), pdfApprovalButton(page, parentId, HELD_CHILD_TITLE)
        .or(pdfApprovalButton(page, parentId, HELD_CHILD_NAME)), async () => { job.release() })
      const release = async () => {
        job.release()
        await child.release()
      }
      await withCleanup(async () => {
        if (!active) {
          await withPDFChildApprovals(context, async () => {
            await child.release()
            await expect(assistantBubbles(page).filter({ hasText: waiting })).toBeVisible()
          }, pdfApprovalButton(page, child.childId, output), release)
        }
        await exercisePDFChild(context, {
          directory,
          wrapOutput: true,
          owner: request => systemText(request.protocol, request.body).includes(childInstruction)
            ? 'target'
            : 'other',
        }, {
          parentId,
          childId: child.childId,
          active,
          ...(active
            ? { beforeReadApproval: readyCommand }
            : {}),
          release,
          finish: active
            ? child.finish
            : async () => {
              // The Worker remains busy until the outstanding job settles. The reply proves the read completed.
              await expect(assistantBubbles(page).filter({ hasText: /PDFANSWER[a-f0-9]{32}/ })).toBeVisible()
              job.release()
              await child.finish()
            },
          matches: marker => ({ system: childInstruction, body: marker }),
          complete: text => active
            ? {
                text,
                toolCalls: [
                  ohMyPiYieldToolCall('steered-child-yield', 'PDF read completed'),
                ],
              }
            : { text },
        })
      }, release)
    }
    if (active)
      return run()
    const { HOME: home, OMP_PROFILE: profile } = leapmuxServer.agentEnv
    if (!home || !profile)
      throw new Error('The idle child needs a private Oh My Pi profile.')
    const path = join(ohMyPiAgentDirectory(home, profile), 'config.yml')
    const config: unknown = JSON.parse(readFileSync(path, 'utf8'))
    if (!isObject(config))
      throw new Error('Oh My Pi has no native configuration.')
    await withNativeConfigurationFile({
      path,
      content: JSON.stringify({
        ...config,
        async: { enabled: true },
      }),
      runDir: getGlobalState().tmpDir,
    }, run)
  })
}
