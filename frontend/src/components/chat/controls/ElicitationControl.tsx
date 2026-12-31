import type { Component } from 'solid-js'
import type { ElicitationField } from './elicitationForm'
import type { ActionsProps, ContentProps, ControlAnswerState } from './types'
import type { ElicitationRequest } from '~/components/chat/model/controlPrompt'
import type { McpElicitationAction } from '~/generated/contracts/mcp-elicitation'
import { createMemo, createSignal, createUniqueId, For, Match, Show, Switch } from 'solid-js'
import { isPillOptions } from '~/components/common/pillOptions'
import { SecretInput } from '~/components/common/SecretInput'
import { SelectMenu } from '~/components/common/SelectMenu'
import { MCP_ELICITATION_ACTION, MCP_ELICITATION_MODE } from '~/generated/contracts/mcp-elicitation'
import { useTextareaCompletion } from '~/lib/completion/useTextareaCompletion'
import { themeStore } from '~/lib/themeStore'
import { UNTRUSTED_LINK_ATTRIBUTE } from '~/lib/untrustedLinkAttribute'
import * as styles from '../ControlRequestBanner.css'
import { MarkdownText } from '../MarkdownText'
import { elicitationDecision } from './controlDecision'
import { ControlDecisionFooter } from './ControlDecisionFooter'
import { ControlJson } from './ControlJson'
import { controlResponseErrorMessage, ReportedControlResponseError } from './controlResponseError'
import { controlRequestImageScope } from './controlResponseState'
import { createElicitationForm, ELICITATION_ACCEPT_CHOICE, elicitationAcceptChoiceKey, elicitationFieldKey, elicitationURL } from './elicitationForm'
import { PermissionRequestContent } from './PermissionRequestContent'
import { prepareSvgPicture, svgDataUrl, svgFigureColors } from './svgFigureTokens'
import { createControlChoice } from './types'

/** Read each field from its own store. A saved choice must never supply a secret. */
function formValues(state: ControlAnswerState, fields: ElicitationField[]): Record<string, string> {
  const values: Record<string, string> = {}
  for (const field of fields) {
    const key = elicitationFieldKey(field.key)
    const source = field.type === 'secret'
      ? state.secrets()
      : state.choices()
    const value = source[key]
    if (value !== undefined)
      values[key] = value
  }
  return values
}

/** Writes the value of one field: a secret to the secrets, which no storage holds. */
function setFieldValue(state: ControlAnswerState, field: ElicitationField, value: string) {
  const update = (previous: Record<string, string>) => ({ ...previous, [elicitationFieldKey(field.key)]: value })
  if (field.type === 'secret')
    state.setSecrets(update)
  else
    state.setChoices(update)
}

/** Free-text elicitation input or textarea wired with `:` and `&` completion (never secrets, numbers, or JSON). */
const ElicitationFreeTextField: Component<{
  id: string
  multiline: boolean
  value: () => string
  placeholder: string | undefined
  onInput: (value: string) => void
}> = (props) => {
  const [el, setEl] = createSignal<HTMLTextAreaElement | HTMLInputElement | undefined>(undefined)
  const completion = useTextareaCompletion({
    element: el,
    value: () => props.value(),
    setValue: next => props.onInput(next),
    config: () => ({
      triggers: ['emoji', 'character'],
      getTarget: () => ({}),
      placement: 'above',
    }),
  })
  return (
    <>
      <Show
        when={props.multiline}
        fallback={(
          <input
            ref={setEl}
            id={props.id}
            type="text"
            value={props.value()}
            placeholder={props.placeholder}
            onInput={event => props.onInput(event.currentTarget.value)}
          />
        )}
      >
        <textarea
          ref={setEl}
          id={props.id}
          value={props.value()}
          placeholder={props.placeholder}
          onInput={event => props.onInput(event.currentTarget.value)}
        />
      </Show>
      <completion.Popover />
    </>
  )
}

