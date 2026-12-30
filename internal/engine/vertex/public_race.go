package vertex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

type publicRaceKey struct{}
type publicRotationKey struct{}

var publicSeqBuckets = struct {
	mu      sync.Mutex
	cursors map[string]uint64
}{
	cursors: make(map[string]uint64),
}

var publicContinueBuckets = struct {
	mu      sync.Mutex
	cursors map[string]*atomic.Uint64
}{
	cursors: make(map[string]*atomic.Uint64),
}

func nextPublicSequentialStart(project string, count int) int {
	if count <= 1 {
		return 0
	}
	publicSeqBuckets.mu.Lock()
	defer publicSeqBuckets.mu.Unlock()
	if len(publicSeqBuckets.cursors) >= 8192 {
		if _, exists := publicSeqBuckets.cursors[project]; !exists {
			clear(publicSeqBuckets.cursors)
		}
	}
	cur := publicSeqBuckets.cursors[project]
	publicSeqBuckets.cursors[project] = cur + 1
	return int(cur % uint64(count))
}

func nextPublicContinueIndex(bucketKey string, count int) int {
	if count <= 1 {
		return 0
	}
	publicContinueBuckets.mu.Lock()
	counter, exists := publicContinueBuckets.cursors[bucketKey]
	if !exists {
		if len(publicContinueBuckets.cursors) >= 8192 {
			clear(publicContinueBuckets.cursors)
		}
		counter = &atomic.Uint64{}
		publicContinueBuckets.cursors[bucketKey] = counter
	}
	publicContinueBuckets.mu.Unlock()
	cur := counter.Add(1) - 1
	return int(cur % uint64(count))
}

type PublicRace struct {
	Project                string
	Adjust                 bool
	ClientHeaders          http.Header
	mu                     sync.Mutex
	rotation               string
	lastIndex              int
	accounts               []PublicAccount
	sessions               map[string]*express.PublicSession
	pool                   *express.PublicPool
	route                  *express.RequestRoute
	requestID              string
	next                   int
	locations              []string
	nextLocation           int
	closed                 bool
	attempts               int
	lastProject, lastGroup string
	lastNodeName           string
}
type PublicAccount struct {
	ProjectID string `json:"project_id"`
	Key       string `json:"-"`
}

// WithPublicProjectRotation 在上下文中指定公开请求的项目轮询方式（random_start | random | sequential | continue）。
func WithPublicProjectRotation(ctx context.Context, rotation string) context.Context {
	norm := config.NormalizeProjectRotation(rotation)
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = context.WithValue(ctx, publicRotationKey{}, norm)
	if p := PublicRaceFrom(ctx); p != nil {
		p.mu.Lock()
		prev := p.rotation
		p.rotation = norm
		if p.attempts == 0 && prev != norm && len(p.accounts) > 0 {
			switch norm {
			case config.ProjectRotationSequential:
				p.next = nextPublicSequentialStart(p.Project, len(p.accounts))
			case config.ProjectRotationContinue:
				p.next = 0
			case config.ProjectRotationRandomStart, config.ProjectRotationRandom:
				if len(p.accounts) > 1 {
					p.next = rand.IntN(len(p.accounts))
				} else {
					p.next = 0
				}
			}
		}
		p.mu.Unlock()
	}
	return ctx
}

// WithPublicAccounts 为公开请求绑定项目凭据列表与共享节点池，按配置的轮询方式轮换凭据组。
func WithPublicAccounts(ctx context.Context, accounts []PublicAccount, adjust bool, pool *express.PublicPool, locations ...[]string) (context.Context, func()) {
	rot := config.DefaultProjectRotation
	if ctx != nil {
		if v, ok := ctx.Value(publicRotationKey{}).(string); ok && v != "" {
			rot = config.NormalizeProjectRotation(v)
		}
	}
	projectID := ""
	if len(accounts) > 0 {
		projectID = accounts[0].ProjectID
	}
	p := &PublicRace{
		Project:   projectID,
		Adjust:    adjust,
		rotation:  rot,
		lastIndex: -1,
		accounts:  append([]PublicAccount(nil), accounts...),
		sessions:  map[string]*express.PublicSession{},
		pool:      pool,
		requestID: RequestIDFromContext(ctx),
	}
	switch rot {
	case config.ProjectRotationSequential:
		p.next = nextPublicSequentialStart(p.Project, len(accounts))
	case config.ProjectRotationContinue:
		p.next = 0
	default:
		if len(accounts) > 1 {
			p.next = rand.IntN(len(accounts))
		}
	}
	if len(locations) > 0 {
		p.locations = append([]string(nil), locations[0]...)
		if len(p.locations) > 1 {
			p.nextLocation = rand.IntN(len(p.locations))
		}
	}
	return context.WithValue(ctx, publicRaceKey{}, p), p.close
}
func (p *PublicRace) RecordExitSuccess(uri string, at int64) {
	if p.pool != nil {
		p.pool.RecordExitSuccess(uri, at)
	}
}

// IsDirect 返回当前公开请求是否使用服务器直连模式。
func (p *PublicRace) IsDirect() bool {
	return p != nil && p.pool != nil && p.pool.IsDirect()
}

