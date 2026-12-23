# `providers/` — the provider plugins

Layer 1 of the chat render pipeline. A plugin reads ONE agent's own wire format and
returns the provider-neutral model (`../model/`, layer 2); the shared renderers
(`../results/`, layer 3) draw it. A plugin never draws a transcript row, and shared
code never parses a provider's bytes.

`registry.ts` holds the `Provider` interface every plugin fills. It mirrors the
backend's `agent.Provider`, and each side carries the hooks its own layer needs.

## Where a module goes

Two locations, and one question decides between them: **does this module turn the
provider's bytes into model?**

- **`extractors/`** — yes. Every reader that answers a `ToolCall`, a `ChatRow`, a
  `TurnEnd` or a `NotificationEntry`.
- **the provider's root** — no. Plugin registration, the control path (a permission
  prompt, a question form, an elicitation), the wire vocabulary, and the settings.

## The module names

One name for each job, in every provider that has that job. A provider omits the file
when it has no such job; it never renames it.

| File | What it holds |
|---|---|
| `plugin.ts` | The `registerProvider` call, and nothing else that another module can hold. |
| `protocol.ts` | Wire tokens only the frontend interprets. Shared tokens live in a generated contract. |
| `toolKinds.ts` | The wire name to `ToolKind` table (`<PROVIDER>_TOOL_KINDS`) and the lookup over it. |
| `toolNames.ts` | The tool NAME vocabulary (`<PROVIDER>_TOOL_NAMES`) and its aliases. |
| `classification.ts` | Which shared message category one frame takes. |
| `extractControl.ts` | One control request read into `ControlPrompt`. |
| `elicitation.ts` | One elicitation form read into `ElicitationRequest`. |
| `askUserQuestion.ts` | The question-request half of the control path: recognize, read, answer. |
| `resolveMessage.ts` | The `Provider.resolveMessage` hook: supplemental content merged into the payload for DISPLAY. |
| `toolSupplement.ts` | The stored supplement read into a typed struct. Input to extraction, not model. |
| `resumeHandle.ts` | The `Provider.validateResumeHandle` hook: which resume handles this provider accepts. |
| `<Provider><Component>.tsx` | A control surface this provider answers itself. The file carries its component's name. |
| `toolResults.fixtures.ts` | Test DATA for the sibling `toolResults.test.ts`. Nothing that ships imports it. |
| `extractors/row.ts` | The `extractRow` entry: one transcript row into `ChatRow`. |
| `extractors/toolCall.ts` | The tool-call entry: one call into `ToolCall`, as `<provider>ToolCall`. |
| `extractors/<kind>.ts` | One `ToolKind`'s reader, named for the kind it answers — `agent.ts`, `read.ts`, `todo.ts`. |
| `extractors/notification.ts` | One notification frame into `NotificationEntry[]`. |
| `extractors/resultDivider.ts` | One turn-end frame into the details of its divider, for the outcome that the completion states. |
| `extractors/toolCommon.ts` | The row shape the kind readers beside it share. |
| `testUtils.tsx` | The shared test helpers a provider FAMILY reuses. `acp/` and `zcode/` hold one each. |

**`extractors/search.ts` answers a FAMILY of kinds, and it is the one file that does.**
`grep`, `glob` and `search` read one output format, and the tool that ran is what picks
between the three. Which of them a provider sends differs -- `acp/` answers `search`
alone, and `claude/`, `pi/` and `zcode/` answer `grep` and `glob` -- so a split by kind
would give the reader three files for one format, and a different three in each
provider. No other kind shares a reader this way.

**There is no `renderers/` directory, and a guard refuses one.** Four providers carried
one until the pipeline closed. Every module in them answered model rather than markup, so
the name sent each reader to the wrong layer. They are `extractors/` now.

