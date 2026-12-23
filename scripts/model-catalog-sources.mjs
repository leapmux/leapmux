// The upstream sources of the model catalog, and one reader for each format.
//
// A reader turns the cached file of its source into neutral records. It converts what LeapMux understands and keeps the
// original record beside it, so a later use of another field needs no new download format.

/**
 * @typedef {object} CatalogRecord
 * @property {string} provider the provider ID as the source writes it
 * @property {string} id the model ID without the provider prefix of the source
 * @property {string} key the unchanged key or ID of the record in the source
 * @property {object} fields the unified fields that the record states, without a price
 * @property {object | null} pricing the prices in USD per million tokens, or null when the record states none
 * @property {object} record the original record
 */

const RAW_GITHUB = 'https://raw.githubusercontent.com'

export const CATALOG_SOURCES = [
  {
    id: 'litellm',
    name: 'LiteLLM',
    file: 'litellm.json',
    url: `${RAW_GITHUB}/BerriAI/litellm/main/model_prices_and_context_window.json`,
    homepage: 'https://github.com/BerriAI/litellm',
    license: 'MIT',
    read: readLitellm,
  },
  {
    id: 'modelsDev',
    name: 'models.dev',
    file: 'models-dev.json',
    url: 'https://models.dev/api.json',
    homepage: 'https://github.com/anomalyco/models.dev',
    license: 'MIT',
    read: readModelsDev,
  },
  {
    id: 'catwalk',
    name: 'Catwalk',
    file: 'catwalk.json',
    url: 'https://catwalk.charm.land/v3/providers',
    homepage: 'https://github.com/charmbracelet/catwalk',
    license: 'MIT',
    read: readCatwalk,
  },
  {
    id: 'genaiPrices',
    name: 'genai-prices',
    file: 'genai-prices.json',
    url: `${RAW_GITHUB}/pydantic/genai-prices/main/prices/data.json`,
    homepage: 'https://github.com/pydantic/genai-prices',
    license: 'MIT',
    read: readGenaiPrices,
  },
  {
    id: 'portkey',
    name: 'Portkey Models',
    file: 'portkey.json',
    // The repository holds one file for each provider, so the fetch script downloads the archive and joins them.
    url: 'https://codeload.github.com/Portkey-AI/models/tar.gz/refs/heads/main',
    homepage: 'https://github.com/Portkey-AI/models',
    license: 'MIT',
    archive: true,
    read: readPortkey,
  },
]

