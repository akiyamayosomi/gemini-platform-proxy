package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

const (
	DiscordUserStatusActive     = "active"
	DiscordUserStatusRevoked    = "revoked"
	DiscordUserStatusBanned     = "banned"
	DiscordUserStatusDenied     = "denied"
	// DiscordUserStatusExpired 仅用于查询筛选与前端有效状态展示；落库状态为 active 且 expires_at <= now。
	DiscordUserStatusExpired    = "expired"
	// DiscordUserStatusNoProjects 仅用于查询筛选：筛选所有用户中关联项目数为 0 的用户。
	DiscordUserStatusNoProjects = "no_projects"

	DiscordAuthEventsMaxRows = 500
)

var (
	// ErrDiscordUserBanned 表示该 Discord 用户已被拉黑，禁止通过登录覆盖状态或自助轮换凭据。
	ErrDiscordUserBanned = errors.New("discord user is banned")
	// ErrDiscordUserNotFound 表示目标 Discord 用户记录不存在。
	ErrDiscordUserNotFound = errors.New("discord user not found")
)

// DiscordUser 表示 discord_users 表中的一条社区用户档案（含已验证及未通过用户）。
// OAuth2 密文凭据字段使用 json:"-" 禁止对外序列化，仅向前端暴露 HasOAuthToken 布尔标记。
type DiscordUser struct {
	DiscordUserID        string   `json:"discord_user_id"`
	Username             string   `json:"username"`
	GlobalName           string   `json:"global_name"`
	GuildNick            string   `json:"guild_nick"`
	AvatarHash           string   `json:"avatar_hash"`
	Roles                []string `json:"roles"`
	Status               string   `json:"status"`
	TokenVersion         int      `json:"token_version"`
	PassIssuedAt         int64    `json:"pass_issued_at"`
	DenyReason           string   `json:"deny_reason"`
	VerifiedAt           int64    `json:"verified_at"`
	ExpiresAt            int64    `json:"expires_at"`
	LastSeenAt           int64    `json:"last_seen_at"`
	Note                 string   `json:"note"`
	OAuthAccessTokenEnc  string   `json:"-"`
	OAuthRefreshTokenEnc string   `json:"-"`
	OAuthTokenExpiresAt  int64    `json:"-"`
	HasOAuthToken        bool     `json:"has_oauth_token"`
	CreatedAt            int64    `json:"created_at"`
	UpdatedAt            int64    `json:"updated_at"`
}

// EffectiveStatus 计算该用户在参考时间 now（Unix 秒）下的有效状态（active / revoked / banned / denied / expired）。
func (u DiscordUser) EffectiveStatus(now int64) string {
	switch u.Status {
	case DiscordUserStatusBanned:
		return DiscordUserStatusBanned
	case DiscordUserStatusDenied:
		return DiscordUserStatusDenied
	case DiscordUserStatusRevoked:
		return DiscordUserStatusRevoked
	default:
		if u.ExpiresAt > 0 && now > 0 && u.ExpiresAt <= now {
			return DiscordUserStatusExpired
		}
		return DiscordUserStatusActive
	}
}

// DiscordUserLoginInput 是 OAuth2 验证通过后写入或刷新用户档案的入参。
type DiscordUserLoginInput struct {
	DiscordUserID        string
	Username             string
	GlobalName           string
	GuildNick            string
	AvatarHash           string
	Roles                []string
	VerifiedAt           int64 // <=0 时默认取 time.Now().Unix()
	ExpiresAt            int64 // 0 表示永不过期
	OAuthAccessTokenEnc  string
	OAuthRefreshTokenEnc string
	OAuthTokenExpiresAt  int64
}

// DiscordUserDeniedInput 是 OAuth2 授权拿到身份但未通过社区/身份组校验时的入参。
type DiscordUserDeniedInput struct {
	DiscordUserID        string
	Username             string
	GlobalName           string
	GuildNick            string
	AvatarHash           string
	Roles                []string
	DenyReason           string // not_in_guild / missing_role
	At                   int64  // <=0 时默认取 time.Now().Unix()
	OAuthAccessTokenEnc  string
	OAuthRefreshTokenEnc string
	OAuthTokenExpiresAt  int64
}

// DiscordUserRefreshInput 是后台主动刷新单个 Discord 用户最新资料与社区资格时的落库入参。
type DiscordUserRefreshInput struct {
	DiscordUserID string
	Username      string
	GlobalName    string
	GuildNick     string
	AvatarHash    string
	Roles         []string
	HasGuildInfo  bool   // true 表示本次已拉取服务器成员信息，需要覆盖 guild_nick 与 roles
	Allowlisted   bool   // true 表示用户在 allow_user_ids 白名单中，绝不降级
	Eligible      bool   // true 表示满足社区与身份组要求
	DenyReason    string // not_in_guild / missing_role（仅 !Eligible 时生效）
	At            int64  // <=0 时默认取 time.Now().Unix()
}

// DiscordUserRefreshResult 表示 ApplyDiscordUserRefresh 的事务结果。
type DiscordUserRefreshResult struct {
	User              DiscordUser
	Demoted           bool
	RecoveredEligible bool
}

// DiscordUserProject 表示单个 Discord 用户在 /express 网关上使用过的关联项目记录。
type DiscordUserProject struct {
	DiscordUserID string `json:"discord_user_id"`
	ProjectID     string `json:"project_id"`
	Nickname      string `json:"nickname,omitempty"`
	FirstSeenAt   int64  `json:"first_seen_at"`
	LastSeenAt    int64  `json:"last_seen_at"`
	RequestCount  int64  `json:"request_count"`
}

// DiscordUsersQuery 定义后台用户列表的分页、筛选与排序条件。
type DiscordUsersQuery struct {
	Search           string         // 模糊匹配 discord_user_id / username / global_name / guild_nick / note / 关联 project_id / 关联项目昵称
	Status           string         // "" / "all" / "active" / "revoked" / "banned" / "denied" / "expired" / "no_projects"
	SortBy           string         // "" / "default" / "last_seen" / "verified_at" / "pass_issued_at" / "expires_at" / "project_count" / "requests_24h" / "cost_24h" / "total_requests" / "total_cost" / "active_concurrent"
	SortDir          string         // "desc"（默认） / "asc"
	ActiveConcurrent map[string]int // 仅 SortBy == "active_concurrent" 时使用，映射 discord_user_id -> 当前在途并发数
	Page             int            // 从 1 开始，默认 1
	Limit            int            // 默认 20，上限 200
	Now              int64          // 可选参考时间（Unix 秒）；<=0 时使用 time.Now().Unix()
}

// DiscordExpiryRecalcResult 表示批量按新有效期天数重算存量活跃用户到期时间的结果。
type DiscordExpiryRecalcResult struct {
	Updated      int `json:"updated"`
	ActiveCount  int `json:"active"`
	ExpiredCount int `json:"expired"`
}

// DiscordUsersSummary 汇总全局 Discord 用户的各有效状态人数。
type DiscordUsersSummary struct {
	Total         int `json:"total"`
	Active        int `json:"active"`
	Revoked       int `json:"revoked"`
	Banned        int `json:"banned"`
	Denied        int `json:"denied"`
	Expired       int `json:"expired"`
	NoProjects    int `json:"no_projects"`
	HasTokenCount int `json:"has_token_count"`
}

// DiscordUserListItem 表示后台用户管理列表的单行数据（含关联项目、去重昵称及 24h/累计用量聚合）。
type DiscordUserListItem struct {
	DiscordUser
	EffectiveStatus string               `json:"effective_status"`
	ProjectCount    int                  `json:"project_count"`
	Projects        []DiscordUserProject `json:"projects"`
	Nicknames       []string             `json:"nicknames"`
	Requests24h     int64                `json:"requests_24h"`
	CostUSD24h      *float64             `json:"cost_usd_24h"`
	CostCNY24h      *float64             `json:"cost_cny_24h"`
	TotalRequests   int64                `json:"total_requests"`
	TotalCostUSD    *float64             `json:"total_cost_usd"`
	TotalCostCNY    *float64             `json:"total_cost_cny"`
}

// DiscordUsersPage 是后台 Discord 用户分页查询的完整响应。
type DiscordUsersPage struct {
	Items   []DiscordUserListItem `json:"items"`
	Total   int                   `json:"total"`
	Page    int                   `json:"page"`
	Limit   int                   `json:"limit"`
	Summary DiscordUsersSummary   `json:"summary"`
}

// DiscordAuthEvent 表示 discord_auth_events 表中的一条认证审计记录。
type DiscordAuthEvent struct {
	ID            int64  `json:"id"`
	TS            int64  `json:"ts"`
	DiscordUserID string `json:"discord_user_id"`
	Username      string `json:"username"`
	EventType     string `json:"event_type"`
	Success       bool   `json:"success"`
	ReasonCode    string `json:"reason_code"`
	Detail        string `json:"detail"`
	IP            string `json:"ip"`
}

