package vertex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/diagnostics"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/spool"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

type expressSignatureFallbackKey struct{}

const signatureFallbackMax5xxRetries = 3

type signatureFallbackState struct {
	retries5xx atomic.Int32
}

func getSignatureFallbackState(ctx context.Context) *signatureFallbackState {
	if ctx == nil {
		return nil
	}
	st, _ := ctx.Value(expressSignatureFallbackKey{}).(*signatureFallbackState)
	return st
}

// missingToolSignature 匹配上游返回的历史工具调用缺少 thought_signature 的报错文本。
var missingToolSignature = regexp.MustCompile("(?i)\\bfunction[ _]?call\\b[^\\r\\n]{0,256}?\\b(?:is\\s+)?missing\\s+(?:an?\\s+)?[\\x60'\"]?thought[_ ]?signature\\b")

func expressErrorStatus(err error) int {
	var upstream *express.UpstreamError
	if errors.As(err, &upstream) {
		return upstream.Status
	}
	var vertex *VertexError
	if errors.As(err, &vertex) {
		return vertex.Code
	}
	return 0
}

func missingExpressToolSignature(err error) bool {
	if expressErrorStatus(err) != http.StatusBadRequest {
		return false
	}
	var upstream *express.UpstreamError
	if errors.As(err, &upstream) {
		var envelope struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		return json.Unmarshal(upstream.Body, &envelope) == nil && missingToolSignature.MatchString(envelope.Error.Message)
	}
	var ve *VertexError
	return errors.As(err, &ve) && ve.UpstreamResponse != "" && missingToolSignature.MatchString(ve.Message)
}

func expressSignatureFallbackApplied(ctx context.Context) bool {
	return getSignatureFallbackState(ctx) != nil
}

func (c *VertexAIClient) retryWithToolSignatures(ctx context.Context, model string, req *transform.GeminiRequest, body *spool.Buffer, err error) (context.Context, *spool.Buffer) {
	if expressSignatureFallbackApplied(ctx) || !missingExpressToolSignature(err) {
		return ctx, nil
	}
	spec, _ := config.ResolveModelSpec(config.ResolveModelName(model))
	if !*spec.ThoughtSignatureFallback {
		return ctx, nil
	}
	var trailer string
	if req.ForcedToolName != "" && !req.Unadjusted {
		settings := req.ForcedToolSettings
		if settings == nil {
			configured := config.DefaultForcedToolSettings()
			if c.cfg != nil {
				configured = c.cfg.ForcedToolSettings()
			}
			settings = &configured
		}
		if instruction, ok := transform.BuildConfiguredControlMessage(req.ForcedToolName, req.Continuation, *settings); ok {
			trailer = instruction.Parts[0].Text
		}
	}
	replacement, count, patchErr := patchExpressToolSignatures(body, trailer)
	if patchErr != nil {
		log.Printf("[ExpressRace] request=%s thought_signature_fallback=build_failed", RequestIDFromContext(ctx))
		return ctx, nil
	}
	if count == 0 {
		return ctx, nil
	}
	diagnostics.RecordThoughtSignatureFallback(ctx, transform.SkipThoughtSentinel, count)
	stats.UpdateReq(RequestIDFromContext(ctx), func(a *stats.ActiveRequest) {
		a.SignatureFallback = true
	})
	log.Printf("[ExpressRace] request=%s thought_signature_fallback=%s patched_calls=%d",
		RequestIDFromContext(ctx), transform.SkipThoughtSentinel, count)
	return context.WithValue(ctx, expressSignatureFallbackKey{}, &signatureFallbackState{}), replacement
}

func signatureFallbackTerminal(ctx context.Context, err error) *VertexError {
	if !stopAfterSignatureFallback(ctx, err) {
		return nil
	}
	ve := *publicRaceError(err)
	ve.PublicTerminal = true
	return &ve
}

func isSignatureFallbackRetryable5xx(err error) bool {
	if err == nil || errors.Is(err, errNoExpressRaceAccounts) || express.IsPublicTerminal(err) {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errWinnerTimeout) {
		return false
	}
	var upstream *express.UpstreamError
	if errors.As(err, &upstream) {
		return upstream.Status >= 500 && upstream.Status <= 599
	}
	var ve *VertexError
	if errors.As(err, &ve) {
		if ve.PublicTerminal || ve.Kind == "infra" {
			return false
		}
		return ve.Code >= 500 && ve.Code <= 599
	}
	mapped := publicRaceError(err)
	if mapped == nil || mapped.PublicTerminal || mapped.Kind == "infra" {
		return false
	}
	return mapped.Code >= 500 && mapped.Code <= 599
}

