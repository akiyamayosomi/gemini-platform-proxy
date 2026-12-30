package api

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
)

const (
	traceModeAuto      = "auto"
	traceModeRecordID  = "record_id"
	traceModeReqID     = "req_id"
	traceModeProjectID = "project_id"
	traceModeNickname  = "nickname"

	traceKindSingle   = "single"
	traceKindIdentity = "identity"

	traceMaxQueryLen         = 128
	traceDefaultLimit        = 50
	traceMaxLimit            = 200
	traceIdentitySearchLimit = 100
	traceRelatedLogLimit     = 200
	runtimeLogMaxLineBytes   = 1 << 20  // 单行扫描缓冲上限 1MB
	runtimeLogMaxScanBytes   = 64 << 20 // 单次查询总扫描字节上限 64MB
	runtimeLogMaxMatches     = 200      // 最多返回 200 条命中行
	runtimeLogMaxLineTextLen = 8192     // 单条命中文本返回上限，保护前端渲染
	runtimeLogRecentFileCap  = 3        // 无时间戳时最多扫描最近 3 个日志文件
)

type recordTraceQuery struct {
	Raw      string `json:"raw"`
	Mode     string `json:"mode"`
	RecordID int64  `json:"record_id"`
	ReqID    string `json:"req_id"`
}

type recordTraceParams struct {
	Raw          string
	Mode         string
	Explicit     bool
	RecordID     int64
	ReqID        string
	IPTarget     traceIPTarget
	Range        string
	FromTS       int64
	ToTS         int64
	Outcome      string
	OnlyFailed   bool
	StatusCode   int
	Model        string
	ErrorQ       string
	IncludeNoise bool
	HasFilters   bool
	Limit        int
	Offset       int
}

type recordTraceUsageRecord struct {
	ID                    int64          `json:"id"`
	TS                    int64          `json:"ts"`
	StartedAt             int64          `json:"started_at"`
	ReqID                 string         `json:"req_id"`
	Model                 string         `json:"model"`
	RequestedModel        string         `json:"requested_model"`
	Family                string         `json:"family"`
	APIKeyName            string         `json:"api_key_name"`
	UseID                 string         `json:"useid"`
	DiscordUserID         string         `json:"discord_user_id"`
	ClientIP              string         `json:"client_ip"`
	NodeName              string         `json:"node_name"`
	NodeURI               string         `json:"node_uri"`
	Streaming             bool           `json:"streaming"`
	ResponseMode          string         `json:"response_mode"`
	AntiTruncate          bool           `json:"anti_truncate"`
	AntiTruncateTransport string         `json:"anti_truncate_transport"`
	ToolTransportAudit    string         `json:"tool_transport_audit"`
	AuditFields           map[string]any `json:"audit_fields"`
	Integrity             string         `json:"integrity"`
	Success               bool           `json:"success"`
	LocalIntercept        bool           `json:"local_intercept"`
	StatusCode            int            `json:"status_code"`
	ErrorReason           string         `json:"error_reason"`
	PromptTokens          int            `json:"prompt_tokens"`
	CandidatesTokens      int            `json:"candidates_tokens"`
	TotalTokens           int            `json:"total_tokens"`
	TotalMs               int64          `json:"total_ms"`
	TTFBMs                int64          `json:"ttfb_ms"`
	UpstreamTTFBMs        int64          `json:"upstream_ttfb_ms"`
	AttemptTTFBMs         int64          `json:"attempt_ttfb_ms"`
	OutputMs              int64          `json:"output_ms"`
	FinishReason          string         `json:"finish_reason"`
	ContinuationTriggered bool           `json:"continuation_triggered"`
	ContinuationSegments  int            `json:"continuation_segments"`
	RateLimits            int            `json:"rate_limits"`
	Channel               string         `json:"channel"`
	UsageSource           string         `json:"usage_source"`
	CachedTokens          int            `json:"cached_tokens"`
	ThoughtTokens         int            `json:"thought_tokens"`
	ToolInputTokens       int            `json:"tool_input_tokens"`
	UsageMetadata         string         `json:"usage_metadata"`
	CostUSD               *float64       `json:"cost_usd"`
	CostDetails           string         `json:"cost_details"`
	CostCNY               *float64       `json:"cost_cny"`
	ExchangeRate          *float64       `json:"exchange_rate"`
	PersonalDirect        bool           `json:"personal_direct"`
}

type recordTraceDiscordUser struct {
	DiscordUserID   string `json:"discord_user_id"`
	Username        string `json:"username"`
	GlobalName      string `json:"global_name"`
	GuildNick       string `json:"guild_nick"`
	Status          string `json:"status"`
	EffectiveStatus string `json:"effective_status"`
	DenyReason      string `json:"deny_reason"`
	Note            string `json:"note"`
	VerifiedAt      int64  `json:"verified_at"`
	ExpiresAt       int64  `json:"expires_at"`
	LastSeenAt      int64  `json:"last_seen_at"`
}

type recordTraceIdentity struct {
	DiscordUserID   string                  `json:"discord_user_id"`
	DiscordUser     *recordTraceDiscordUser `json:"discord_user"`
	ProjectID       string                  `json:"project_id"`
	ProjectNickname string                  `json:"project_nickname"`
	ClientIP        string                  `json:"client_ip"`
	IPBlocked       bool                    `json:"ip_blocked"`
}

type recordTraceHTTPLogItem struct {
	db.HTTPLogRecord
	IsDiagnostic bool `json:"is_diagnostic"`
}

type recordTraceRuntimeLogLine struct {
	File       string `json:"file"`
	LineNumber int    `json:"line_number"`
	Text       string `json:"text"`
}

type recordTraceRuntimeLogs struct {
	Matched      []recordTraceRuntimeLogLine `json:"matched"`
	ScannedFiles []string                    `json:"scanned_files"`
	Truncated    bool                        `json:"truncated"`
	Note         string                      `json:"note"`
}

type recordTraceResponse struct {
	OK          bool                     `json:"ok"`
	Found       bool                     `json:"found"`
	Kind        string                   `json:"kind"`
	Message     string                   `json:"message"`
	Query       recordTraceQuery         `json:"query"`
	InFlight    bool                     `json:"in_flight"`
	Record      *recordTraceUsageRecord  `json:"record"`
	Active      *stats.ActiveRequest     `json:"active"`
	Identity    recordTraceIdentity      `json:"identity"`
	HTTPLogs    []recordTraceHTTPLogItem `json:"http_logs"`
	RaceLogs    []db.RaceLogRecord       `json:"race_logs"`
	RuntimeLogs recordTraceRuntimeLogs   `json:"runtime_logs"`
}

type recordTraceIdentityProject struct {
	ProjectID     string `json:"project_id"`
	Nickname      string `json:"nickname"`
	DiscordUserID string `json:"discord_user_id,omitempty"`
}

type recordTraceIdentityDiscordUser struct {
	DiscordUserID   string `json:"discord_user_id"`
	Username        string `json:"username"`
	GlobalName      string `json:"global_name"`
	GuildNick       string `json:"guild_nick"`
	DisplayName     string `json:"display_name"`
	Status          string `json:"status"`
	EffectiveStatus string `json:"effective_status"`
	DenyReason      string `json:"deny_reason"`
	Note            string `json:"note"`
	VerifiedAt      int64  `json:"verified_at"`
	ExpiresAt       int64  `json:"expires_at"`
	LastSeenAt      int64  `json:"last_seen_at"`
}

type recordTraceIdentityIP struct {
	IP      string `json:"ip"`
	Blocked bool   `json:"blocked"`
}

type recordTraceIdentityStats struct {
	Total         int64 `json:"total"`
	Success       int64 `json:"success"`
	Errors        int64 `json:"errors"`
	Canceled      int64 `json:"canceled"`
	Intercepted   int64 `json:"intercepted"`
	Total429      int64 `json:"total_429"`
	AvgFirstMs    int64 `json:"avg_first_ms"`
	TruncatedScan bool  `json:"truncated_scan,omitempty"`
}

type recordTraceIdentitySummary struct {
	MatchedProjects     []recordTraceIdentityProject     `json:"matched_projects"`
	MatchedDiscordUsers []recordTraceIdentityDiscordUser `json:"matched_discord_users"`
	RecentIPs           []recordTraceIdentityIP          `json:"recent_ips"`
	Stats               recordTraceIdentityStats         `json:"stats"`
}

