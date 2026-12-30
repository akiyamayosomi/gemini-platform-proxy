package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDiscordAuth_MigrationFromLegacyDBIdempotent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-discord.db")
	raw, err := sqlOpenOld(dbPath)
	if err != nil {
		t.Fatalf("sqlOpenOld: %v", err)
	}
	// 创建旧版 project_nicknames（无 discord_user_id 列）及旧版 discord_users（无 oauth_* 列）并写入存量数据。
	if _, err := raw.Exec(`
		CREATE TABLE project_nicknames (
			project_id TEXT PRIMARY KEY,
			nickname TEXT NOT NULL
		);
		CREATE TABLE discord_users (
			discord_user_id TEXT PRIMARY KEY,
			username TEXT NOT NULL DEFAULT '',
			global_name TEXT NOT NULL DEFAULT '',
			guild_nick TEXT NOT NULL DEFAULT '',
			avatar_hash TEXT NOT NULL DEFAULT '',
			roles_json TEXT NOT NULL DEFAULT '[]',
			status TEXT NOT NULL DEFAULT 'active',
			token_version INTEGER NOT NULL DEFAULT 1,
			verified_at INTEGER NOT NULL DEFAULT 0,
			expires_at INTEGER NOT NULL DEFAULT 0,
			last_seen_at INTEGER NOT NULL DEFAULT 0,
			note TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO project_nicknames (project_id, nickname) VALUES ('proj-legacy', '老昵称');
		INSERT INTO discord_users (discord_user_id, username, status, verified_at) VALUES ('999000000000000001', 'legacy_user', 'active', 1700000000);
		INSERT INTO usage_log (ts, model, success, status_code) VALUES (1700000000, 'gemini-old', 1, 200);
	`); err != nil {
		_ = raw.Close()
		t.Fatalf("seed legacy tables: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	// 第一次 Open 完成迁移，第二次 Open 验证幂等性。
	for attempt := 1; attempt <= 2; attempt++ {
		database, err := Open(dbPath)
		if err != nil {
			t.Fatalf("Open attempt %d failed: %v", attempt, err)
		}
		if attempt == 1 {
			_ = database.Close()
			continue
		}
		defer func() { _ = database.Close() }()

		for _, tbl := range []string{"discord_users", "discord_user_projects", "discord_auth_events"} {
			var cnt int
			if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&cnt); err != nil || cnt != 1 {
				t.Fatalf("expected table %s, count=%d err=%v", tbl, cnt, err)
			}
		}
		for _, idx := range []string{"idx_discord_user_projects_uid", "idx_discord_auth_events_ts", "idx_usage_log_discord_ts", "idx_project_nicknames_discord_uid"} {
			var cnt int
			if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&cnt); err != nil || cnt != 1 {
				t.Fatalf("expected index %s, count=%d err=%v", idx, cnt, err)
			}
		}

		// 验证旧版 discord_users 表已平滑补齐 oauth_* 与 pass_issued_at / deny_reason 列且存量数据完好。
		legacyUser, found, err := NewUsageStore(database).GetDiscordUser(context.Background(), "999000000000000001")
		if err != nil || !found || legacyUser.Username != "legacy_user" || legacyUser.PassIssuedAt != 1700000000 || legacyUser.HasOAuthToken {
			t.Fatalf("legacy discord_users migration mismatch: %+v found=%v err=%v", legacyUser, found, err)
		}

		store := NewUsageStore(database)
		ctx := context.Background()

		// 存量项目昵称完好，旧接口与新接口均可正常操作。
		names, err := store.ProjectNicknames(ctx)
		if err != nil || names["proj-legacy"] != "老昵称" {
			t.Fatalf("legacy nickname lost: %+v err=%v", names, err)
		}
		if err := store.SetProjectNicknameWithDiscord(ctx, "proj-legacy", "新昵称", "111111111111111111"); err != nil {
			t.Fatalf("SetProjectNicknameWithDiscord: %v", err)
		}
		// 传空 discordUserID 更新昵称时应保留原有 discord_user_id。
		if err := store.SetProjectNicknameWithDiscord(ctx, "proj-legacy", "再改昵称", ""); err != nil {
			t.Fatalf("SetProjectNicknameWithDiscord empty uid: %v", err)
		}
		// 旧 SetProjectNickname 同样保留原有 discord_user_id。
		if err := store.SetProjectNickname(ctx, "proj-legacy", "旧接口更新"); err != nil {
			t.Fatalf("SetProjectNickname: %v", err)
		}
		var savedNick, savedUID string
		if err := database.QueryRow("SELECT nickname, discord_user_id FROM project_nicknames WHERE project_id = ?", "proj-legacy").Scan(&savedNick, &savedUID); err != nil {
			t.Fatalf("query project_nicknames: %v", err)
		}
		if savedNick != "旧接口更新" || savedUID != "111111111111111111" {
			t.Fatalf("unexpected project_nicknames row: nick=%q uid=%q", savedNick, savedUID)
		}
		// 传空 nickname 删除。
		if err := store.SetProjectNicknameWithDiscord(ctx, "proj-legacy", "", "111111111111111111"); err != nil {
			t.Fatalf("delete nickname: %v", err)
		}
		names, _ = store.ProjectNicknames(ctx)
		if _, exists := names["proj-legacy"]; exists {
			t.Fatalf("expected proj-legacy deleted, got %+v", names)
		}

		// usage_log.discord_user_id 读写正常（含 Insert 与 InsertBatch）。
		if err := store.Insert(UsageRecord{
			TS: 1700000100, ReqID: "dc-1", Model: "gemini-4", Success: true, DiscordUserID: "222222222222222222",
		}); err != nil {
			t.Fatalf("Insert with DiscordUserID: %v", err)
		}
		if err := store.InsertBatch([]UsageRecord{{
			TS: 1700000200, ReqID: "dc-2", Model: "gemini-4", Success: true, DiscordUserID: "333333333333333333",
		}}); err != nil {
			t.Fatalf("InsertBatch with DiscordUserID: %v", err)
		}
		hist, err := store.History(1, 10)
		if err != nil || len(hist.Items) != 3 {
			t.Fatalf("History mismatch: %+v err=%v", hist, err)
		}
		if hist.Items[0].DiscordUserID != "333333333333333333" || hist.Items[1].DiscordUserID != "222222222222222222" || hist.Items[2].DiscordUserID != "" {
			t.Fatalf("unexpected DiscordUserIDs in History: %+v", hist.Items)
		}
	}
}

