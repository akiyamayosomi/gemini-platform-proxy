package api

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

type nodePoolStat struct {
	Requests   int     `json:"requests"`
	Success    int     `json:"success"`
	Errors     int     `json:"errors"`
	Attempts   int     `json:"attempts"`
	Wins       int     `json:"wins"`
	Collects   int     `json:"collects"`
	Timeouts   int     `json:"timeouts"`
	RaceErrors int     `json:"race_errors"`
	RateLimits int     `json:"rate_limits"`
	AvgMs      float64 `json:"avg_ms"`
}

// adminGetNodesStatsByURI 按节点返回请求与竞速统计；current=1 仅统计当前节点池内的节点，默认返回保留期内的全部节点统计。
func (adm *AdminHandler) adminGetNodesStatsByURI(w http.ResponseWriter, r *http.Request) {
	store, ok := adm.requireUsageStore(w)
	if !ok {
		return
	}
	days := int64(0)
	if n, err := strconv.ParseInt(r.URL.Query().Get("days"), 10, 64); err == nil && n >= 0 && n <= 3650 {
		days = n
	}
	current := r.URL.Query().Get("current") == "1"
	key := nodeStatsKey{store: store, days: days, retention: int64(stats.RetentionDays()), revision: store.StatsRevision(), current: current}
	if current && adm.deps.Exit != nil {
		list := adm.deps.Exit.LoadNodes()
		ids := make([]string, 0, len(list))
		for _, n := range list {
			ids = append(ids, n.RawURI+"\x00"+n.Name)
		}
		sort.Strings(ids)
		h := fnv.New64a()
		for _, id := range ids {
			_, _ = h.Write([]byte(id + "\x00"))
		}
		key.scope = h.Sum64()
	}
	data, err := adm.nodeStats.get(r.Context(), key, func(ctx context.Context) ([]byte, error) {
		now := time.Now()
		window := days
		if window == 0 {
			window = key.retention
		}
		from := now.Unix() - window*86400
		if from < 0 {
			from = 0
		}
		to := now.Unix() + 1
		var usageRows []db.UsageRow
		var raceRows []db.RaceNodeStat
		var err error
		if current {
			usageRows, err = store.PoolUsageByNode(ctx, from, to)
		} else {
			usageRows, err = store.ByNodeContext(ctx, from, to)
		}
		if err != nil {
			return nil, err
		}
		if current {
			raceRows, err = store.PoolRaceByNode(ctx, from, to)
		} else {
			raceRows, err = store.RaceByNodeContext(ctx, from, to)
		}
		if err != nil {
			return nil, err
		}
		out := map[string]*nodePoolStat{}
		entry := func(name, uri string) *nodePoolStat {
			k := adm.nodeStatKey(name, uri)
			if k == "" {
				return nil
			}
			if out[k] == nil {
				out[k] = &nodePoolStat{}
			}
			return out[k]
		}
		for _, row := range usageRows {
			if m := entry(row.Name, row.RawURI); m != nil {
				m.Requests += row.Requests
				m.Success += row.Success
				m.Errors += row.Errors
			}
		}
		for _, row := range raceRows {
			if m := entry(row.Name, row.RawURI); m != nil {
				total := m.Attempts + row.Attempts
				if total > 0 {
					m.AvgMs = (m.AvgMs*float64(m.Attempts) + row.AvgMs*float64(row.Attempts)) / float64(total)
				}
				m.Attempts = total
				m.Wins += row.Wins
				m.Collects += row.Collects
				m.Timeouts += row.Timeouts
				m.RaceErrors += row.Errors
				m.RateLimits += row.RateLimits
			}
		}
		return json.Marshal(map[string]any{"days": days, "stats": out, "updated_at": time.Now().Unix(), "current_only": current})
	})
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeJSON(w, http.StatusServiceUnavailable, adminErr("节点统计暂时不可用: "+err.Error()))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}