// CredentialCount 返回当前公开请求携带的可轮询项目凭据组数。
func (p *PublicRace) CredentialCount() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.accounts)
}

func PublicCredentialCount(ctx context.Context) int {
	return PublicRaceFrom(ctx).CredentialCount()
}

func (p *PublicRace) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for _, session := range p.sessions {
		session.Close()
	}
	if p.route != nil {
		p.route.Close()
	}
}
func (p *PublicRace) nextAccount() (config.ExpressRaceAccount, ExpressRaceOpener, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return config.ExpressRaceAccount{}, nil, "", context.Canceled
	}
	if len(p.accounts) == 0 {
		return config.ExpressRaceAccount{}, nil, "", errors.New("no public accounts configured")
	}
	n := len(p.accounts)
	var index int
	switch p.rotation {
	case config.ProjectRotationRandom:
		if n <= 1 {
			index = 0
		} else if p.attempts > 0 && p.lastIndex >= 0 && p.lastIndex < n {
			r := rand.IntN(n - 1)
			if r >= p.lastIndex {
				r++
			}
			index = r
		} else {
			index = rand.IntN(n)
		}
		p.next = (index + 1) % n
	case config.ProjectRotationContinue:
		index = nextPublicContinueIndex(p.Project, n)
		p.next = (index + 1) % n
	default:
		index = p.next % n
		p.next = (index + 1) % n
	}
	p.lastIndex = index
	p.attempts++
	location := ""
	if len(p.locations) > 0 {
		location = p.locations[p.nextLocation]
		p.nextLocation = (p.nextLocation + 1) % len(p.locations)
	}
	a := p.accounts[index]
	session := p.sessions[a.ProjectID]
	if session == nil {
		if p.route == nil {
			p.route = p.pool.NewRequestRoute(p.requestID, p.Project)
		}
		session = p.pool.NewRequestSession(a.ProjectID, p.route)
		p.sessions[a.ProjectID] = session
	}
	return config.ExpressRaceAccount{ProjectID: a.ProjectID, APIKey: a.Key, ID: fmt.Sprint(index + 1)}, session, location, nil
}
func (p *PublicRace) progress(reqID, group string, _ int, projects ...string) {
	p.mu.Lock()
	attempts := p.attempts
	if len(projects) > 0 {
		p.lastProject = projects[0]
		p.lastGroup = group
		if len(projects) > 1 {
			p.lastNodeName = projects[1]
		}
	}
	p.mu.Unlock()
	stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
		a.ExpressAttempts = attempts
		a.ExpressGroup = group
	})
}
func PublicCredentialAttempt(ctx context.Context) (string, string) {
	p := PublicRaceFrom(ctx)
	if p == nil {
		return "", ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastProject, p.lastGroup
}
func PublicCredentialProjects(ctx context.Context) []string {
	p := PublicRaceFrom(ctx)
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, a := range p.accounts {
		out = append(out, a.ProjectID)
	}
	return out
}
func (p *PublicRace) redact(value string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, a := range p.accounts {
		if a.Key != "" {
			value = strings.ReplaceAll(value, a.Key, "[REDACTED]")
		}
	}
	return redactContinuationTokenFields(value)
}

func PublicRaceFrom(ctx context.Context) *PublicRace {
	p, _ := ctx.Value(publicRaceKey{}).(*PublicRace)
	return p
}
func PublicRoutingAudit(ctx context.Context) any {
	p := PublicRaceFrom(ctx)
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []express.ProjectDiscovery
	seen := map[string]bool{}
	for _, a := range p.accounts {
		if seen[a.ProjectID] {
			continue
		}
		seen[a.ProjectID] = true
		if session := p.sessions[a.ProjectID]; session != nil {
			out = append(out, session.Discoveries()...)
		}
	}
	return out
}
func publicRaceError(err error) *VertexError {
	var up *express.UpstreamError
	if errors.As(err, &up) {
		ve := parseErrorResponse(string(up.Body))
		if ve == nil {
			ve = NewInternalError("Express upstream failed", nil)
		}
		ve.Code = up.Status
		if up.Status == http.StatusRequestEntityTooLarge && ve.Kind != "payload_too_large" {
			ve.Kind = "payload_too_large"
		}
		ve.UpstreamResponse = string(up.Body)
		if up.RetryAfter > 0 {
			ve.RetryAfter = up.RetryAfter
		}
		if express.IsPublicTerminal(err) {
			ve.PublicTerminal = true
		}
		return ve
	}
	return NormalizeError(err)
}
func PublicErrorBody(ctx context.Context, e *VertexError) json.RawMessage {
	if PublicRaceFrom(ctx) == nil || e == nil || e.UpstreamResponse == "" {
		return nil
	}
	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	raw := json.RawMessage(e.UpstreamResponse)
	if json.Unmarshal(raw, &envelope) == nil && len(envelope.Error) > 0 {
		return raw
	}
	return nil
}

func PublicLastAttemptNode(ctx context.Context) string {
	p := PublicRaceFrom(ctx)
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastNodeName == "" {
		return ""
	}
	return "[Express] " + p.lastNodeName
}
