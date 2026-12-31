-- name: GetWebPushVapidKey :one
SELECT * FROM web_push_vapid_keys WHERE id = 1;

-- name: InsertWebPushVapidKey :exec
INSERT INTO web_push_vapid_keys (id, public_key, private_key, subject) VALUES (1, ?, ?, ?)
ON CONFLICT (id) DO NOTHING;

-- name: UpsertWebPushSubscription :one
INSERT INTO web_push_subscriptions (id, owner_user_id, endpoint, p256dh, auth, label, user_agent)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (endpoint) DO UPDATE SET
    p256dh = excluded.p256dh, auth = excluded.auth, label = excluded.label, user_agent = excluded.user_agent,
    enabled = 1, last_error = ''
WHERE web_push_subscriptions.owner_user_id = excluded.owner_user_id
RETURNING *;

-- name: GetWebPushSubscription :one
SELECT * FROM web_push_subscriptions WHERE owner_user_id = ? AND id = ?;

-- name: ListWebPushSubscriptions :many
SELECT * FROM web_push_subscriptions WHERE owner_user_id = ? AND enabled = 1
ORDER BY created_at DESC, id;

-- name: DeleteWebPushSubscription :execrows
DELETE FROM web_push_subscriptions WHERE owner_user_id = ? AND id = ?;

-- name: DeleteWebPushSubscriptionAfterSend :execrows
DELETE FROM web_push_subscriptions WHERE owner_user_id = ? AND id = ? AND p256dh = ? AND auth = ?;

-- name: UpdateWebPushSubscriptionDelivery :execrows
UPDATE web_push_subscriptions SET last_sent_at = ?, last_error = ?
WHERE owner_user_id = ? AND id = ? AND p256dh = ? AND auth = ?;

-- name: InsertMessagingActionToken :exec
INSERT INTO messaging_action_tokens (token, channel_id, agent_id, request_id, claim_token, action, option_value, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetMessagingActionToken :one
SELECT * FROM messaging_action_tokens WHERE token = ? AND channel_id = ? AND expires_at > ?;

-- name: DeleteExpiredMessagingActionTokens :execrows
DELETE FROM messaging_action_tokens WHERE expires_at <= ?;

-- name: InsertMessagingSentCard :execrows
INSERT INTO messaging_sent_cards (channel_id, agent_id, request_id, claim_token, external_channel_id, external_message_id)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (channel_id, agent_id, request_id, claim_token) DO NOTHING;

-- name: ListMessagingSentCards :many
SELECT * FROM messaging_sent_cards WHERE agent_id = ? AND request_id = ? AND claim_token = ?
ORDER BY channel_id;

-- name: ListAllMessagingSentCards :many
SELECT * FROM messaging_sent_cards
ORDER BY created_at, channel_id;

-- name: DeleteMessagingSentCard :execrows
DELETE FROM messaging_sent_cards WHERE channel_id = ? AND agent_id = ? AND request_id = ? AND claim_token = ?;

-- name: DeleteMessagingSentCardsByChannel :execrows
DELETE FROM messaging_sent_cards WHERE channel_id = ?;

-- name: DeleteExpiredMessagingSentCards :execrows
DELETE FROM messaging_sent_cards WHERE created_at <= ?;