func TestDiscordAuth_UserLifecycleBanRevokeAndReadWriteSplit(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "discord-rw.db")
	writer, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = writer.Close() }()
	reader, err := OpenReader(dbPath)
	if err != nil {
		t.Fatalf("OpenReader: %v", err)
	}
	defer func() { _ = reader.Close() }()

	store := NewUsageStoreWithReader(writer, reader)
	ctx := context.Background()
	const uid = "123456789012345678"

	// 1. 查询不存在用户
	if _, ok, err := store.GetDiscordUser(ctx, uid); err != nil || ok {
		t.Fatalf("expected missing user, ok=%v err=%v", ok, err)
	}

	// 2. 首次登录创建
	u1, err := store.UpsertDiscordUserLogin(ctx, DiscordUserLoginInput{
		DiscordUserID: uid,
		Username:      "alice",
		GlobalName:    "Alice",
		GuildNick:     "社区爱丽丝",
		AvatarHash:    "av1",
		Roles:         []string{"r1", "r2", "r1", " "},
		VerifiedAt:    1700000000,
		ExpiresAt:     1702592000,
	})
	if err != nil {
		t.Fatalf("UpsertDiscordUserLogin: %v", err)
	}
	if u1.Status != DiscordUserStatusActive || u1.TokenVersion != 1 || !slices.Equal(u1.Roles, []string{"r1", "r2"}) {
		t.Fatalf("unexpected created user: %+v", u1)
	}

	// 读写分离验证：reader 可立即读到刚写入的用户。
	got, ok, err := store.GetDiscordUser(ctx, uid)
	if err != nil || !ok || got.GuildNick != "社区爱丽丝" || got.TokenVersion != 1 {
		t.Fatalf("GetDiscordUser via reader mismatch: %+v ok=%v err=%v", got, ok, err)
	}

	// 3. 备注与活跃/项目记录
	if err := store.SetDiscordUserNote(ctx, uid, "核心测试员"); err != nil {
		t.Fatalf("SetDiscordUserNote: %v", err)
	}
	if err := store.TouchDiscordUserActivity(ctx, uid, []string{"proj-a", "proj-b", "proj-a"}, 1700000500); err != nil {
		t.Fatalf("TouchDiscordUserActivity 1: %v", err)
	}
	// 更旧时间戳不应倒退 last_seen_at，但 request_count 应递增
	if err := store.TouchDiscordUserActivity(ctx, uid, []string{"proj-a"}, 1700000400); err != nil {
		t.Fatalf("TouchDiscordUserActivity 2: %v", err)
	}
	cnt, err := store.CountDiscordUserProjects(ctx, uid)
	if err != nil || cnt != 2 {
		t.Fatalf("CountDiscordUserProjects=%d err=%v, want 2", cnt, err)
	}
	projs, err := store.ListDiscordUserProjects(ctx, uid)
	if err != nil || len(projs) != 2 || projs[0].ProjectID != "proj-a" || projs[0].RequestCount != 2 || projs[0].LastSeenAt != 1700000500 {
		t.Fatalf("ListDiscordUserProjects mismatch: %+v err=%v", projs, err)
	}

	// 4. 自助轮换（setRevoked=false）-> token_version=2，保持 active
	v2, err := store.RotateDiscordUserTokenVersion(ctx, uid, false)
	if err != nil || v2 != 2 {
		t.Fatalf("self rotate: v=%d err=%v, want 2", v2, err)
	}
	got, _, _ = store.GetDiscordUser(ctx, uid)
	if got.Status != DiscordUserStatusActive || got.TokenVersion != 2 || got.LastSeenAt != 1700000500 {
		t.Fatalf("after self rotate: %+v", got)
	}

	// 5. 后台踢出重验（setRevoked=true）-> status='revoked', token_version=3
	v3, err := store.RotateDiscordUserTokenVersion(ctx, uid, true)
	if err != nil || v3 != 3 {
		t.Fatalf("admin revoke: v=%d err=%v, want 3", v3, err)
	}
	got, _, _ = store.GetDiscordUser(ctx, uid)
	if got.Status != DiscordUserStatusRevoked || got.TokenVersion != 3 {
		t.Fatalf("after admin revoke: %+v", got)
	}

	// 6. revoked 用户重新登录 -> 恢复 active，保留 token_version=3、note 与 last_seen_at
	uRelogin, err := store.UpsertDiscordUserLogin(ctx, DiscordUserLoginInput{
		DiscordUserID: uid,
		Username:      "alice_new",
		GlobalName:    "Alice2",
		GuildNick:     "新群昵称",
		AvatarHash:    "av2",
		Roles:         []string{"r3"},
		VerifiedAt:    1700001000,
		ExpiresAt:     1703000000,
	})
	if err != nil {
		t.Fatalf("relogin after revoke failed: %v", err)
	}
	if uRelogin.Status != DiscordUserStatusActive || uRelogin.TokenVersion != 3 || uRelogin.Note != "核心测试员" || uRelogin.LastSeenAt != 1700000500 {
		t.Fatalf("relogin state mismatch: %+v", uRelogin)
	}

	// 7. 拉黑 -> status='banned', token_version=4, 更新备注
	banReason := "滥用共享接口"
	if err := store.SetDiscordUserBanned(ctx, uid, true, &banReason); err != nil {
		t.Fatalf("SetDiscordUserBanned(true): %v", err)
	}
	got, _, _ = store.GetDiscordUser(ctx, uid)
	if got.Status != DiscordUserStatusBanned || got.TokenVersion != 4 || got.Note != "滥用共享接口" {
		t.Fatalf("after ban: %+v", got)
	}

	// 8. banned 状态下尝试重新登录 -> 必须返回 ErrDiscordUserBanned 且绝不覆盖 banned 状态！
	uBlocked, err := store.UpsertDiscordUserLogin(ctx, DiscordUserLoginInput{
		DiscordUserID: uid,
		Username:      "hacker_override",
		VerifiedAt:    1700002000,
	})
	if !errors.Is(err, ErrDiscordUserBanned) {
		t.Fatalf("expected ErrDiscordUserBanned, got err=%v user=%+v", err, uBlocked)
	}
	got, _, _ = store.GetDiscordUser(ctx, uid)
	if got.Status != DiscordUserStatusBanned || got.Username != "alice_new" || got.TokenVersion != 4 {
		t.Fatalf("banned user was mutated by login attempt: %+v", got)
	}
	// banned 状态下自助轮换被拒绝；后台踢出不降级 banned 状态
	if _, err := store.RotateDiscordUserTokenVersion(ctx, uid, false); !errors.Is(err, ErrDiscordUserBanned) {
		t.Fatalf("expected ErrDiscordUserBanned on self rotate, got %v", err)
	}
	if v5, err := store.RotateDiscordUserTokenVersion(ctx, uid, true); err != nil || v5 != 5 {
		t.Fatalf("admin rotate on banned user: v=%d err=%v", v5, err)
	}
	got, _, _ = store.GetDiscordUser(ctx, uid)
	if got.Status != DiscordUserStatusBanned {
		t.Fatalf("admin rotate must not downgrade banned status: %+v", got)
	}

	// 9. 解封（note=nil 保留原备注）-> status='revoked' 强制重验，保留 token_version=5
	if err := store.SetDiscordUserBanned(ctx, uid, false, nil); err != nil {
		t.Fatalf("SetDiscordUserBanned(false): %v", err)
	}
	got, _, _ = store.GetDiscordUser(ctx, uid)
	if got.Status != DiscordUserStatusRevoked || got.TokenVersion != 5 || got.Note != "滥用共享接口" {
		t.Fatalf("after unban: %+v", got)
	}

	// 10. 重置关联项目
	if err := store.ResetDiscordUserProjects(ctx, uid); err != nil {
		t.Fatalf("ResetDiscordUserProjects: %v", err)
	}
	if cnt, err := store.CountDiscordUserProjects(ctx, uid); err != nil || cnt != 0 {
		t.Fatalf("expected 0 projects after reset, got %d err=%v", cnt, err)
	}

	// 11. 不存在的用户操作返回 ErrDiscordUserNotFound
	if _, err := store.RotateDiscordUserTokenVersion(ctx, "missing", true); !errors.Is(err, ErrDiscordUserNotFound) {
		t.Fatalf("rotate missing: %v", err)
	}
	if err := store.SetDiscordUserBanned(ctx, "missing", true, nil); !errors.Is(err, ErrDiscordUserNotFound) {
		t.Fatalf("ban missing: %v", err)
	}
	if err := store.SetDiscordUserNote(ctx, "missing", "x"); !errors.Is(err, ErrDiscordUserNotFound) {
		t.Fatalf("note missing: %v", err)
	}
}

