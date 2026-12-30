package stats

import (
	"cmp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

var publicTrackingDisabled atomic.Bool

// SetPublicTrackingEnabled 控制是否维护公开状态页的近期完成记录与最近首字榜单。
func SetPublicTrackingEnabled(enabled bool) {
	publicTrackingDisabled.Store(!enabled)
	if !enabled {
		activeMu.Lock()
		clear(publicCompleted)
		clear(publicLatest)
		clear(recentWinners)
		activeMu.Unlock()
	}
}

type publicSequence struct {
	id int64
	at time.Time
}

var publicCompleted = map[string]ActiveRequest{}
var publicLatest = map[string]publicSequence{}
var publicPruned time.Time

func publicUser(user, id string) string {
	if user != "" {
		return user
	}
	return "request:" + id
}

func publicRequestStartedLocked(reqID, user string, id int64) {
	if publicTrackingDisabled.Load() {
		return
	}
	key := publicUser(user, reqID)
	if latest, ok := publicLatest[key]; ok && latest.id >= id {
		return
	}
	delete(publicCompleted, key)
	publicLatest[key] = publicSequence{id, time.Now()}
}

func recordPublicCompletion(rec db.UsageRecord) {
	if publicTrackingDisabled.Load() || rec.PersonalDirect {
		return
	}
	activeMu.Lock()
	defer activeMu.Unlock()
	a := activeReqs[rec.ReqID]
	if a == nil || a.PersonalDirect {
		return
	}
	user := rec.UseID
	if user == "" {
		user = a.UseID
	}
	key := publicUser(user, rec.ReqID)
	if latest, ok := publicLatest[key]; ok && latest.id > a.ID {
		return
	}
	publicLatest[key] = publicSequence{a.ID, time.Now()}
	cp := *a
	cp.upstreams = nil
	cp.UpstreamProgress = a.upstreams.snapshot()
	cp.UpstreamProgress.Active = 0
	cp.UpstreamProgress.FirstData = 0
	cp.UpstreamProgress.Waiting = 0
	cp.UpstreamProgress.ExpressActive = 0
	cp.UpstreamProgress.ExpressFirstData = 0
	cp.UpstreamProgress.CurrentWaitMs = nil
	cp.FinishedAt = time.Now().Unix()
	cp.FinalStatus = rec.StatusCode
	cp.Status = "失败"
	if rec.LocalIntercept {
		cp.Status = "请求非法"
	} else if rec.Success {
		cp.Status = "成功"
	} else if cp.ModelOutputWritten && (rec.StatusCode == 499 || strings.HasPrefix(rec.ErrorReason, "[upstream canceled] ") ||
		(reqControls[rec.ReqID] != nil && reqControls[rec.ReqID].stopped)) {
		cp.Status = "取消出字"
	} else if rec.StatusCode == 499 {
		cp.Status = "已取消"
	}
	success := rec.Success
	cp.Success = &success
	cp.UseID = user
	if rec.NodeName != "" {
		cp.NodeName = rec.NodeName
	}
	if rec.Family != "" {
		cp.Family = rec.Family
	}
	cp.Model = rec.Model
	cp.RawModel = rec.RequestedModel
	cp.ElapsedMs = rec.TotalMs
	cp.TTFBMs = rec.TTFBMs
	cp.UpstreamTTFBMs = rec.UpstreamTTFBMs
	cp.AttemptTTFBMs = rec.AttemptTTFBMs
	cp.PromptTok = rec.PromptTokens
	cp.CandTok = rec.CandidatesTokens
	var outputMs int64
	switch rec.ResponseMode {
	case "增量":
		outputMs = rec.OutputMs
	case "单次", "聚合":
		if rec.UpstreamTTFBMs > 0 {
			outputMs = rec.TotalMs - rec.UpstreamTTFBMs
		}
	}
	if rec.Success && rec.CandidatesTokens > 0 && outputMs > 0 {
		tps := 1000 * float64(rec.CandidatesTokens) / float64(outputMs)
		cp.TPS = &tps
	}
	cp.TotalTok = rec.TotalTokens
	cp.UsageAccounting = rec.UsageAccounting
	cp.ErrorReason = rec.ErrorReason
	cp.FinishReason = rec.FinishReason
	cp.ContinuationTriggered = rec.ContinuationTriggered
	cp.ContinuationSegments = rec.ContinuationSegments
	cp.ReviewTruncated = rec.Integrity == "content_filter" && rec.CandidatesTokens > 0 && rec.OutputMs > 0
	publicCompleted[key] = cp
}

func PublicRequests() []ActiveRequest {
	activeMu.Lock()
	now := time.Now()
	unix := now.Unix()
	live := make([]ActiveRequest, 0, len(activeReqs))
	for _, a := range activeReqs {
		if a == nil || a.PersonalDirect {
			continue
		}
		key := publicUser(a.UseID, a.ReqID)
		latest := publicLatest[key]
		if ctl := reqControls[a.ReqID]; latest.id > a.ID && ctl != nil &&
			(ctl.stopped || (ctl.ctx != nil && ctl.ctx.Err() != nil)) {
			continue
		}
		live = append(live, snapshotActiveRequest(a, unix))
	}
	if now.Sub(publicPruned) > time.Minute {
		present := map[string]bool{}
		for _, a := range activeReqs {
			if a == nil || a.PersonalDirect {
				continue
			}
			present[publicUser(a.UseID, a.ReqID)] = true
		}
		for key, seq := range publicLatest {
			if now.Sub(seq.at) >= time.Hour && !present[key] {
				delete(publicLatest, key)
				delete(publicCompleted, key)
			}
		}
		publicPruned = now
	}
	ids := map[string]bool{}
	for _, a := range live {
		ids[a.ReqID] = true
	}
	for _, a := range publicCompleted {
		if a.PersonalDirect {
			continue
		}
		if now.Unix()-a.FinishedAt < 3600 && !ids[a.ReqID] {
			live = append(live, a)
		}
	}
	activeMu.Unlock()

	slices.SortFunc(live, func(a, b ActiveRequest) int {
		if a.StartedAt != b.StartedAt {
			return cmp.Compare(b.StartedAt, a.StartedAt)
		}
		return cmp.Compare(b.ID, a.ID)
	})
	return live
}