func cleanStringList(items []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, raw := range items {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func marshalDiscordRoles(roles []string) string {
	clean := cleanStringList(roles)
	b, err := json.Marshal(clean)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func unmarshalDiscordRoles(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func hasDiscordOAuthToken(accessEnc, refreshEnc string) bool {
	return strings.TrimSpace(accessEnc) != "" || strings.TrimSpace(refreshEnc) != ""
}

func scanDiscordUserRow(scan func(dest ...any) error) (DiscordUser, error) {
	var u DiscordUser
	var rolesJSON string
	if err := scan(
		&u.DiscordUserID, &u.Username, &u.GlobalName, &u.GuildNick, &u.AvatarHash,
		&rolesJSON, &u.Status, &u.TokenVersion, &u.PassIssuedAt, &u.DenyReason,
		&u.VerifiedAt, &u.ExpiresAt, &u.LastSeenAt, &u.Note,
		&u.OAuthAccessTokenEnc, &u.OAuthRefreshTokenEnc, &u.OAuthTokenExpiresAt,
		&u.CreatedAt, &u.UpdatedAt,
	); err != nil {
		return DiscordUser{}, err
	}
	u.Roles = unmarshalDiscordRoles(rolesJSON)
	if u.TokenVersion < 1 {
		u.TokenVersion = 1
	}
	u.HasOAuthToken = hasDiscordOAuthToken(u.OAuthAccessTokenEnc, u.OAuthRefreshTokenEnc)
	return u, nil
}

const discordUserSelectCols = `discord_user_id, username, global_name, guild_nick, avatar_hash,
	roles_json, status, token_version, pass_issued_at, deny_reason, verified_at, expires_at, last_seen_at, note,
	oauth_access_token_enc, oauth_refresh_token_enc, oauth_token_expires_at, created_at, updated_at`

// UpsertDiscordUserLogin 在 OAuth2 验证通过后写入或刷新 Discord 用户档案。
// 若用户当前为 banned，绝不覆盖状态，返回现有记录与 ErrDiscordUserBanned。
// 若用户原为 active（正常续期/重登），保留现有 token_version 与 pass_issued_at；
// 若用户原为 revoked 或 denied（重新通过验证），恢复为 active 并更新 pass_issued_at 为当前验证时间。
func (s *UsageStore) UpsertDiscordUserLogin(ctx context.Context, input DiscordUserLoginInput) (DiscordUser, error) {
	uid := strings.TrimSpace(input.DiscordUserID)
	if uid == "" {
		return DiscordUser{}, errors.New("discord_user_id is required")
	}
	now := input.VerifiedAt
	if now <= 0 {
		now = time.Now().Unix()
	}
	expiresAt := max(int64(0), input.ExpiresAt)
	roles := cleanStringList(input.Roles)
	rolesJSON := marshalDiscordRoles(roles)
	username := strings.TrimSpace(input.Username)
	globalName := strings.TrimSpace(input.GlobalName)
	guildNick := strings.TrimSpace(input.GuildNick)
	avatarHash := strings.TrimSpace(input.AvatarHash)
	accessEnc := strings.TrimSpace(input.OAuthAccessTokenEnc)
	refreshEnc := strings.TrimSpace(input.OAuthRefreshTokenEnc)
	tokenExp := max(int64(0), input.OAuthTokenExpiresAt)
	hasInputToken := hasDiscordOAuthToken(accessEnc, refreshEnc)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DiscordUser{}, err
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := scanDiscordUserRow(tx.QueryRowContext(ctx,
		"SELECT "+discordUserSelectCols+" FROM discord_users WHERE discord_user_id = ?", uid).Scan)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return DiscordUser{}, err
	}

	if err == nil {
		if existing.Status == DiscordUserStatusBanned {
			return existing, ErrDiscordUserBanned
		}
		tokenVer := existing.TokenVersion
		if tokenVer < 1 {
			tokenVer = 1
		}
		passIssuedAt := existing.PassIssuedAt
		if existing.Status != DiscordUserStatusActive || passIssuedAt <= 0 {
			passIssuedAt = now
		}
		nextAccessEnc := existing.OAuthAccessTokenEnc
		nextRefreshEnc := existing.OAuthRefreshTokenEnc
		nextTokenExp := existing.OAuthTokenExpiresAt
		if hasInputToken {
			nextAccessEnc = accessEnc
			if refreshEnc != "" {
				nextRefreshEnc = refreshEnc
			}
			nextTokenExp = tokenExp
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE discord_users
			SET username = ?, global_name = ?, guild_nick = ?, avatar_hash = ?,
				roles_json = ?, status = ?, token_version = ?, pass_issued_at = ?, deny_reason = '',
				verified_at = ?, expires_at = ?,
				oauth_access_token_enc = ?, oauth_refresh_token_enc = ?, oauth_token_expires_at = ?,
				updated_at = ?
			WHERE discord_user_id = ?`,
			username, globalName, guildNick, avatarHash,
			rolesJSON, DiscordUserStatusActive, tokenVer, passIssuedAt,
			now, expiresAt,
			nextAccessEnc, nextRefreshEnc, nextTokenExp,
			now, uid); err != nil {
			return DiscordUser{}, err
		}
		if err := tx.Commit(); err != nil {
			return DiscordUser{}, err
		}
		return DiscordUser{
			DiscordUserID:        uid,
			Username:             username,
			GlobalName:           globalName,
			GuildNick:            guildNick,
			AvatarHash:           avatarHash,
			Roles:                roles,
			Status:               DiscordUserStatusActive,
			TokenVersion:         tokenVer,
			PassIssuedAt:         passIssuedAt,
			DenyReason:           "",
			VerifiedAt:           now,
			ExpiresAt:            expiresAt,
			LastSeenAt:           existing.LastSeenAt,
			Note:                 existing.Note,
			OAuthAccessTokenEnc:  nextAccessEnc,
			OAuthRefreshTokenEnc: nextRefreshEnc,
			OAuthTokenExpiresAt:  nextTokenExp,
			HasOAuthToken:        hasDiscordOAuthToken(nextAccessEnc, nextRefreshEnc),
			CreatedAt:            existing.CreatedAt,
			UpdatedAt:            now,
		}, nil
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO discord_users (
			discord_user_id, username, global_name, guild_nick, avatar_hash,
			roles_json, status, token_version, pass_issued_at, deny_reason, verified_at, expires_at,
			last_seen_at, note, oauth_access_token_enc, oauth_refresh_token_enc, oauth_token_expires_at,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, '', ?, ?, 0, '', ?, ?, ?, ?, ?)`,
		uid, username, globalName, guildNick, avatarHash,
		rolesJSON, DiscordUserStatusActive, now, now, expiresAt,
		accessEnc, refreshEnc, tokenExp, now, now); err != nil {
		return DiscordUser{}, err
	}
	if err := tx.Commit(); err != nil {
		return DiscordUser{}, err
	}
	return DiscordUser{
		DiscordUserID:        uid,
		Username:             username,
		GlobalName:           globalName,
		GuildNick:            guildNick,
		AvatarHash:           avatarHash,
		Roles:                roles,
		Status:               DiscordUserStatusActive,
		TokenVersion:         1,
		PassIssuedAt:         now,
		DenyReason:           "",
		VerifiedAt:           now,
		ExpiresAt:            expiresAt,
		LastSeenAt:           0,
		Note:                 "",
		OAuthAccessTokenEnc:  accessEnc,
		OAuthRefreshTokenEnc: refreshEnc,
		OAuthTokenExpiresAt:  tokenExp,
		HasOAuthToken:        hasDiscordOAuthToken(accessEnc, refreshEnc),
		CreatedAt:            now,
		UpdatedAt:            now,
	}, nil
}

// UpsertDiscordUserDenied 在 OAuth2 授权拿到身份但未通过社区/身份组校验时写入或更新用户档案。
// 若原用户为 banned，绝不降级，返回现有记录与 ErrDiscordUserBanned；
// 若原用户为 active（例如续期复查发现退群或失去身份组），降级为 denied 并递增 token_version 立即作废旧代理密码。
func (s *UsageStore) UpsertDiscordUserDenied(ctx context.Context, input DiscordUserDeniedInput) (DiscordUser, error) {
	uid := strings.TrimSpace(input.DiscordUserID)
	if uid == "" {
		return DiscordUser{}, errors.New("discord_user_id is required")
	}
	now := input.At
	if now <= 0 {
		now = time.Now().Unix()
	}
	roles := cleanStringList(input.Roles)
	rolesJSON := marshalDiscordRoles(roles)
	username := strings.TrimSpace(input.Username)
	globalName := strings.TrimSpace(input.GlobalName)
	guildNick := strings.TrimSpace(input.GuildNick)
	avatarHash := strings.TrimSpace(input.AvatarHash)
	denyReason := strings.TrimSpace(input.DenyReason)
	accessEnc := strings.TrimSpace(input.OAuthAccessTokenEnc)
	refreshEnc := strings.TrimSpace(input.OAuthRefreshTokenEnc)
	tokenExp := max(int64(0), input.OAuthTokenExpiresAt)
	hasInputToken := hasDiscordOAuthToken(accessEnc, refreshEnc)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DiscordUser{}, err
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := scanDiscordUserRow(tx.QueryRowContext(ctx,
		"SELECT "+discordUserSelectCols+" FROM discord_users WHERE discord_user_id = ?", uid).Scan)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return DiscordUser{}, err
	}

	if err == nil {
		if existing.Status == DiscordUserStatusBanned {
			return existing, ErrDiscordUserBanned
		}
		tokenVer := existing.TokenVersion
		if tokenVer < 1 {
			tokenVer = 1
		}
		if existing.Status == DiscordUserStatusActive {
			tokenVer++
		}
		nextAccessEnc := existing.OAuthAccessTokenEnc
		nextRefreshEnc := existing.OAuthRefreshTokenEnc
		nextTokenExp := existing.OAuthTokenExpiresAt
		if hasInputToken {
			nextAccessEnc = accessEnc
			if refreshEnc != "" {
				nextRefreshEnc = refreshEnc
			}
			nextTokenExp = tokenExp
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE discord_users
			SET username = ?, global_name = ?, guild_nick = ?, avatar_hash = ?,
				roles_json = ?, status = ?, token_version = ?, pass_issued_at = 0,
				deny_reason = ?, expires_at = 0,
				oauth_access_token_enc = ?, oauth_refresh_token_enc = ?, oauth_token_expires_at = ?,
				updated_at = ?
			WHERE discord_user_id = ?`,
			username, globalName, guildNick, avatarHash,
			rolesJSON, DiscordUserStatusDenied, tokenVer, denyReason,
			nextAccessEnc, nextRefreshEnc, nextTokenExp,
			now, uid); err != nil {
			return DiscordUser{}, err
		}
		if err := tx.Commit(); err != nil {
			return DiscordUser{}, err
		}
		return DiscordUser{
			DiscordUserID:        uid,
			Username:             username,
			GlobalName:           globalName,
			GuildNick:            guildNick,
			AvatarHash:           avatarHash,
			Roles:                roles,
			Status:               DiscordUserStatusDenied,
			TokenVersion:         tokenVer,
			PassIssuedAt:         0,
			DenyReason:           denyReason,
			VerifiedAt:           existing.VerifiedAt,
			ExpiresAt:            0,
			LastSeenAt:           existing.LastSeenAt,
			Note:                 existing.Note,
			OAuthAccessTokenEnc:  nextAccessEnc,
			OAuthRefreshTokenEnc: nextRefreshEnc,
			OAuthTokenExpiresAt:  nextTokenExp,
			HasOAuthToken:        hasDiscordOAuthToken(nextAccessEnc, nextRefreshEnc),
			CreatedAt:            existing.CreatedAt,
			UpdatedAt:            now,
		}, nil
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO discord_users (
			discord_user_id, username, global_name, guild_nick, avatar_hash,
			roles_json, status, token_version, pass_issued_at, deny_reason, verified_at, expires_at,
			last_seen_at, note, oauth_access_token_enc, oauth_refresh_token_enc, oauth_token_expires_at,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, 1, 0, ?, 0, 0, 0, '', ?, ?, ?, ?, ?)`,
		uid, username, globalName, guildNick, avatarHash,
		rolesJSON, DiscordUserStatusDenied, denyReason,
		accessEnc, refreshEnc, tokenExp, now, now); err != nil {
		return DiscordUser{}, err
	}
	if err := tx.Commit(); err != nil {
		return DiscordUser{}, err
	}
	return DiscordUser{
		DiscordUserID:        uid,
		Username:             username,
		GlobalName:           globalName,
		GuildNick:            guildNick,
		AvatarHash:           avatarHash,
		Roles:                roles,
		Status:               DiscordUserStatusDenied,
		TokenVersion:         1,
		PassIssuedAt:         0,
		DenyReason:           denyReason,
		VerifiedAt:           0,
		ExpiresAt:            0,
		LastSeenAt:           0,
		Note:                 "",
		OAuthAccessTokenEnc:  accessEnc,
		OAuthRefreshTokenEnc: refreshEnc,
		OAuthTokenExpiresAt:  tokenExp,
		HasOAuthToken:        hasDiscordOAuthToken(accessEnc, refreshEnc),
		CreatedAt:            now,
		UpdatedAt:            now,
	}, nil
}

// GetDiscordUser 按 discord_user_id 读取单条用户档案。
func (s *UsageStore) GetDiscordUser(ctx context.Context, discordUserID string) (DiscordUser, bool, error) {
	uid := strings.TrimSpace(discordUserID)
	if uid == "" {
		return DiscordUser{}, false, nil
	}
	u, err := scanDiscordUserRow(s.readDB().QueryRowContext(ctx,
		"SELECT "+discordUserSelectCols+" FROM discord_users WHERE discord_user_id = ?", uid).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return DiscordUser{}, false, nil
	}
	if err != nil {
		return DiscordUser{}, false, err
	}
	return u, true, nil
}

// GetDiscordUserForRefresh 走主写库强一致读取单条 Discord 用户记录（含加密 OAuth2 令牌），
// 避免刷新/轮换令牌时读写分离连接读到过期的 refresh_token。
func (s *UsageStore) GetDiscordUserForRefresh(ctx context.Context, discordUserID string) (DiscordUser, bool, error) {
	uid := strings.TrimSpace(discordUserID)
	if uid == "" {
		return DiscordUser{}, false, nil
	}
	u, err := scanDiscordUserRow(s.db.QueryRowContext(ctx,
		"SELECT "+discordUserSelectCols+" FROM discord_users WHERE discord_user_id = ?", uid).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return DiscordUser{}, false, nil
	}
	if err != nil {
		return DiscordUser{}, false, err
	}
	return u, true, nil
}

// UpdateDiscordUserOAuthTokens 立刻持久化加密后的 OAuth2 access_token / refresh_token 与过期时间。
// 不改动 updated_at，避免令牌轮换本身打乱用户列表的活跃排序。
func (s *UsageStore) UpdateDiscordUserOAuthTokens(ctx context.Context, discordUserID, accessTokenEnc, refreshTokenEnc string, expiresAt int64) error {
	uid := strings.TrimSpace(discordUserID)
	if uid == "" {
		return ErrDiscordUserNotFound
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE discord_users
		SET oauth_access_token_enc = ?, oauth_refresh_token_enc = ?, oauth_token_expires_at = ?
		WHERE discord_user_id = ?`,
		strings.TrimSpace(accessTokenEnc), strings.TrimSpace(refreshTokenEnc), max(int64(0), expiresAt), uid)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDiscordUserNotFound
	}
	return nil
}

// ClearDiscordUserOAuthTokens 清空用户的加密 OAuth2 令牌（例如用户已撤销授权 invalid_grant 时调用）。
func (s *UsageStore) ClearDiscordUserOAuthTokens(ctx context.Context, discordUserID string) error {
	return s.UpdateDiscordUserOAuthTokens(ctx, discordUserID, "", "", 0)
}

// ApplyDiscordUserRefresh 在事务内按当前真实状态原子应用刷新结果：
// - banned：仅更新资料与角色，绝不解封；
// - 白名单 allowlisted：仅更新资料与角色，绝不降级（原 denied 时保持 denied 并标记 RecoveredEligible）；
// - active 且不满足社区/身份组要求：降级为 denied、记录真实 deny_reason、递增 token_version、清空 pass_issued_at 与 expires_at；
// - denied 且已重新满足要求：仅更新资料与角色，保持 denied 状态等待用户重登，并标记 RecoveredEligible；
// - 其他（active 仍合格、revoked、denied 仍不合格）：仅更新最新资料与角色（denied 仍不合格时同步更新 deny_reason）。
func (s *UsageStore) ApplyDiscordUserRefresh(ctx context.Context, input DiscordUserRefreshInput) (DiscordUserRefreshResult, error) {
	uid := strings.TrimSpace(input.DiscordUserID)
	if uid == "" {
		return DiscordUserRefreshResult{}, ErrDiscordUserNotFound
	}
	now := input.At
	if now <= 0 {
		now = time.Now().Unix()
	}
	username := strings.TrimSpace(input.Username)
	globalName := strings.TrimSpace(input.GlobalName)
	avatarHash := strings.TrimSpace(input.AvatarHash)
	denyReason := strings.TrimSpace(input.DenyReason)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DiscordUserRefreshResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := scanDiscordUserRow(tx.QueryRowContext(ctx,
		"SELECT "+discordUserSelectCols+" FROM discord_users WHERE discord_user_id = ?", uid).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return DiscordUserRefreshResult{}, ErrDiscordUserNotFound
	}
	if err != nil {
		return DiscordUserRefreshResult{}, err
	}

	nextGuildNick := existing.GuildNick
	nextRoles := existing.Roles
	if input.HasGuildInfo {
		nextGuildNick = strings.TrimSpace(input.GuildNick)
		nextRoles = cleanStringList(input.Roles)
	}
	nextRolesJSON := marshalDiscordRoles(nextRoles)

	nextStatus := existing.Status
	nextTokenVer := existing.TokenVersion
	if nextTokenVer < 1 {
		nextTokenVer = 1
	}
	nextPassIssuedAt := existing.PassIssuedAt
	nextExpiresAt := existing.ExpiresAt
	nextDenyReason := existing.DenyReason
	demoted := false
	recoveredEligible := false

	switch existing.Status {
	case DiscordUserStatusBanned:
		// 仅更新基础资料与角色，绝不解封。
	case DiscordUserStatusActive:
		if !input.Allowlisted && !input.Eligible {
			nextStatus = DiscordUserStatusDenied
			nextTokenVer++
			nextPassIssuedAt = 0
			nextExpiresAt = 0
			nextDenyReason = denyReason
			demoted = true
		}
	case DiscordUserStatusDenied:
		if input.Allowlisted || input.Eligible {
			// 保持 denied 状态，等待用户自行重新登录验证。
			recoveredEligible = true
		} else if denyReason != "" {
			nextDenyReason = denyReason
		}
	default:
		// revoked 等其他状态仅更新最新资料与角色。
	}

	changed := demoted ||
		username != existing.Username ||
		globalName != existing.GlobalName ||
		nextGuildNick != existing.GuildNick ||
		avatarHash != existing.AvatarHash ||
		nextDenyReason != existing.DenyReason ||
		!slices.Equal(nextRoles, existing.Roles)

	nextUpdatedAt := existing.UpdatedAt
	if changed {
		nextUpdatedAt = now
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE discord_users
		SET username = ?, global_name = ?, guild_nick = ?, avatar_hash = ?,
			roles_json = ?, status = ?, token_version = ?, pass_issued_at = ?,
			deny_reason = ?, expires_at = ?, updated_at = ?
		WHERE discord_user_id = ?`,
		username, globalName, nextGuildNick, avatarHash,
		nextRolesJSON, nextStatus, nextTokenVer, nextPassIssuedAt,
		nextDenyReason, nextExpiresAt, nextUpdatedAt, uid); err != nil {
		return DiscordUserRefreshResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return DiscordUserRefreshResult{}, err
	}

	updated := existing
	updated.Username = username
	updated.GlobalName = globalName
	updated.GuildNick = nextGuildNick
	updated.AvatarHash = avatarHash
	updated.Roles = nextRoles
	updated.Status = nextStatus
	updated.TokenVersion = nextTokenVer
	updated.PassIssuedAt = nextPassIssuedAt
	updated.DenyReason = nextDenyReason
	updated.ExpiresAt = nextExpiresAt
	updated.UpdatedAt = nextUpdatedAt
	return DiscordUserRefreshResult{
		User:              updated,
		Demoted:           demoted,
		RecoveredEligible: recoveredEligible,
	}, nil
}

// ListAllDiscordUserIDs 按活跃优先顺序返回全部 Discord 用户 ID，供全员状态刷新使用。
func (s *UsageStore) ListAllDiscordUserIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT discord_user_id
		FROM discord_users
		ORDER BY CASE WHEN status = 'active' THEN 0 ELSE 1 END ASC,
			MAX(last_seen_at, verified_at, updated_at) DESC,
			discord_user_id ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		if uid != "" {
			out = append(out, uid)
		}
	}
	return out, rows.Err()
}

// RotateDiscordUserTokenVersion 递增指定用户的 token_version 以立刻作废旧通行证。
// 用户自助重置传 setRevoked=false（若已被拉黑则拒绝返回 ErrDiscordUserBanned）；
// 后台踢出重验传 setRevoked=true（设为 revoked，但若用户原为 banned 则保持 banned 不降级）。
func (s *UsageStore) RotateDiscordUserTokenVersion(ctx context.Context, discordUserID string, setRevoked bool) (int, error) {
	uid := strings.TrimSpace(discordUserID)
	if uid == "" {
		return 0, ErrDiscordUserNotFound
	}
	now := time.Now().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var status string
	var curVer int
	err = tx.QueryRowContext(ctx,
		"SELECT status, token_version FROM discord_users WHERE discord_user_id = ?", uid).Scan(&status, &curVer)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrDiscordUserNotFound
	}
	if err != nil {
		return 0, err
	}
	if status == DiscordUserStatusBanned && !setRevoked {
		return 0, ErrDiscordUserBanned
	}
	if curVer < 1 {
		curVer = 1
	}
	nextVer := curVer + 1
	nextStatus := status
	nextPassIssuedAt := now
	if setRevoked {
		if status != DiscordUserStatusBanned {
			nextStatus = DiscordUserStatusRevoked
		}
		nextPassIssuedAt = 0
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE discord_users SET token_version = ?, status = ?, pass_issued_at = ?, updated_at = ? WHERE discord_user_id = ?",
		nextVer, nextStatus, nextPassIssuedAt, now, uid); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return nextVer, nil
}

// SetDiscordUserBanned 设置或解除用户的拉黑状态。
// 拉黑时置 status='banned' 并递增 token_version；解封时置 status='revoked' 强制重新登录校验且保留原 token_version。
// note 为非 nil 时同步更新备注，为 nil 时保留原备注。
func (s *UsageStore) SetDiscordUserBanned(ctx context.Context, discordUserID string, banned bool, note *string) error {
	uid := strings.TrimSpace(discordUserID)
	if uid == "" {
		return ErrDiscordUserNotFound
	}
	now := time.Now().Unix()
	var res sql.Result
	var err error
	if banned {
		if note != nil {
			res, err = s.db.ExecContext(ctx, `
				UPDATE discord_users
				SET status = ?, token_version = CASE WHEN token_version < 1 THEN 2 ELSE token_version + 1 END,
					pass_issued_at = 0, note = ?, updated_at = ?
				WHERE discord_user_id = ?`,
				DiscordUserStatusBanned, strings.TrimSpace(*note), now, uid)
		} else {
			res, err = s.db.ExecContext(ctx, `
				UPDATE discord_users
				SET status = ?, token_version = CASE WHEN token_version < 1 THEN 2 ELSE token_version + 1 END,
					pass_issued_at = 0, updated_at = ?
				WHERE discord_user_id = ?`,
				DiscordUserStatusBanned, now, uid)
		}
	} else {
		if note != nil {
			res, err = s.db.ExecContext(ctx, `
				UPDATE discord_users
				SET status = ?, pass_issued_at = 0, deny_reason = '', note = ?, updated_at = ?
				WHERE discord_user_id = ?`,
				DiscordUserStatusRevoked, strings.TrimSpace(*note), now, uid)
		} else {
			res, err = s.db.ExecContext(ctx, `
				UPDATE discord_users
				SET status = ?, pass_issued_at = 0, deny_reason = '', updated_at = ?
				WHERE discord_user_id = ?`,
				DiscordUserStatusRevoked, now, uid)
		}
	}
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDiscordUserNotFound
	}
	return nil
}

