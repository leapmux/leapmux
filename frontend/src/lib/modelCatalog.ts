/**
 * The model catalog in the browser: the prices that the Worker uses for its cost estimates.
 *
 * The Worker sends the catalog as it stores it, compressed with gzip. This module unpacks it, and it looks up exact
 * names only. The Worker alone matches the other spellings that an agent reports
 * (backend/internal/worker/modelcatalog/match.go).
 */

/** The prices of 1 million tokens in USD, from one day on. */
export interface CatalogPrice {
  /** The first UTC day of the price, as YYYY-MM-DD. The first price has none. */
  from?: string
  usdPerMtok: { input: number, output: number, cacheRead?: number, cacheWrite?: number, reasoning?: number }
}

/** One model of one provider. scripts/model-catalog.schema.json lists the fields that the app does not read yet. */
export interface CatalogModel {
  provider: string
  id: string
  name?: string
  /** What the model does, such as "chat" or "embedding". It is absent when no source states it. */
  mode?: string
  /** An ISO date, or a part of one. */
  releaseDate?: string
  /** The oldest price first. */
  prices?: CatalogPrice[]
}

export interface ModelCatalog {
  version: string
  updatedAt: string
  models: Record<string, CatalogModel>
  providers: Record<string, { name?: string }>
  /** The providers that sell their own models, in the order of a list. */
  vendors: string[]
  /** Another name of a model, such as its ID alone, and the key of the model. */
  names: Record<string, string>
}

/** The model of a name, and its price on the day of the lookup. */
export interface PricedModel {
  model: CatalogModel
  price: CatalogPrice
}

/** Unpack the catalog that GetModelCatalog returned. */
export async function unpackModelCatalog(gzip: Uint8Array): Promise<ModelCatalog> {
  // The copy has an ArrayBuffer of its own, which Blob requires.
  const unpacked = new Blob([
    new Uint8Array(gzip),
  ]).stream().pipeThrough(new DecompressionStream('gzip'))
  return await new Response(unpacked).json() as ModelCatalog
}

/** Find the model with this name and its price at a time. Case does not matter. */
export function findPricedModel(catalog: ModelCatalog, name: string, at: Date): PricedModel | undefined {
  const key = name.trim().toLowerCase()
  const lookup = <T>(record: Record<string, T>, field: string): T | undefined => Object.hasOwn(record, field)
    ? record[field]
    : undefined
  const model = lookup(catalog.models, key) ?? lookup(catalog.models, lookup(catalog.names, key) ?? '')
  const day = at.toISOString().slice(0, 10)
  const price = model?.prices?.findLast(({ from }) => from === undefined || from <= day)
  return model && price && { model, price }
}

/** A model that its vendor sells, under the name that stands for it in the price list. */
export interface VendorModel extends PricedModel {
  name: string
  vendor: string
}

/** Other uses of a model than a conversation, such as an embedding, have prices that say nothing about an agent. */
const CHAT_MODES = new Set([
  undefined,
  'chat',
  'completion',
  'responses',
])

/**
 * List the models with a price that a person can choose: those of the vendors, without the resellers that repeat them. The
 * vendors have the order of the catalog, and the models of one vendor follow each other, the newest first.
 */
export function vendorModels(catalog: ModelCatalog, at: Date): VendorModel[] {
  const models: VendorModel[] = []
  for (const [name, key] of Object.entries(catalog.names)) {
    const model = catalog.models[key]
    // The other names of a model, such as "opus", repeat the one with its ID.
    if (!model || !catalog.vendors.includes(model.provider) || model.id.toLowerCase() !== name || !CHAT_MODES.has(model.mode))
      continue
    const priced = findPricedModel(catalog, name, at)
    if (priced)
      models.push({ ...priced, name, vendor: catalog.providers[model.provider]?.name ?? model.provider })
  }
  const rank = ({ model }: VendorModel) => catalog.vendors.indexOf(model.provider)
  return models.sort((a, b) => rank(a) - rank(b)
    || (b.model.releaseDate ?? '').localeCompare(a.model.releaseDate ?? '')
    || a.name.localeCompare(b.name))
}