func stopAfterSignatureFallback(ctx context.Context, err error) bool {
	state := getSignatureFallbackState(ctx)
	if state == nil || err == nil || expressErrorStatus(err) == http.StatusTooManyRequests {
		return false
	}
	if ctx.Err() != nil {
		return true
	}
	// Keep the patched body when an individual attempt exhausts its wait budget.
	// Request cancellation and winner deadlines retain their normal termination.
	if errors.Is(err, errCandidateRaceTimeout) || errors.Is(err, express.ErrAttemptWaitTimeout) || errors.Is(err, express.ErrIdleTimeout) {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errWinnerTimeout) {
		return true
	}
	if isSignatureFallbackRetryable5xx(err) {
		return state.retries5xx.Add(1) > signatureFallbackMax5xxRetries
	}
	return true
}

// patchExpressToolSignatures 在已构建的请求体 JSON 中为当前对话轮次内缺少签名的工具调用组补入占位签名。
func patchExpressToolSignatures(body *spool.Buffer, controlText string) (*spool.Buffer, int, error) {
	type object = map[string]json.RawMessage
	type content struct {
		raw   object
		parts []object
		index int
		dirty bool
	}
	dec := json.NewDecoder(body.Section(0, body.Len()))
	var payload object
	if err := dec.Decode(&payload); err != nil {
		return nil, 0, err
	}
	if _, err := dec.Token(); err == nil {
		return nil, 0, errors.New("unexpected trailing request data")
	} else if !errors.Is(err, io.EOF) {
		return nil, 0, err
	}
	var history []json.RawMessage
	if len(payload["contents"]) == 0 {
		return nil, 0, nil
	}
	if err := json.Unmarshal(payload["contents"], &history); err != nil {
		return nil, 0, err
	}
	turn := make([]content, 0)
	for i := len(history) - 1; i >= 0; i-- {
		item := content{index: i}
		role := "user"
		if err := json.Unmarshal(history[i], &item.raw); err != nil {
			return nil, 0, err
		}
		if rawRole, ok := item.raw["role"]; ok {
			if err := json.Unmarshal(rawRole, &role); err != nil {
				return nil, 0, err
			}
		}
		if err := json.Unmarshal(item.raw["parts"], &item.parts); err != nil {
			return nil, 0, err
		}
		if strings.EqualFold(role, "user") && !hasExpressFunctionResponse(item.parts) {
			// Arena's own trailing tool prompt does not start a client turn.
			if controlText != "" && i == len(history)-1 && len(item.parts) == 1 && len(item.parts[0]) == 1 {
				var text string
				if json.Unmarshal(item.parts[0]["text"], &text) == nil && text == controlText {
					continue
				}
			}
			break
		}
		turn = append(turn, item)
	}

	var firstCall object
	var head *content
	groupSigned := false
	patched := 0
	finishStep := func() {
		if firstCall != nil && !groupSigned {
			field := "thoughtSignature"
			if _, snake := firstCall["thought_signature"]; snake {
				field = "thought_signature"
			}
			firstCall[field] = json.RawMessage(`"` + transform.SkipThoughtSentinel + `"`)
			head.dirty = true
			patched++
		}
		firstCall, head, groupSigned = nil, nil, false
	}
	for i := len(turn) - 1; i >= 0; i-- {
		for _, part := range turn[i].parts {
			switch {
			case hasExpressPart(part, "functionResponse", "function_response"):
				finishStep()
			case hasExpressPart(part, "functionCall", "function_call"):
				if firstCall == nil {
					firstCall = part
					head = &turn[i]
				}
				groupSigned = groupSigned || hasExpressSignature(part)
			}
		}
	}
	finishStep()
	if patched == 0 {
		return nil, 0, nil
	}

	for _, item := range turn {
		if !item.dirty {
			continue
		}
		parts, err := json.Marshal(item.parts)
		if err != nil {
			return nil, 0, err
		}
		item.raw["parts"] = parts
		entry, err := json.Marshal(item.raw)
		if err != nil {
			return nil, 0, err
		}
		history[item.index] = entry
	}
	raw, err := json.Marshal(history)
	if err != nil {
		return nil, 0, err
	}
	payload["contents"] = raw
	out := spool.NewLimited(1 << 20)
	if err := json.NewEncoder(out).Encode(payload); err != nil {
		_ = out.Close()
		return nil, 0, err
	}
	return out, patched, nil
}

func hasExpressPart(part map[string]json.RawMessage, camel, snake string) bool {
	return (len(part[camel]) > 0 && string(part[camel]) != "null") ||
		(len(part[snake]) > 0 && string(part[snake]) != "null")
}

func hasExpressFunctionResponse(parts []map[string]json.RawMessage) bool {
	for _, part := range parts {
		if hasExpressPart(part, "functionResponse", "function_response") {
			return true
		}
	}
	return false
}

func hasExpressSignature(part map[string]json.RawMessage) bool {
	for _, name := range []string{"thoughtSignature", "thought_signature"} {
		if value := string(part[name]); value != "" && value != "null" && value != `""` {
			return true
		}
	}
	return false
}
