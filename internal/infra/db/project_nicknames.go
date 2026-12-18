package db

import "context"

func (s *UsageStore) SetProjectNickname(ctx context.Context, project, nickname string) error {
	if nickname == "" {
		_, err := s.db.ExecContext(ctx, "DELETE FROM project_nicknames WHERE project_id = ?", project)
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO project_nicknames (project_id,nickname) VALUES (?,?)
		ON CONFLICT(project_id) DO UPDATE SET nickname=excluded.nickname`, project, nickname)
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