type recordTraceIdentityActiveView struct {
	adminActiveRequestView
	IPBlocked bool `json:"ip_blocked"`
}

type recordTraceIdentityRecordView struct {
	recordTraceUsageRecord
	ProjectNickname    string `json:"project_nickname"`
	DiscordDisplayName string `json:"discord_display_name"`
	DiscordUsername    string `json:"discord_username"`
	IPBlocked          bool   `json:"ip_blocked"`
}

type recordTraceIdentityQuery struct {
	Raw            string `json:"raw"`
	Mode           string `json:"mode"`
	Range          string `json:"range,omitempty"`
	EffectiveRange string `json:"effective_range,omitempty"`
	FromTS         int64  `json:"from_ts,omitempty"`
	ToTS           int64  `json:"to_ts,omitempty"`
	Outcome        string `json:"outcome,omitempty"`
	OnlyFailed     bool   `json:"only_failed"`
	StatusCode     int    `json:"status_code,omitempty"`
	Model          string `json:"model,omitempty"`
	ErrorQ         string `json:"error_q,omitempty"`
	IncludeNoise   bool   `json:"include_noise,omitempty"`
	Limit          int    `json:"limit"`
	Offset         int    `json:"offset"`
}

type recordTraceIdentityResponse struct {
	OK                bool                            `json:"ok"`
	Found             bool                            `json:"found"`
	Kind              string                          `json:"kind"`
	Message           string                          `json:"message"`
	Query             recordTraceIdentityQuery        `json:"query"`
	IdentitySummary   recordTraceIdentitySummary      `json:"identity_summary"`
	ActiveRequests    []recordTraceIdentityActiveView `json:"active_requests"`
	Records           []recordTraceIdentityRecordView `json:"records"`
	Total             int                             `json:"total"`
	Limit             int                             `json:"limit"`
	Offset            int                             `json:"offset"`
	DiscordEvents     []db.DiscordAuthEvent           `json:"discord_events"`
	DiscordEventTotal int                             `json:"discord_event_total"`
}

// adminTraceRecord 统一运维追踪接口：
// - 单条追踪（record_id / req_id）：聚合查询落库记录、在途快照、身份与昵称、上游 HTTP/诊断日志、竞速日志与运行日志（kind="single"）；
// - 身份/项目追踪（project_id / nickname / auto）：检索项目昵称与 Discord 用户并双向展开，返回身份汇总卡、匹配在途请求与分页历史记录（kind="identity"）。
func (adm *AdminHandler) adminTraceRecord(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	params, errMsg := parseRecordTraceParams(r)
	if errMsg != "" {
		writeJSON(w, http.StatusBadRequest, adminErr(errMsg))
		return
	}

	ctx := r.Context()
	switch params.Mode {
	case traceModeRecordID:
		resp, status, errText := adm.executeSingleRecordTrace(ctx, recordTraceQuery{
			Raw:      params.Raw,
			Mode:     traceModeRecordID,
			RecordID: params.RecordID,
		})
		if errText != "" {
			writeJSON(w, status, adminErr(errText))
			return
		}
		// auto 模式下输入的 17-20 位纯数字若未命中 record_id，自动兜底尝试匹配 Discord Snowflake ID。
		if !resp.Found {
			if idResp, ok := adm.tryAutoSnowflakeIdentityFallback(ctx, params); ok {
				writeJSON(w, http.StatusOK, idResp)
				return
			}
		}
		writeJSON(w, http.StatusOK, resp)
	case traceModeReqID:
		resp, status, errText := adm.executeSingleRecordTrace(ctx, recordTraceQuery{
			Raw:   params.Raw,
			Mode:  traceModeReqID,
			ReqID: params.ReqID,
		})
		if errText != "" {
			writeJSON(w, status, adminErr(errText))
			return
		}
		// 超过 math.MaxInt64 的 19-20 位纯数字（如大数 Discord Snowflake ID）在 auto 模式下会落入 req_id，同样兜底匹配 Discord 用户。
		if !resp.Found {
			if idResp, ok := adm.tryAutoSnowflakeIdentityFallback(ctx, params); ok {
				writeJSON(w, http.StatusOK, idResp)
				return
			}
		}
		writeJSON(w, http.StatusOK, resp)
	case traceModeProjectID, traceModeNickname:
		resp, status, errText := adm.executeIdentityRecordTrace(ctx, params)
		if errText != "" {
			writeJSON(w, status, adminErr(errText))
			return
		}
		writeJSON(w, http.StatusOK, resp)
	case traceModeIP:
		resp, status, errText := adm.executeIPRecordTrace(ctx, params)
		if errText != "" {
			writeJSON(w, status, adminErr(errText))
			return
		}
		writeJSON(w, http.StatusOK, resp)
	case traceModeNode:
		resp, status, errText := adm.executeNodeRecordTrace(ctx, params)
		if errText != "" {
			writeJSON(w, status, adminErr(errText))
			return
		}
		writeJSON(w, http.StatusOK, resp)
	case traceModeGlobal:
		resp, status, errText := adm.executeGlobalRecordTrace(ctx, params)
		if errText != "" {
			writeJSON(w, status, adminErr(errText))
			return
		}
		writeJSON(w, http.StatusOK, resp)
	default: // traceModeAuto（非纯数字、非 #数字、非 24 位十六进制、非 IP/CIDR）
		idResp, status, errText := adm.executeIdentityRecordTrace(ctx, params)
		if errText != "" {
			writeJSON(w, status, adminErr(errText))
			return
		}
		if idResp.Found {
			writeJSON(w, http.StatusOK, idResp)
			return
		}
		// auto 下若未命中任何项目/昵称且未附带全局筛选、且不含空白，回退尝试单条 req_id 追踪（兼容自定义 req_id 与运行日志捞取）。
		if !params.HasFilters && isValidTraceReqID(params.Raw) {
			singleResp, sStatus, sErr := adm.executeSingleRecordTrace(ctx, recordTraceQuery{
				Raw:   params.Raw,
				Mode:  traceModeReqID,
				ReqID: params.Raw,
			})
			if sErr != "" {
				writeJSON(w, sStatus, adminErr(sErr))
				return
			}
			writeJSON(w, http.StatusOK, singleResp)
			return
		}
		writeJSON(w, http.StatusOK, idResp)
	}
}

func (adm *AdminHandler) tryAutoSnowflakeIdentityFallback(ctx context.Context, params recordTraceParams) (recordTraceIdentityResponse, bool) {
	if params.Explicit || strings.HasPrefix(params.Raw, "#") ||
		len(params.Raw) < 17 || len(params.Raw) > 20 || !isAllASCIIDigits(params.Raw) {
		return recordTraceIdentityResponse{}, false
	}
	fallbackParams := params
	fallbackParams.Mode = traceModeNickname
	idResp, idStatus, idErr := adm.executeIdentityRecordTrace(ctx, fallbackParams)
	if idErr == "" && idStatus == http.StatusOK && idResp.Found {
		return idResp, true
	}
	return recordTraceIdentityResponse{}, false
}

