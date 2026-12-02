package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"
)

const coordinatorSchema = `
CREATE TABLE IF NOT EXISTS seller_fairness (
	user_id      INTEGER PRIMARY KEY,
	lead_balance REAL NOT NULL DEFAULT 0,
	rank_balance REAL NOT NULL DEFAULT 0,
	updated_at   INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS fairness_waves (
	wave_key   TEXT PRIMARY KEY,
	applied_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS fairness_waves_at ON fairness_waves(applied_at);
CREATE TABLE IF NOT EXISTS fairness_wave_users (
	wave_key   TEXT NOT NULL,
	user_id    INTEGER NOT NULL,
	applied_at INTEGER NOT NULL,
	PRIMARY KEY (wave_key, user_id)
);
CREATE INDEX IF NOT EXISTS fairness_wave_users_at ON fairness_wave_users(applied_at);
CREATE TABLE IF NOT EXISTS buy_post_claims (
	listing_id INTEGER PRIMARY KEY,
	user_id    INTEGER NOT NULL,
	task_id    INTEGER NOT NULL,
	claimed_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS buy_post_claims_exp ON buy_post_claims(expires_at);
CREATE TABLE IF NOT EXISTS coordinated_posts (
	chat    TEXT NOT NULL,
	id      TEXT NOT NULL,
	user_id INTEGER NOT NULL DEFAULT 0,
	ts      INTEGER NOT NULL,
	PRIMARY KEY (chat, id)
);
CREATE INDEX IF NOT EXISTS coordinated_posts_ts ON coordinated_posts(ts);
`

const (
	maxLeadBalance = 2.0
	maxRankBalance = 4.0
)

// SellerFairness holds one account's persisted deficit round-robin balances
// across contested multi-account meal waves.
type SellerFairness struct {
	UserID      int64
	LeadBalance float64
	RankBalance float64
	UpdatedAt   time.Time
}

func clampFloat(v, lo, hi float64) float64 {
	return math.Max(lo, math.Min(hi, v))
}

// NormalizedRankDelta maps 0-based rank i out of k (>=2) contenders to [-1, +1]
// so the sum across all contenders is 0 regardless of group size (5..20+).
func NormalizedRankDelta(i, k int) float64 {
	if k < 2 {
		return 0
	}
	return (2.0*float64(i)/float64(k-1) - 1.0)
}

// FairnessBalances reads the persisted fairness rows for userIDs from the
// shared board database. Users without a row default to zero balances.
func (s *Store) FairnessBalances(ctx context.Context, userIDs []int64) (map[int64]SellerFairness, error) {
	out := make(map[int64]SellerFairness, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(userIDs))
	for _, id := range userIDs {
		if _, seen := out[id]; !seen {
			out[id] = SellerFairness{UserID: id}
			args = append(args, id)
		}
	}
	rows, err := s.boardDB().QueryContext(ctx,
		`SELECT user_id, lead_balance, rank_balance, updated_at FROM seller_fairness WHERE user_id IN (`+placeholders(len(args))+`)`,
		args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f SellerFairness
		var ts int64
		if err := rows.Scan(&f.UserID, &f.LeadBalance, &f.RankBalance, &ts); err != nil {
			return nil, err
		}
		if ts > 0 {
			f.UpdatedAt = time.Unix(ts, 0)
		}
		out[f.UserID] = f
	}
	return out, rows.Err()
}

