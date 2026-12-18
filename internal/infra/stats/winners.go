package stats

import (
	"cmp"
	"slices"
	"time"
)

type RecentWinner struct {
	ReqID      string `json:"req_id"`
	Username   string `json:"username"`
	Model      string `json:"model"`
	FirstMs    int64  `json:"first_ms"`
	WonAt      int64  `json:"won_at"`
	FinishedAt int64  `json:"finished_at"`
}

type winnerEvent struct {
	request    *ActiveRequest
	snapshot   RecentWinner
	at         int64
	finishedAt int64
}

var recentWinners = map[string]winnerEvent{}

func rememberWinnerLocked(a *ActiveRequest) {
	if publicTrackingDisabled.Load() || a == nil || a.PersonalDirect {
		return
	}
	now := time.Now().UnixMilli()
	for id, e := range recentWinners {
		if e.finishedAt > 0 && now-e.finishedAt >= 60000 {
			delete(recentWinners, id)
		}
	}
	recentWinners[a.ReqID] = winnerEvent{request: a, at: now}
}

func AbsorbWinners(items []RecentWinner) {
	if len(items) == 0 || publicTrackingDisabled.Load() {
		return
	}
	activeMu.Lock()
	defer activeMu.Unlock()
	now := time.Now().UnixMilli()
	for id, e := range recentWinners {
		if e.finishedAt > 0 && now-e.finishedAt >= 60000 {
			delete(recentWinners, id)
		}
	}
	for _, item := range items {
		if item.ReqID == "" {
			continue
		}
		if item.FinishedAt > 0 && now-item.FinishedAt >= 60000 {
			continue
		}
		if existing, ok := recentWinners[item.ReqID]; ok {
			if existing.request != nil {
				continue
			}
			if existing.finishedAt > 0 {
				continue
			}
			if item.FinishedAt > 0 {
				wonAt := item.WonAt
				if wonAt <= 0 {
					wonAt = existing.at
				}
				merged := existing.snapshot
				if item.Username != "" {
					merged.Username = item.Username
				}
				if item.Model != "" {
					merged.Model = item.Model
				}
				if item.FirstMs > 0 {
					merged.FirstMs = item.FirstMs
				}
				merged.WonAt = wonAt
				merged.FinishedAt = item.FinishedAt
				recentWinners[item.ReqID] = winnerEvent{
					snapshot:   merged,
					at:         wonAt,
					finishedAt: item.FinishedAt,
				}
				continue
			}
			if item.WonAt > existing.at {
				recentWinners[item.ReqID] = winnerEvent{
					snapshot:   item,
					at:         item.WonAt,
					finishedAt: item.FinishedAt,
				}
			}
			continue
		}
		recentWinners[item.ReqID] = winnerEvent{
			snapshot:   item,
			at:         item.WonAt,
			finishedAt: item.FinishedAt,
		}
	}
}

func RecentWinners() []RecentWinner {
	activeMu.Lock()
	now := time.Now().UnixMilli()
	out := make([]RecentWinner, 0, len(recentWinners))
	for id, e := range recentWinners {
		if e.finishedAt > 0 && now-e.finishedAt >= 60000 {
			delete(recentWinners, id)
			continue
		}
		if e.request != nil {
			a := e.request
			out = append(out, RecentWinner{
				ReqID:      a.ReqID,
				Username:   a.UseID,
				Model:      a.Model,
				FirstMs:    a.UpstreamTTFBMs,
				WonAt:      e.at,
				FinishedAt: e.finishedAt,
			})
		} else {
			w := e.snapshot
			w.WonAt = e.at
			w.FinishedAt = e.finishedAt
			out = append(out, w)
		}
	}
	activeMu.Unlock()

	slices.SortFunc(out, func(a, b RecentWinner) int {
		if a.WonAt != b.WonAt {
			return cmp.Compare(b.WonAt, a.WonAt)
		}
		return cmp.Compare(a.ReqID, b.ReqID)
	})
	return out
}

func finishWinnerLocked(reqID string) {
	if e, ok := recentWinners[reqID]; ok && e.finishedAt == 0 {
		e.finishedAt = time.Now().UnixMilli()
		recentWinners[reqID] = e
	}
}
