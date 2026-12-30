package vertex

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

var errNoExpressRaceAccounts = errors.New("服务端暂无可用的上游配置")

type personalAccountSelectorKey struct{}

type personalAccountSelector struct {
	mu      sync.Mutex
	started bool
	nextIdx int
	lastID  string
}

func (c *VertexAIClient) withPersonalAccountRotation(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Value(personalAccountSelectorKey{}).(*personalAccountSelector); ok {
		return ctx
	}
	return context.WithValue(ctx, personalAccountSelectorKey{}, &personalAccountSelector{})
}

func (c *VertexAIClient) personalRotationMode() string {
	if c == nil || c.cfg == nil {
		return config.DefaultProjectRotation
	}
	return config.NormalizeProjectRotation(c.cfg.PersonalProjectRotation())
}

func (c *VertexAIClient) expressRaceAccounts() []config.ExpressRaceAccount {
	if c == nil || c.cfg == nil || !c.cfg.PersonalGatewayEnabled() {
		return nil
	}
	var out []config.ExpressRaceAccount
	seen := map[string]bool{}
	for idx, a := range config.ExpressRaceAccounts(c.cfg) {
		if a.ID == "" {
			a.ID = fmt.Sprintf("acc-%d", idx+1)
		}
		if a.Disabled || seen[a.ID] || !express.ValidProjectID(a.ProjectID) || a.APIKey == "" || strings.ContainsAny(a.APIKey, "\r\n\x00") {
			continue
		}
		seen[a.ID] = true
		out = append(out, a)
	}
	return out
}

// ExpressRaceAccountCount 返回当前个人项目池已启用的项目组数量。
func (c *VertexAIClient) ExpressRaceAccountCount() int {
	return len(c.expressRaceAccounts())
}

// selectExpressRaceAccount 按当前配置的轮询方式选取个人项目池凭据。
func (c *VertexAIClient) selectExpressRaceAccount(ctx context.Context) (config.ExpressRaceAccount, error) {
	accounts := c.expressRaceAccounts()
	if len(accounts) == 0 {
		return config.ExpressRaceAccount{}, errNoExpressRaceAccounts
	}
	rot := c.personalRotationMode()
	var sel *personalAccountSelector
	if ctx != nil {
		sel, _ = ctx.Value(personalAccountSelectorKey{}).(*personalAccountSelector)
	}
	if sel == nil {
		sel = &personalAccountSelector{}
	}

	if rot == config.ProjectRotationContinue {
		n := len(accounts)
		c.expressAccountMu.Lock()
		seq := c.expressSeqCursor.Add(1) - 1
		index := int(seq % uint64(n))
		if c.expressLastAccount != "" {
			for i, a := range accounts {
				if a.ID == c.expressLastAccount {
					index = (i + 1) % n
					break
				}
			}
		}
		selected := accounts[index]
		c.expressLastAccount = selected.ID
		c.expressAccountMu.Unlock()

		sel.mu.Lock()
		sel.started = true
		sel.nextIdx = (index + 1) % n
		sel.lastID = selected.ID
		sel.mu.Unlock()
		return selected, nil
	}

	sel.mu.Lock()
	n := len(accounts)
	index := 0
	switch rot {
	case config.ProjectRotationRandom:
		if sel.started && n > 1 && sel.lastID != "" {
			candidates := make([]int, 0, n-1)
			for i, a := range accounts {
				if a.ID != sel.lastID {
					candidates = append(candidates, i)
				}
			}
			if len(candidates) > 0 {
				index = candidates[rand.IntN(len(candidates))]
			} else {
				index = rand.IntN(n)
			}
		} else {
			index = rand.IntN(n)
		}
		sel.started = true
		sel.lastID = accounts[index].ID
	case config.ProjectRotationSequential:
		if !sel.started {
			seq := c.expressSeqCursor.Add(1) - 1
			index = int(seq % uint64(n))
			sel.started = true
			sel.nextIdx = (index + 1) % n
		} else {
			index = sel.nextIdx % n
			if sel.lastID != "" {
				for i, a := range accounts {
					if a.ID == sel.lastID {
						index = (i + 1) % n
						break
					}
				}
			}
			sel.nextIdx = (index + 1) % n
		}
		sel.lastID = accounts[index].ID
	default: // config.ProjectRotationRandomStart
		if !sel.started {
			index = rand.IntN(n)
			sel.started = true
			sel.nextIdx = (index + 1) % n
		} else {
			index = sel.nextIdx % n
			if sel.lastID != "" {
				for i, a := range accounts {
					if a.ID == sel.lastID {
						index = (i + 1) % n
						break
					}
				}
			}
			sel.nextIdx = (index + 1) % n
		}
		sel.lastID = accounts[index].ID
	}
	selected := accounts[index]
	sel.mu.Unlock()

	c.expressAccountMu.Lock()
	c.expressLastAccount = selected.ID
	c.expressAccountMu.Unlock()
	return selected, nil
}

// nextExpressRaceAccount 按当前配置的轮询策略返回下一个可用的个人项目池凭据。
func (c *VertexAIClient) nextExpressRaceAccount() (config.ExpressRaceAccount, error) {
	return c.selectExpressRaceAccount(context.Background())
}