function isRecord(value) {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

/** A finite price that is not negative, rounded to a millionth of a dollar, or undefined. */
function usd(value, scale = 1) {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0
    ? Math.round(value * scale * 1e6) / 1e6
    : undefined
}

function positive(value) {
  return typeof value === 'number' && Number.isFinite(value) && value > 0
    ? value
    : undefined
}

function text(value) {
  return typeof value === 'string' && value.trim() !== ''
    ? value.trim()
    : undefined
}

function flag(value) {
  return typeof value === 'boolean'
    ? value
    : undefined
}

function textList(value) {
  const list = Array.isArray(value)
    ? value.filter(item => typeof item === 'string' && item !== '')
    : []
  return list.length > 0
    ? list
    : undefined
}

/** Drop the undefined values, and return undefined for an object that holds nothing else. */
export function compact(object) {
  const entries = Object.entries(object).filter(([, value]) => value !== undefined)
  return entries.length > 0
    ? Object.fromEntries(entries)
    : undefined
}

/** A price needs an input and an output rate. Zero for both is a free or an unknown price, which no vote may use. */
function pricing(rates, extra = {}) {
  if (!rates || rates.input === undefined || rates.output === undefined || (rates.input === 0 && rates.output === 0))
    return null
  return {
    usdPerMtok: rates,
    ...compact(extra),
  }
}

const LITELLM_RATES = {
  input_cost_per_token: 'input',
  output_cost_per_token: 'output',
  cache_read_input_token_cost: 'cacheRead',
  cache_creation_input_token_cost: 'cacheWrite',
  output_cost_per_reasoning_token: 'reasoning',
  input_cost_per_audio_token: 'inputAudio',
  output_cost_per_audio_token: 'outputAudio',
}
const LITELLM_RATE_PATTERN = new RegExp(`^(${Object.keys(LITELLM_RATES).join('|')})(_above_1hr)?(?:_above_(\\d+)k_tokens)?(?:_(batches|flex|priority))?$`)

function litellmPricing(entry) {
  const base = {}
  const modes = {}
  const tiers = new Map()
  for (const [field, value] of Object.entries(entry)) {
    const match = LITELLM_RATE_PATTERN.exec(field)
    const rate = usd(value, 1e6)
    if (!match || rate === undefined)
      continue
    const [, name, oneHour, tier, mode] = match
    const key = oneHour
      ? 'cacheWrite1h'
      : LITELLM_RATES[name]
    if (tier && mode)
      continue // The original record keeps the few prices that combine a tier with a mode.
    if (tier) {
      const aboveInputTokens = Number(tier) * 1000
      tiers.set(aboveInputTokens, {
        ...tiers.get(aboveInputTokens),
        [key]: rate,
      })
    }
    else if (mode) {
      const target = mode === 'batches'
        ? 'batch'
        : mode
      modes[target] = { ...modes[target], [key]: rate }
    }
    else {
      base[key] = rate
    }
  }
  return pricing(base, {
    tiers: tiers.size > 0
      ? [...tiers].sort(([a], [b]) => a - b).map(([aboveInputTokens, rates]) => ({ aboveInputTokens, usdPerMtok: rates }))
      : undefined,
    modes: compact(modes),
  })
}

function readLitellm(json) {
  const records = []
  for (const [key, entry] of Object.entries(json)) {
    if (key === 'sample_spec' || !isRecord(entry) || !text(entry.litellm_provider))
      continue
    const provider = entry.litellm_provider
    // A key can start with the provider, or with the family of the provider: "bedrock/..." has the provider
    // "bedrock_converse", and "vertex_ai/..." has "vertex_ai-anthropic_models".
    const slash = key.indexOf('/')
    const id = slash > 0 && provider.startsWith(key.slice(0, slash))
      ? key.slice(slash + 1)
      : key
    const efforts = textList(entry.reasoning_effort_levels)
    records.push({
      provider,
      id,
      key,
      fields: compact({
        mode: text(entry.mode),
        deprecationDate: text(entry.deprecation_date),
        successor: text(entry.successor_model),
        limits: compact({
          context: positive(entry.max_input_tokens) ?? positive(entry.max_tokens),
          output: positive(entry.max_output_tokens),
        }),
        modalities: compact({
          input: textList(entry.supported_modalities),
          output: textList(entry.supported_output_modalities),
        }),
        capabilities: compact({
          toolCall: flag(entry.supports_function_calling),
          structuredOutput: flag(entry.supports_response_schema),
          reasoning: flag(entry.supports_reasoning),
          vision: flag(entry.supports_vision),
          pdfInput: flag(entry.supports_pdf_input),
          audioInput: flag(entry.supports_audio_input),
          promptCaching: flag(entry.supports_prompt_caching),
          webSearch: flag(entry.supports_web_search),
          computerUse: flag(entry.supports_computer_use),
        }),
        reasoning: compact({ levels: efforts }),
      }) ?? {},
      pricing: litellmPricing(entry),
      record: entry,
    })
  }
  return { records, providers: [] }
}

function modelsDevRates(cost) {
  return compact({
    input: usd(cost?.input),
    output: usd(cost?.output),
    cacheRead: usd(cost?.cache_read),
    cacheWrite: usd(cost?.cache_write),
    reasoning: usd(cost?.reasoning),
    inputAudio: usd(cost?.input_audio),
    outputAudio: usd(cost?.output_audio),
  })
}

function readModelsDev(json) {
  const records = []
  const providers = []
  for (const [provider, { models, ...entry }] of Object.entries(json)) {
    providers.push({
      provider,
      fields: compact({
        name: text(entry.name),
        apiUrl: text(entry.api),
        docsUrl: text(entry.doc),
        envVars: textList(entry.env),
        npmPackage: text(entry.npm),
      }) ?? {},
      record: entry,
    })
    for (const [id, model] of Object.entries(models ?? {})) {
      const options = Array.isArray(model.reasoning_options)
        ? model.reasoning_options
        : []
      const budget = options.find(option => option.type === 'budget_tokens')
      const modes = Object.entries(model.experimental?.modes ?? {}).map(([name, mode]) => [
        name,
        modelsDevRates(mode.cost),
      ])
      records.push({
        provider,
        id,
        key: id,
        fields: compact({
          name: text(model.name),
          description: text(model.description),
          canonicalId: text(model.canonical_model_id),
          family: text(model.family),
          mode: text(model.type),
          status: text(model.status),
          openWeights: flag(model.open_weights),
          releaseDate: text(model.release_date),
          lastUpdated: text(model.last_updated),
          knowledgeCutoff: text(model.knowledge),
          limits: compact({
            context: positive(model.limit?.context),
            input: positive(model.limit?.input),
            output: positive(model.limit?.output),
          }),
          modalities: compact({
            input: textList(model.modalities?.input),
            output: textList(model.modalities?.output),
          }),
          capabilities: compact({
            toolCall: flag(model.tool_call),
            structuredOutput: flag(model.structured_output),
            reasoning: flag(model.reasoning),
            attachments: flag(model.attachment),
            temperature: flag(model.temperature),
          }),
          reasoning: compact({
            levels: textList(options.find(option => option.type === 'effort')?.values),
            budgetTokens: compact({
              min: positive(budget?.min),
              max: positive(budget?.max),
            }),
          }),
        }) ?? {},
        pricing: pricing(modelsDevRates(model.cost), {
          tiers: model.cost?.tiers?.filter(tier => tier.tier?.type === 'context' && positive(tier.tier.size)).map(tier => ({
            aboveInputTokens: tier.tier.size,
            usdPerMtok: modelsDevRates(tier),
          })),
          modes: compact(Object.fromEntries(modes)),
        }),
        record: model,
      })
    }
  }
  return { records, providers }
}

function readCatwalk(json) {
  const records = []
  const providers = []
  for (const { models, ...entry } of json) {
    providers.push({
      provider: entry.id,
      fields: compact({
        name: text(entry.name),
        // Catwalk writes a setting such as "$ANTHROPIC_API_ENDPOINT" where the user configures the address.
        apiUrl: text(entry.api_endpoint)?.startsWith('$')
          ? undefined
          : text(entry.api_endpoint),
        apiType: text(entry.type),
        envVars: text(entry.api_key)?.startsWith('$')
          ? [
              entry.api_key.slice(1),
            ]
          : undefined,
        defaultLargeModel: text(entry.default_large_model_id),
        defaultSmallModel: text(entry.default_small_model_id),
      }) ?? {},
      record: entry,
    })
    for (const model of models ?? []) {
      records.push({
        provider: entry.id,
        id: model.id,
        key: model.id,
        fields: compact({
          name: text(model.name),
          limits: compact({
            context: positive(model.context_window),
          }),
          defaultMaxOutputTokens: positive(model.default_max_tokens),
          maxAttachments: positive(model.max_attachments),
          capabilities: compact({
            vision: flag(model.capabilities?.vision),
            audioInput: flag(model.capabilities?.audio),
          }),
          reasoning: compact({
            levels: textList(model.reasoning?.effort_levels?.map(level => level.value)),
            defaultLevel: text(model.reasoning?.default_effort_level),
            thinking: text(model.reasoning?.thinking),
          }),
        }) ?? {},
        pricing: pricing(compact({
          input: usd(model.pricing?.input),
          output: usd(model.pricing?.output),
          cacheRead: usd(model.pricing?.cache_hit),
          cacheWrite: usd(model.pricing?.cache_create),
        })),
        record: model,
      })
    }
  }
  return { records, providers }
}

const GENAI_RATES = {
  input_mtok: 'input',
  output_mtok: 'output',
  cache_read_mtok: 'cacheRead',
  cache_write_mtok: 'cacheWrite',
  input_audio_mtok: 'inputAudio',
  output_audio_mtok: 'outputAudio',
}

/**
 * The price that applies on `date`. genai-prices lists a price without a condition first, and the last price whose
 * condition holds wins. A condition on the hour of the day marks the peak hours, which the other sources list also.
 */
function genaiCurrentPrices(prices, date) {
  if (!Array.isArray(prices))
    return prices
  return prices.findLast(({ constraint }) => !constraint?.start_date || constraint.start_date <= date)?.prices
}

function readGenaiPrices(json, { date }) {
  const records = []
  const providers = []
  for (const { models, ...entry } of Array.isArray(json)
    ? json
    : json.providers) {
    providers.push({
      provider: entry.id,
      fields: compact({
        name: text(entry.name),
        pricingUrls: textList(entry.pricing_urls),
      }) ?? {},
      record: entry,
    })
    for (const model of models) {
      const rates = {}
      const tiers = new Map()
      for (const [field, value] of Object.entries(genaiCurrentPrices(model.prices, date) ?? {})) {
        const key = GENAI_RATES[field]
        if (!key)
          continue
        const base = usd(isRecord(value)
          ? value.base
          : value)
        if (base !== undefined)
          rates[key] = base
        for (const tier of value?.tiers ?? []) {
          const rate = usd(tier.price)
          if (rate !== undefined && positive(tier.start)) {
            tiers.set(tier.start, {
              ...tiers.get(tier.start),
              [key]: rate,
            })
          }
        }
      }
      records.push({
        provider: entry.id,
        id: model.id,
        key: model.id,
        fields: compact({
          name: text(model.name),
          description: text(model.description),
          limits: compact({
            context: positive(model.context_window),
          }),
        }) ?? {},
        pricing: pricing(rates, {
          tiers: tiers.size > 0
            ? [...tiers].sort(([a], [b]) => a - b).map(([aboveInputTokens, usdPerMtok]) => ({ aboveInputTokens, usdPerMtok }))
            : undefined,
        }),
        record: model,
      })
    }
  }
  return { records, providers }
}

/** Portkey lists cents per token. */
const PORTKEY_SCALE = 1e4

function portkeyRates(config) {
  const price = field => usd(config?.[field]?.price, PORTKEY_SCALE)
  return compact({
    input: price('request_token'),
    output: price('response_token'),
    cacheRead: price('cache_read_input_token'),
    cacheWrite: price('cache_write_input_token'),
    cacheWrite1h: usd(config?.additional_units?.cache_write_1h?.price, PORTKEY_SCALE),
  })
}

function readPortkey(json) {
  const records = []
  const providers = []
  for (const [provider, general] of Object.entries(json.general)) {
    providers.push({ provider, fields: compact({
      name: text(general.name),
    }) ?? {}, record: general })
  }
  for (const [provider, models] of Object.entries(json.pricing)) {
    for (const [id, model] of Object.entries(models)) {
      if (id === 'default' || !isRecord(model))
        continue
      records.push({
        provider,
        id,
        key: id,
        fields: {},
        pricing: pricing(portkeyRates(model.pricing_config?.pay_as_you_go), {
          modes: compact({
            batch: portkeyRates(model.pricing_config?.batch_config),
          }),
        }),
        record: model,
      })
    }
  }
  return { records, providers }
}
