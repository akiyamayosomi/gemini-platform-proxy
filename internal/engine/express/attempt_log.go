package express

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

var (
	reHTMLScriptStyle       = regexp.MustCompile(`(?is)<(?:script|style)\b[^>]*>.*?</(?:script|style)>`)
	reHTMLTag               = regexp.MustCompile(`<[^>]*>`)
	reQuerySecret           = regexp.MustCompile(`(?i)([?&](?:key|access_token|api[-_]?key|continuation_?token)=)[^&\s"']+`)
	reBearerSecret          = regexp.MustCompile(`(?i)Bearer\s+[^\s"']+`)
	reTokenPrefix           = regexp.MustCompile(`(?:AQ\.|sk-|vx1\.|vxe1\.|dp1\.|ya29\.|AIza)[A-Za-z0-9_.-]+`)
	reURLAuth               = regexp.MustCompile(`(https?://)[^/@\s]+@`)
	reContinuationTokenJSON = regexp.MustCompile(`(?i)("continuation_?token"\s*:\s*")((?:\\.|[^"\\])+)(")`)
)

func secretReplacementVariants(secret string, extraSecrets ...string) []string {
	seen := map[string]struct{}{}
	add := func(v string) {
		if v == "" {
			return
		}
		seen[v] = struct{}{}
	}
	all := make([]string, 0, 1+len(extraSecrets))
	if secret != "" {
		all = append(all, secret)
	}
	all = append(all, extraSecrets...)
	for _, s := range all {
		if s == "" {
			continue
		}
		add(s)
		if b, err := json.Marshal(s); err == nil && len(b) >= 2 {
			add(string(b[1 : len(b)-1]))
		}
		add(url.QueryEscape(s))
	}
	if len(seen) == 0 {
		return nil
	}
	variants := make([]string, 0, len(seen))
	for v := range seen {
		variants = append(variants, v)
	}
	slices.SortFunc(variants, func(a, b string) int {
		if c := cmp.Compare(len(b), len(a)); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
	return variants
}

func redactBody(body []byte, secret string, extraSecrets ...string) []byte {
	if len(body) == 0 {
		return body
	}
	out := append([]byte(nil), body...)
	for _, v := range secretReplacementVariants(secret, extraSecrets...) {
		out = bytes.ReplaceAll(out, []byte(v), []byte("[REDACTED]"))
	}
	return reContinuationTokenJSON.ReplaceAll(out, []byte("${1}[REDACTED]${3}"))
}

func errorSummary(status int, body []byte, attemptErr error, secret string, extraSecrets ...string) string {
	summary := fmt.Sprintf("upstream HTTP %d", status)
	if attemptErr != nil {
		summary = "proxy/network request failed: " + attemptErr.Error()
	}
	if status > 0 && len(body) > 0 {
		var envelope struct {
			Error struct {
				Message string `json:"message"`
				Status  string `json:"status"`
				Details []struct {
					Reason          string `json:"reason"`
					Domain          string `json:"domain"`
					FieldViolations []struct {
						Field       string `json:"field"`
						Description string `json:"description"`
					} `json:"fieldViolations"`
				} `json:"details"`
			} `json:"error"`
		}
		if json.Unmarshal(body, &envelope) == nil && (envelope.Error.Message != "" || envelope.Error.Status != "" || len(envelope.Error.Details) > 0) {
			switch {
			case envelope.Error.Status != "" && envelope.Error.Message != "":
				summary = fmt.Sprintf("upstream HTTP %d %s: %s", status, envelope.Error.Status, envelope.Error.Message)
			case envelope.Error.Message != "":
				summary = fmt.Sprintf("upstream HTTP %d: %s", status, envelope.Error.Message)
			case envelope.Error.Status != "":
				summary = fmt.Sprintf("upstream HTTP %d %s", status, envelope.Error.Status)
			}
			var details []string
			for _, d := range envelope.Error.Details {
				if d.Reason != "" {
					if d.Domain != "" {
						details = append(details, d.Reason+"@"+d.Domain)
					} else {
						details = append(details, d.Reason)
					}
				}
				for _, fv := range d.FieldViolations {
					switch {
					case fv.Field != "" && fv.Description != "":
						details = append(details, fv.Field+": "+fv.Description)
					case fv.Field != "":
						details = append(details, fv.Field)
					case fv.Description != "":
						details = append(details, fv.Description)
					}
				}
			}
			if len(details) > 0 {
				summary += " [" + strings.Join(details, "; ") + "]"
			}
		} else {
			text := reHTMLScriptStyle.ReplaceAllString(string(body), " ")
			text = reHTMLTag.ReplaceAllString(text, " ")
			text = strings.Join(strings.Fields(html.UnescapeString(text)), " ")
			if text != "" {
				summary += ": " + text
			}
		}
	}
	for _, v := range secretReplacementVariants(secret, extraSecrets...) {
		summary = strings.ReplaceAll(summary, v, "[REDACTED]")
	}
	summary = reContinuationTokenJSON.ReplaceAllString(summary, "${1}[REDACTED]${3}")
	summary = reQuerySecret.ReplaceAllString(summary, "${1}[REDACTED]")
	summary = reBearerSecret.ReplaceAllString(summary, "Bearer [REDACTED]")
	summary = reTokenPrefix.ReplaceAllString(summary, "[REDACTED]")
	summary = reURLAuth.ReplaceAllString(summary, "${1}[REDACTED]@")
	summary = strings.Join(strings.Fields(summary), " ")
	text := []rune(summary)
	if len(text) > 1000 {
		summary = string(text[:1000]) + "…"
	}
	return summary
}
func attemptLog(req Request, project string, node Node, path string, status, attempt, streak int, summary string) {
	// 仅记录脱敏后的路径与摘要，不包含查询参数、请求体、密钥或代理 URI。
	if parsed, err := url.Parse(path); err == nil {
		path = parsed.Path
	}
	if req.ContinuationSegment > 0 {
		log.Printf("[Express] request=%s project=%q model=%s node=%q upstream=%s status=%d attempt=%d segment=%d consecutive429=%d detail=%q", req.RequestID, project, req.Model, node.Name, path, status, attempt, req.ContinuationSegment, streak, summary)
		return
	}
	log.Printf("[Express] request=%s project=%q model=%s node=%q upstream=%s status=%d attempt=%d consecutive429=%d detail=%q", req.RequestID, project, req.Model, node.Name, path, status, attempt, streak, summary)
}
