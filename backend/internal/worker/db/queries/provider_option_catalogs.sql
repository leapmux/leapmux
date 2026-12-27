-- name: UpsertProviderOptionCatalog :exec
INSERT INTO provider_option_catalogs (agent_provider, option_groups, updated_at)
VALUES (?, ?, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
ON CONFLICT(agent_provider) DO UPDATE SET
  option_groups = excluded.option_groups,
  updated_at = excluded.updated_at;

-- name: GetProviderOptionCatalog :one
SELECT agent_provider, option_groups, updated_at
FROM provider_option_catalogs
WHERE agent_provider = ?;

-- name: ListProviderOptionCatalogs :many
SELECT agent_provider, option_groups, updated_at
FROM provider_option_catalogs;
