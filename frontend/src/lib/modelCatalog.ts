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
  /** The oldest price first. */
  prices?: CatalogPrice[]
}

export interface ModelCatalog {
  version: string
  updatedAt: string
  models: Record<string, CatalogModel>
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

/**
 * Suggest the names of models with a price for a text that the user types. Each word of the text must be in the name.
 * The names that start with the text come first, and then the shorter ones.
 */
export function suggestModelNames(catalog: ModelCatalog, text: string, limit: number): string[] {
  const query = text.trim().toLowerCase()
  if (!query)
    return []
  const words = query.split(/\s+/)
  return Object.keys(catalog.names)
    // The names with a provider are those of resellers, which repeat the names of the vendors.
    .filter(name => !name.includes('/') && words.every(word => name.includes(word)))
    .filter(name => catalog.models[catalog.names[name] ?? '']?.prices)
    .sort((a, b) => Number(b.startsWith(query)) - Number(a.startsWith(query)) || a.length - b.length || a.localeCompare(b))
    .slice(0, limit)
}