func TestDiscordAuth_ListUsersPageSearchFilterAndAggregation(t *testing.T) {
	store := memStore(t)
	ctx := context.Background()
	const now int64 = 1_750_000_000

	// 构造 5 个用户：
	// u-active: active 且未过期（expires_at=0 永久）
	// u-expired: status=active 但 expires_at <= now -> effective_status=expired
	// u-revoked: status=revoked 且 expires_at <= now -> 仍归类 revoked（非 expired）
	// u-banned:  status=banned 且 expires_at <= now  -> 仍归类 banned（非 expired）
	// u-special: active，note 含 100%_test 验证 LIKE 转义
	seedUsers := []DiscordUserLoginInput{
		{DiscordUserID: "100000000000000001", Username: "alice", GlobalName: "AliceG", GuildNick: "星辰爱丽丝", VerifiedAt: now - 300, ExpiresAt: 0},
		{DiscordUserID: "100000000000000002", Username: "bob", GlobalName: "BobG", GuildNick: "过期小鲍", VerifiedAt: now - 500, ExpiresAt: now - 10},
		{DiscordUserID: "100000000000000003", Username: "carol", GlobalName: "CarolG", GuildNick: "被踢卡罗", VerifiedAt: now - 400, ExpiresAt: now - 20},
		{DiscordUserID: "100000000000000004", Username: "dave", GlobalName: "DaveG", GuildNick: "拉黑戴夫", VerifiedAt: now - 200, ExpiresAt: now - 30},
		{DiscordUserID: "100000000000000005", Username: "eve", GlobalName: "EveG", GuildNick: "伊芙", VerifiedAt: now - 100, ExpiresAt: now + 3600},
	}
	for _, in := range seedUsers {
		if _, err := store.UpsertDiscordUserLogin(ctx, in); err != nil {
			t.Fatalf("seed %s: %v", in.Username, err)
		}
	}
	if _, err := store.RotateDiscordUserTokenVersion(ctx, "100000000000000003", true); err != nil {
		t.Fatal(err)
	}
	banNote := "违规账号"
	if err := store.SetDiscordUserBanned(ctx, "100000000000000004", true, &banNote); err != nil {
		t.Fatal(err)
	}
	if err := store.SetDiscordUserNote(ctx, "100000000000000005", "VIP_100%_vip"); err != nil {
		t.Fatal(err)
	}

	// 关联项目：alice 有 2 个项目
	if err := store.TouchDiscordUserActivity(ctx, "100000000000000001", []string{"alpha-proj-99", "beta-proj-01"}, now-50); err != nil {
		t.Fatal(err)
	}
	if err := store.TouchDiscordUserActivity(ctx, "100000000000000001", []string{"alpha-proj-99"}, now-40); err != nil {
		t.Fatal(err)
	}

	// 写入 usage_log：alice 在 24h 内有 2 条，24h 外有 1 条
	usd1, cny1 := 0.50, 3.60
	usd2, cny2 := 1.25, 9.00
	usdOld, cnyOld := 2.00, 14.40
	if err := store.InsertBatch([]UsageRecord{
		{TS: now - 1000, Model: "m", Success: true, DiscordUserID: "100000000000000001", UsageAccounting: UsageAccounting{CostUSD: &usd1, CostCNY: &cny1}},
		{TS: now - 2000, Model: "m", Success: true, DiscordUserID: "100000000000000001", UsageAccounting: UsageAccounting{CostUSD: &usd2, CostCNY: &cny2}},
		{TS: now - 90000, Model: "m", Success: true, DiscordUserID: "100000000000000001", UsageAccounting: UsageAccounting{CostUSD: &usdOld, CostCNY: &cnyOld}},
		{TS: now - 500, Model: "m", Success: true, DiscordUserID: "100000000000000002"},
	}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	// 1. 全量分页检查与全局汇总
	page1, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{Page: 1, Limit: 2, Now: now})
	if err != nil {
		t.Fatalf("ListDiscordUsersPage: %v", err)
	}
	if page1.Summary != (DiscordUsersSummary{Total: 5, Active: 2, Revoked: 1, Banned: 1, Expired: 1, NoProjects: 4}) {
		t.Fatalf("unexpected summary: %+v", page1.Summary)
	}
	// 补验 denied 用户入库、筛选与 active 降级作废逻辑
	deniedNew, err := store.UpsertDiscordUserDenied(ctx, DiscordUserDeniedInput{
		DiscordUserID: "100000000000000099",
		Username:      "outsider",
		DenyReason:    "not_in_guild",
		At:            now,
	})
	if err != nil || deniedNew.Status != DiscordUserStatusDenied || deniedNew.DenyReason != "not_in_guild" || deniedNew.PassIssuedAt != 0 {
		t.Fatalf("UpsertDiscordUserDenied new user failed: %+v err=%v", deniedNew, err)
	}
	pgDenied, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{Status: DiscordUserStatusDenied, Now: now})
	if err != nil || pgDenied.Total != 1 || pgDenied.Summary.Denied != 1 || pgDenied.Items[0].DiscordUserID != "100000000000000099" {
		t.Fatalf("filter denied failed: %+v err=%v", pgDenied, err)
	}
	// 清理测试临时用户以保持后续断言计数不变
	if _, err := store.db.ExecContext(ctx, "DELETE FROM discord_users WHERE discord_user_id = ?", "100000000000000099"); err != nil {
		t.Fatal(err)
	}
	if page1.Total != 5 || len(page1.Items) != 2 {
		t.Fatalf("unexpected page1 total/len: total=%d len=%d", page1.Total, len(page1.Items))
	}
	// 超页返回空非 nil 切片
	pageEmpty, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{Page: 99, Limit: 2, Now: now})
	if err != nil || pageEmpty.Items == nil || len(pageEmpty.Items) != 0 || pageEmpty.Total != 5 {
		t.Fatalf("unexpected out-of-range page: %+v err=%v", pageEmpty, err)
	}

	// 2. 状态筛选校验
	for _, tc := range []struct {
		status    string
		wantTotal int
		wantID    string
	}{
		{DiscordUserStatusActive, 2, "100000000000000001"},
		{DiscordUserStatusExpired, 1, "100000000000000002"},
		{DiscordUserStatusRevoked, 1, "100000000000000003"},
		{DiscordUserStatusBanned, 1, "100000000000000004"},
		{DiscordUserStatusNoProjects, 4, ""},
	} {
		pg, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{Status: tc.status, Now: now})
		if err != nil {
			t.Fatalf("filter %s: %v", tc.status, err)
		}
		if pg.Total != tc.wantTotal || len(pg.Items) != tc.wantTotal {
			t.Fatalf("filter %s: got total=%d len=%d want %d", tc.status, pg.Total, len(pg.Items), tc.wantTotal)
		}
		if tc.status != DiscordUserStatusNoProjects && pg.Items[0].EffectiveStatus != tc.status {
			t.Fatalf("filter %s: item EffectiveStatus=%q", tc.status, pg.Items[0].EffectiveStatus)
		}
		if tc.wantTotal == 1 && tc.wantID != "" && pg.Items[0].DiscordUserID != tc.wantID {
			t.Fatalf("filter %s: got id=%q want %q", tc.status, pg.Items[0].DiscordUserID, tc.wantID)
		}
		// 无论如何筛选，Summary 始终为全局统计
		if pg.Summary.Total != 5 {
			t.Fatalf("filter %s mutated global summary: %+v", tc.status, pg.Summary)
		}
	}

	// 2b. 排序维度与并发排序校验（project_count / requests_24h / cost_24h / total_requests / total_cost / expires_at / active_concurrent）
	pgProjDesc, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{SortBy: "project_count", SortDir: "desc", Now: now})
	if err != nil || len(pgProjDesc.Items) != 5 || pgProjDesc.Items[0].DiscordUserID != "100000000000000001" {
		t.Fatalf("sort project_count desc failed: %+v err=%v", pgProjDesc.Items, err)
	}
	pgReq24Desc, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{SortBy: "requests_24h", SortDir: "desc", Now: now})
	if err != nil || pgReq24Desc.Items[0].DiscordUserID != "100000000000000001" || pgReq24Desc.Items[1].DiscordUserID != "100000000000000002" {
		t.Fatalf("sort requests_24h desc failed: %+v err=%v", pgReq24Desc.Items, err)
	}
	pgCostDesc, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{SortBy: "total_cost", SortDir: "desc", Now: now})
	if err != nil || pgCostDesc.Items[0].DiscordUserID != "100000000000000001" {
		t.Fatalf("sort total_cost desc failed: %+v err=%v", pgCostDesc.Items, err)
	}
	pgExpAsc, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{SortBy: "expires_at", SortDir: "asc", Now: now})
	if err != nil || pgExpAsc.Items[0].DiscordUserID != "100000000000000002" {
		t.Fatalf("sort expires_at asc should put earliest expiring active/expired first: got %s err=%v", pgExpAsc.Items[0].DiscordUserID, err)
	}
	pgConcDesc, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{
		SortBy:           "active_concurrent",
		SortDir:          "desc",
		ActiveConcurrent: map[string]int{"100000000000000005": 4, "100000000000000001": 1},
		Now:              now,
	})
	if err != nil || pgConcDesc.Items[0].DiscordUserID != "100000000000000005" || pgConcDesc.Items[1].DiscordUserID != "100000000000000001" {
		t.Fatalf("sort active_concurrent desc failed: got %s, %s err=%v", pgConcDesc.Items[0].DiscordUserID, pgConcDesc.Items[1].DiscordUserID, err)
	}

	// 2c. 方案 A 批量重算有效期（verified_at + N天；置 0 永久；revoked/banned 不受影响）
	recalcShort, err := store.RecalculateDiscordActiveUsersExpiry(ctx, 1, now+2*86400)
	if err != nil {
		t.Fatalf("RecalculateDiscordActiveUsersExpiry(1d): %v", err)
	}
	if recalcShort.Updated != 3 || recalcShort.ActiveCount != 0 || recalcShort.ExpiredCount != 3 {
		t.Fatalf("short ttl should expire all 3 active-status users: %+v", recalcShort)
	}
	recalcLong, err := store.RecalculateDiscordActiveUsersExpiry(ctx, 30, now+2*86400)
	if err != nil || recalcLong.ActiveCount != 3 || recalcLong.ExpiredCount != 0 {
		t.Fatalf("extending ttl should restore all 3 active-status users: %+v err=%v", recalcLong, err)
	}
	recalcPerm, err := store.RecalculateDiscordActiveUsersExpiry(ctx, 0, now+2*86400)
	if err != nil || recalcPerm.ActiveCount != 3 || recalcPerm.ExpiredCount != 0 {
		t.Fatalf("ttl=0 should make active users permanent: %+v err=%v", recalcPerm, err)
	}
	uRevAfter, _, _ := store.GetDiscordUser(ctx, "100000000000000003")
	uBanAfter, _, _ := store.GetDiscordUser(ctx, "100000000000000004")
	if uRevAfter.Status != DiscordUserStatusRevoked || uBanAfter.Status != DiscordUserStatusBanned {
		t.Fatalf("recalc must not touch revoked/banned status: rev=%s ban=%s", uRevAfter.Status, uBanAfter.Status)
	}
	// 恢复 u1/u2/u5 原到期状态以免干扰下方现有断言
	if _, err := store.db.ExecContext(ctx, "UPDATE discord_users SET expires_at = ? WHERE discord_user_id = ?", now+3600, "100000000000000001"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE discord_users SET expires_at = ? WHERE discord_user_id = ?", now-10, "100000000000000002"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE discord_users SET expires_at = 0 WHERE discord_user_id = ?", "100000000000000005"); err != nil {
		t.Fatal(err)
	}

	// 3. 关联 project_id 搜索与 24h / 累计用量聚合精确验证
	byProj, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{Search: "alpha-proj-99", Now: now})
	if err != nil || byProj.Total != 1 || len(byProj.Items) != 1 {
		t.Fatalf("search by project_id failed: %+v err=%v", byProj, err)
	}
	alice := byProj.Items[0]
	if alice.DiscordUserID != "100000000000000001" || alice.ProjectCount != 2 || len(alice.Projects) != 2 {
		t.Fatalf("alice projects mismatch: %+v", alice)
	}
	if alice.Requests24h != 2 || alice.TotalRequests != 3 {
		t.Fatalf("alice request counts mismatch: 24h=%d total=%d", alice.Requests24h, alice.TotalRequests)
	}
	if alice.CostUSD24h == nil || *alice.CostUSD24h != 1.75 || alice.CostCNY24h == nil || *alice.CostCNY24h != 12.6 {
		t.Fatalf("alice 24h cost mismatch: usd=%v cny=%v", alice.CostUSD24h, alice.CostCNY24h)
	}
	if alice.TotalCostUSD == nil || *alice.TotalCostUSD != 3.75 || alice.TotalCostCNY == nil || *alice.TotalCostCNY != 27.0 {
		t.Fatalf("alice total cost mismatch: usd=%v cny=%v", alice.TotalCostUSD, alice.TotalCostCNY)
	}

	// 4. 关键字搜索覆盖 guild_nick / note / LIKE 特殊字符转义
	if pg, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{Search: "星辰爱丽丝", Now: now}); err != nil || pg.Total != 1 {
		t.Fatalf("search by guild_nick failed: %+v err=%v", pg, err)
	}
	if pg, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{Search: "100%_vip", Now: now}); err != nil || pg.Total != 1 || pg.Items[0].Username != "eve" {
		t.Fatalf("search with LIKE wildcards failed: %+v err=%v", pg, err)
	}
	// 纯 "%" 搜索不应匹配所有用户，只能匹配字面含 "%" 的 eve
	if pg, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{Search: "%", Now: now}); err != nil || pg.Total != 1 || pg.Items[0].Username != "eve" {
		t.Fatalf("LIKE wildcard escaping failed: got total=%d items=%+v err=%v", pg.Total, pg.Items, err)
	}
}

