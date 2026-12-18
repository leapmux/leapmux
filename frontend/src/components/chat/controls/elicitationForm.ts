import type { Schema } from '@cfworker/json-schema'
import type { ElicitationFieldRule, ElicitationPicture, ElicitationRequest } from '../model/controlPrompt'
import { Validator } from '@cfworker/json-schema'
import { isObject, pickString } from '~/lib/jsonPick'

export interface ElicitationOption {
  value: string
  label: string
}

export interface ElicitationField {
  key: string
  label: string
  description: string
  type: 'text' | 'number' | 'select' | 'multiple' | 'json'
  options: ElicitationOption[]
  initial: string
  hasDefault: boolean
  required: boolean
  /** The value is a secret: the form masks a text, and keeps it in memory alone. */
  secret: boolean
  /** The text can hold line breaks, so the form shows a text area. */
  multiline: boolean
  /** The hint that the field shows while it is empty, or ''. */
  placeholder: string
  /** The pictures that the field shows beside its question. */
  pictures: ElicitationPicture[]
}

export interface ElicitationForm {
  fields: ElicitationField[]
  visibleFields: (values: Record<string, string>) => ElicitationField[]
  read: (values: Record<string, string>) => { content?: Record<string, unknown>, error?: string }
}

function enumOptions(schema: Record<string, unknown>): ElicitationOption[] {
  if (Array.isArray(schema.enum)) {
    const labels = Array.isArray(schema.enumNames)
      ? schema.enumNames
      : []
    return schema.enum.map((value, index) => ({
      value: JSON.stringify(value),
      label: typeof labels[index] === 'string'
        ? labels[index]
        : String(value),
    }))
  }
  const variants = Array.isArray(schema.oneOf)
    ? schema.oneOf
    : Array.isArray(schema.anyOf)
      ? schema.anyOf
      : []
  if (variants.length > 0 && variants.every(item => isObject(item) && Object.hasOwn(item, 'const'))) {
    return variants.map(item => ({
      value: JSON.stringify(item.const),
      label: pickString(item, 'title', String(item.const)),
    }))
  }
  return []
}

function fieldFor(key: string, schema: unknown, required: boolean, rule: ElicitationFieldRule | undefined): ElicitationField {
  const definition = isObject(schema)
    ? schema
    : {}
  const multiple = definition.type === 'array' && isObject(definition.items)
  let options = enumOptions(multiple ? definition.items as Record<string, unknown> : definition)
  // A boolean keeps the titles that its schema gives its two values.
  if (definition.type === 'boolean' && options.length === 0) {
    options = [
      { value: 'true', label: 'Yes' },
      { value: 'false', label: 'No' },
    ]
  }
  const type = options.length > 0
    ? multiple ? 'multiple' : 'select'
    : definition.type === 'string'
      ? 'text'
      : definition.type === 'number' || definition.type === 'integer'
        ? 'number'
        : 'json'
  const initial = definition.default === undefined
    ? ''
    : type === 'text'
      ? String(definition.default)
      : JSON.stringify(definition.default)
  return {
    key,
    label: pickString(definition, 'title', key),
    description: pickString(definition, 'description', ''),
    type,
    options,
    initial,
    hasDefault: Object.hasOwn(definition, 'default'),
    required,
    secret: rule?.secret === true,
    multiline: rule?.multiline === true,
    placeholder: rule?.placeholder ?? '',
    pictures: rule?.pictures ?? [],
  }
}

/**
 * The key of one field in the control-answer record. The value of a secret field
 * stays in the record's secrets, which no storage holds, and the value of every
 * other field in its durable choices.
 */
export function elicitationFieldKey(key: string): string {
  return `elicitation:${JSON.stringify(key)}`
}

