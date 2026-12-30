package db

import (
	"context"
	"testing"
)

func TestNormalizeIPBlacklistTarget(t *testing.T) {
	validCases := []struct {
		in       string
		want     string
		wantCIDR bool
	}{
		{"1.2.3.4", "1.2.3.4", false},
		{"  ::ffff:1.2.3.4  ", "1.2.3.4", false},
		{"2001:0db8:0000:0000:0000:0000:0000:0001", "2001:db8::1", false},
		{"[2001:db8::1]", "2001:db8::1", false},
		{"1.2.3.99/24", "1.2.3.0/24", true},
		{"::ffff:198.51.100.77/120", "198.51.100.0/24", true},
		{"2001:db8::abcd/64", "2001:db8::/64", true},
		{"203.0.113.5/32", "203.0.113.5/32", true},
	}
	for _, tc := range validCases {
		got, prefix, isCIDR, err := NormalizeIPBlacklistTarget(tc.in)
		if err != nil {
			t.Fatalf("NormalizeIPBlacklistTarget(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want || isCIDR != tc.wantCIDR || !prefix.IsValid() {
			t.Fatalf("NormalizeIPBlacklistTarget(%q) = (%q, cidr=%v), want (%q, cidr=%v)", tc.in, got, isCIDR, tc.want, tc.wantCIDR)
		}
	}

	rejectCases := []string{
		"",
		"   ",
		"not-an-ip",
		"999.1.2.3",
		"1.2.3.4/33",
		"127.0.0.1",
		"127.10.20.30",
		"::1",
		"::ffff:127.0.0.1",
		"127.0.0.0/8",
		"127.0.0.1/32",
		"126.0.0.0/7",
		"::1/128",
		"::/1",
		"0.0.0.0/0",
		"::/0",
		"::ffff:0:0/96",
		"fe80::1%eth0",
	}
	for _, raw := range rejectCases {
		if got, _, _, err := NormalizeIPBlacklistTarget(raw); err == nil {
			t.Fatalf("NormalizeIPBlacklistTarget(%q) expected error, got %q", raw, got)
		}
	}
}

func TestIPBlacklistCRUDHitsAndExpiry(t *testing.T) {
	s := memStore(t)
	ctx := context.Background()
	const baseNow int64 = 1_750_000_000

	// 1. 新增单 IP（带 ::ffff: 映射形态）与 CIDR（未归零主机位）
	e1, err := s.UpsertIPBlacklist(ctx, "::ffff:203.0.113.9", "测试单 IP", 0, baseNow)
	if err != nil {
		t.Fatalf("UpsertIPBlacklist single: %v", err)
	}
	if e1.Target != "203.0.113.9" || e1.IsCIDR || !e1.Active || e1.ExpiresAt != 0 || e1.Note != "测试单 IP" {
		t.Fatalf("single entry mismatch: %+v", e1)
	}

	e2, err := s.UpsertIPBlacklist(ctx, "198.51.100.88/24", "临时网段", baseNow+3600, baseNow)
	if err != nil {
		t.Fatalf("UpsertIPBlacklist cidr: %v", err)
	}
	if e2.Target != "198.51.100.0/24" || !e2.IsCIDR || !e2.Active || e2.ExpiresAt != baseNow+3600 {
		t.Fatalf("cidr entry mismatch: %+v", e2)
	}

	// 2. 批量累加命中计数并验证更新规则时保留命中计数与 created_at
	if err := s.RecordIPBlacklistHits(ctx, map[string]IPBlacklistHitDelta{
		"203.0.113.9":     {Count: 3, LastHitAt: baseNow + 10},
		"198.51.100.0/24": {Count: 5, LastHitAt: baseNow + 20},
	}); err != nil {
		t.Fatalf("RecordIPBlacklistHits: %v", err)
	}

	updated, err := s.UpsertIPBlacklist(ctx, "203.0.113.9", "更新备注", baseNow+7200, baseNow+30)
	if err != nil {
		t.Fatalf("UpsertIPBlacklist update: %v", err)
	}
	if updated.HitCount != 3 || updated.LastHitAt != baseNow+10 || updated.CreatedAt != baseNow || updated.UpdatedAt != baseNow+30 || updated.Note != "更新备注" {
		t.Fatalf("update did not preserve hits/created_at: %+v", updated)
	}

	// 3. 验证实时 IsIPBlocked 与过期自动放行
	if blocked, err := s.IsIPBlocked(ctx, "198.51.100.42", baseNow+3599); err != nil || !blocked {
		t.Fatalf("before expiry expected blocked, got blocked=%v err=%v", blocked, err)
	}
	if blocked, err := s.IsIPBlocked(ctx, "198.51.100.42", baseNow+3600); err != nil || blocked {
		t.Fatalf("at expiry boundary expected unblocked, got blocked=%v err=%v", blocked, err)
	}
	if blocked, err := s.IsIPBlocked(ctx, "127.0.0.1", baseNow+10); err != nil || blocked {
		t.Fatalf("loopback must never be blocked: blocked=%v err=%v", blocked, err)
	}

	// 4. 列表排序：生效中排在已过期之前
	list, err := s.ListIPBlacklist(ctx, baseNow+4000)
	if err != nil {
		t.Fatalf("ListIPBlacklist: %v", err)
	}
	if len(list) != 2 || list[0].Target != "203.0.113.9" || !list[0].Active || list[1].Target != "198.51.100.0/24" || list[1].Active {
		t.Fatalf("unexpected list order/status: %+v", list)
	}

	// 5. 删除支持未规范化输入形式
	canon, deleted, err := s.DeleteIPBlacklist(ctx, "198.51.100.123/24")
	if err != nil || !deleted || canon != "198.51.100.0/24" {
		t.Fatalf("DeleteIPBlacklist: canon=%q deleted=%v err=%v", canon, deleted, err)
	}
	if _, deletedAgain, err := s.DeleteIPBlacklist(ctx, "198.51.100.0/24"); err != nil || deletedAgain {
		t.Fatalf("second delete expected deleted=false, got deleted=%v err=%v", deletedAgain, err)
	}
}

func TestBatchLookupProjectNicknamesAndDiscordDisplay(t *testing.T) {
	s := memStore(t)
	ctx := context.Background()

	if err := s.SetProjectNickname(ctx, "proj-a", "阿尔法项目"); err != nil {
		t.Fatalf("SetProjectNickname a: %v", err)
	}
	if err := s.SetProjectNickname(ctx, "proj-b", "贝塔项目"); err != nil {
		t.Fatalf("SetProjectNickname b: %v", err)
	}
	nicks, err := s.ProjectNicknamesByIDs(ctx, []string{"proj-a", "proj-a", "anonymous", "", "proj-missing"})
	if err != nil {
		t.Fatalf("ProjectNicknamesByIDs: %v", err)
	}
	if len(nicks) != 1 || nicks["proj-a"] != "阿尔法项目" {
		t.Fatalf("unexpected project nicknames map: %+v", nicks)
	}

	if _, err := s.UpsertDiscordUserLogin(ctx, DiscordUserLoginInput{
		DiscordUserID: "dc-1",
		Username:      "alice_u",
		GlobalName:    "Alice Global",
		GuildNick:     "社区爱丽丝",
	}); err != nil {
		t.Fatalf("UpsertDiscordUserLogin 1: %v", err)
	}
	if _, err := s.UpsertDiscordUserLogin(ctx, DiscordUserLoginInput{
		DiscordUserID: "dc-2",
		Username:      "bob_u",
		GlobalName:    "Bob Global",
	}); err != nil {
		t.Fatalf("UpsertDiscordUserLogin 2: %v", err)
	}

	dcMap, err := s.GetDiscordUsersDisplayByIDs(ctx, []string{"dc-1", "dc-2", "dc-1", "dc-missing", ""})
	if err != nil {
		t.Fatalf("GetDiscordUsersDisplayByIDs: %v", err)
	}
	if len(dcMap) != 2 || dcMap["dc-1"].GuildNick != "社区爱丽丝" || dcMap["dc-1"].Username != "alice_u" || dcMap["dc-2"].GlobalName != "Bob Global" {
		t.Fatalf("unexpected discord display map: %+v", dcMap)
	}
}