func TestDiscordAuth_EventsAutoPruneAt500(t *testing.T) {
	store := memStore(t)
	ctx := context.Background()

	// 空列表返回非 nil 空切片
	empty, err := store.ListDiscordAuthEvents(ctx, 20)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty events, got %#v err=%v", empty, err)
	}

	const totalInserted = 515
	for i := 1; i <= totalInserted; i++ {
		if err := store.RecordDiscordAuthEvent(ctx, DiscordAuthEvent{
			TS:            int64(1700000000 + i),
			DiscordUserID: fmt.Sprintf("10000000000000%04d", i),
			Username:      fmt.Sprintf("user-%d", i),
			EventType:     "oauth_login",
			Success:       i%2 == 0,
			ReasonCode:    "ok",
			Detail:        fmt.Sprintf("ev-%d", i),
			IP:            "127.0.0.1",
		}); err != nil {
			t.Fatalf("RecordDiscordAuthEvent %d: %v", i, err)
		}
	}

	// 验证表内恰好只保留最新 500 条（编号 16..515）。
	all, err := store.ListDiscordAuthEvents(ctx, 600)
	if err != nil {
		t.Fatalf("ListDiscordAuthEvents: %v", err)
	}
	if len(all) != DiscordAuthEventsMaxRows {
		t.Fatalf("expected %d retained events, got %d", DiscordAuthEventsMaxRows, len(all))
	}
	if all[0].Detail != "ev-515" || all[0].Success {
		t.Fatalf("newest event mismatch: %+v", all[0])
	}
	if all[len(all)-1].Detail != "ev-16" || !all[len(all)-1].Success {
		t.Fatalf("oldest retained event mismatch: %+v", all[len(all)-1])
	}

	// 默认 limit=50
	top, err := store.ListDiscordAuthEvents(ctx, 0)
	if err != nil || len(top) != 50 {
		t.Fatalf("default limit=50 mismatch: len=%d err=%v", len(top), err)
	}
}