// CommitFairnessDelta applies one user's lead and rank balance delta for
// waveKey idempotently. Calling it twice for the same (waveKey, userID) is a
// no-op and returns false.
func (s *Store) CommitFairnessDelta(ctx context.Context, waveKey string, userID int64, dLead, dRank float64, now time.Time) (bool, error) {
	if waveKey == "" {
		return false, nil
	}
	tx, err := s.boardDB().BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO fairness_wave_users(wave_key, user_id, applied_at) VALUES(?, ?, ?)`,
		waveKey, userID, now.Unix())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}

	var curLead, curRank float64
	err = tx.QueryRowContext(ctx, `SELECT lead_balance, rank_balance FROM seller_fairness WHERE user_id=?`, userID).Scan(&curLead, &curRank)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("read fairness for user %d: %w", userID, err)
	}
	if errors.Is(err, sql.ErrNoRows) {
		curLead, curRank = 0, 0
	}
	newLead := clampFloat(curLead+dLead, -maxLeadBalance, maxLeadBalance)
	newRank := clampFloat(curRank+dRank, -maxRankBalance, maxRankBalance)
	if _, err := tx.ExecContext(ctx, `INSERT INTO seller_fairness(user_id, lead_balance, rank_balance, updated_at)
		VALUES(?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET lead_balance=excluded.lead_balance, rank_balance=excluded.rank_balance, updated_at=excluded.updated_at`,
		userID, newLead, newRank, now.Unix()); err != nil {
		return false, fmt.Errorf("update fairness for user %d: %w", userID, err)
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// ApplyFairnessWave records one contested multi-account wave idempotently
// under waveKey. orderedUserIDs are the distinct competing accounts in awarded
// rank order (winners first), and leads is how many of them received an
// immediate first-wave slot across the available groups (1 <= leads <= len).
//
// When leads < k, every competing user earns +leads/k to lead_balance and the
// first leads users pay -1.0 (zero-sum). Every user also adjusts rank_balance
// by NormalizedRankDelta(i, k) in [-1, +1] so users pushed furthest back break
// ties first next time without saturating the clamp on larger groups.
func (s *Store) ApplyFairnessWave(ctx context.Context, waveKey string, orderedUserIDs []int64, leads int, now time.Time) (bool, error) {
	seen := make(map[int64]bool, len(orderedUserIDs))
	users := make([]int64, 0, len(orderedUserIDs))
	for _, id := range orderedUserIDs {
		if !seen[id] {
			seen[id] = true
			users = append(users, id)
		}
	}
	k := len(users)
	if waveKey == "" || k < 2 {
		return false, nil
	}
	if leads < 1 {
		leads = 1
	}
	if leads > k {
		leads = k
	}

	tx, err := s.boardDB().BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO fairness_waves(wave_key, applied_at) VALUES(?, ?)`, waveKey, now.Unix())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}

	leadCredit := 0.0
	if leads < k {
		leadCredit = float64(leads) / float64(k)
	}

	for i, uid := range users {
		var curLead, curRank float64
		err := tx.QueryRowContext(ctx, `SELECT lead_balance, rank_balance FROM seller_fairness WHERE user_id=?`, uid).Scan(&curLead, &curRank)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("read fairness for user %d: %w", uid, err)
		}
		if errors.Is(err, sql.ErrNoRows) {
			curLead, curRank = 0, 0
		}
		dLead := leadCredit
		if leads < k && i < leads {
			dLead -= 1.0
		}
		dRank := NormalizedRankDelta(i, k)
		newLead := clampFloat(curLead+dLead, -maxLeadBalance, maxLeadBalance)
		newRank := clampFloat(curRank+dRank, -maxRankBalance, maxRankBalance)
		if _, err := tx.ExecContext(ctx, `INSERT INTO seller_fairness(user_id, lead_balance, rank_balance, updated_at)
			VALUES(?, ?, ?, ?)
			ON CONFLICT(user_id) DO UPDATE SET lead_balance=excluded.lead_balance, rank_balance=excluded.rank_balance, updated_at=excluded.updated_at`,
			uid, newLead, newRank, now.Unix()); err != nil {
			return false, fmt.Errorf("update fairness for user %d: %w", uid, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// RecordCoordinatedPost notes that (chat, id) was posted by a messwa sell task
// so fellow messwa accounts do not count it as external activity in Store.After.
func (s *Store) RecordCoordinatedPost(ctx context.Context, chat, id string, userID int64, ts time.Time) error {
	if chat == "" || id == "" {
		return nil
	}
	_, err := s.boardDB().ExecContext(ctx,
		`INSERT OR IGNORE INTO coordinated_posts(chat, id, user_id, ts) VALUES(?, ?, ?, ?)`,
		chat, id, userID, ts.Unix())
	return err
}

// ClaimBuyPost atomically acquires or renews a short-lived exclusive lease on
// buy listing listingID for (userID, taskID). It returns false when another
// active task holds an unexpired lease.
func (s *Store) ClaimBuyPost(ctx context.Context, listingID, userID, taskID int64, now time.Time, ttl time.Duration) (bool, error) {
	if listingID <= 0 || ttl <= 0 {
		return true, nil
	}
	nowUnix := now.Unix()
	expUnix := now.Add(ttl).Unix()
	if expUnix <= nowUnix {
		expUnix = nowUnix + 1
	}

	res, err := s.boardDB().ExecContext(ctx,
		`INSERT INTO buy_post_claims(listing_id, user_id, task_id, claimed_at, expires_at)
		 VALUES(?, ?, ?, ?, ?)
		 ON CONFLICT(listing_id) DO UPDATE SET
		   user_id=excluded.user_id,
		   task_id=excluded.task_id,
		   claimed_at=excluded.claimed_at,
		   expires_at=excluded.expires_at
		 WHERE (buy_post_claims.user_id=? AND buy_post_claims.task_id=?)
		    OR buy_post_claims.expires_at <= ?`,
		listingID, userID, taskID, nowUnix, expUnix,
		userID, taskID, nowUnix)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ReleaseBuyPostClaim releases a buy-post lease held by (userID, taskID).
func (s *Store) ReleaseBuyPostClaim(ctx context.Context, listingID, userID, taskID int64) error {
	if listingID <= 0 {
		return nil
	}
	_, err := s.boardDB().ExecContext(ctx,
		`DELETE FROM buy_post_claims WHERE listing_id=? AND user_id=? AND task_id=?`,
		listingID, userID, taskID)
	return err
}

// ReleaseTaskBuyPostClaims releases every buy-post lease held by (userID, taskID).
func (s *Store) ReleaseTaskBuyPostClaims(ctx context.Context, userID, taskID int64) error {
	_, err := s.boardDB().ExecContext(ctx,
		`DELETE FROM buy_post_claims WHERE user_id=? AND task_id=?`,
		userID, taskID)
	return err
}

func (s *Store) pruneCoordinator(ctx context.Context, before time.Time) error {
	cut := before.Unix()
	if _, err := s.boardDB().ExecContext(ctx, `DELETE FROM coordinated_posts WHERE ts < ?`, cut); err != nil {
		return err
	}
	if _, err := s.boardDB().ExecContext(ctx, `DELETE FROM fairness_waves WHERE applied_at < ?`, cut); err != nil {
		return err
	}
	if _, err := s.boardDB().ExecContext(ctx, `DELETE FROM fairness_wave_users WHERE applied_at < ?`, cut); err != nil {
		return err
	}
	_, err := s.boardDB().ExecContext(ctx, `DELETE FROM buy_post_claims WHERE expires_at < ?`, cut)
	return err
}