/** Build typed inputs while the validator retains the complete provider schema. */
export function createElicitationForm(schema: unknown, fieldRules: readonly ElicitationFieldRule[] = []): ElicitationForm {
  const definition = isObject(schema)
    ? schema
    : undefined
  const properties = definition && isObject(definition.properties)
    ? definition.properties
    : undefined
  const required = definition && Array.isArray(definition.required)
    ? definition.required
    : []
  const rules = new Map(fieldRules.map(rule => [rule.key, rule]))
  const fields = properties
    ? Object.entries(properties).map(([key, value]) => fieldFor(key, value, required.includes(key), rules.get(key)))
    : [
        fieldFor('', {}, true, undefined),
      ]
  let validator: Validator | undefined
  let schemaError: string | undefined
  try {
    if (!definition && typeof schema !== 'boolean')
      throw new Error('Could not read the form schema.')
    // Ajv compiles schemas with new Function. The production content security policy forbids it.
    // The validator adds lookup metadata. JSON serialization also copies reactive store proxies,
    // which structuredClone rejects. The provider schema contains JSON values only.
    const validationSchema: Schema | boolean = JSON.parse(JSON.stringify(schema))
    // Conditional required fields are checked against active fields below.
    if (isObject(validationSchema) && Array.isArray(validationSchema.required))
      validationSchema.required = validationSchema.required.filter(key => !rules.get(key)?.conditions?.length)
    validator = new Validator(validationSchema, '2020-12')
  }
  catch {
    schemaError = 'Could not read the form schema.'
  }
  return {
    fields,
    visibleFields(values) {
      const { active } = readFields(fields, rules, values)
      return active.filter(field => !rules.get(field.key)?.hidden)
    },
    read(values) {
      if (!validator) {
        // Every path that leaves the validator unset has set `schemaError`;
        // `?? ''` is the type-level guard alone.
        return { error: schemaError ?? '' }
      }
      try {
        const { entries, active, error } = readFields(fields, rules, values)
        if (error)
          return { error }
        const content: unknown = properties
          ? Object.fromEntries(entries)
          : entries.get('')
        if (!isObject(content))
          return { error: 'Enter a JSON object.' }
        for (const key of required) {
          if (typeof key === 'string' && active.some(field => field.key === key) && !Object.hasOwn(content, key))
            return { error: `${fields.find(field => field.key === key)?.label || key} is required.` }
        }
        const result = validator.validate(content)
        if (!result.valid) {
          const first = result.errors[0]
          return {
            error: first
              ? `${first.instanceLocation === '#'
                ? 'Response'
                : first.instanceLocation}: ${first.error.replace(/^Instance /, 'The value ')}`
              : 'Check the form values.',
          }
        }
        return { content }
      }
      catch {
        return { error: 'The form schema could not validate this response.' }
      }
    },
  }
}

/** Evaluate in field order so an inactive answer cannot activate a later field. */
function readFields(fields: readonly ElicitationField[], rules: ReadonlyMap<string, ElicitationFieldRule>, values: Record<string, string>) {
  const entries = new Map<string, unknown>()
  const active: ElicitationField[] = []
  let error: string | undefined
  for (const field of fields) {
    const conditions = rules.get(field.key)?.conditions ?? []
    if (!conditions.every((condition) => {
      if (!entries.has(condition.field))
        return false
      const value = entries.get(condition.field)
      const equal = Array.isArray(value)
        ? value.includes(condition.value)
        : value === condition.value
      return condition.comparison === 'equal'
        ? equal
        : !equal
    })) {
      continue
    }
    active.push(field)
    const key = elicitationFieldKey(field.key)
    const value = values[key] ?? field.initial
    if (value === '' && (field.type !== 'text' || (!Object.hasOwn(values, key) && !field.hasDefault)))
      continue
    try {
      const parsed: unknown = field.type === 'text'
        ? value
        : JSON.parse(value, (_key, value: unknown) => {
            if (typeof value === 'number' && (!Number.isFinite(value) || (Number.isInteger(value) && !Number.isSafeInteger(value))))
              throw new RangeError('The number cannot be represented exactly.')
            return value
          })
      entries.set(field.key, parsed)
    }
    catch (cause) {
      error ??= cause instanceof RangeError
        ? `${field.label || 'Response'}: This number is too large to send without changing its value.`
        : `${field.label || 'Response'}: Enter valid ${field.type === 'number'
          ? 'number'
          : 'JSON'}.`
    }
  }
  return { entries, active, error }
}

/** URL interactions open only explicit HTTP or HTTPS links. */
export function elicitationURL(value: string | undefined): string | undefined {
  try {
    const url = new URL(value ?? '')
    if ((url.protocol === 'https:' || url.protocol === 'http:') && !url.username && !url.password)
      return url.href
  }
  catch {
    return undefined
  }
  return undefined
}

/** The worker restores the provider's original response identifier. */
export const ELICITATION_ACCEPT_CHOICE = 'elicitation-accept-choice'

/**
 * The key of the accept choice that an accept sends: the one the reader picked when the
 * request offers it, else the first that the request offers, else "" for a plain accept.
 * The pill group draws the same key as selected, so the accept sends what the reader
 * sees. The Worker's provider reads the choice's metadata by its key.
 */
export function elicitationAcceptChoiceKey(request: ElicitationRequest, choices: Record<string, string>): string {
  const offered = request.acceptChoices ?? []
  const picked = choices[ELICITATION_ACCEPT_CHOICE]
  return offered.find(choice => choice.key === picked)?.key ?? offered[0]?.key ?? ''
}
