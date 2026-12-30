package db

import (
	"context"
	"strings"
)

func (s *UsageStore) SetProjectNickname(ctx context.Context, project, nickname string) error {
	if nickname == "" {
		_, err := s.db.ExecContext(ctx, "DELETE FROM project_nicknames WHERE project_id = ?", project)
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO project_nicknames (project_id,nickname) VALUES (?,?)
		ON CONFLICT(project_id) DO UPDATE SET nickname=excluded.nickname`, project, nickname)
	return err
}

// SetProjectNicknameWithDiscord 保存或清空项目昵称，同时记录提交该昵称绑定的 Discord 用户 ID。
// 若 discordUserID 非空则同步写入/更新；为空时保留已有的 discord_user_id 不被覆盖。
func (s *UsageStore) SetProjectNicknameWithDiscord(ctx context.Context, project, nickname, discordUserID string) error {
	if nickname == "" {
		_, err := s.db.ExecContext(ctx, "DELETE FROM project_nicknames WHERE project_id = ?", project)
		return err
	}
	uid := strings.TrimSpace(discordUserID)
	_, err := s.db.ExecContext(ctx, `INSERT INTO project_nicknames (project_id,nickname,discord_user_id) VALUES (?,?,?)
		ON CONFLICT(project_id) DO UPDATE SET
			nickname=excluded.nickname,
			discord_user_id=CASE WHEN excluded.discord_user_id<>'' THEN excluded.discord_user_id ELSE project_nicknames.discord_user_id END`,
		project, nickname, uid)
	return err
}

func (s *UsageStore) ProjectNicknames(ctx context.Context) (map[string]string, error) {
	rows, err := s.readDB().QueryContext(ctx, "SELECT project_id,nickname FROM project_nicknames")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := make(map[string]string)
	for rows.Next() {
		var project, nickname string
		if err := rows.Scan(&project, &nickname); err != nil {
			return nil, err
		}
		names[project] = nickname
	}
	return names, rows.Err()
}

// ProjectNicknamesByIDs 按项目 ID 集合单次批量查询项目昵称（去重、跳过空值与 anonymous，避免 N+1）。
func (s *UsageStore) ProjectNicknamesByIDs(ctx context.Context, projectIDs []string) (map[string]string, error) {
	names := make(map[string]string)
	if len(projectIDs) == 0 {
		return names, nil
	}
	unique := make([]string, 0, len(projectIDs))
	seen := make(map[string]struct{}, len(projectIDs))
	for _, raw := range projectIDs {
		id := strings.TrimSpace(raw)
		if id == "" || strings.EqualFold(id, "anonymous") {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return names, nil
	}

	const chunkSize = 400
	for start := 0; start < len(unique); start += chunkSize {
		end := min(start+chunkSize, len(unique))
		batch := unique[start:end]
		placeholders := make([]string, len(batch))
		args := make([]any, len(batch))
		for i, id := range batch {
			placeholders[i] = "?"
			args[i] = id
		}
		rows, err := s.readDB().QueryContext(ctx,
			"SELECT project_id, nickname FROM project_nicknames WHERE project_id IN ("+strings.Join(placeholders, ",")+")",
			args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var project, nickname string
			if err := rows.Scan(&project, &nickname); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if nick := strings.TrimSpace(nickname); nick != "" {
				names[project] = nick
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return names, nil
}

// ProjectNicknameEntry 表示 project_nicknames 表中的单条项目昵称绑定记录。
type ProjectNicknameEntry struct {
	ProjectID     string `json:"project_id"`
	Nickname      string `json:"nickname"`
	DiscordUserID string `json:"discord_user_id"`
}

// SearchProjectNicknames 对 nickname 与 project_id 做大小写不敏感模糊匹配（精确匹配优先）。
func (s *UsageStore) SearchProjectNicknames(ctx context.Context, keyword string, limit int) ([]ProjectNicknameEntry, error) {
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return []ProjectNicknameEntry{}, nil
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
		SELECT project_id, nickname, discord_user_id
		FROM project_nicknames
		WHERE LOWER(nickname) LIKE ? ESCAPE '\' OR LOWER(project_id) LIKE ? ESCAPE '\'
		ORDER BY CASE WHEN LOWER(project_id) = ? OR LOWER(nickname) = ? THEN 0 ELSE 1 END ASC, project_id ASC
		LIMIT ?`,
		pattern, pattern, lowerKW, lowerKW, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []ProjectNicknameEntry{}
	for rows.Next() {
		var e ProjectNicknameEntry
		if err := rows.Scan(&e.ProjectID, &e.Nickname, &e.DiscordUserID); err != nil {
			return nil, err
		}
		e.ProjectID = strings.TrimSpace(e.ProjectID)
		e.Nickname = strings.TrimSpace(e.Nickname)
		e.DiscordUserID = strings.TrimSpace(e.DiscordUserID)
		out = append(out, e)
	}
	return out, rows.Err()
}