func (adm *AdminHandler) executeSingleRecordTrace(ctx context.Context, query recordTraceQuery) (recordTraceResponse, int, string) {
	activeList := adm.mergedActiveRequests()
	matchedActive := findActiveRequestByQuery(activeList, query.Mode, query.RecordID, query.ReqID)

	resolvedRecordID := query.RecordID
	resolvedReqID := query.ReqID
	if matchedActive != nil {
		if resolvedReqID == "" && matchedActive.ReqID != "" {
			resolvedReqID = matchedActive.ReqID
		}
		if resolvedRecordID == 0 && matchedActive.RecordID > 0 {
			resolvedRecordID = matchedActive.RecordID
		}
	}

	store := adm.usageStore()
	var matchedRecord *recordTraceUsageRecord
	if store != nil {
		var (
			rec   db.UsageRecord
			found bool
			err   error
		)
		if query.Mode == traceModeRecordID {
			rec, found, err = store.GetByID(query.RecordID)
			if err == nil && !found && resolvedReqID != "" {
				rec, found, err = store.GetByReqID(resolvedReqID)
			}
		} else {
			rec, found, err = store.GetByReqID(query.ReqID)
		}
		if err != nil {
			return recordTraceResponse{}, http.StatusInternalServerError, "查询请求记录失败: " + err.Error()
		}
		if found {
			mapped := toTraceUsageRecord(rec)
			matchedRecord = &mapped
			if resolvedRecordID == 0 && rec.ID > 0 {
				resolvedRecordID = rec.ID
			}
			if resolvedReqID == "" && rec.ReqID != "" {
				resolvedReqID = rec.ReqID
			}
			// 刚落库尚未从内存注册表移除的短暂窗口内，再按解析出的 ID/req_id 补查一次在途快照。
			if matchedActive == nil {
				matchedActive = findActiveRequestByResolved(activeList, resolvedRecordID, resolvedReqID)
			}
		}
	}

	query.RecordID = resolvedRecordID
	query.ReqID = resolvedReqID

	inFlight := matchedActive != nil && matchedActive.FinishedAt == 0
	identity := adm.resolveTraceIdentity(ctx, store, matchedRecord, matchedActive)

	httpLogs := []recordTraceHTTPLogItem{}
	if resolvedReqID != "" && adm.deps.HTTPLog != nil {
		rawHTTPLogs, err := adm.deps.HTTPLog.ListByReqID(resolvedReqID, traceRelatedLogLimit)
		if err != nil {
			return recordTraceResponse{}, http.StatusInternalServerError, "查询关联 HTTP 日志失败: " + err.Error()
		}
		httpLogs = make([]recordTraceHTTPLogItem, 0, len(rawHTTPLogs))
		for _, item := range rawHTTPLogs {
			httpLogs = append(httpLogs, recordTraceHTTPLogItem{
				HTTPLogRecord: item,
				IsDiagnostic:  item.Scope == db.FailureDiagnosticScope,
			})
		}
	}

	raceLogs := []db.RaceLogRecord{}
	if resolvedReqID != "" && store != nil {
		rawRaceLogs, err := store.ListByReqID(resolvedReqID, traceRelatedLogLimit)
		if err != nil {
			return recordTraceResponse{}, http.StatusInternalServerError, "查询关联竞速日志失败: " + err.Error()
		}
		raceLogs = nonNilSlice(rawRaceLogs)
	}

	refTS := resolveTraceReferenceTS(matchedRecord, matchedActive, httpLogs, raceLogs)
	runtimeLogs := adm.scanTraceRuntimeLogs(ctx, resolvedReqID, resolvedRecordID, refTS, inFlight)

	found := matchedRecord != nil ||
		matchedActive != nil ||
		len(httpLogs) > 0 ||
		len(raceLogs) > 0 ||
		len(runtimeLogs.Matched) > 0

	message := ""
	if !found {
		message = "未查询到匹配的请求记录、在途快照或关联日志（可能已过保留期、尚未落库或编号有误）"
	}

	return recordTraceResponse{
		OK:          true,
		Found:       found,
		Kind:        traceKindSingle,
		Message:     message,
		Query:       query,
		InFlight:    inFlight,
		Record:      matchedRecord,
		Active:      matchedActive,
		Identity:    identity,
		HTTPLogs:    httpLogs,
		RaceLogs:    raceLogs,
		RuntimeLogs: runtimeLogs,
	}, http.StatusOK, ""
}