export const ElicitationContent: Component<ContentProps & { elicitation: ElicitationRequest }> = (props) => {
  const fallbackScopeId = createUniqueId()
  const markdownContext = {
    get imageScope() {
      return controlRequestImageScope(props.request, fallbackScopeId)
    },
  }
  const form = createMemo(() => createElicitationForm(props.elicitation.schema, props.elicitation.fieldRules))
  const values = createMemo(() => formValues(props.answerState, form().fields))
  const validation = createMemo(() => form().read(values()))
  const setValue = (field: ElicitationField, value: string) => setFieldValue(props.answerState, field, value)
  const description = () => (
    <>
      <Show when={props.elicitation.server}><div>{props.elicitation.server}</div></Show>
      <MarkdownText text={props.elicitation.message} context={markdownContext} />
      <Show when={props.elicitation.description}><MarkdownText text={props.elicitation.description!} context={markdownContext} /></Show>
    </>
  )
  return (
    <>
      <Show
        when={props.elicitation.purpose === 'permission'}
        fallback={(
          <>
            <div class={styles.controlBannerTitle}>{props.elicitation.title || 'Input requested'}</div>
            {description()}
            <ControlJson value={props.elicitation.arguments} hideEmpty />
          </>
        )}
      >
        <PermissionRequestContent
          request={props.request}
          source={{
            // The generic title is the banner's own; any other replaces it.
            // Omitted when absent — `Show` reads it the same either way.
            ...(props.elicitation.title === undefined || props.elicitation.title === 'Permission required'
              ? {}
              : { title: props.elicitation.title }),
            input: props.elicitation.arguments,
          }}
        >
          {description()}
        </PermissionRequestContent>
      </Show>
      <Show when={props.elicitation.argumentNotice}><div class={styles.bannerHint}>{props.elicitation.argumentNotice}</div></Show>
      <Switch fallback={<p>This request type is not supported. You can reject or cancel it.</p>}>
        <Match when={props.elicitation.mode === MCP_ELICITATION_MODE.Form}>
          <Show when={form().fields.length > 0 || validation().error}>
            <fieldset disabled={props.optionsDisabled} style={{ 'min-width': '0', 'display': 'grid', 'gap': 'var(--space-3, 0.75rem)' }} data-elicitation-form data-testid="elicitation-form">
              <For each={form().visibleFields(values())}>
                {(field) => {
                  const id = createUniqueId()
                  const label = `${field.label || 'Response'}${field.required ? ' *' : ''}`
                  const value = () => values()[elicitationFieldKey(field.key)] ?? field.initial
                  const selected = createMemo(() => {
                    try {
                      const array: unknown = JSON.parse(value() || '[]')
                      return Array.isArray(array)
                        ? array.map(item => JSON.stringify(item))
                        : []
                    }
                    catch {
                      return []
                    }
                  })
                  const selectOptions = createMemo(() => [
                    { value: '', label: 'Select an option', pinned: true },
                    ...field.options,
                  ])
                  return (
                    <div>
                      <Show when={field.type === 'select'} fallback={<label for={id}>{label}</label>}>
                        <div>{label}</div>
                      </Show>
                      <Show when={field.description}><MarkdownText text={field.description} context={markdownContext} /></Show>
                      <For each={field.pictures}>
                        {(picture) => {
                          if (picture.kind === 'raster') {
                            return (
                              <img
                                class={styles.elicitationPicture}
                                src={picture.src}
                                alt={picture.alt}
                                width={picture.width}
                                height={picture.height}
                                data-testid={`elicitation-picture-${field.key}`}
                              />
                            )
                          }
                          // An <img> draws an SVG in its secure static mode: no script, no load, no link. The form
                          // never puts the markup of a picture into the page. It draws the figure tokens in the
                          // colours of the theme that shows, and draws the picture again when the theme changes.
                          const src = createMemo(() => svgDataUrl(prepareSvgPicture(picture.markup, svgFigureColors(themeStore.resolvedVariant()))))
                          return (
                            <img
                              class={styles.elicitationVectorPicture}
                              src={src()}
                              alt={picture.alt}
                              data-vector="true"
                              data-testid={`elicitation-picture-${field.key}`}
                            />
                          )
                        }}
                      </For>
                      <Switch>
                        <Match when={field.type === 'select'}>
                          <SelectMenu
                            ariaLabel={label}
                            value={value()}
                            options={selectOptions()}
                            emptyLabel="No options"
                            disabled={props.optionsDisabled}
                            data-testid={`elicitation-select-${field.key}`}
                            onChange={value => setValue(field, value)}
                          />
                        </Match>
                        <Match when={field.type === 'multiple'}>
                          <div id={id} role="group" aria-label={field.label}>
                            <For each={field.options}>
                              {option => (
                                <label>
                                  <input
                                    type="checkbox"
                                    checked={selected().includes(option.value)}
                                    onChange={(event) => {
                                      const next = event.currentTarget.checked
                                        ? [
                                            ...selected(),
                                            option.value,
                                          ]
                                        : selected().filter(value => value !== option.value)
                                      setValue(field, JSON.stringify(next.map(value => JSON.parse(value))))
                                    }}
                                  />
                                  {option.label}
                                </label>
                              )}
                            </For>
                          </div>
                        </Match>
                        <Match when={field.type === 'secret'}>
                          <SecretInput
                            id={id}
                            ariaLabel={label}
                            value={value()}
                            placeholder={field.placeholder || undefined}
                            disabled={props.optionsDisabled}
                            onInput={value => setValue(field, value)}
                            testId={`elicitation-secret-${field.key}`}
                          />
                        </Match>
                        <Match when={field.type === 'text' && field.multiline}>
                          <ElicitationFreeTextField
                            id={id}
                            multiline
                            value={value}
                            placeholder={field.placeholder || undefined}
                            onInput={next => setValue(field, next)}
                          />
                        </Match>
                        <Match when={field.type === 'text'}>
                          <ElicitationFreeTextField
                            id={id}
                            multiline={false}
                            value={value}
                            placeholder={field.placeholder || undefined}
                            onInput={next => setValue(field, next)}
                          />
                        </Match>
                        <Match when={field.type === 'number'}>
                          <input
                            id={id}
                            type="text"
                            inputMode="decimal"
                            value={value()}
                            placeholder={field.placeholder || undefined}
                            onInput={event => setValue(field, event.currentTarget.value)}
                          />
                        </Match>
                        <Match when={field.type === 'json'}>
                          <textarea id={id} value={value()} spellcheck={false} onInput={event => setValue(field, event.currentTarget.value)} />
                        </Match>
                      </Switch>
                    </div>
                  )
                }}
              </For>
              <Show when={validation().error}><div role="status">{validation().error}</div></Show>
            </fieldset>
          </Show>
        </Match>
        <Match when={props.elicitation.mode === MCP_ELICITATION_MODE.URL}>
          <Show when={elicitationURL(props.elicitation.url)} fallback={<p>The request contains no usable web link.</p>}>
            {url => <a href={url()} target="_blank" rel="noopener noreferrer nofollow" {...{ [UNTRUSTED_LINK_ATTRIBUTE]: '' }}>{url()}</a>}
          </Show>
        </Match>
      </Switch>
    </>
  )
}