**Codex has no `extractors/toolCall.ts`, and that is the shape of its protocol.** One
Codex item carries the arguments and result data. The request frame and the result
frame differ only in status -- so reading the row and reading the call are one read, and
`extractors/row.ts` does both. A second module there would be a boundary the data does
not have. An Agent Client Protocol member with no adapter has none for a different
reason: the shared build in `acp/` reads its calls. Providers with separate tool request
and result frames keep a tool-call reader.

**Codex has no `toolKinds.ts`, because it sends no tool name.** The item TYPE is its
whole tool identity, and `CodexToolFacts.type` says so at its declaration. Three facts
follow from that.

- The kind is a function of the WHOLE item, not a lookup in a table. `codexItemKind`
  reads `item.changes` for a file change, and the action for a web search.
- `codexItemKind` stays in `extractors/row.ts`, because it calls
  `extractors/webSearch.ts`. Every other vocabulary module runs the other way: an
  extractor imports it, and it imports no extractor.
- `itemVocabulary.ts` holds the vocabulary that IS a table and that the browser alone
  reads: the status words, and the one category that rides on a method. The item types
  and the JSON-RPC method names cross the language boundary, so
  `~/generated/contracts/codex-protocol` holds them and a call site imports them from
  there. `itemVocabulary.test.ts` walks the generated item types the way each
  `toolVocabulary.test.ts` walks a tool-name table.

## The families

Each provider that speaks the Agent Client Protocol builds its plugin with
`createACPProvider` (`acp/registerACPProvider.ts`). The registration calls in the
`plugin.ts` files are the one list of the members, so this file keeps no copy of it.
Grok Build and Devin CLI each call `registerACPProvider` in their plugin.
It builds and registers the plugin in one call.

Run this command from `frontend/` to list the members:

```sh
rg -l 'createACPProvider|registerACPProvider' --glob 'plugin.ts' src/components/chat/providers
```

Every other provider builds its own plugin and calls `registerProvider` in its own
`plugin.ts`. Some of them resemble another provider or a family, and the paragraphs
below state why each of those keeps its own reader.

**Copilot is not an Agent Client Protocol provider**, although
its adapter shape resembles one. It reaches the browser as native session events
rather than as the session updates `acp/` reads, `copilot/protocol.ts` unwraps them,
and the worker asserts its arguments hold no `--acp`.

**OpenCode v2 has a native plugin.** The Worker drives its native HTTP server and
persists its events. The plugin reads native events and projected message parts. The
Worker reads its native forms and permission requests into neutral prompts.

**Oh My Pi shares no code with Pi**, although omp began as a fork of Pi. Its RPC
events, commands and session files differ from Pi's, so `ohmypi/` reads omp's own
frames, and the worker drives omp through a package of its own.

### Tool calls over ACP

Both providers pass their adapter from `extractors/toolCall.ts` to `registerACPProvider`.
The adapter reads provider-specific fields such as Grok's `_meta["x.ai/tool"].name`.
Call `base()` for tools the shared ACP reader understands.

**`acpRemapFacts` is the supported route to re-derive the facts under a new kind. A
hand-written `{...facts}` is NOT.** `acpToolFacts` derives `args`, `text` and `images`
from the KIND and from the CONTENT, so a clone keeps all three at their pre-remap
values. The text then stays the text of the original frame. A completed read whose wire
content is empty falls back to that stale empty string, and it draws no result body at all.
`args` and `images` fail the same way: the `locations` path recovery never runs, and the
pictures stay the pictures of the original `rawInput`.

## The guards

- The `chat-pipeline` plugin of oxlint checks layer imports, shared provider decisions,
  forbidden correlated assertions, and plugin hook registration.
- `src/test-support/chatLayerStructure.test.ts` — the structure those lint rules
  assume: the module-name rules above (a PascalCase `.tsx` carries its
  component's name, and no `renderers/` directory comes back), every `classify`
  hook arriving from a `classification.ts` module, one `model/tools/<kind>.ts` file
  per `ToolKind`, and every exception path the lint config carves out pinned to
  a file that exists. It resolves each `classify` hook to the module it arrives
  from, and that module must be a `classification.ts`.