func (adm *AdminHandler) executeIdentityRecordTrace(ctx context.Context, params recordTraceParams) (recordTraceIdentityResponse, int, string) {
	store := adm.usageStore()
	kw := strings.TrimSpace(params.Raw)
	lowerKW := strings.ToLower(kw)
	nowUnix := time.Now().Unix()
	effRange, effFrom, effTo := resolveTraceTimeWindow(params.Range, params.FromTS, params.ToTS, false, nowUnix)

	queryCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	projectMap := make(map[string]*recordTraceIdentityProject)
	discordUserMap := make(map[string]db.DiscordUser)
	discordIDSet := make(map[string]struct{})

	addProject := func(pid, nick, dcUID string) {
		pid = strings.TrimSpace(pid)
		if pid == "" || strings.EqualFold(pid, "anonymous") {
			return
		}
		nick = strings.TrimSpace(nick)
		dcUID = strings.TrimSpace(dcUID)
		existing := projectMap[pid]
		if existing == nil {
			projectMap[pid] = &recordTraceIdentityProject{
				ProjectID:     pid,
				Nickname:      nick,
				DiscordUserID: dcUID,
			}
		} else {
			if existing.Nickname == "" && nick != "" {
				existing.Nickname = nick
			}
			if existing.DiscordUserID == "" && dcUID != "" {
				existing.DiscordUserID = dcUID
			}
		}
		if dcUID != "" {
			discordIDSet[dcUID] = struct{}{}
		}
	}
	addDiscordUser := func(u db.DiscordUser) {
		uid := strings.TrimSpace(u.DiscordUserID)
		if uid == "" {
			return
		}
		discordUserMap[uid] = u
		discordIDSet[uid] = struct{}{}
	}

	canDirectProject := (params.Mode == traceModeProjectID || params.Mode == traceModeAuto) &&
		isValidTraceReqID(kw) && !strings.EqualFold(kw, "anonymous")
	directProjectHit := false

	if store != nil {
		// 1. 检索 project_nicknames 与 discord_users
		if entries, err := store.SearchProjectNicknames(queryCtx, kw, traceIdentitySearchLimit); err != nil {
			return recordTraceIdentityResponse{}, http.StatusInternalServerError, "检索项目昵称失败: " + err.Error()
		} else {
			for _, e := range entries {
				if params.Mode == traceModeNickname {
					if !strings.Contains(strings.ToLower(e.Nickname), lowerKW) {
						continue
					}
				} else if params.Mode == traceModeProjectID {
					if !strings.Contains(strings.ToLower(e.ProjectID), lowerKW) {
						continue
					}
				}
				addProject(e.ProjectID, e.Nickname, e.DiscordUserID)
				if strings.EqualFold(e.ProjectID, kw) {
					directProjectHit = true
				}
			}
		}

		if params.Mode == traceModeNickname || params.Mode == traceModeAuto {
			if users, err := store.SearchDiscordUsersByKeyword(queryCtx, kw, traceIdentitySearchLimit); err != nil {
				return recordTraceIdentityResponse{}, http.StatusInternalServerError, "检索 Discord 用户失败: " + err.Error()
			} else {
				for _, u := range users {
					addDiscordUser(u)
				}
			}
		}

		// 若支持直接按项目 ID 查询，先查该项目是否已有 Discord 关联（即使未绑定项目昵称）。
		if canDirectProject {
			if relUsers, err := store.ListDiscordUsersByProjectIDs(queryCtx, []string{kw}); err == nil {
				if uids := relUsers[kw]; len(uids) > 0 {
					directProjectHit = true
					for _, uid := range uids {
						addProject(kw, "", uid)
					}
				}
			}
		}

		// 2. 双向展开：Discord 用户 -> 项目，项目 -> Discord 用户
		if len(discordIDSet) > 0 {
			uidList := make([]string, 0, len(discordIDSet))
			for uid := range discordIDSet {
				uidList = append(uidList, uid)
			}
			if projByUser, err := store.ListProjectsByDiscordUserIDs(queryCtx, uidList); err != nil {
				return recordTraceIdentityResponse{}, http.StatusInternalServerError, "展开用户关联项目失败: " + err.Error()
			} else {
				for uid, pids := range projByUser {
					for _, pid := range pids {
						addProject(pid, "", uid)
					}
				}
			}
		}

		if len(projectMap) > 0 {
			pidList := make([]string, 0, len(projectMap))
			for pid := range projectMap {
				pidList = append(pidList, pid)
			}
			if usersByProj, err := store.ListDiscordUsersByProjectIDs(queryCtx, pidList); err != nil {
				return recordTraceIdentityResponse{}, http.StatusInternalServerError, "展开项目关联用户失败: " + err.Error()
			} else {
				for pid, uids := range usersByProj {
					for _, uid := range uids {
						addProject(pid, "", uid)
					}
				}
			}
		}
	}

	// 3. 构造用于查询在途与 usage_log 的完整候选集合
	queryProjectSet := make(map[string]struct{}, len(projectMap)+1)
	queryProjectIDs := make([]string, 0, len(projectMap)+1)
	for pid := range projectMap {
		queryProjectSet[pid] = struct{}{}
		queryProjectIDs = append(queryProjectIDs, pid)
	}
	if canDirectProject {
		if _, exists := queryProjectSet[kw]; !exists {
			queryProjectSet[kw] = struct{}{}
			queryProjectIDs = append(queryProjectIDs, kw)
		}
	}

	queryDiscordIDs := make([]string, 0, len(discordIDSet))
	for uid := range discordIDSet {
		queryDiscordIDs = append(queryDiscordIDs, uid)
	}

	// 4. 筛选匹配到的当前在途请求
	rawActiveList := adm.mergedActiveRequests()
	matchedRawActive := make([]stats.ActiveRequest, 0)
	for _, item := range rawActiveList {
		hit := false
		if _, ok := queryProjectSet[item.UseID]; ok {
			hit = true
			if canDirectProject && item.UseID == kw {
				directProjectHit = true
				addProject(kw, "", item.DiscordUserID)
			}
		} else if item.ExpressProject != "" {
			if _, ok := queryProjectSet[item.ExpressProject]; ok {
				hit = true
				if canDirectProject && item.ExpressProject == kw {
					directProjectHit = true
					addProject(kw, "", item.DiscordUserID)
				}
			}
		}
		if !hit && item.DiscordUserID != "" {
			if _, ok := discordIDSet[item.DiscordUserID]; ok {
				hit = true
			}
		}
		if hit && activeMatchesTraceFilters(item, params, effFrom, effTo) {
			matchedRawActive = append(matchedRawActive, item)
		}
	}

	// 5. 查询关联 usage_log 分页记录与聚合统计（接入通用组合筛选）
	var (
		rawRecords []db.UsageRecord
		total      int
		summary    db.TraceUsageSummary
	)
	if store != nil && (len(queryProjectIDs) > 0 || len(queryDiscordIDs) > 0) {
		var err error
		rawRecords, total, summary, err = store.QueryTraceUsage(queryCtx, db.TraceUsageFilter{
			ProjectIDs:     queryProjectIDs,
			DiscordUserIDs: queryDiscordIDs,
			FromTS:         effFrom,
			ToTS:           effTo,
			Outcome:        params.Outcome,
			OnlyFailed:     params.OnlyFailed,
			StatusCode:     params.StatusCode,
			ModelKeyword:   params.Model,
			ErrorKeyword:   params.ErrorQ,
			Limit:          params.Limit,
			Offset:         params.Offset,
		})
		if err != nil {
			return recordTraceIdentityResponse{}, http.StatusInternalServerError, "查询关联请求记录失败: " + err.Error()
		}
		// 合并跨全部分页历史行聚合得到的关联 Discord 用户（带上限保护），避免分页或昵称查项目时漏查档案与审计事件。
		for _, uid := range summary.AssociatedUsers {
			uid = strings.TrimSpace(uid)
			if uid != "" && len(discordIDSet) < traceIdentitySearchLimit {
				discordIDSet[uid] = struct{}{}
			}
		}
		for _, rec := range rawRecords {
			if uid := strings.TrimSpace(rec.DiscordUserID); uid != "" && len(discordIDSet) < traceIdentitySearchLimit {
				discordIDSet[uid] = struct{}{}
			}
		}
		if canDirectProject && (summary.Total > 0 || len(rawRecords) > 0) {
			for _, rec := range rawRecords {
				if rec.UseID == kw {
					directProjectHit = true
					addProject(kw, "", rec.DiscordUserID)
				}
			}
			if !directProjectHit && len(projectMap) == 0 {
				directProjectHit = true
				firstUID := ""
				if len(summary.AssociatedUsers) > 0 {
					firstUID = summary.AssociatedUsers[0]
				}
				addProject(kw, "", firstUID)
			}
		}
	}

	// 5b. 查询匹配到的 Discord 用户近期审计事件（最多 30 条；包含从全量历史聚合中新发现的关联用户）
	dcEvents := []db.DiscordAuthEvent{}
	dcEventTotal := 0
	if store != nil && len(discordIDSet) > 0 {
		eventDiscordIDs := make([]string, 0, len(discordIDSet))
		for uid := range discordIDSet {
			eventDiscordIDs = append(eventDiscordIDs, uid)
		}
		slices.Sort(eventDiscordIDs)
		events, evTotal, err := store.ListDiscordAuthEventsFiltered(queryCtx, db.DiscordAuthEventFilter{
			DiscordUserIDs: eventDiscordIDs,
			FromTS:         effFrom,
			ToTS:           effTo,
			Limit:          traceIdentityDiscordEventsLimit,
		})
		if err != nil {
			return recordTraceIdentityResponse{}, http.StatusInternalServerError, "查询关联 Discord 审计事件失败: " + err.Error()
		}
		dcEvents = nonNilSlice(events)
		dcEventTotal = evTotal
	}

	// 6. 补全展开后新增的 Discord 用户档案与项目昵称（排序保证截断确定性）
	if store != nil && len(discordIDSet) > 0 {
		pendingUIDs := make([]string, 0, len(discordIDSet))
		for uid := range discordIDSet {
			if _, ok := discordUserMap[uid]; !ok {
				pendingUIDs = append(pendingUIDs, uid)
			}
		}
		slices.Sort(pendingUIDs)
		for i, uid := range pendingUIDs {
			if i >= traceIdentitySearchLimit {
				break
			}
			if u, found, err := store.GetDiscordUser(queryCtx, uid); err == nil && found {
				discordUserMap[uid] = u
			}
		}
	}

	// 统一批量补齐展示名与 IP 拉黑状态（零 N+1）
	lookupProjIDs := make([]string, 0, len(projectMap)+len(matchedRawActive)+len(rawRecords))
	lookupDiscordIDs := make([]string, 0, len(discordIDSet)+len(matchedRawActive)+len(rawRecords))
	for pid := range projectMap {
		lookupProjIDs = append(lookupProjIDs, pid)
	}
	for uid := range discordIDSet {
		lookupDiscordIDs = append(lookupDiscordIDs, uid)
	}
	for _, act := range matchedRawActive {
		if act.UseID != "" {
			lookupProjIDs = append(lookupProjIDs, act.UseID)
		}
		if act.ExpressProject != "" {
			lookupProjIDs = append(lookupProjIDs, act.ExpressProject)
		}
		if act.DiscordUserID != "" {
			lookupDiscordIDs = append(lookupDiscordIDs, act.DiscordUserID)
		}
	}
	for _, rec := range rawRecords {
		if rec.UseID != "" {
			lookupProjIDs = append(lookupProjIDs, rec.UseID)
		}
		if rec.DiscordUserID != "" {
			lookupDiscordIDs = append(lookupDiscordIDs, rec.DiscordUserID)
		}
	}
	nicknames, dcDisplay := adm.batchLookupDisplayNames(ctx, store, lookupProjIDs, lookupDiscordIDs)
	for pid, entry := range projectMap {
		if entry.Nickname == "" {
			entry.Nickname = nicknames[pid]
		}
	}

	ipBlockedCache := make(map[string]bool)
	checkIPBlocked := func(rawIP string) bool {
		ip := strings.TrimSpace(rawIP)
		if ip == "" {
			return false
		}
		if cached, ok := ipBlockedCache[ip]; ok {
			return cached
		}
		blocked := adm.isIPCurrentlyBlocked(ctx, ip)
		ipBlockedCache[ip] = blocked
		return blocked
	}

	matchedProjects := make([]recordTraceIdentityProject, 0, len(projectMap))
	for _, p := range projectMap {
		matchedProjects = append(matchedProjects, *p)
	}
	slices.SortFunc(matchedProjects, func(a, b recordTraceIdentityProject) int {
		return cmp.Compare(a.ProjectID, b.ProjectID)
	})

	matchedDiscordUsers := make([]recordTraceIdentityDiscordUser, 0, len(discordUserMap))
	for _, u := range discordUserMap {
		matchedDiscordUsers = append(matchedDiscordUsers, recordTraceIdentityDiscordUser{
			DiscordUserID:   u.DiscordUserID,
			Username:        u.Username,
			GlobalName:      u.GlobalName,
			GuildNick:       u.GuildNick,
			DisplayName:     discordDisplayName(u.Username, u.GlobalName, u.GuildNick, u.DiscordUserID),
			Status:          u.Status,
			EffectiveStatus: u.EffectiveStatus(nowUnix),
			DenyReason:      u.DenyReason,
			Note:            u.Note,
			VerifiedAt:      u.VerifiedAt,
			ExpiresAt:       u.ExpiresAt,
			LastSeenAt:      u.LastSeenAt,
		})
	}
	slices.SortFunc(matchedDiscordUsers, func(a, b recordTraceIdentityDiscordUser) int {
		if c := cmp.Compare(b.LastSeenAt, a.LastSeenAt); c != 0 {
			return c
		}
		return cmp.Compare(a.DiscordUserID, b.DiscordUserID)
	})

	// 汇总近期来源 IP（历史近期 IP + 匹配在途 IP 去重，最多 20 条）
	recentIPs := make([]recordTraceIdentityIP, 0, len(summary.RecentIPs))
	seenIP := make(map[string]struct{}, len(summary.RecentIPs)+len(matchedRawActive))
	addRecentIP := func(rawIP string) {
		ip := strings.TrimSpace(rawIP)
		if ip == "" || len(recentIPs) >= 20 {
			return
		}
		if _, dup := seenIP[ip]; dup {
			return
		}
		seenIP[ip] = struct{}{}
		recentIPs = append(recentIPs, recordTraceIdentityIP{
			IP:      ip,
			Blocked: checkIPBlocked(ip),
		})
	}
	for _, act := range matchedRawActive {
		addRecentIP(act.ClientIP)
	}
	for _, ip := range summary.RecentIPs {
		addRecentIP(ip)
	}

	activeViews := make([]recordTraceIdentityActiveView, 0, len(matchedRawActive))
	for _, item := range matchedRawActive {
		view := adminActiveRequestView{ActiveRequest: item}
		if nick := nicknames[item.UseID]; nick != "" {
			view.ProjectNickname = nick
		} else if nick := nicknames[item.ExpressProject]; nick != "" {
			view.ProjectNickname = nick
		}
		if item.DiscordUserID != "" {
			if info, ok := dcDisplay[item.DiscordUserID]; ok {
				view.DiscordDisplayName = discordDisplayName(info.Username, info.GlobalName, info.GuildNick, info.DiscordUserID)
				view.DiscordUsername = info.Username
			} else if u, ok := discordUserMap[item.DiscordUserID]; ok {
				view.DiscordDisplayName = discordDisplayName(u.Username, u.GlobalName, u.GuildNick, u.DiscordUserID)
				view.DiscordUsername = u.Username
			}
		}
		activeViews = append(activeViews, recordTraceIdentityActiveView{
			adminActiveRequestView: view,
			IPBlocked:              checkIPBlocked(item.ClientIP),
		})
	}

	recordViews := make([]recordTraceIdentityRecordView, 0, len(rawRecords))
	for _, rec := range rawRecords {
		mapped := toTraceUsageRecord(rec)
		dcName := ""
		dcUser := ""
		if rec.DiscordUserID != "" {
			if info, ok := dcDisplay[rec.DiscordUserID]; ok {
				dcName = discordDisplayName(info.Username, info.GlobalName, info.GuildNick, info.DiscordUserID)
				dcUser = info.Username
			} else if u, ok := discordUserMap[rec.DiscordUserID]; ok {
				dcName = discordDisplayName(u.Username, u.GlobalName, u.GuildNick, u.DiscordUserID)
				dcUser = u.Username
			}
		}
		recordViews = append(recordViews, recordTraceIdentityRecordView{
			recordTraceUsageRecord: mapped,
			ProjectNickname:        nicknames[rec.UseID],
			DiscordDisplayName:     dcName,
			DiscordUsername:        dcUser,
			IPBlocked:              checkIPBlocked(rec.ClientIP),
		})
	}

	resolvedMode := params.Mode
	if resolvedMode == traceModeAuto {
		if directProjectHit || (len(matchedProjects) > 0 && len(matchedDiscordUsers) == 0) {
			resolvedMode = traceModeProjectID
		} else {
			resolvedMode = traceModeNickname
		}
	}

	found := len(matchedProjects) > 0 || len(matchedDiscordUsers) > 0 || len(activeViews) > 0 || summary.Total > 0 || total > 0 || dcEventTotal > 0
	message := ""
	if !found {
		message = "未查询到匹配的项目 ID、项目昵称、Discord 用户或关联请求记录"
	}

	return recordTraceIdentityResponse{
		OK:      true,
		Found:   found,
		Kind:    traceKindIdentity,
		Message: message,
		Query:   buildTraceListQuery(params, resolvedMode, effRange, effFrom, effTo),
		IdentitySummary: recordTraceIdentitySummary{
			MatchedProjects:     matchedProjects,
			MatchedDiscordUsers: matchedDiscordUsers,
			RecentIPs:           recentIPs,
			Stats:               traceStatsFromSummary(summary),
		},
		ActiveRequests:    activeViews,
		Records:           recordViews,
		Total:             total,
		Limit:             params.Limit,
		Offset:            params.Offset,
		DiscordEvents:     dcEvents,
		DiscordEventTotal: dcEventTotal,
	}, http.StatusOK, ""
}

