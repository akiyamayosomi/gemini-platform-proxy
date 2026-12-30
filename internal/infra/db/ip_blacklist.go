package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

var (
	loopbackPrefixV4    = netip.MustParsePrefix("127.0.0.0/8")
	loopbackPrefixV6    = netip.MustParsePrefix("::1/128")
	loopbackPrefixV4In6 = netip.MustParsePrefix("::ffff:127.0.0.0/104")
)

// IPBlacklistEntry 表示 ip_blacklist 表中的一条 IP/CIDR 拉黑规则。
type IPBlacklistEntry struct {
	Target    string `json:"target"`
	IsCIDR    bool   `json:"is_cidr"`
	Note      string `json:"note"`
	ExpiresAt int64  `json:"expires_at"`
	Active    bool   `json:"active"`
	HitCount  int64  `json:"hit_count"`
	LastHitAt int64  `json:"last_hit_at"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// IsActive 报告该黑名单规则在参考时间 now（Unix 秒）下是否处于生效状态。
// ExpiresAt == 0 表示永久生效；ExpiresAt > 0 且 now >= ExpiresAt 表示已过期。
func (e IPBlacklistEntry) IsActive(now int64) bool {
	if e.ExpiresAt <= 0 {
		return true
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	return now < e.ExpiresAt
}

// IPBlacklistHitDelta 表示单个黑名单目标待合并落库的命中统计增量。
type IPBlacklistHitDelta struct {
	Count     int64
	LastHitAt int64
}

// ParseClientIP 将原始 IP 字符串解析并规范化为纯 netip.Addr（自动剥离方括号并将 ::ffff:x.x.x.x 归一为 IPv4）。
func ParseClientIP(raw string) (netip.Addr, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return netip.Addr{}, false
	}
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		trimmed = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	}
	addr, err := netip.ParseAddr(trimmed)
	if err != nil || !addr.IsValid() || addr.Zone() != "" {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

// NormalizeIPBlacklistTarget 使用 net/netip 校验并规范化单 IP 或 CIDR 黑名单目标：
// - 单 IP：将 ::ffff:1.2.3.4 归一为 1.2.3.4，IPv6 输出标准压缩形态；
// - CIDR：掩码归零规范化（如 1.2.3.4/24 -> 1.2.3.0/24）；
// - 安全硬防线：严禁拉黑回环地址（127.0.0.0/8、::1 等）、包含回环地址的网段及全网段（0.0.0.0/0、::/0）。
func NormalizeIPBlacklistTarget(raw string) (canonical string, prefix netip.Prefix, isCIDR bool, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", netip.Prefix{}, false, errors.New("目标 IP 或 CIDR 不能为空")
	}

	if strings.Contains(trimmed, "/") {
		p, parseErr := netip.ParsePrefix(trimmed)
		if parseErr != nil || !p.IsValid() {
			return "", netip.Prefix{}, false, fmt.Errorf("无效的 CIDR 网段格式: %s", trimmed)
		}
		if p.Addr().Zone() != "" {
			return "", netip.Prefix{}, false, fmt.Errorf("不支持带区域标识的 CIDR 地址: %s", trimmed)
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		p = p.Masked()
		if p.Bits() == 0 {
			return "", netip.Prefix{}, false, errors.New("禁止拉黑全网地址段（0.0.0.0/0 或 ::/0）")
		}
		if p.Overlaps(loopbackPrefixV4) || p.Overlaps(loopbackPrefixV6) || p.Overlaps(loopbackPrefixV4In6) {
			return "", netip.Prefix{}, false, errors.New("禁止拉黑回环地址或包含回环地址的网段")
		}
		return p.String(), p, true, nil
	}

	candidate := trimmed
	if strings.HasPrefix(candidate, "[") && strings.HasSuffix(candidate, "]") {
		candidate = candidate[1 : len(candidate)-1]
	}
	addr, parseErr := netip.ParseAddr(candidate)
	if parseErr != nil || !addr.IsValid() {
		return "", netip.Prefix{}, false, fmt.Errorf("无效的 IP 地址格式: %s", trimmed)
	}
	if addr.Zone() != "" {
		return "", netip.Prefix{}, false, fmt.Errorf("不支持带区域标识的 IPv6 地址: %s", trimmed)
	}
	addr = addr.Unmap()
	if addr.IsLoopback() {
		return "", netip.Prefix{}, false, errors.New("禁止拉黑回环地址（如 127.0.0.1、::1）")
	}
	return addr.String(), netip.PrefixFrom(addr, addr.BitLen()), false, nil
}

func scanIPBlacklistEntry(scan func(dest ...any) error, now int64) (IPBlacklistEntry, error) {
	var (
		e      IPBlacklistEntry
		isCIDR int
	)
	if err := scan(
		&e.Target, &isCIDR, &e.Note, &e.ExpiresAt,
		&e.HitCount, &e.LastHitAt, &e.CreatedAt, &e.UpdatedAt,
	); err != nil {
		return IPBlacklistEntry{}, err
	}
	e.IsCIDR = isCIDR != 0
	e.Active = e.IsActive(now)
	return e, nil
}

// UpsertIPBlacklist 新增或更新一条 IP/CIDR 黑名单规则；更新已有目标时保留原命中计数与创建时间。
func (s *UsageStore) UpsertIPBlacklist(ctx context.Context, target, note string, expiresAt, now int64) (IPBlacklistEntry, error) {
	canonical, _, isCIDR, err := NormalizeIPBlacklistTarget(target)
	if err != nil {
		return IPBlacklistEntry{}, err
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	if expiresAt < 0 {
		expiresAt = 0
	}
	isCIDRInt := 0
	if isCIDR {
		isCIDRInt = 1
	}
	cleanNote := strings.TrimSpace(note)

	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO ip_blacklist (target, is_cidr, note, expires_at, hit_count, last_hit_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, 0, 0, ?, ?)
		ON CONFLICT(target) DO UPDATE SET
			is_cidr = excluded.is_cidr,
			note = excluded.note,
			expires_at = excluded.expires_at,
			updated_at = excluded.updated_at`,
		canonical, isCIDRInt, cleanNote, expiresAt, now, now,
	); err != nil {
		return IPBlacklistEntry{}, err
	}

	entry, found, err := s.GetIPBlacklistEntry(ctx, canonical, now)
	if err != nil {
		return IPBlacklistEntry{}, err
	}
	if !found {
		return IPBlacklistEntry{
			Target:    canonical,
			IsCIDR:    isCIDR,
			Note:      cleanNote,
			ExpiresAt: expiresAt,
			Active:    expiresAt == 0 || now < expiresAt,
			CreatedAt: now,
			UpdatedAt: now,
		}, nil
	}
	return entry, nil
}

