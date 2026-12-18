package express

import (
	"context"
	"encoding/json"
	"io"
	"math/rand/v2"
	"net/http"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/spool"
)

// VerifyProject 借用出口节点验证项目凭据可用性，不计入正式请求完成计数。
func (p *PublicPool) VerifyProject(ctx context.Context, project, key string, progress func(int)) bool {
	if !ValidProjectID(project) {
		return false
	}
	locations := []string{"global"}
	if p.opts.Settings != nil {
		locations = p.opts.Settings().LocationList()
	}
	startLocation := rand.IntN(len(locations))
	if p.opts.Direct {
		directNode := Node{URI: DirectNodeURI, Name: "直连"}
		maxProbes := min(3, max(1, len(locations)))
		for i := 0; i < maxProbes && ctx.Err() == nil; i++ {
			if progress != nil {
				progress(i + 1)
			}
			if p.verifyProjectOnNode(ctx, directNode, project, key, locations[(startLocation+i)%len(locations)]) {
				return true
			}
		}
		return false
	}
	if p.opts.Nodes == nil {
		return false
	}
	seen := make(map[string]bool, 3)
	for len(seen) < 3 && ctx.Err() == nil {
		node, borrowed := p.reserveProbeExit(seen)
		if node.URI == "" {
			break
		}
		seen[node.URI] = true
		ok := func() bool {
			defer func() {
				p.mu.Lock()
				defer p.mu.Unlock()
				p.releaseDispatchLocked(node.URI, true, borrowed, time.Now())
			}()
			progress(len(seen))
			return p.verifyProjectOnNode(ctx, node, project, key, locations[(startLocation+len(seen)-1)%len(locations)])
		}()
		if ok {
			return true
		}
	}
	return false
}

func (p *PublicPool) reserveProbeExit(seen map[string]bool) (Node, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	p.refreshDispatchLocked(now)
	p.advanceDispatchLocked(now)
	d := &p.dispatch
	queues := [5]dispatchHeap{d.ready[3], d.ready[2], d.ready[1], d.ready[0], d.cooling}
	for i, queue := range queues {
		if len(queue) == 0 {
			continue
		}
		start := rand.IntN(len(queue))
		for offset := range len(queue) {
			e := queue[(start+offset)%len(queue)].exit
			uri := e.node.URI
			if seen[uri] || (p.opts.ExitAllowed != nil && !p.opts.ExitAllowed(uri)) {
				continue
			}
			p.reserveDispatchLocked(e)
			return e.node, i == len(queues)-1
		}
	}
	return Node{}, false
}

func (p *PublicPool) verifyProjectOnNode(ctx context.Context, node Node, project, key, location string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	// Production requests always go to Google's HTTPS origin with normal TLS
	// verification. A proxy transport error never counts as an HTTP response.
	service := newServiceWithPool(Options{
		Endpoint:           p.opts.Endpoint,
		Direct:             p.opts.Direct,
		Dialer:             p.opts.Dialer,
		BlockExit:          p.opts.BlockExit,
		DisableExit:        p.opts.DisableExit,
		RecordTLSHandshake: p.opts.RecordTLSHandshake,
		Nodes:              func() []Node { return []Node{node} },
	}, p.sharedRoutes, false)
	defer service.Close()
	route, _, _, err := service.acquire("", node)
	if err != nil {
		service.observeAcquireFailure(node, err)
		return false
	}
	defer service.release(route)
	const model = "gemini-3.5-flash-lite"
	path := "/v1/projects/" + project + "/locations/" + location + "/publishers/google/models/" + model + ":generateContent"
	body := spool.NewLimited(1024)
	defer body.Close()
	if _, err := io.WriteString(body, `{"contents":[{"role":"user","parts":[{"text":"Reply with OK."}]}],"generationConfig":{"maxOutputTokens":8}}`); err != nil {
		return false
	}
	settings := config.ExpressSettings{Enabled: true, UpstreamHeaderMode: config.ExpressHeadersNone}
	startedAt := time.Now()
	resp, err := service.send(probeCtx, route, Request{
		UpstreamAPIKey: key,
		Body:           body,
		Headers:        http.Header{"Content-Type": {"application/json"}},
		OnSend:         func(at time.Time) { startedAt = at },
	}, Target{Path: path}, settings)
	if err != nil {
		if ctx.Err() == nil {
			service.observeExitFailure(node, nil, nil, err, time.Since(startedAt))
		}
		return false
	}
	defer resp.Body.Close()
	if !service.opts.Direct && resp.TLS != nil && service.opts.RecordTLSHandshake != nil {
		service.opts.RecordTLSHandshake(node.URI, true)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return true
	}
	rawBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if ctx.Err() == nil {
		service.observeExitFailure(node, resp, rawBody, readErr, time.Since(startedAt))
	}
	if resp.StatusCode != http.StatusTooManyRequests || readErr != nil {
		return false
	}
	var payload struct {
		Error struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	return json.Unmarshal(rawBody, &payload) == nil && payload.Error.Code == http.StatusTooManyRequests
}