export const ElicitationActions: Component<ActionsProps & { elicitation: ElicitationRequest }> = (props) => {
  const form = createMemo(() => createElicitationForm(props.elicitation.schema, props.elicitation.fieldRules))
  const answer = createMemo(() => form().read(formValues(props.answerState, form().fields)))
  const canAccept = () => props.elicitation.mode === MCP_ELICITATION_MODE.Form
    ? !!answer().content
    : props.elicitation.mode === MCP_ELICITATION_MODE.URL && !!elicitationURL(props.elicitation.url)
  const choice = createControlChoice(() => props.answerState, ELICITATION_ACCEPT_CHOICE)
  const acceptChoiceKey = () => elicitationAcceptChoiceKey(props.elicitation, props.answerState.choices())
  const choicePill = createMemo(() => {
    const options = props.elicitation.acceptChoices ?? []
    if (options.length < 2 || !isPillOptions(options))
      return undefined
    return {
      label: 'Allow as',
      options,
      selected: acceptChoiceKey(),
      onSelect: choice.setChoice,
    }
  })
  const [pending, setPending] = createSignal(false)
  const [error, setError] = createSignal('')
  const respond = async (action: McpElicitationAction) => {
    if (pending() || (action === MCP_ELICITATION_ACTION.Accept && !canAccept()))
      return
    setPending(true)
    setError('')
    try {
      await props.onDecide(elicitationDecision(action, props.elicitation.mode === MCP_ELICITATION_MODE.Form
        ? answer().content
        : undefined, acceptChoiceKey()))
    }
    catch (error) {
      if (!(error instanceof ReportedControlResponseError))
        setError(controlResponseErrorMessage(error))
    }
    finally {
      // A successful send can leave the request open when the Worker cannot confirm its response.
      // Reset pending after both success and failure so the user can answer that open request again.
      // A completed response removes this component, where the reset has no further effect.
      setPending(false)
    }
  }
  return (
    <ControlDecisionFooter
      hasEditorContent={false}
      answerPending={props.answerState.responsePending()}
      onSendFeedback={props.onTriggerSend}
      allowChoicePill={choicePill}
      error={error()}
      negativeAction={{
        label: props.elicitation.purpose === 'permission'
          ? 'Deny'
          : 'Reject',
        testId: 'control-deny-btn',
        disabled: pending(),
        onSelect: () => respond(MCP_ELICITATION_ACTION.Decline),
      }}
      positiveAction={{
        label: props.elicitation.purpose === 'permission'
          ? 'Allow'
          : 'Approve',
        testId: 'control-allow-btn',
        disabled: pending() || !canAccept(),
        onSelect: () => respond(MCP_ELICITATION_ACTION.Accept),
      }}
      additionalActions={() => [
        {
          label: 'Cancel',
          testId: 'control-cancel-btn',
          disabled: pending(),
          onSelect: () => respond(MCP_ELICITATION_ACTION.Cancel),
        },
      ]}
    />
  )
}