// parseRecordTraceParams 解析并校验追踪查询参数，支持全量模式与通用组合筛选条。
func parseRecordTraceParams(r *http.Request) (recordTraceParams, string) {
	if r == nil || r.URL == nil {
		return recordTraceParams{}, "缺少查询参数"
	}
	qValues := r.URL.Query()
	recordIDRaw := strings.TrimSpace(qValues.Get("record_id"))
	reqIDRaw := strings.TrimSpace(qValues.Get("req_id"))
	qRaw := strings.TrimSpace(qValues.Get("q"))
	modeRaw := strings.ToLower(strings.TrimSpace(qValues.Get("mode")))

	rangeRaw := strings.ToLower(strings.TrimSpace(qValues.Get("range")))
	switch rangeRaw {
	case "", "1h", "24h", "7d", "30d", "all":
	default:
		return recordTraceParams{}, "range 仅支持 1h、24h、7d、30d 或 all"
	}
	var fromTS, toTS int64
	if rawFrom := strings.TrimSpace(qValues.Get("from_ts")); rawFrom != "" {
		n, err := strconv.ParseInt(rawFrom, 10, 64)
		if err != nil || n < 0 {
			return recordTraceParams{}, "from_ts 必须为非负整数时间戳"
		}
		fromTS = n
	}
	if rawTo := strings.TrimSpace(qValues.Get("to_ts")); rawTo != "" {
		n, err := strconv.ParseInt(rawTo, 10, 64)
		if err != nil || n < 0 {
			return recordTraceParams{}, "to_ts 必须为非负整数时间戳"
		}
		toTS = n
	}
	if fromTS > 0 && toTS > 0 && toTS < fromTS {
		return recordTraceParams{}, "to_ts 不能早于 from_ts"
	}

	outcomeRaw := strings.ToLower(strings.TrimSpace(qValues.Get("outcome")))
	switch outcomeRaw {
	case "", "failed", "upstream_failed", "intercepted", "canceled":
	default:
		return recordTraceParams{}, "outcome 仅支持 failed、upstream_failed、intercepted 或 canceled"
	}
	onlyFailed := parseGatewayBlockBoolParam(qValues.Get("only_failed"))
	includeNoise := parseGatewayBlockBoolParam(qValues.Get("include_noise"))

	statusCode := 0
	if rawStatus := strings.TrimSpace(qValues.Get("status_code")); rawStatus != "" {
		n, err := strconv.Atoi(rawStatus)
		if err != nil || n < 100 || n > 599 {
			return recordTraceParams{}, "status_code 必须为 100–599 之间的 HTTP 状态码"
		}
		statusCode = n
	}

	modelRaw := strings.TrimSpace(qValues.Get("model"))
	if modelRaw != "" && !isValidTraceQueryText(modelRaw) {
		return recordTraceParams{}, "model 筛选关键词格式无效：不能包含控制字符或超过 128 字符"
	}
	errorQRaw := strings.TrimSpace(qValues.Get("error_q"))
	if errorQRaw != "" && !isValidTraceQueryText(errorQRaw) {
		return recordTraceParams{}, "error_q 筛选关键词格式无效：不能包含控制字符或超过 128 字符"
	}

	limit := traceDefaultLimit
	if rawLimit := strings.TrimSpace(qValues.Get("limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n <= 0 {
			return recordTraceParams{}, "limit 必须为正整数"
		}
		limit = min(n, traceMaxLimit)
	}
	offset := 0
	if rawOffset := strings.TrimSpace(qValues.Get("offset")); rawOffset != "" {
		n, err := strconv.Atoi(rawOffset)
		if err != nil || n < 0 {
			return recordTraceParams{}, "offset 必须为非负整数"
		}
		offset = n
	}

	hasFilters := rangeRaw != "" || fromTS > 0 || toTS > 0 ||
		outcomeRaw != "" || onlyFailed ||
		statusCode > 0 || modelRaw != "" || errorQRaw != ""

	base := recordTraceParams{
		Raw:          qRaw,
		Range:        rangeRaw,
		FromTS:       fromTS,
		ToTS:         toTS,
		Outcome:      outcomeRaw,
		OnlyFailed:   onlyFailed,
		StatusCode:   statusCode,
		Model:        modelRaw,
		ErrorQ:       errorQRaw,
		IncludeNoise: includeNoise,
		HasFilters:   hasFilters,
		Limit:        limit,
		Offset:       offset,
	}

	if recordIDRaw != "" {
		id, ok := parsePositiveRecordID(recordIDRaw)
		if !ok {
			return recordTraceParams{}, "record_id 必须为正整数（如 12345 或 #12345）"
		}
		base.Raw = recordIDRaw
		base.Mode = traceModeRecordID
		base.Explicit = true
		base.RecordID = id
		return base, ""
	}
	if reqIDRaw != "" {
		if !isValidTraceReqID(reqIDRaw) {
			return recordTraceParams{}, "req_id 格式无效：不能为空白、包含控制字符或超过 128 字符"
		}
		base.Raw = reqIDRaw
		base.Mode = traceModeReqID
		base.Explicit = true
		base.ReqID = reqIDRaw
		return base, ""
	}

	if modeRaw == "" {
		modeRaw = traceModeAuto
	}
	switch modeRaw {
	case traceModeAuto, traceModeRecordID, traceModeReqID, traceModeProjectID, traceModeNickname,
		traceModeIP, traceModeNode, traceModeGlobal:
	default:
		return recordTraceParams{}, "mode 仅支持 auto、record_id、req_id、project_id、nickname、ip、node 或 global"
	}

	base.Mode = modeRaw
	base.Explicit = modeRaw != traceModeAuto

	if modeRaw == traceModeGlobal {
		if qRaw != "" && !isValidTraceQueryText(qRaw) {
			return recordTraceParams{}, "查询参数格式无效：不能包含控制字符，且长度不能超过 128"
		}
		return base, ""
	}

	if qRaw == "" {
		if modeRaw == traceModeAuto && hasFilters {
			base.Mode = traceModeGlobal
			return base, ""
		}
		return recordTraceParams{}, "请提供查询参数 q、record_id、req_id 或至少一项筛选条件"
	}
	if !isValidTraceQueryText(qRaw) {
		return recordTraceParams{}, "查询参数格式无效：不能包含控制字符，且长度不能超过 128"
	}

	switch modeRaw {
	case traceModeRecordID:
		id, ok := parsePositiveRecordID(qRaw)
		if !ok {
			return recordTraceParams{}, "记录编号必须为正整数（如 12345 或 #12345）"
		}
		base.RecordID = id
		return base, ""
	case traceModeReqID:
		if !isValidTraceReqID(qRaw) {
			return recordTraceParams{}, "req_id 格式无效：不能包含空白或控制字符，且长度不能超过 128"
		}
		base.ReqID = qRaw
		return base, ""
	case traceModeProjectID:
		if !isValidTraceReqID(qRaw) {
			return recordTraceParams{}, "项目 ID 不能包含空白或控制字符"
		}
		return base, ""
	case traceModeNickname, traceModeNode:
		return base, ""
	case traceModeIP:
		target, ok, errMsg := parseTraceIPTarget(qRaw)
		if !ok {
			return recordTraceParams{}, errMsg
		}
		base.IPTarget = target
		return base, ""
	default: // auto
		if strings.HasPrefix(qRaw, "#") {
			id, ok := parsePositiveRecordID(qRaw)
			if !ok {
				return recordTraceParams{}, "记录编号格式无效：# 后必须为正整数"
			}
			base.Mode = traceModeRecordID
			base.RecordID = id
			return base, ""
		}
		if strings.HasPrefix(qRaw, "-") && len(qRaw) > 1 && isAllASCIIDigits(qRaw[1:]) {
			return recordTraceParams{}, "记录编号必须为正整数"
		}
		if isAllASCIIDigits(qRaw) {
			id, err := strconv.ParseInt(qRaw, 10, 64)
			if err == nil {
				if id <= 0 {
					return recordTraceParams{}, "记录编号必须为正整数"
				}
				base.Mode = traceModeRecordID
				base.RecordID = id
				return base, ""
			}
			if errors.Is(err, strconv.ErrRange) {
				base.Mode = traceModeReqID
				base.ReqID = qRaw
				return base, ""
			}
			return recordTraceParams{}, "记录编号格式无效"
		}
		if isHex24(qRaw) {
			base.Mode = traceModeReqID
			base.ReqID = qRaw
			return base, ""
		}
		if target, ok, ipErr := parseTraceIPTarget(qRaw); ok {
			base.Mode = traceModeIP
			base.IPTarget = target
			return base, ""
		} else if ipErr == errTraceFullNetworkCIDR {
			return recordTraceParams{}, ipErr
		}
		base.Mode = traceModeAuto
		return base, ""
	}
}