func TestDiscordAuth_NicknamesDualSourceMergeAndSearch(t *testing.T) {
	store := memStore(t)
	ctx := context.Background()
	const now int64 = 1_760_000_000

	for _, in := range []DiscordUserLoginInput{
		{DiscordUserID: "200000000000000001", Username: "alice", VerifiedAt: now - 100},
		{DiscordUserID: "200000000000000002", Username: "bob", VerifiedAt: now - 200},
		{DiscordUserID: "200000000000000003", Username: "carol", VerifiedAt: now - 300},
	} {
		if _, err := store.UpsertDiscordUserLogin(ctx, in); err != nil {
			t.Fatalf("seed %s: %v", in.Username, err)
		}
	}

	// alice：
	// - proj-a1（调用 2 次）绑昵称 "星尘主号"，且 project_nicknames.discord_user_id 为空（纯来源 a）
	// - proj-a2（调用 1 次）绑相同昵称 "星尘主号"（测试去重）
	// - proj-a3（无调用记录）通过 discord_user_id 绑定昵称 "刚绑未调用"（纯来源 b）
	if err := store.TouchDiscordUserActivity(ctx, "200000000000000001", []string{"proj-a1", "proj-a2"}, now-20); err != nil {
		t.Fatal(err)
	}
	if err := store.TouchDiscordUserActivity(ctx, "200000000000000001", []string{"proj-a1"}, now-10); err != nil {
		t.Fatal(err)
	}
	if err := store.SetProjectNickname(ctx, "proj-a1", "星尘主号"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetProjectNicknameWithDiscord(ctx, "proj-a2", "星尘主号", "200000000000000001"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetProjectNicknameWithDiscord(ctx, "proj-a3", "刚绑未调用", "200000000000000001"); err != nil {
		t.Fatal(err)
	}

	// carol：曾经使用 proj-c1 并绑定带 LIKE 特殊字符的昵称，随后清空关联项目计数 -> 来源 (b) 仍保留昵称展示与搜索
	if err := store.TouchDiscordUserActivity(ctx, "200000000000000003", []string{"proj-c1"}, now-30); err != nil {
		t.Fatal(err)
	}
	if err := store.SetProjectNicknameWithDiscord(ctx, "proj-c1", "清空后100%_仍留", "200000000000000003"); err != nil {
		t.Fatal(err)
	}
	if err := store.ResetDiscordUserProjects(ctx, "200000000000000003"); err != nil {
		t.Fatal(err)
	}

	// 1. 列表合并去重 & 非 nil 空切片校验
	page, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{Page: 1, Limit: 20, Now: now})
	if err != nil || len(page.Items) != 3 {
		t.Fatalf("ListDiscordUsersPage failed: len=%d err=%v", len(page.Items), err)
	}
	byUID := make(map[string]DiscordUserListItem, 3)
	for _, it := range page.Items {
		byUID[it.DiscordUserID] = it
	}

	alice := byUID["200000000000000001"]
	if !slices.Equal(alice.Nicknames, []string{"星尘主号", "刚绑未调用"}) {
		t.Fatalf("alice nicknames mismatch: %+v", alice.Nicknames)
	}
	if len(alice.Projects) != 2 || alice.Projects[0].ProjectID != "proj-a1" || alice.Projects[0].Nickname != "星尘主号" || alice.Projects[1].Nickname != "星尘主号" {
		t.Fatalf("alice projects nickname mismatch: %+v", alice.Projects)
	}

	// 单查项目列表同样带出昵称
	aliceProjs, err := store.ListDiscordUserProjects(ctx, "200000000000000001")
	if err != nil || len(aliceProjs) != 2 || aliceProjs[0].Nickname != "星尘主号" {
		t.Fatalf("ListDiscordUserProjects nickname mismatch: %+v err=%v", aliceProjs, err)
	}

	// bob 无任何昵称：Nicknames 必须是非 nil 空切片，序列化出 [] 而非 null
	bob := byUID["200000000000000002"]
	if bob.Nicknames == nil || len(bob.Nicknames) != 0 {
		t.Fatalf("bob nicknames should be non-nil empty slice, got %#v", bob.Nicknames)
	}
	bobJSON, err := json.Marshal(bob)
	if err != nil || !strings.Contains(string(bobJSON), `"nicknames":[]`) {
		t.Fatalf("bob JSON missing empty nicknames array: %s err=%v", string(bobJSON), err)
	}

	// carol 已清空 discord_user_projects，但来源 (b) 依然展示昵称
	carol := byUID["200000000000000003"]
	if carol.ProjectCount != 0 || !slices.Equal(carol.Nicknames, []string{"清空后100%_仍留"}) {
		t.Fatalf("carol nicknames after project reset mismatch: %+v", carol)
	}

	// GetDiscordUserListItem 与列表视图一致
	aliceSingle, found, err := store.GetDiscordUserListItem(ctx, "200000000000000001", now)
	if err != nil || !found || !slices.Equal(aliceSingle.Nicknames, alice.Nicknames) || len(aliceSingle.Projects) != 2 {
		t.Fatalf("GetDiscordUserListItem mismatch: %+v found=%v err=%v", aliceSingle, found, err)
	}

	// 2. 搜索框按昵称搜索（覆盖来源 a、来源 b 与 LIKE 特殊字符转义）
	for _, tc := range []struct {
		kw      string
		wantUID string
	}{
		{"星尘主号", "200000000000000001"},
		{"刚绑未调用", "200000000000000001"},
		{"清空后100%_仍留", "200000000000000003"},
		{"100%_", "200000000000000003"},
	} {
		pg, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{Search: tc.kw, Now: now})
		if err != nil || pg.Total != 1 || len(pg.Items) != 1 || pg.Items[0].DiscordUserID != tc.wantUID {
			t.Fatalf("search by nickname %q failed: total=%d items=%+v err=%v", tc.kw, pg.Total, pg.Items, err)
		}
	}
}

