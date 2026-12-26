package store

import "context"

// CountOtherActiveBotsBoundToOwnerChat counts distinct Bots (other than
// excludeBotID) with an active non-notify binding to the same external chat or
// thread across all of the owner's channels. Used to enforce the multi-Bot group
// rule (non-notify bindings must be mention/observe, never always).
func (q *Queries) CountOtherActiveBotsBoundToOwnerChat(ctx context.Context, ownerType string, ownerID int64, chatExtID, threadExtID string, excludeBotID int64) (int64, error) {
	const query = `SELECT COUNT(DISTINCT bcb.bot_id) FROM bot_chat_bindings bcb
JOIN bots b ON b.id = bcb.bot_id
JOIN im_bot_channels c ON c.id = bcb.channel_id
WHERE b.owner_type = ? AND b.owner_id = ?
  AND c.owner_type = b.owner_type AND c.owner_id = b.owner_id
  AND bcb.enabled = 1
  AND bcb.status <> 'disabled'
  AND bcb.purpose <> 'notify'
  AND bcb.bot_id <> ?
  AND (bcb.external_chat_id = '' OR bcb.external_chat_id = ?)
  AND (bcb.external_thread_id = '' OR bcb.external_thread_id = ?)`
	row := q.db.QueryRowContext(ctx, query, ownerType, ownerID, excludeBotID, chatExtID, threadExtID)
	var count int64
	err := row.Scan(&count)
	return count, err
}