func isValidTraceQueryText(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > traceMaxQueryLen {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func isHex24(s string) bool {
	if len(s) != 24 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

func parsePositiveRecordID(raw string) (int64, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "#")
	if s == "" || !isAllASCIIDigits(s) {
		return 0, false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isValidTraceReqID(s string) bool {
	if s == "" || len(s) > traceMaxQueryLen {
		return false
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func findActiveRequestByQuery(list []stats.ActiveRequest, mode string, recordID int64, reqID string) *stats.ActiveRequest {
	for i := range list {
		if mode == traceModeRecordID {
			if recordID > 0 && list[i].RecordID == recordID {
				cp := list[i]
				return &cp
			}
		} else if reqID != "" && list[i].ReqID == reqID {
			cp := list[i]
			return &cp
		}
	}
	return nil
}

func findActiveRequestByResolved(list []stats.ActiveRequest, recordID int64, reqID string) *stats.ActiveRequest {
	for i := range list {
		if (recordID > 0 && list[i].RecordID == recordID) || (reqID != "" && list[i].ReqID == reqID) {
			cp := list[i]
			return &cp
		}
	}
	return nil
}

func toTraceUsageRecord(rec db.UsageRecord) recordTraceUsageRecord {
	return recordTraceUsageRecord{
		ID:                    rec.ID,
		TS:                    rec.TS,
		StartedAt:             calcRecordStartedAt(rec.TS, rec.TotalMs),
		ReqID:                 rec.ReqID,
		Model:                 rec.Model,
		RequestedModel:        rec.RequestedModel,
		Family:                rec.Family,
		APIKeyName:            rec.APIKeyName,
		UseID:                 rec.UseID,
		DiscordUserID:         rec.DiscordUserID,
		ClientIP:              rec.ClientIP,
		NodeName:              rec.NodeName,
		NodeURI:               rec.NodeURI,
		Streaming:             rec.Streaming,
		ResponseMode:          rec.ResponseMode,
		AntiTruncate:          rec.AntiTruncate,
		AntiTruncateTransport: rec.AntiTruncateTransport,
		ToolTransportAudit:    rec.ToolTransportAudit,
		AuditFields:           parseAuditFieldsMap(rec.ToolTransportAudit),
		Integrity:             rec.Integrity,
		Success:               rec.Success,
		LocalIntercept:        rec.LocalIntercept,
		StatusCode:            rec.StatusCode,
		ErrorReason:           rec.ErrorReason,
		PromptTokens:          rec.PromptTokens,
		CandidatesTokens:      rec.CandidatesTokens,
		TotalTokens:           rec.TotalTokens,
		TotalMs:               rec.TotalMs,
		TTFBMs:                rec.TTFBMs,
		UpstreamTTFBMs:        rec.UpstreamTTFBMs,
		AttemptTTFBMs:         rec.AttemptTTFBMs,
		OutputMs:              rec.OutputMs,
		FinishReason:          rec.FinishReason,
		ContinuationTriggered: rec.ContinuationTriggered,
		ContinuationSegments:  rec.ContinuationSegments,
		RateLimits:            rec.RateLimits,
		Channel:               rec.Channel,
		UsageSource:           rec.UsageSource,
		CachedTokens:          rec.CachedTokens,
		ThoughtTokens:         rec.ThoughtTokens,
		ToolInputTokens:       rec.ToolInputTokens,
		UsageMetadata:         rec.UsageMetadata,
		CostUSD:               rec.CostUSD,
		CostDetails:           rec.CostDetails,
		CostCNY:               rec.CostCNY,
		ExchangeRate:          rec.ExchangeRate,
		PersonalDirect:        rec.PersonalDirect,
	}
}

func parseAuditFieldsMap(raw string) map[string]any {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "{") {
		return map[string]any{}
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || parsed == nil {
		return map[string]any{}
	}
	return parsed
}

func (adm *AdminHandler) resolveTraceIdentity(
	ctx context.Context,
	store *db.UsageStore,
	rec *recordTraceUsageRecord,
	active *stats.ActiveRequest,
) recordTraceIdentity {
	var out recordTraceIdentity

	if rec != nil && strings.TrimSpace(rec.DiscordUserID) != "" {
		out.DiscordUserID = strings.TrimSpace(rec.DiscordUserID)
	} else if active != nil && strings.TrimSpace(active.DiscordUserID) != "" {
		out.DiscordUserID = strings.TrimSpace(active.DiscordUserID)
	}

	if rec != nil && strings.TrimSpace(rec.ClientIP) != "" {
		out.ClientIP = strings.TrimSpace(rec.ClientIP)
	} else if active != nil && strings.TrimSpace(active.ClientIP) != "" {
		out.ClientIP = strings.TrimSpace(active.ClientIP)
	}
	if out.ClientIP != "" {
		out.IPBlocked = adm.isIPCurrentlyBlocked(ctx, out.ClientIP)
	}

	out.ProjectID = extractTraceProjectID(rec, active)
	if store == nil {
		return out
	}

	queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	if out.ProjectID != "" {
		if nicknames, err := store.ProjectNicknamesByIDs(queryCtx, []string{out.ProjectID}); err == nil {
			out.ProjectNickname = nicknames[out.ProjectID]
		}
	}
	if out.DiscordUserID != "" {
		if user, found, err := store.GetDiscordUser(queryCtx, out.DiscordUserID); err == nil && found {
			now := time.Now().Unix()
			out.DiscordUser = &recordTraceDiscordUser{
				DiscordUserID:   user.DiscordUserID,
				Username:        user.Username,
				GlobalName:      user.GlobalName,
				GuildNick:       user.GuildNick,
				Status:          user.Status,
				EffectiveStatus: user.EffectiveStatus(now),
				DenyReason:      user.DenyReason,
				Note:            user.Note,
				VerifiedAt:      user.VerifiedAt,
				ExpiresAt:       user.ExpiresAt,
				LastSeenAt:      user.LastSeenAt,
			}
		}
	}
	return out
}

func extractTraceProjectID(rec *recordTraceUsageRecord, active *stats.ActiveRequest) string {
	candidates := []string{}
	if rec != nil {
		candidates = append(candidates, rec.UseID)
		if rec.AuditFields != nil {
			if s, ok := rec.AuditFields["successful_express_project"].(string); ok {
				candidates = append(candidates, s)
			}
			if s, ok := rec.AuditFields["last_express_project"].(string); ok {
				candidates = append(candidates, s)
			}
		}
	}
	if active != nil {
		candidates = append(candidates, active.UseID, active.ExpressProject)
	}
	for _, raw := range candidates {
		v := strings.TrimSpace(raw)
		if v != "" && !strings.EqualFold(v, "anonymous") {
			return v
		}
	}
	return ""
}

func resolveTraceReferenceTS(
	rec *recordTraceUsageRecord,
	active *stats.ActiveRequest,
	httpLogs []recordTraceHTTPLogItem,
	raceLogs []db.RaceLogRecord,
) int64 {
	if rec != nil && rec.TS > 0 {
		return rec.TS
	}
	if active != nil {
		if active.StartedAt > 0 {
			return active.StartedAt
		}
		return time.Now().Unix()
	}
	for _, item := range httpLogs {
		if item.TS > 0 {
			return item.TS
		}
	}
	for _, item := range raceLogs {
		if item.TS > 0 {
			return item.TS
		}
	}
	return 0
}

type runtimeLogScanOptions struct {
	maxLineBytes     int
	maxScanBytes     int64
	maxMatches       int
	maxLineTextBytes int
	now              time.Time
}

func defaultRuntimeLogScanOptions() runtimeLogScanOptions {
	return runtimeLogScanOptions{
		maxLineBytes:     runtimeLogMaxLineBytes,
		maxScanBytes:     runtimeLogMaxScanBytes,
		maxMatches:       runtimeLogMaxMatches,
		maxLineTextBytes: runtimeLogMaxLineTextLen,
		now:              tz.Now(),
	}
}

func (adm *AdminHandler) traceConfigProvider() config.ConfigProvider {
	if adm == nil {
		return nil
	}
	if adm.cfg != nil {
		return adm.cfg
	}
	return adm.deps.Cfg
}

// resolveTraceLogDir 优先定位配置目录同级 logs 目录，不存在时回退至当前工作目录 logs。
func (adm *AdminHandler) resolveTraceLogDir() string {
	if cfg := adm.traceConfigProvider(); cfg != nil {
		if cfgDir := strings.TrimSpace(cfg.ConfigDir()); cfgDir != "" {
			candidate := filepath.Join(filepath.Dir(cfgDir), "logs")
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				return candidate
			}
		}
	}
	if info, err := os.Stat("logs"); err == nil && info.IsDir() {
		return "logs"
	}
	return ""
}

func (adm *AdminHandler) scanTraceRuntimeLogs(
	ctx context.Context,
	reqID string,
	recordID int64,
	refTS int64,
	inFlight bool,
) recordTraceRuntimeLogs {
	logDir := adm.resolveTraceLogDir()
	if logDir == "" {
		return recordTraceRuntimeLogs{
			Matched:      []recordTraceRuntimeLogLine{},
			ScannedFiles: []string{},
			Truncated:    false,
			Note:         "未找到运行日志目录",
		}
	}
	return scanRuntimeLogsInDir(ctx, logDir, reqID, recordID, refTS, inFlight, defaultRuntimeLogScanOptions())
}

func scanRuntimeLogsInDir(
	ctx context.Context,
	logDir string,
	reqID string,
	recordID int64,
	refTS int64,
	inFlight bool,
	opts runtimeLogScanOptions,
) recordTraceRuntimeLogs {
	out := recordTraceRuntimeLogs{
		Matched:      []recordTraceRuntimeLogLine{},
		ScannedFiles: []string{},
	}
	if opts.maxLineBytes <= 0 {
		opts.maxLineBytes = runtimeLogMaxLineBytes
	}
	if opts.maxScanBytes <= 0 {
		opts.maxScanBytes = runtimeLogMaxScanBytes
	}
	if opts.maxMatches <= 0 {
		opts.maxMatches = runtimeLogMaxMatches
	}
	if opts.maxLineTextBytes <= 0 {
		opts.maxLineTextBytes = runtimeLogMaxLineTextLen
	}
	if opts.now.IsZero() {
		opts.now = tz.Now()
	}

	reqID = strings.TrimSpace(reqID)
	if reqID == "" && recordID <= 0 {
		out.Note = "缺少可用的 req_id 或记录编号，已跳过运行日志扫描"
		return out
	}

	files, err := selectRuntimeLogFiles(logDir, refTS, inFlight, opts.now)
	if err != nil {
		out.Note = "读取运行日志目录失败"
		return out
	}
	if len(files) == 0 {
		out.Note = "目标时间窗口内未找到可扫描的运行日志文件"
		return out
	}

	matcher := buildRuntimeLogMatcher(reqID, recordID)
	var scannedBytes int64
	notes := []string{}

	for _, fileName := range files {
		if ctx.Err() != nil {
			out.Truncated = true
			notes = append(notes, "请求已取消，提前结束运行日志扫描")
			break
		}
		if len(out.Matched) >= opts.maxMatches {
			out.Truncated = true
			notes = append(notes, fmt.Sprintf("已达到最多 %d 条运行日志命中上限", opts.maxMatches))
			break
		}
		remaining := opts.maxScanBytes - scannedBytes
		if remaining <= 0 {
			out.Truncated = true
			notes = append(notes, "已达到单次查询运行日志总扫描字节上限，后续日志文件已跳过")
			break
		}

		out.ScannedFiles = append(out.ScannedFiles, fileName)
		res := scanSingleRuntimeLogFile(ctx, filepath.Join(logDir, fileName), fileName, matcher, remaining, opts, &out.Matched)
		scannedBytes += res.bytesRead
		if res.hitMatchLimit {
			out.Truncated = true
			notes = append(notes, fmt.Sprintf("已达到最多 %d 条运行日志命中上限", opts.maxMatches))
			break
		}
		if res.hitByteLimit {
			out.Truncated = true
			notes = append(notes, "已达到单次查询运行日志总扫描字节上限，部分日志内容未扫描")
			break
		}
		if res.hitCanceled {
			out.Truncated = true
			notes = append(notes, "请求已取消，提前结束运行日志扫描")
			break
		}
		if res.note != "" {
			out.Truncated = true
			notes = append(notes, res.note)
		}
	}

	out.Note = strings.Join(notes, "；")
	return out
}

type logFileCandidate struct {
	name    string
	modTime int64
}

// selectRuntimeLogFiles 按配置时区与记录时间戳优先锁定目标日期 ±1 天的 gpp-YYYY-MM-DD.log，
// 同时兼容目录中可能残留的历史 logs_latest.log；
// 若无时间戳，则按修改时间优先选取最近 3 个日志文件（当日 gpp-YYYY-MM-DD.log 优先）。
func selectRuntimeLogFiles(logDir string, refTS int64, inFlight bool, now time.Time) ([]string, error) {
	entries, err := os.ReadDir(logDir)
	if err != nil {
		return nil, err
	}
	available := make(map[string]int64, len(entries))
	allLogs := make([]logFileCandidate, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".log") {
			continue
		}
		var modUnix int64
		if info, infoErr := entry.Info(); infoErr == nil {
			modUnix = info.ModTime().UnixNano()
		}
		available[name] = modUnix
		allLogs = append(allLogs, logFileCandidate{name: name, modTime: modUnix})
	}
	if len(available) == 0 {
		return nil, nil
	}

	loc := tz.Location()
	nowLocal := now.In(loc)
	todayLog := fmt.Sprintf("gpp-%s.log", nowLocal.Format("2006-01-02"))

	if refTS > 0 {
		refTime := time.Unix(refTS, 0).In(loc)
		day0 := fmt.Sprintf("gpp-%s.log", refTime.Format("2006-01-02"))
		dayPrev := fmt.Sprintf("gpp-%s.log", refTime.AddDate(0, 0, -1).Format("2006-01-02"))
		dayNext := fmt.Sprintf("gpp-%s.log", refTime.AddDate(0, 0, 1).Format("2006-01-02"))

		var order []string
		if inFlight && todayLog != day0 {
			order = []string{todayLog, day0, dayPrev, dayNext, "logs_latest.log"}
		} else {
			order = []string{day0, dayPrev, dayNext, "logs_latest.log"}
		}
		selected := make([]string, 0, len(order))
		seen := make(map[string]struct{}, len(order))
		for _, name := range order {
			if _, exists := available[name]; !exists {
				continue
			}
			if _, dup := seen[name]; dup {
				continue
			}
			seen[name] = struct{}{}
			selected = append(selected, name)
		}
		return selected, nil
	}

	// 无参考时间戳时，优先当日 gpp-YYYY-MM-DD.log，其余按修改时间降序凑足最近 3 个文件（兼容遗留 logs_latest.log）。
	slices.SortFunc(allLogs, func(a, b logFileCandidate) int {
		if c := cmp.Compare(b.modTime, a.modTime); c != 0 {
			return c
		}
		return cmp.Compare(b.name, a.name)
	})
	selected := make([]string, 0, runtimeLogRecentFileCap)
	seen := make(map[string]struct{}, runtimeLogRecentFileCap)
	if _, exists := available[todayLog]; exists {
		selected = append(selected, todayLog)
		seen[todayLog] = struct{}{}
	}
	for _, item := range allLogs {
		if len(selected) >= runtimeLogRecentFileCap {
			break
		}
		if _, dup := seen[item.name]; dup {
			continue
		}
		seen[item.name] = struct{}{}
		selected = append(selected, item.name)
	}
	return selected, nil
}

type singleFileScanResult struct {
	bytesRead     int64
	hitMatchLimit bool
	hitByteLimit  bool
	hitCanceled   bool
	note          string
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func scanSingleRuntimeLogFile(
	ctx context.Context,
	fullPath string,
	fileName string,
	matcher func(string) bool,
	budgetBytes int64,
	opts runtimeLogScanOptions,
	matched *[]recordTraceRuntimeLogLine,
) singleFileScanResult {
	f, err := os.Open(fullPath)
	if err != nil {
		return singleFileScanResult{note: fmt.Sprintf("打开日志文件 %s 失败", fileName)}
	}
	defer func() { _ = f.Close() }()

	var fileSize int64
	if info, statErr := f.Stat(); statErr == nil {
		fileSize = info.Size()
	}

	cr := &countingReader{r: io.LimitReader(f, budgetBytes)}
	scanner := bufio.NewScanner(cr)
	initCap := min(64*1024, opts.maxLineBytes)
	scanner.Buffer(make([]byte, 0, initCap), opts.maxLineBytes)

	lineNo := 0
	for scanner.Scan() {
		lineNo++
		if lineNo&0xfff == 0 && ctx.Err() != nil {
			return singleFileScanResult{bytesRead: cr.n, hitCanceled: true}
		}
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" || !matcher(line) {
			continue
		}
		if len(*matched) >= opts.maxMatches {
			return singleFileScanResult{bytesRead: cr.n, hitMatchLimit: true}
		}
		*matched = append(*matched, recordTraceRuntimeLogLine{
			File:       fileName,
			LineNumber: lineNo,
			Text:       truncateUTF8Text(line, opts.maxLineTextBytes),
		})
	}

	res := singleFileScanResult{bytesRead: cr.n}
	if scanErr := scanner.Err(); scanErr != nil {
		if errors.Is(scanErr, bufio.ErrTooLong) {
			res.note = fmt.Sprintf("日志文件 %s 存在超过单行缓冲上限的超长行，已跳过剩余内容", fileName)
		} else {
			res.note = fmt.Sprintf("读取日志文件 %s 时发生错误", fileName)
		}
	}
	if fileSize > budgetBytes && cr.n >= budgetBytes {
		res.hitByteLimit = true
	}
	return res
}

func buildRuntimeLogMatcher(reqID string, recordID int64) func(string) bool {
	if reqID != "" {
		return func(line string) bool {
			return strings.Contains(line, reqID)
		}
	}
	idStr := strconv.FormatInt(recordID, 10)
	patterns := []string{
		"record_id=" + idStr,
		`"record_id":` + idStr,
		`"record_id": ` + idStr,
		"record=" + idStr,
		"记录#" + idStr,
		"编号#" + idStr,
		"#" + idStr,
	}
	return func(line string) bool {
		for _, pat := range patterns {
			if matchTokenWithDigitBoundary(line, pat, pat[0] == '#') {
				return true
			}
		}
		return false
	}
}

// matchTokenWithDigitBoundary 检查 line 中是否存在 pat，且紧随其后的字符不是数字；
// 当 requireNonAlnumBefore 为 true 时，还要求起始位置前一字符不是 ASCII 字母或数字，降低 #123 误报。
func matchTokenWithDigitBoundary(line, pat string, requireNonAlnumBefore bool) bool {
	start := 0
	for start < len(line) {
		idx := strings.Index(line[start:], pat)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(pat)
		afterOK := end >= len(line) || line[end] < '0' || line[end] > '9'
		beforeOK := true
		if requireNonAlnumBefore && pos > 0 {
			prev := line[pos-1]
			if (prev >= '0' && prev <= '9') || (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') {
				beforeOK = false
			}
		}
		if beforeOK && afterOK {
			return true
		}
		start = pos + 1
	}
	return false
}

// truncateUTF8Text 按字节上限安全截断字符串，避免从多字节 UTF-8 字符中间切开。
func truncateUTF8Text(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "...(已截断)"
}