// SetDiscordUserNote 更新指定用户的管理员备注。
func (s *UsageStore) SetDiscordUserNote(ctx context.Context, discordUserID, note string) error {
	uid := strings.TrimSpace(discordUserID)
	if uid == "" {
		return ErrDiscordUserNotFound
	}
	res, err := s.db.ExecContext(ctx,
		"UPDATE discord_users SET note = ?, updated_at = ? WHERE discord_user_id = ?",
		strings.TrimSpace(note), time.Now().Unix(), uid)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDiscordUserNotFound
	}
	return nil
}

// TouchDiscordUserActivity 低频更新用户的最近活跃时间并累计关联项目的使用次数。
func (s *UsageStore) TouchDiscordUserActivity(ctx context.Context, discordUserID string, projectIDs []string, nowTS int64) error {
	uid := strings.TrimSpace(discordUserID)
	if uid == "" {
		return nil
	}
	if nowTS <= 0 {
		nowTS = time.Now().Unix()
	}
	projects := cleanStringList(projectIDs)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		"UPDATE discord_users SET last_seen_at = MAX(last_seen_at, ?), updated_at = MAX(updated_at, ?) WHERE discord_user_id = ?",
		nowTS, nowTS, uid); err != nil {
		return err
	}
	if len(projects) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO discord_user_projects (discord_user_id, project_id, first_seen_at, last_seen_at, request_count)
			VALUES (?, ?, ?, ?, 1)
			ON CONFLICT(discord_user_id, project_id) DO UPDATE SET
				last_seen_at = MAX(discord_user_projects.last_seen_at, excluded.last_seen_at),
				request_count = discord_user_projects.request_count + 1`)
		if err != nil {
			return err
		}
		defer func() { _ = stmt.Close() }()
		for _, pid := range projects {
			if _, err := stmt.ExecContext(ctx, uid, pid, nowTS, nowTS); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// ListDiscordUserProjects 返回指定用户关联的所有项目记录（附带项目昵称），按请求数与最近活跃时间倒序。
func (s *UsageStore) ListDiscordUserProjects(ctx context.Context, discordUserID string) ([]DiscordUserProject, error) {
	uid := strings.TrimSpace(discordUserID)
	if uid == "" {
		return []DiscordUserProject{}, nil
	}
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT p.discord_user_id, p.project_id, COALESCE(pn.nickname, ''), p.first_seen_at, p.last_seen_at, p.request_count
		FROM discord_user_projects p
		LEFT JOIN project_nicknames pn ON pn.project_id = p.project_id
		WHERE p.discord_user_id = ?
		ORDER BY p.request_count DESC, p.last_seen_at DESC, p.project_id ASC`, uid)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []DiscordUserProject{}
	for rows.Next() {
		var p DiscordUserProject
		if err := rows.Scan(&p.DiscordUserID, &p.ProjectID, &p.Nickname, &p.FirstSeenAt, &p.LastSeenAt, &p.RequestCount); err != nil {
			return nil, err
		}
		p.Nickname = strings.TrimSpace(p.Nickname)
		out = append(out, p)
	}
	return out, rows.Err()
}

