package nodestore

import "database/sql"

// ProbeNodeState 描述批量探测提交时单个节点的启用或禁用状态更新。
type ProbeNodeState struct {
	URI      string
	Disabled bool
}

func UpdateProbeNodeStates(db *sql.DB, states []ProbeNodeState) error {
	if db == nil || len(states) == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare("UPDATE nodes SET disabled=?, disabled_by_health=0 WHERE raw_uri=?")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, state := range states {
		if _, err := stmt.Exec(state.Disabled, state.URI); err != nil {
			return err
		}
	}
	return tx.Commit()
}