func TestDiscordAuth_OAuthTokensHiddenAndRefreshStateMachine(t *testing.T) {
	store := memStore(t)
	ctx := context.Background()
	const now int64 = 1_760_000_000

	// 1. 写入带密文令牌的用户，验证 JSON 绝不泄露密文字段，且 has_oauth_token 准确
	u, err := store.UpsertDiscordUserLogin(ctx, DiscordUserLoginInput{
		DiscordUserID:        "300000000000000001",
		Username:             "tokuser",
		GlobalName:           "TokUser",
		GuildNick:            "老群昵称",
		Roles:                []string{"r1"},
		VerifiedAt:           now - 500,
		ExpiresAt:            now + 86400,
		OAuthAccessTokenEnc:  "enc_access_secret_blob_123",
		OAuthRefreshTokenEnc: "enc_refresh_secret_blob_456",
		OAuthTokenExpiresAt:  now + 3600,
	})
	if err != nil || !u.HasOAuthToken || u.OAuthAccessTokenEnc != "enc_access_secret_blob_123" {
		t.Fatalf("UpsertDiscordUserLogin with tokens mismatch: %+v err=%v", u, err)
	}
	rawJSON, err := json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	jsonStr := string(rawJSON)
	if strings.Contains(jsonStr, "enc_access_secret_blob_123") || strings.Contains(jsonStr, "enc_refresh_secret_blob_456") || strings.Contains(jsonStr, "oauth_access") {
		t.Fatalf("DiscordUser JSON leaked encrypted token fields: %s", jsonStr)
	}
	if !strings.Contains(jsonStr, `"has_oauth_token":true`) {
		t.Fatalf("DiscordUser JSON missing has_oauth_token=true: %s", jsonStr)
	}

	// 2. 更新与清空密文令牌不破坏 updated_at，且同步更新 HasOAuthToken
	if err := store.UpdateDiscordUserOAuthTokens(ctx, u.DiscordUserID, "enc_access_2", "enc_refresh_2", now+7200); err != nil {
		t.Fatal(err)
	}
	got, found, err := store.GetDiscordUserForRefresh(ctx, u.DiscordUserID)
	if err != nil || !found || got.OAuthRefreshTokenEnc != "enc_refresh_2" || got.OAuthTokenExpiresAt != now+7200 || got.UpdatedAt != now-500 {
		t.Fatalf("UpdateDiscordUserOAuthTokens mismatch: %+v err=%v", got, err)
	}
	if err := store.ClearDiscordUserOAuthTokens(ctx, u.DiscordUserID); err != nil {
		t.Fatal(err)
	}
	gotCleared, _, _ := store.GetDiscordUserForRefresh(ctx, u.DiscordUserID)
	if gotCleared.HasOAuthToken || gotCleared.OAuthAccessTokenEnc != "" || gotCleared.OAuthRefreshTokenEnc != "" || gotCleared.OAuthTokenExpiresAt != 0 {
		t.Fatalf("ClearDiscordUserOAuthTokens failed: %+v", gotCleared)
	}

	// 3. ApplyDiscordUserRefresh 状态机：
	// (a) active 且白名单（即使 !Eligible）-> 仅更新资料与角色，绝不降级
	resAllow, err := store.ApplyDiscordUserRefresh(ctx, DiscordUserRefreshInput{
		DiscordUserID: u.DiscordUserID,
		Username:      "tokuser_new",
		GlobalName:    "TokNew",
		GuildNick:     "新群昵称",
		Roles:         []string{},
		HasGuildInfo:  true,
		Allowlisted:   true,
		Eligible:      false,
		DenyReason:    "not_in_guild",
		At:            now,
	})
	if err != nil || resAllow.Demoted || resAllow.User.Status != DiscordUserStatusActive || resAllow.User.GuildNick != "新群昵称" || resAllow.User.TokenVersion != 1 {
		t.Fatalf("allowlisted refresh should not demote: %+v err=%v", resAllow, err)
	}

	// (b) active 且非白名单且 !Eligible -> 降级为 denied，递增 token_version，清空 pass_issued_at 与 expires_at
	resDemote, err := store.ApplyDiscordUserRefresh(ctx, DiscordUserRefreshInput{
		DiscordUserID: u.DiscordUserID,
		Username:      "tokuser_new",
		GlobalName:    "TokNew",
		GuildNick:     "",
		Roles:         nil,
		HasGuildInfo:  true,
		Allowlisted:   false,
		Eligible:      false,
		DenyReason:    "not_in_guild",
		At:            now + 10,
	})
	if err != nil || !resDemote.Demoted || resDemote.User.Status != DiscordUserStatusDenied || resDemote.User.DenyReason != "not_in_guild" ||
		resDemote.User.TokenVersion != 2 || resDemote.User.PassIssuedAt != 0 || resDemote.User.ExpiresAt != 0 {
		t.Fatalf("demote refresh mismatch: %+v err=%v", resDemote, err)
	}

	// (c) denied 且复查已重新满足资格 -> 仅更新最新资料与角色，保持 denied 状态并标记 RecoveredEligible=true
	resRecover, err := store.ApplyDiscordUserRefresh(ctx, DiscordUserRefreshInput{
		DiscordUserID: u.DiscordUserID,
		Username:      "tokuser_back",
		GlobalName:    "TokBack",
		GuildNick:     "归来昵称",
		Roles:         []string{"r1", "r2"},
		HasGuildInfo:  true,
		Allowlisted:   false,
		Eligible:      true,
		At:            now + 20,
	})
	if err != nil || !resRecover.RecoveredEligible || resRecover.Demoted || resRecover.User.Status != DiscordUserStatusDenied ||
		resRecover.User.GuildNick != "归来昵称" || !slices.Equal(resRecover.User.Roles, []string{"r1", "r2"}) {
		t.Fatalf("recovered eligible refresh mismatch: %+v err=%v", resRecover, err)
	}

	// (d) banned 用户刷新 -> 仅更新基础资料与角色，绝不解封
	if err := store.SetDiscordUserBanned(ctx, u.DiscordUserID, true, nil); err != nil {
		t.Fatal(err)
	}
	resBanned, err := store.ApplyDiscordUserRefresh(ctx, DiscordUserRefreshInput{
		DiscordUserID: u.DiscordUserID,
		Username:      "banned_renamed",
		GlobalName:    "BannedG",
		GuildNick:     "封禁改名",
		Roles:         []string{"r1"},
		HasGuildInfo:  true,
		Allowlisted:   true,
		Eligible:      true,
		At:            now + 30,
	})
	if err != nil || resBanned.Demoted || resBanned.RecoveredEligible || resBanned.User.Status != DiscordUserStatusBanned ||
		resBanned.User.Username != "banned_renamed" || resBanned.User.GuildNick != "封禁改名" {
		t.Fatalf("banned refresh must only update profile and never unban: %+v err=%v", resBanned, err)
	}
}

