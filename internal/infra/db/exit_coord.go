package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

const exitCoordOpTimeout = 3 * time.Second

// withImmediateTx 在单个独占连接上以 BEGIN IMMEDIATE 开启 SQLite 写事务，
// 避免 DEFERRED 读锁升级写锁时绕过 busy_timeout 直接返回 SQLITE_BUSY。
func withImmediateTx(ctx context.Context, database *sql.DB, fn func(ctx context.Context, conn *sql.Conn) error) error {
	if database == nil {
		return sql.ErrConnDone
	}
	conn, err := database.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			rbCtx, rbCancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer rbCancel()
			_, _ = conn.ExecContext(rbCtx, "ROLLBACK")
		}
	}()

	if err := fn(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

// ExitCoordStore 基于 SQLite 协调跨进程出口节点独占租约与冷却截止时间。
// 自身无可变内存状态，并发安全由底层 *sql.DB 连接池与 SQLite IMMEDIATE 事务保障。
type ExitCoordStore struct {
	db *sql.DB
}

// NewExitCoordStore 构造跨进程出口节点协调仓储。database 必须已由 db.Open 初始化表结构。
func NewExitCoordStore(database *sql.DB) *ExitCoordStore {
	return &ExitCoordStore{db: database}
}

// TryAcquireLease 在 BEGIN IMMEDIATE 事务中尝试为 (owner, leaseID) 抢占节点 uri 的独占租约。
// 若 uri 当前已被其他未过期租约占用（owner != ? OR lease_id != ? 且 expires_at_ms > nowMs），
// 返回 (false, nil)；否则原子 UPSERT 租约并返回 (true, nil)。
func (s *ExitCoordStore) TryAcquireLease(uri, owner, leaseID string, nowMs, ttlMs int64) (bool, error) {
	if s == nil || s.db == nil {
		return false, sql.ErrConnDone
	}
	if uri == "" || owner == "" || leaseID == "" {
		return false, fmt.Errorf("invalid lease arguments")
	}
	if ttlMs <= 0 {
		return false, fmt.Errorf("invalid lease ttl: %d", ttlMs)
	}

	ctx, cancel := context.WithTimeout(context.Background(), exitCoordOpTimeout)
	defer cancel()

	expiresAtMs := nowMs + ttlMs
	acquired := false
	err := withImmediateTx(ctx, s.db, func(ctx context.Context, conn *sql.Conn) error {
		var curOwner, curLeaseID string
		var curExpires int64
		err := conn.QueryRowContext(ctx,
			"SELECT owner, lease_id, expires_at_ms FROM exit_leases WHERE uri = ?",
			uri,
		).Scan(&curOwner, &curLeaseID, &curExpires)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == nil && (curOwner != owner || curLeaseID != leaseID) && curExpires > nowMs {
			acquired = false
			return nil
		}

		_, err = conn.ExecContext(ctx, `
			INSERT INTO exit_leases(uri, owner, lease_id, expires_at_ms)
			VALUES(?, ?, ?, ?)
			ON CONFLICT(uri) DO UPDATE SET
				owner = excluded.owner,
				lease_id = excluded.lease_id,
				expires_at_ms = excluded.expires_at_ms`,
			uri, owner, leaseID, expiresAtMs,
		)
		if err != nil {
			return err
		}
		acquired = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return acquired, nil
}

// RenewOwnerLeases 续期指定 owner 名下所有未过期租约。
func (s *ExitCoordStore) RenewOwnerLeases(owner string, nowMs, ttlMs int64) error {
	if s == nil || s.db == nil {
		return sql.ErrConnDone
	}
	if owner == "" {
		return nil
	}
	if ttlMs <= 0 {
		return fmt.Errorf("invalid lease ttl: %d", ttlMs)
	}

	ctx, cancel := context.WithTimeout(context.Background(), exitCoordOpTimeout)
	defer cancel()

	expiresAtMs := nowMs + ttlMs
	return withImmediateTx(ctx, s.db, func(ctx context.Context, conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx,
			"UPDATE exit_leases SET expires_at_ms = MAX(expires_at_ms, ?) WHERE owner = ? AND expires_at_ms > ?",
			expiresAtMs, owner, nowMs,
		)
		return err
	})
}

// ReleaseLease 删除精确匹配 (uri, owner, leaseID) 的租约；
// 若 cooldownUntilNs > 0，在同一事务内写入或延长 exit_cooldowns（取较大截止时间）。
func (s *ExitCoordStore) ReleaseLease(uri, owner, leaseID string, cooldownUntilNs int64) error {
	if s == nil || s.db == nil {
		return sql.ErrConnDone
	}
	if uri == "" {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), exitCoordOpTimeout)
	defer cancel()

	return withImmediateTx(ctx, s.db, func(ctx context.Context, conn *sql.Conn) error {
		if owner != "" && leaseID != "" {
			if _, err := conn.ExecContext(ctx,
				"DELETE FROM exit_leases WHERE uri = ? AND owner = ? AND lease_id = ?",
				uri, owner, leaseID,
			); err != nil {
				return err
			}
		}
		if cooldownUntilNs > 0 {
			if _, err := conn.ExecContext(ctx, `
				INSERT INTO exit_cooldowns(uri, until_ns)
				VALUES(?, ?)
				ON CONFLICT(uri) DO UPDATE SET
					until_ns = MAX(exit_cooldowns.until_ns, excluded.until_ns)`,
				uri, cooldownUntilNs,
			); err != nil {
				return err
			}
		}
		return nil
	})
}

// ReleaseOwnerLeases 清理指定 owner 名下的全部租约。
func (s *ExitCoordStore) ReleaseOwnerLeases(owner string) error {
	if s == nil || s.db == nil {
		return sql.ErrConnDone
	}
	if owner == "" {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), exitCoordOpTimeout)
	defer cancel()

	return withImmediateTx(ctx, s.db, func(ctx context.Context, conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, "DELETE FROM exit_leases WHERE owner = ?", owner)
		return err
	})
}