// CountDiscordUserProjects 返回指定用户已记录的关联项目总数。
func (s *UsageStore) CountDiscordUserProjects(ctx context.Context, discordUserID string) (int, error) {
	uid := strings.TrimSpace(discordUserID)
	if uid == "" {
		return 0, nil
	}
	var count int
	if err := s.readDB().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM discord_user_projects WHERE discord_user_id = ?", uid).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// ResetDiscordUserProjects 清空指定用户的关联项目计数记录。
func (s *UsageStore) ResetDiscordUserProjects(ctx context.Context, discordUserID string) error {
	uid := strings.TrimSpace(discordUserID)
	if uid == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM discord_user_projects WHERE discord_user_id = ?", uid)
	return err
}

// RecalculateDiscordActiveUsersExpiry 按新有效期天数（0 表示长期有效）即时重算所有 status='active' 用户
// （包含当前正常与已过期用户）的 expires_at。重算基准为各用户最近一次验证/续期时间 verified_at（若缺失则回退至 pass_issued_at / created_at）。
// revoked / banned / denied 用户不受影响。
func (s *UsageStore) RecalculateDiscordActiveUsersExpiry(ctx context.Context, passTTLDays int, now int64) (DiscordExpiryRecalcResult, error) {
	if now <= 0 {
		now = time.Now().Unix()
	}
	if passTTLDays < 0 {
		passTTLDays = 0
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DiscordExpiryRecalcResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var execRes sql.Result
	if passTTLDays == 0 {
		execRes, err = tx.ExecContext(ctx, `
			UPDATE discord_users
			SET expires_at = 0, updated_at = ?
			WHERE status = 'active'`, now)
	} else {
		ttlSec := int64(passTTLDays) * 86400
		execRes, err = tx.ExecContext(ctx, `
			UPDATE discord_users
			SET expires_at = (
				CASE
					WHEN verified_at > 0 THEN verified_at
					WHEN pass_issued_at > 0 THEN pass_issued_at
					WHEN created_at > 0 THEN created_at
					ELSE ?
				END
			) + ?, updated_at = ?
			WHERE status = 'active'`, now, ttlSec, now)
	}
	if err != nil {
		return DiscordExpiryRecalcResult{}, err
	}
	affected, _ := execRes.RowsAffected()

	var activeCnt, expiredCnt int
	if err := tx.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN status = 'active' AND (expires_at = 0 OR expires_at > ?) THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'active' AND expires_at > 0 AND expires_at <= ? THEN 1 ELSE 0 END), 0)
		FROM discord_users`, now, now).Scan(&activeCnt, &expiredCnt); err != nil {
		return DiscordExpiryRecalcResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return DiscordExpiryRecalcResult{}, err
	}
	return DiscordExpiryRecalcResult{
		Updated:      int(affected),
		ActiveCount:  activeCnt,
		ExpiredCount: expiredCnt,
	}, nil
}

func escapeSQLiteLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func buildDiscordUsersWhere(search, status string, now int64) (string, []any) {
	clauses := make([]string, 0, 2)
	args := make([]any, 0, 8)

	if kw := strings.TrimSpace(search); kw != "" {
		pattern := "%" + escapeSQLiteLike(strings.ToLower(kw)) + "%"
		clauses = append(clauses, `(
			LOWER(u.discord_user_id) LIKE ? ESCAPE '\'
			OR LOWER(u.username) LIKE ? ESCAPE '\'
			OR LOWER(u.global_name) LIKE ? ESCAPE '\'
			OR LOWER(u.guild_nick) LIKE ? ESCAPE '\'
			OR LOWER(u.note) LIKE ? ESCAPE '\'
			OR EXISTS (
				SELECT 1 FROM discord_user_projects p
				LEFT JOIN project_nicknames pn ON pn.project_id = p.project_id
				WHERE p.discord_user_id = u.discord_user_id
					AND (
						LOWER(p.project_id) LIKE ? ESCAPE '\'
						OR LOWER(COALESCE(pn.nickname, '')) LIKE ? ESCAPE '\'
					)
			)
			OR EXISTS (
				SELECT 1 FROM project_nicknames pn
				WHERE pn.discord_user_id = u.discord_user_id
					AND LOWER(pn.nickname) LIKE ? ESCAPE '\'
			)
		)`)
		args = append(args, pattern, pattern, pattern, pattern, pattern, pattern, pattern, pattern)
	}

	switch strings.ToLower(strings.TrimSpace(status)) {
	case DiscordUserStatusActive:
		clauses = append(clauses, "(u.status = 'active' AND (u.expires_at = 0 OR u.expires_at > ?))")
		args = append(args, now)
	case DiscordUserStatusRevoked:
		clauses = append(clauses, "u.status = 'revoked'")
	case DiscordUserStatusBanned:
		clauses = append(clauses, "u.status = 'banned'")
	case DiscordUserStatusDenied:
		clauses = append(clauses, "u.status = 'denied'")
	case DiscordUserStatusExpired:
		clauses = append(clauses, "(u.status = 'active' AND u.expires_at > 0 AND u.expires_at <= ?)")
		args = append(args, now)
	case DiscordUserStatusNoProjects:
		clauses = append(clauses, "NOT EXISTS (SELECT 1 FROM discord_user_projects p WHERE p.discord_user_id = u.discord_user_id)")
	}

	if len(clauses) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

func buildDiscordUsersSort(sortBy, sortDir string, now int64, activeConc map[string]int) (joinSQL string, joinArgs []any, orderSQL string, orderArgs []any) {
	dir := "DESC"
	asc := strings.EqualFold(strings.TrimSpace(sortDir), "asc")
	if asc {
		dir = "ASC"
	}
	tieBreak := "MAX(u.last_seen_at, u.verified_at, u.updated_at) DESC, u.created_at DESC, u.discord_user_id ASC"
	since24h := now - 86400

	switch strings.ToLower(strings.TrimSpace(sortBy)) {
	case "last_seen":
		return "", nil, "CASE WHEN u.last_seen_at > 0 THEN 0 ELSE 1 END ASC, u.last_seen_at " + dir + ", " + tieBreak, nil
	case "verified_at":
		return "", nil, "CASE WHEN u.verified_at > 0 THEN 0 ELSE 1 END ASC, u.verified_at " + dir + ", " + tieBreak, nil
	case "pass_issued_at":
		effIssued := "CASE WHEN u.status = 'active' THEN COALESCE(NULLIF(u.pass_issued_at, 0), u.verified_at) ELSE 0 END"
		return "", nil, "CASE WHEN " + effIssued + " > 0 THEN 0 ELSE 1 END ASC, " + effIssued + " " + dir + ", " + tieBreak, nil
	case "expires_at":
		// 非 active（revoked/banned/denied）无生效有效期，始终沉底；
		// active 内：降序时永久有效(0)排最前，升序时有明确到期时间的快过期用户排最前、永久有效(0)排在后方。
		if asc {
			return "", nil, "CASE WHEN u.status = 'active' THEN 0 ELSE 1 END ASC, CASE WHEN u.expires_at > 0 THEN 0 ELSE 1 END ASC, u.expires_at ASC, " + tieBreak, nil
		}
		return "", nil, "CASE WHEN u.status = 'active' THEN 0 ELSE 1 END ASC, CASE WHEN u.expires_at = 0 THEN 0 ELSE 1 END ASC, u.expires_at DESC, " + tieBreak, nil
	case "project_count":
		joinSQL = ` LEFT JOIN (
			SELECT discord_user_id, COUNT(*) AS project_count
			FROM discord_user_projects
			GROUP BY discord_user_id
		) sort_pc ON sort_pc.discord_user_id = u.discord_user_id`
		return joinSQL, nil, "COALESCE(sort_pc.project_count, 0) " + dir + ", " + tieBreak, nil
	case "requests_24h":
		joinSQL = ` LEFT JOIN (
			SELECT discord_user_id, COUNT(*) AS req_24h
			FROM usage_log
			WHERE discord_user_id <> '' AND ts >= ?
			GROUP BY discord_user_id
		) sort_u24 ON sort_u24.discord_user_id = u.discord_user_id`
		return joinSQL, []any{since24h}, "COALESCE(sort_u24.req_24h, 0) " + dir + ", " + tieBreak, nil
	case "cost_24h":
		joinSQL = ` LEFT JOIN (
			SELECT discord_user_id, COALESCE(SUM(cost_usd), 0) AS cost_24h
			FROM usage_log
			WHERE discord_user_id <> '' AND ts >= ?
			GROUP BY discord_user_id
		) sort_c24 ON sort_c24.discord_user_id = u.discord_user_id`
		return joinSQL, []any{since24h}, "COALESCE(sort_c24.cost_24h, 0) " + dir + ", " + tieBreak, nil
	case "total_requests":
		joinSQL = ` LEFT JOIN (
			SELECT discord_user_id, COUNT(*) AS total_req
			FROM usage_log
			WHERE discord_user_id <> ''
			GROUP BY discord_user_id
		) sort_ua ON sort_ua.discord_user_id = u.discord_user_id`
		return joinSQL, nil, "COALESCE(sort_ua.total_req, 0) " + dir + ", " + tieBreak, nil
	case "total_cost":
		joinSQL = ` LEFT JOIN (
			SELECT discord_user_id, COALESCE(SUM(cost_usd), 0) AS total_cost
			FROM usage_log
			WHERE discord_user_id <> ''
			GROUP BY discord_user_id
		) sort_ca ON sort_ca.discord_user_id = u.discord_user_id`
		return joinSQL, nil, "COALESCE(sort_ca.total_cost, 0) " + dir + ", " + tieBreak, nil
	case "active_concurrent":
		type uidConc struct {
			uid  string
			conc int
		}
		entries := make([]uidConc, 0, len(activeConc))
		for uid, n := range activeConc {
			if uid != "" && n > 0 {
				entries = append(entries, uidConc{uid: uid, conc: n})
			}
		}
		if len(entries) == 0 {
			return "", nil, tieBreak, nil
		}
		slices.SortFunc(entries, func(a, b uidConc) int {
			if a.conc != b.conc {
				return b.conc - a.conc
			}
			return strings.Compare(a.uid, b.uid)
		})
		if len(entries) > 400 {
			entries = entries[:400]
		}
		var sb strings.Builder
		sb.WriteString("CASE u.discord_user_id")
		args := make([]any, 0, len(entries)*2)
		for _, e := range entries {
			sb.WriteString(" WHEN ? THEN ?")
			args = append(args, e.uid, e.conc)
		}
		sb.WriteString(" ELSE 0 END ")
		sb.WriteString(dir)
		sb.WriteString(", ")
		sb.WriteString(tieBreak)
		return "", nil, sb.String(), args
	default:
		if asc {
			return "", nil, "MAX(u.last_seen_at, u.verified_at, u.updated_at) ASC, u.created_at ASC, u.discord_user_id ASC", nil
		}
		return "", nil, tieBreak, nil
	}
}

// ListDiscordUsersPage 分页查询已验证 Discord 用户，返回全局状态汇总、关联项目列表以及 24h 与累计用量统计。
func (s *UsageStore) ListDiscordUsersPage(ctx context.Context, query DiscordUsersQuery) (DiscordUsersPage, error) {
	page := query.Page
	if page < 1 {
		page = 1
	}
	limit := query.Limit
	if limit < 1 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	now := query.Now
	if now <= 0 {
		now = time.Now().Unix()
	}

	res := DiscordUsersPage{
		Items: []DiscordUserListItem{},
		Page:  page,
		Limit: limit,
	}

	// 1. 全局状态汇总统计（不受当前筛选条件与分页限制）。
	if err := s.readDB().QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN status = 'active' AND (expires_at = 0 OR expires_at > ?) THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'revoked' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'banned' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'denied' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'active' AND expires_at > 0 AND expires_at <= ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN NOT EXISTS (SELECT 1 FROM discord_user_projects p WHERE p.discord_user_id = discord_users.discord_user_id) THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN TRIM(oauth_access_token_enc) <> '' OR TRIM(oauth_refresh_token_enc) <> '' THEN 1 ELSE 0 END), 0)
		FROM discord_users`, now, now).Scan(
		&res.Summary.Total, &res.Summary.Active, &res.Summary.Revoked, &res.Summary.Banned, &res.Summary.Denied, &res.Summary.Expired, &res.Summary.NoProjects, &res.Summary.HasTokenCount,
	); err != nil {
		return DiscordUsersPage{}, err
	}

	// 2. 按筛选条件统计命中总数并拉取当前页用户基础档案。
	whereSQL, whereArgs := buildDiscordUsersWhere(query.Search, query.Status, now)
	if err := s.readDB().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM discord_users u"+whereSQL, whereArgs...).Scan(&res.Total); err != nil {
		return DiscordUsersPage{}, err
	}
	if res.Total == 0 {
		return res, nil
	}

	offset := (page - 1) * limit
	if offset >= res.Total {
		return res, nil
	}

	joinSQL, joinArgs, orderSQL, orderArgs := buildDiscordUsersSort(query.SortBy, query.SortDir, now, query.ActiveConcurrent)
	listArgs := make([]any, 0, len(joinArgs)+len(whereArgs)+len(orderArgs)+2)
	listArgs = append(listArgs, joinArgs...)
	listArgs = append(listArgs, whereArgs...)
	listArgs = append(listArgs, orderArgs...)
	listArgs = append(listArgs, limit, offset)
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT u.discord_user_id, u.username, u.global_name, u.guild_nick, u.avatar_hash,
			u.roles_json, u.status, u.token_version, u.pass_issued_at, u.deny_reason, u.verified_at, u.expires_at,
			u.last_seen_at, u.note, u.oauth_access_token_enc, u.oauth_refresh_token_enc, u.oauth_token_expires_at,
			u.created_at, u.updated_at
		FROM discord_users u`+joinSQL+whereSQL+`
		ORDER BY `+orderSQL+`
		LIMIT ? OFFSET ?`, listArgs...)
	if err != nil {
		return DiscordUsersPage{}, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]DiscordUserListItem, 0, min(limit, res.Total-offset))
	for rows.Next() {
		u, err := scanDiscordUserRow(rows.Scan)
		if err != nil {
			return DiscordUsersPage{}, err
		}
		items = append(items, DiscordUserListItem{
			DiscordUser:     u,
			EffectiveStatus: u.EffectiveStatus(now),
			Projects:        []DiscordUserProject{},
			Nicknames:       []string{},
		})
	}
	if err := rows.Err(); err != nil {
		return DiscordUsersPage{}, err
	}
	if len(items) == 0 {
		res.Items = items
		return res, nil
	}

	if err := hydrateDiscordUserItems(ctx, s.readDB(), items, now); err != nil {
		return DiscordUsersPage{}, err
	}

	res.Items = items
	return res, nil
}

// GetDiscordUserListItem 走主写库读取指定 Discord 用户的完整列表视图（含关联项目、双来源去重昵称与 24h/累计用量聚合）。
func (s *UsageStore) GetDiscordUserListItem(ctx context.Context, discordUserID string, now int64) (DiscordUserListItem, bool, error) {
	if now <= 0 {
		now = time.Now().Unix()
	}
	u, found, err := s.GetDiscordUserForRefresh(ctx, discordUserID)
	if err != nil || !found {
		return DiscordUserListItem{}, found, err
	}
	items := []DiscordUserListItem{{
		DiscordUser:     u,
		EffectiveStatus: u.EffectiveStatus(now),
		Projects:        []DiscordUserProject{},
		Nicknames:       []string{},
	}}
	if err := hydrateDiscordUserItems(ctx, s.db, items, now); err != nil {
		return DiscordUserListItem{}, false, err
	}
	return items[0], true, nil
}

// hydrateDiscordUserItems 批量填充当前页用户的关联项目（含项目昵称）、双来源去重昵称列表以及 24h/累计用量与花费。
func hydrateDiscordUserItems(ctx context.Context, conn *sql.DB, items []DiscordUserListItem, now int64) error {
	if len(items) == 0 {
		return nil
	}
	idxByUID := make(map[string]int, len(items))
	placeholders := make([]string, len(items))
	uidArgs := make([]any, len(items))
	nickSeen := make([]map[string]struct{}, len(items))
	for i := range items {
		if items[i].Projects == nil {
			items[i].Projects = []DiscordUserProject{}
		}
		if items[i].Nicknames == nil {
			items[i].Nicknames = []string{}
		}
		idxByUID[items[i].DiscordUserID] = i
		placeholders[i] = "?"
		uidArgs[i] = items[i].DiscordUserID
		nickSeen[i] = make(map[string]struct{})
	}
	addNickname := func(idx int, raw string) {
		nick := strings.TrimSpace(raw)
		if nick == "" {
			return
		}
		if _, dup := nickSeen[idx][nick]; dup {
			return
		}
		nickSeen[idx][nick] = struct{}{}
		items[idx].Nicknames = append(items[idx].Nicknames, nick)
	}
	inClause := strings.Join(placeholders, ",")

	// 1. 来源 (a)：discord_user_projects LEFT JOIN project_nicknames ON project_id（同时填充每个项目的 Nickname）。
	projRows, err := conn.QueryContext(ctx, `
		SELECT p.discord_user_id, p.project_id, COALESCE(pn.nickname, ''), p.first_seen_at, p.last_seen_at, p.request_count
		FROM discord_user_projects p
		LEFT JOIN project_nicknames pn ON pn.project_id = p.project_id
		WHERE p.discord_user_id IN (`+inClause+`)
		ORDER BY p.request_count DESC, p.last_seen_at DESC, p.project_id ASC`, uidArgs...)
	if err != nil {
		return err
	}
	defer func() { _ = projRows.Close() }()
	for projRows.Next() {
		var p DiscordUserProject
		if err := projRows.Scan(&p.DiscordUserID, &p.ProjectID, &p.Nickname, &p.FirstSeenAt, &p.LastSeenAt, &p.RequestCount); err != nil {
			return err
		}
		p.Nickname = strings.TrimSpace(p.Nickname)
		if idx, ok := idxByUID[p.DiscordUserID]; ok {
			items[idx].Projects = append(items[idx].Projects, p)
			items[idx].ProjectCount = len(items[idx].Projects)
			addNickname(idx, p.Nickname)
		}
	}
	if err := projRows.Err(); err != nil {
		return err
	}

	// 2. 来源 (b)：project_nicknames WHERE discord_user_id IN (...)（覆盖尚无调用或已清空项目计数的绑定昵称）。
	nickRows, err := conn.QueryContext(ctx, `
		SELECT discord_user_id, nickname
		FROM project_nicknames
		WHERE discord_user_id IN (`+inClause+`) AND nickname <> ''
		ORDER BY project_id ASC`, uidArgs...)
	if err != nil {
		return err
	}
	defer func() { _ = nickRows.Close() }()
	for nickRows.Next() {
		var uid, nick string
		if err := nickRows.Scan(&uid, &nick); err != nil {
			return err
		}
		if idx, ok := idxByUID[uid]; ok {
			addNickname(idx, nick)
		}
	}
	if err := nickRows.Err(); err != nil {
		return err
	}

	// 3. 批量聚合当前页用户的 24h 与累计请求数及花费。
	since24h := now - 86400
	usageArgs := make([]any, 0, 3+len(uidArgs))
	usageArgs = append(usageArgs, since24h, since24h, since24h)
	usageArgs = append(usageArgs, uidArgs...)
	usageRows, err := conn.QueryContext(ctx, `
		SELECT
			discord_user_id,
			COUNT(*),
			SUM(cost_usd),
			SUM(cost_cny),
			COALESCE(SUM(CASE WHEN ts >= ? THEN 1 ELSE 0 END), 0),
			SUM(CASE WHEN ts >= ? THEN cost_usd END),
			SUM(CASE WHEN ts >= ? THEN cost_cny END)
		FROM usage_log
		WHERE discord_user_id IN (`+inClause+`)
		GROUP BY discord_user_id`, usageArgs...)
	if err != nil {
		return err
	}
	defer func() { _ = usageRows.Close() }()
	for usageRows.Next() {
		var uid string
		var totalReqs, reqs24h int64
		var totalUSD, totalCNY, usd24h, cny24h *float64
		if err := usageRows.Scan(&uid, &totalReqs, &totalUSD, &totalCNY, &reqs24h, &usd24h, &cny24h); err != nil {
			return err
		}
		if idx, ok := idxByUID[uid]; ok {
			items[idx].TotalRequests = totalReqs
			items[idx].TotalCostUSD = totalUSD
			items[idx].TotalCostCNY = totalCNY
			items[idx].Requests24h = reqs24h
			items[idx].CostUSD24h = usd24h
			items[idx].CostCNY24h = cny24h
		}
	}
	return usageRows.Err()
}

// RecordDiscordAuthEvent 写入一条 Discord 认证审计事件，并自动裁剪保留最新 500 条。
func (s *UsageStore) RecordDiscordAuthEvent(ctx context.Context, ev DiscordAuthEvent) error {
	ts := ev.TS
	if ts <= 0 {
		ts = time.Now().Unix()
	}
	successInt := 0
	if ev.Success {
		successInt = 1
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO discord_auth_events (ts, discord_user_id, username, event_type, success, reason_code, detail, ip)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		ts, strings.TrimSpace(ev.DiscordUserID), strings.TrimSpace(ev.Username),
		strings.TrimSpace(ev.EventType), successInt, strings.TrimSpace(ev.ReasonCode),
		strings.TrimSpace(ev.Detail), strings.TrimSpace(ev.IP)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM discord_auth_events
		WHERE id NOT IN (
			SELECT id FROM discord_auth_events
			ORDER BY ts DESC, id DESC
			LIMIT ?
		)`, DiscordAuthEventsMaxRows); err != nil {
		return err
	}
	return tx.Commit()
}