func TestDiscordAuth_SummaryHasTokenCount(t *testing.T) {
	store := memStore(t)
	ctx := context.Background()
	const now int64 = 1_760_100_000

	// 1. 写入 5 类用户：双令牌、仅 access、仅 refresh、纯空白令牌、无令牌。
	for _, in := range []DiscordUserLoginInput{
		{DiscordUserID: "400000000000000001", Username: "both_tok", VerifiedAt: now, OAuthAccessTokenEnc: "enc_a1", OAuthRefreshTokenEnc: "enc_r1"},
		{DiscordUserID: "400000000000000002", Username: "only_access", VerifiedAt: now, OAuthAccessTokenEnc: "enc_a2"},
		{DiscordUserID: "400000000000000003", Username: "only_refresh", VerifiedAt: now, OAuthRefreshTokenEnc: "enc_r3"},
		{DiscordUserID: "400000000000000004", Username: "blank_tok", VerifiedAt: now, OAuthAccessTokenEnc: "   ", OAuthRefreshTokenEnc: "\t"},
		{DiscordUserID: "400000000000000005", Username: "no_tok", VerifiedAt: now},
	} {
		if _, err := store.UpsertDiscordUserLogin(ctx, in); err != nil {
			t.Fatalf("seed %s: %v", in.Username, err)
		}
	}

	page, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{Page: 1, Limit: 20, Now: now})
	if err != nil {
		t.Fatalf("ListDiscordUsersPage: %v", err)
	}
	if page.Summary.Total != 5 || page.Summary.HasTokenCount != 3 {
		t.Fatalf("unexpected Summary.HasTokenCount: %+v, want total=5 has_token_count=3", page.Summary)
	}

	// 2. 筛选条件不影响全局 summary.has_token_count。
	filtered, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{Search: "no_tok", Page: 1, Limit: 20, Now: now})
	if err != nil || filtered.Total != 1 || filtered.Summary.HasTokenCount != 3 {
		t.Fatalf("filtered query should preserve global has_token_count=3: %+v err=%v", filtered.Summary, err)
	}

	// 3. 清空其中一个用户的令牌后，has_token_count 立即减 1。
	if err := store.ClearDiscordUserOAuthTokens(ctx, "400000000000000002"); err != nil {
		t.Fatalf("ClearDiscordUserOAuthTokens: %v", err)
	}
	pageAfter, err := store.ListDiscordUsersPage(ctx, DiscordUsersQuery{Page: 1, Limit: 20, Now: now})
	if err != nil || pageAfter.Summary.HasTokenCount != 2 {
		t.Fatalf("after clear expected has_token_count=2, got %+v err=%v", pageAfter.Summary, err)
	}
}