// ActiveOccupiedURIs 返回除 excludeOwner 之外、当前未过期的被占用 uri 集合。
func (s *ExitCoordStore) ActiveOccupiedURIs(excludeOwner string, nowMs int64) (map[string]bool, error) {
	if s == nil || s.db == nil {
		return nil, sql.ErrConnDone
	}

	ctx, cancel := context.WithTimeout(context.Background(), exitCoordOpTimeout)
	defer cancel()

	var (
		rows *sql.Rows
		err  error
	)
	if excludeOwner == "" {
		rows, err = s.db.QueryContext(ctx, "SELECT uri FROM exit_leases WHERE expires_at_ms > ?", nowMs)
	} else {
		rows, err = s.db.QueryContext(ctx, "SELECT uri FROM exit_leases WHERE expires_at_ms > ? AND owner != ?", nowMs, excludeOwner)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]bool)
	for rows.Next() {
		var uri string
		if err := rows.Scan(&uri); err != nil {
			return nil, err
		}
		out[uri] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// LoadActiveCooldowns 返回所有 until_ns > nowNs 的冷却截止时间，并在存在过期记录时惰性清理。
func (s *ExitCoordStore) LoadActiveCooldowns(nowNs int64) (map[string]int64, error) {
	if s == nil || s.db == nil {
		return nil, sql.ErrConnDone
	}

	ctx, cancel := context.WithTimeout(context.Background(), exitCoordOpTimeout)
	defer cancel()

	rows, err := s.db.QueryContext(ctx, "SELECT uri, until_ns FROM exit_cooldowns")
	if err != nil {
		return nil, err
	}

	out := make(map[string]int64)
	hasExpired := false
	for rows.Next() {
		var uri string
		var untilNs int64
		if err := rows.Scan(&uri, &untilNs); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if untilNs > nowNs {
			out[uri] = untilNs
		} else {
			hasExpired = true
		}
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		return nil, rowsErr
	}

	if hasExpired {
		// 先释放 rows 再执行清理，兼容 MaxOpenConns=1 连接池避免自锁。
		_ = withImmediateTx(ctx, s.db, func(ctx context.Context, conn *sql.Conn) error {
			_, err := conn.ExecContext(ctx, "DELETE FROM exit_cooldowns WHERE until_ns <= ?", nowNs)
			return err
		})
	}
	return out, nil
}