// GetIPBlacklistEntry 走主写库读取指定 target 的黑名单记录。
func (s *UsageStore) GetIPBlacklistEntry(ctx context.Context, target string, now int64) (IPBlacklistEntry, bool, error) {
	if now <= 0 {
		now = time.Now().Unix()
	}
	key := strings.TrimSpace(target)
	if canonical, _, _, err := NormalizeIPBlacklistTarget(key); err == nil {
		key = canonical
	}
	if key == "" {
		return IPBlacklistEntry{}, false, nil
	}
	entry, err := scanIPBlacklistEntry(s.db.QueryRowContext(ctx, `
		SELECT target, is_cidr, note, expires_at, hit_count, last_hit_at, created_at, updated_at
		FROM ip_blacklist
		WHERE target = ?`, key).Scan, now)
	if errors.Is(err, sql.ErrNoRows) {
		return IPBlacklistEntry{}, false, nil
	}
	if err != nil {
		return IPBlacklistEntry{}, false, err
	}
	return entry, true, nil
}

// DeleteIPBlacklist 删除指定 IP/CIDR 黑名单目标，自动兼容未规范化输入形式，返回规范化后的目标与是否命中删除。
func (s *UsageStore) DeleteIPBlacklist(ctx context.Context, target string) (string, bool, error) {
	raw := strings.TrimSpace(target)
	if raw == "" {
		return "", false, errors.New("缺少要解除拉黑的 target")
	}
	canonical := raw
	if norm, _, _, err := NormalizeIPBlacklistTarget(raw); err == nil {
		canonical = norm
	}

	res, err := s.db.ExecContext(ctx, "DELETE FROM ip_blacklist WHERE target = ? OR target = ?", canonical, raw)
	if err != nil {
		return canonical, false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return canonical, false, err
	}
	return canonical, affected > 0, nil
}

// ListIPBlacklist 返回全部 IP 黑名单记录（生效中排前，其后按更新时间倒序）。
func (s *UsageStore) ListIPBlacklist(ctx context.Context, now int64) ([]IPBlacklistEntry, error) {
	if now <= 0 {
		now = time.Now().Unix()
	}
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT target, is_cidr, note, expires_at, hit_count, last_hit_at, created_at, updated_at
		FROM ip_blacklist
		ORDER BY CASE WHEN expires_at = 0 OR expires_at > ? THEN 0 ELSE 1 END ASC,
			updated_at DESC, created_at DESC, target ASC`, now)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]IPBlacklistEntry, 0)
	for rows.Next() {
		entry, scanErr := scanIPBlacklistEntry(rows.Scan, now)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

// RecordIPBlacklistHits 在单事务内批量累加黑名单命中次数并推进最近命中时间。
func (s *UsageStore) RecordIPBlacklistHits(ctx context.Context, hits map[string]IPBlacklistHitDelta) error {
	if len(hits) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
		UPDATE ip_blacklist
		SET hit_count = hit_count + ?,
			last_hit_at = MAX(last_hit_at, ?)
		WHERE target = ?`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()

	for target, delta := range hits {
		if target == "" || delta.Count <= 0 {
			continue
		}
		if _, err := stmt.ExecContext(ctx, delta.Count, delta.LastHitAt, target); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// IsIPBlocked 直接查询数据库判断指定 IP 在 now 时刻是否命中任意有效黑名单规则（不会增加命中计数）。
func (s *UsageStore) IsIPBlocked(ctx context.Context, rawIP string, now int64) (bool, error) {
	addr, ok := ParseClientIP(rawIP)
	if !ok || addr.IsLoopback() {
		return false, nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	entries, err := s.ListIPBlacklist(ctx, now)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if !entry.Active {
			continue
		}
		_, prefix, _, normErr := NormalizeIPBlacklistTarget(entry.Target)
		if normErr != nil {
			continue
		}
		if prefix.Contains(addr) {
			return true, nil
		}
	}
	return false, nil
}