// ListDiscordAuthEvents 按时间倒序返回最近 limit 条认证审计事件（默认 50，上限 500）。
func (s *UsageStore) ListDiscordAuthEvents(ctx context.Context, limit int) ([]DiscordAuthEvent, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > DiscordAuthEventsMaxRows {
		limit = DiscordAuthEventsMaxRows
	}
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT id, ts, discord_user_id, username, event_type, success, reason_code, detail, ip
		FROM discord_auth_events
		ORDER BY ts DESC, id DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []DiscordAuthEvent{}
	for rows.Next() {
		var ev DiscordAuthEvent
		var successInt int
		if err := rows.Scan(
			&ev.ID, &ev.TS, &ev.DiscordUserID, &ev.Username, &ev.EventType,
			&successInt, &ev.ReasonCode, &ev.Detail, &ev.IP,
		); err != nil {
			return nil, err
		}
		ev.Success = successInt != 0
		out = append(out, ev)
	}
	return out, rows.Err()
}

// DiscordUserDisplayInfo 保存批量展示所需的 Discord 用户精简昵称信息。
type DiscordUserDisplayInfo struct {
	DiscordUserID string
	Username      string
	GlobalName    string
	GuildNick     string
}

// GetDiscordUsersDisplayByIDs 按 discord_user_id 集合单次批量查询用户名与社区展示名（避免 N+1）。
func (s *UsageStore) GetDiscordUsersDisplayByIDs(ctx context.Context, userIDs []string) (map[string]DiscordUserDisplayInfo, error) {
	out := make(map[string]DiscordUserDisplayInfo)
	if len(userIDs) == 0 {
		return out, nil
	}
	unique := cleanStringList(userIDs)
	if len(unique) == 0 {
		return out, nil
	}

	const chunkSize = 400
	for start := 0; start < len(unique); start += chunkSize {
		end := min(start+chunkSize, len(unique))
		batch := unique[start:end]
		placeholders := make([]string, len(batch))
		args := make([]any, len(batch))
		for i, uid := range batch {
			placeholders[i] = "?"
			args[i] = uid
		}
		rows, err := s.readDB().QueryContext(ctx,
			"SELECT discord_user_id, username, global_name, guild_nick FROM discord_users WHERE discord_user_id IN ("+strings.Join(placeholders, ",")+")",
			args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var info DiscordUserDisplayInfo
			if err := rows.Scan(&info.DiscordUserID, &info.Username, &info.GlobalName, &info.GuildNick); err != nil {
				_ = rows.Close()
				return nil, err
			}
			info.Username = strings.TrimSpace(info.Username)
			info.GlobalName = strings.TrimSpace(info.GlobalName)
			info.GuildNick = strings.TrimSpace(info.GuildNick)
			out[info.DiscordUserID] = info
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

// SearchDiscordUsersByKeyword 对 guild_nick / global_name / username / discord_user_id 做大小写不敏感模糊匹配。
func (s *UsageStore) SearchDiscordUsersByKeyword(ctx context.Context, keyword string, limit int) ([]DiscordUser, error) {
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return []DiscordUser{}, nil
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	lowerKW := strings.ToLower(kw)
	pattern := "%" + escapeSQLiteLike(lowerKW) + "%"
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT `+discordUserSelectCols+`
		FROM discord_users
		WHERE LOWER(guild_nick) LIKE ? ESCAPE '\'
			OR LOWER(global_name) LIKE ? ESCAPE '\'
			OR LOWER(username) LIKE ? ESCAPE '\'
			OR LOWER(discord_user_id) LIKE ? ESCAPE '\'
		ORDER BY CASE
			WHEN LOWER(discord_user_id) = ? OR LOWER(username) = ? OR LOWER(global_name) = ? OR LOWER(guild_nick) = ? THEN 0
			ELSE 1
		END ASC,
			MAX(last_seen_at, verified_at, updated_at) DESC,
			discord_user_id ASC
		LIMIT ?`,
		pattern, pattern, pattern, pattern,
		lowerKW, lowerKW, lowerKW, lowerKW,
		limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []DiscordUser{}
	for rows.Next() {
		u, scanErr := scanDiscordUserRow(rows.Scan)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// ListProjectsByDiscordUserIDs 批量查询指定 Discord 用户关联的全部项目 ID（合并使用记录表与项目昵称绑定表并去重）。
func (s *UsageStore) ListProjectsByDiscordUserIDs(ctx context.Context, userIDs []string) (map[string][]string, error) {
	out := make(map[string][]string)
	unique := cleanStringList(userIDs)
	if len(unique) == 0 {
		return out, nil
	}
	seenByUser := make(map[string]map[string]struct{}, len(unique))
	addPair := func(uid, pid string) {
		uid = strings.TrimSpace(uid)
		pid = strings.TrimSpace(pid)
		if uid == "" || pid == "" || strings.EqualFold(pid, "anonymous") {
			return
		}
		seen := seenByUser[uid]
		if seen == nil {
			seen = make(map[string]struct{})
			seenByUser[uid] = seen
		}
		if _, dup := seen[pid]; dup {
			return
		}
		seen[pid] = struct{}{}
		out[uid] = append(out[uid], pid)
	}

	const chunkSize = 400
	for start := 0; start < len(unique); start += chunkSize {
		end := min(start+chunkSize, len(unique))
		batch := unique[start:end]
		ph := make([]string, len(batch))
		args := make([]any, len(batch))
		for i, uid := range batch {
			ph[i] = "?"
			args[i] = uid
		}
		inClause := strings.Join(ph, ",")

		rows, err := s.readDB().QueryContext(ctx, `
			SELECT discord_user_id, project_id
			FROM discord_user_projects
			WHERE discord_user_id IN (`+inClause+`)
			ORDER BY request_count DESC, last_seen_at DESC, project_id ASC`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var uid, pid string
			if err := rows.Scan(&uid, &pid); err != nil {
				_ = rows.Close()
				return nil, err
			}
			addPair(uid, pid)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()

		nickRows, err := s.readDB().QueryContext(ctx, `
			SELECT discord_user_id, project_id
			FROM project_nicknames
			WHERE discord_user_id IN (`+inClause+`) AND project_id <> ''
			ORDER BY project_id ASC`, args...)
		if err != nil {
			return nil, err
		}
		for nickRows.Next() {
			var uid, pid string
			if err := nickRows.Scan(&uid, &pid); err != nil {
				_ = nickRows.Close()
				return nil, err
			}
			addPair(uid, pid)
		}
		if err := nickRows.Err(); err != nil {
			_ = nickRows.Close()
			return nil, err
		}
		_ = nickRows.Close()
	}
	return out, nil
}

// ListDiscordUsersByProjectIDs 批量反查指定项目 ID 关联的全部 Discord 用户 ID（合并使用记录表与项目昵称绑定表并去重）。
func (s *UsageStore) ListDiscordUsersByProjectIDs(ctx context.Context, projectIDs []string) (map[string][]string, error) {
	out := make(map[string][]string)
	unique := cleanIdentityFilterList(projectIDs, true)
	if len(unique) == 0 {
		return out, nil
	}
	seenByProj := make(map[string]map[string]struct{}, len(unique))
	addPair := func(pid, uid string) {
		pid = strings.TrimSpace(pid)
		uid = strings.TrimSpace(uid)
		if pid == "" || uid == "" {
			return
		}
		seen := seenByProj[pid]
		if seen == nil {
			seen = make(map[string]struct{})
			seenByProj[pid] = seen
		}
		if _, dup := seen[uid]; dup {
			return
		}
		seen[uid] = struct{}{}
		out[pid] = append(out[pid], uid)
	}

	const chunkSize = 400
	for start := 0; start < len(unique); start += chunkSize {
		end := min(start+chunkSize, len(unique))
		batch := unique[start:end]
		ph := make([]string, len(batch))
		args := make([]any, len(batch))
		for i, pid := range batch {
			ph[i] = "?"
			args[i] = pid
		}
		inClause := strings.Join(ph, ",")

		rows, err := s.readDB().QueryContext(ctx, `
			SELECT project_id, discord_user_id
			FROM discord_user_projects
			WHERE project_id IN (`+inClause+`) AND discord_user_id <> ''
			ORDER BY request_count DESC, last_seen_at DESC, discord_user_id ASC`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var pid, uid string
			if err := rows.Scan(&pid, &uid); err != nil {
				_ = rows.Close()
				return nil, err
			}
			addPair(pid, uid)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()

		nickRows, err := s.readDB().QueryContext(ctx, `
			SELECT project_id, discord_user_id
			FROM project_nicknames
			WHERE project_id IN (`+inClause+`) AND discord_user_id <> ''
			ORDER BY discord_user_id ASC`, args...)
		if err != nil {
			return nil, err
		}
		for nickRows.Next() {
			var pid, uid string
			if err := nickRows.Scan(&pid, &uid); err != nil {
				_ = nickRows.Close()
				return nil, err
			}
			addPair(pid, uid)
		}
		if err := nickRows.Err(); err != nil {
			_ = nickRows.Close()
			return nil, err
		}
		_ = nickRows.Close()
	}
	return out, nil
}

// DiscordAuthEventFilter 定义 Discord 认证审计事件的按用户、IP/CIDR 与时间窗查询条件。
type DiscordAuthEventFilter struct {
	DiscordUserIDs []string
	ClientIP       string
	ClientCIDR     string
	FromTS         int64
	ToTS           int64
	Limit          int
}

// ListDiscordAuthEventsFiltered 支持按用户 ID 列表、单 IP 或 CIDR 网段及时间窗查询近期 Discord 认证审计事件及匹配总数。
func (s *UsageStore) ListDiscordAuthEventsFiltered(ctx context.Context, f DiscordAuthEventFilter) ([]DiscordAuthEvent, int, error) {
	if f.FromTS > 0 && f.ToTS > 0 && f.ToTS < f.FromTS {
		return []DiscordAuthEvent{}, 0, nil
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > DiscordAuthEventsMaxRows {
		limit = DiscordAuthEventsMaxRows
	}

	var conds []string
	var args []any

	cleanUsers := cleanStringList(f.DiscordUserIDs)
	if len(cleanUsers) > 0 {
		if len(cleanUsers) > 500 {
			cleanUsers = cleanUsers[:500]
		}
		ph := make([]string, len(cleanUsers))
		for i, uid := range cleanUsers {
			ph[i] = "?"
			args = append(args, uid)
		}
		conds = append(conds, "discord_user_id IN ("+strings.Join(ph, ",")+")")
	}
	if f.FromTS > 0 {
		conds = append(conds, "ts >= ?")
		args = append(args, f.FromTS)
	}
	if f.ToTS > 0 {
		conds = append(conds, "ts <= ?")
		args = append(args, f.ToTS)
	}

	if rawCIDR := strings.TrimSpace(f.ClientCIDR); rawCIDR != "" {
		prefix, err := parseCIDRPrefix(rawCIDR)
		if err != nil {
			return nil, 0, err
		}
		if rawIP := strings.TrimSpace(f.ClientIP); rawIP != "" {
			ipCond, ipArgs := buildClientIPExactSQLCond("ip", rawIP)
			conds = append(conds, ipCond)
			args = append(args, ipArgs...)
		}
		conds = append(conds, "ip <> ''")
		whereSQL := " WHERE " + strings.Join(conds, " AND ")
		rows, err := s.readDB().QueryContext(ctx, `
			SELECT id, ts, discord_user_id, username, event_type, success, reason_code, detail, ip
			FROM discord_auth_events`+whereSQL+`
			ORDER BY ts DESC, id DESC`, args...)
		if err != nil {
			return nil, 0, err
		}
		defer func() { _ = rows.Close() }()

		out := make([]DiscordAuthEvent, 0, min(limit, 64))
		total := 0
		for rows.Next() {
			var ev DiscordAuthEvent
			var successInt int
			if err := rows.Scan(
				&ev.ID, &ev.TS, &ev.DiscordUserID, &ev.Username, &ev.EventType,
				&successInt, &ev.ReasonCode, &ev.Detail, &ev.IP,
			); err != nil {
				return nil, 0, err
			}
			ev.Success = successInt != 0
			addr, ok := ParseClientIP(ev.IP)
			if !ok || !prefix.Contains(addr) {
				continue
			}
			if len(out) < limit {
				out = append(out, ev)
			}
			total++
		}
		if err := rows.Err(); err != nil {
			return nil, 0, err
		}
		return out, total, nil
	}

	if rawIP := strings.TrimSpace(f.ClientIP); rawIP != "" {
		ipCond, ipArgs := buildClientIPExactSQLCond("ip", rawIP)
		conds = append(conds, ipCond)
		args = append(args, ipArgs...)
	}

	whereSQL := ""
	if len(conds) > 0 {
		whereSQL = " WHERE " + strings.Join(conds, " AND ")
	}
	var total int
	if err := s.readDB().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM discord_auth_events"+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []DiscordAuthEvent{}, 0, nil
	}

	listArgs := make([]any, 0, len(args)+1)
	listArgs = append(listArgs, args...)
	listArgs = append(listArgs, limit)
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT id, ts, discord_user_id, username, event_type, success, reason_code, detail, ip
		FROM discord_auth_events`+whereSQL+`
		ORDER BY ts DESC, id DESC
		LIMIT ?`, listArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]DiscordAuthEvent, 0, min(limit, total))
	for rows.Next() {
		var ev DiscordAuthEvent
		var successInt int
		if err := rows.Scan(
			&ev.ID, &ev.TS, &ev.DiscordUserID, &ev.Username, &ev.EventType,
			&successInt, &ev.ReasonCode, &ev.Detail, &ev.IP,
		); err != nil {
			return nil, 0, err
		}
		ev.Success = successInt != 0
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}
