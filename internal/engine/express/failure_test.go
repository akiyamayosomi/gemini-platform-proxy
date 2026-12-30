package express

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestHTTPFailurePolicy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   failureAction
	}{
		{"html forbidden", 403, `<html><h1>Access denied</h1></html>`, switchFailure},
		{"empty forbidden", 403, "", switchFailure},
		{"ambiguous permission", 403, `{"error":{"status":"PERMISSION_DENIED","message":"The caller does not have permission"}}`, switchFailure},
		{"ip restriction", 403, `{"error":{"details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","domain":"googleapis.com","reason":"API_KEY_IP_ADDRESS_BLOCKED"}]}}`, switchFailure},
		{"service disabled", 403, `{"error":{"details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","domain":"googleapis.com","reason":"SERVICE_DISABLED"}]}}`, returnFailure},
		{"invalid key", 400, `{"error":{"message":"API key not valid. Please pass a valid API key."}}`, returnFailure},
		{"iam permission", 403, `{"error":{"message":"Permission 'aiplatform.endpoints.predict' denied on resource"}}`, returnFailure},
		{"unsupported region", 400, `{"error":{"message":"User location is not supported for the API use."}}`, switchFailure},
		{"bad arguments", 400, `{"error":{"message":"Invalid argument"}}`, returnFailure},
		{"authentication", 401, "", returnFailure},
		{"payload", 413, "", returnFailure},
		{"unprocessable", 422, "", returnFailure},
		{"quota", 429, "", retryFailure},
		{"model", 404, "", retryFailure},
		{"proxy authentication", 407, "", switchFailure},
		{"request timeout", 408, "", switchFailure},
		{"too early", 425, "", switchFailure},
		{"internal", 500, "", switchFailure},
		{"gateway", 502, "", switchFailure},
		{"unavailable", 503, "", switchFailure},
		{"gateway timeout", 504, "", switchFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyFailure(tc.status, []byte(tc.body)); got != tc.want {
				t.Fatalf("action=%v want=%v", got, tc.want)
			}
		})
	}
}

func TestForbiddenRotatesOnlyFailedProjectAndStaysSticky(t *testing.T) {
	calls := 0
	s, dialer, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(403)
			_, _ = io.WriteString(w, `<html><h1>Access denied</h1></html>`)
			return
		}
		_, _ = io.WriteString(w, `{ "untouched": true }`)
	})
	s.learn("", "other", Node{URI: "proxy-a", Name: "A"})
	s.learn("", "a", Node{URI: "proxy-a", Name: "A"})
	waits := 0
	s.wait = func(context.Context, time.Duration) error {
		waits++
		if findProject(t, s, "a").NodeName != "B" || findProject(t, s, "other").NodeName != "A" {
			t.Fatal("403 rotation affected another project or was delayed")
		}
		return nil
	}
	for range 2 {
		resp, node, err := s.Open(context.Background(), managedRequest(t, "a", "generateContent"))
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || node.Name != "B" || string(body) != `{ "untouched": true }` {
			t.Fatal(node, string(body), err)
		}
	}
	if p := findProject(t, s, "a"); waits != 1 || calls != 3 || p.Switches != 1 || p.Consecutive429 != 0 {
		t.Fatal(p, waits, calls)
	}
	if len(dialer.closed) != 0 {
		t.Fatal("other project's shared transport was closed", dialer.closed)
	}
}

func TestUnknownForbiddenRotatesBeforeProjectDiscovery(t *testing.T) {
	for _, discover := range []bool{false, true} {
		t.Run(map[bool]string{false: "unknown", true: "discovered"}[discover], func(t *testing.T) {
			calls := 0
			s, _, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
				calls++
				if calls == 1 {
					w.WriteHeader(403)
					if discover {
						_, _ = io.WriteString(w, `{"error":{"message":"Access denied for projects/123456/locations/global/"}}`)
					}
					return
				}
				_, _ = io.WriteString(w, `{}`)
			})
			resp, node, err := s.Open(context.Background(), Request{Model: "test", Action: "generateContent", Body: payload(t, `{}`)})
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if node.Name != "B" || calls != 2 {
				t.Fatal(node, calls)
			}
			if discover {
				if findProject(t, s, "123456").NodeName != "B" {
					t.Fatal("new binding reused failed exit")
				}
			} else if len(testProjects(s)) != 0 {
				t.Fatal("invented a project")
			}
		})
	}
}

func TestPermanentHTTPFailuresReturnOnceWithDetails(t *testing.T) {
	for _, status := range []int{400, 401, 403, 413, 422} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			body := `{"error":{"code":403,"message":"API not enabled","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","domain":"googleapis.com","reason":"SERVICE_DISABLED","metadata":{"consumer":"projects/123456"}}]}}`
			calls := 0
			s, _, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
				calls++
				w.WriteHeader(status)
				_, _ = io.WriteString(w, body)
			})
			s.wait = func(context.Context, time.Duration) error { t.Fatal("permanent failure retried"); return nil }
			_, _, err := s.Open(context.Background(), managedRequest(t, "a", "generateContent"))
			var failure *UpstreamError
			if !errors.As(err, &failure) || failure.Status != status || string(failure.Body) != body || strings.Contains(err.Error(), "模型不存在") || calls != 1 || findProject(t, s, "a").Switches != 0 {
				t.Fatal(err, calls)
			}
		})
	}
}

func TestLateForbiddenCannotRotateNewBinding(t *testing.T) {
	s, _, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) })
	r, id, generation, err := s.acquire("a", Node{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.release(r)
	if err := s.SwitchIfCurrent("a", "proxy-a"); err != nil {
		t.Fatal(err)
	}
	s.result(managedRequest(t, "a", "generateContent"), id, generation, r.node, "/test", 1, 403, nil, "late forbidden", true)
	p := findProject(t, s, "a")
	if p.NodeName != "B" || p.Switches != 1 || p.LastError != "" {
		t.Fatal("late 403 changed new binding", p)
	}
}

func TestFailureSummaryAndResponseProtectSavedKey(t *testing.T) {
	body := []byte(`<html><script>private-script</script><h1>Forbidden &amp; denied</h1><p>saved-secret</p></html>`)
	summary := errorSummary(403, body, nil, "saved-secret")
	if !strings.Contains(summary, "Forbidden & denied") || strings.Contains(summary, "<") || strings.Contains(summary, "private-script") || strings.Contains(summary, "saved-secret") {
		t.Fatal(summary)
	}
	err := upstreamFailure(403, body, "saved-secret")
	if err.Status != 403 || strings.Contains(string(err.Body), "saved-secret") || !strings.Contains(string(err.Body), "PERMISSION_DENIED") {
		t.Fatal(err)
	}
	err = upstreamFailure(403, []byte(`{"error":{"message":"saved-secret","details":[{"reason":"SERVICE_DISABLED"}]}}`), "saved-secret")
	if strings.Contains(string(err.Body), "saved-secret") || !strings.Contains(string(err.Body), "details") {
		t.Fatal(err)
	}
}

func TestUpstreamFailureNonJSONGRPCStatusMapping(t *testing.T) {
	cases := []struct {
		status int
		want   string
	}{
		{400, "INVALID_ARGUMENT"},
		{401, "UNAUTHENTICATED"},
		{403, "PERMISSION_DENIED"},
		{404, "NOT_FOUND"},
		{408, "DEADLINE_EXCEEDED"},
		{413, "INVALID_ARGUMENT"},
		{429, "RESOURCE_EXHAUSTED"},
		{500, "INTERNAL"},
		{502, "UNAVAILABLE"},
		{503, "UNAVAILABLE"},
		{504, "DEADLINE_EXCEEDED"},
		{418, "UPSTREAM_ERROR"},
	}
	for _, tc := range cases {
		up := upstreamFailure(tc.status, []byte("plain error text"), "")
		var env struct {
			Error struct {
				Code   int    `json:"code"`
				Status string `json:"status"`
			} `json:"error"`
		}
		if err := json.Unmarshal(up.Body, &env); err != nil {
			t.Fatalf("status=%d invalid json: %v", tc.status, err)
		}
		if env.Error.Code != tc.status || env.Error.Status != tc.want {
			t.Errorf("status=%d got code=%d status=%q, want %q", tc.status, env.Error.Code, env.Error.Status, tc.want)
		}
	}
}

func TestParseRetryAfterAndOpenPreservesRetryAfter(t *testing.T) {
	t.Run("parse_retry_after_matrix", func(t *testing.T) {
		future15 := time.Now().Add(15 * time.Second).UTC().Format(http.TimeFormat)
		future600 := time.Now().Add(600 * time.Second).UTC().Format(http.TimeFormat)
		past := time.Now().Add(-10 * time.Second).UTC().Format(http.TimeFormat)

		cases := []struct {
			name   string
			status int
			val    string
			wantLo int
			wantHi int
		}{
			{"429_int", 429, "12", 12, 12},
			{"503_clamp_high", 503, "999", 300, 300},
			{"429_zero", 429, "0", 0, 0},
			{"429_negative", 429, "-5", 0, 0},
			{"429_invalid", 429, "not-a-date", 0, 0},
			{"429_http_date", 429, future15, 1, 20},
			{"503_http_date_clamp", 503, future600, 300, 300},
			{"429_http_date_past", 429, past, 0, 0},
			{"500_ignored", 500, "15", 0, 0},
		}
		for _, tc := range cases {
			h := http.Header{}
			if tc.val != "" {
				h.Set("Retry-After", tc.val)
			}
			got := parseRetryAfter(tc.status, h)
			if got < tc.wantLo || got > tc.wantHi {
				t.Errorf("%s: got %d, want [%d, %d]", tc.name, got, tc.wantLo, tc.wantHi)
			}
		}
	})

	t.Run("open_single_attempt_and_redact_preserve_retry_after", func(t *testing.T) {
		s, _, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "42")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota for secret-key"}}`)
		})
		req := managedRequest(t, "a", "generateContent")
		req.SingleAttempt = true
		_, _, err := s.Open(context.Background(), req)
		var up *UpstreamError
		if !errors.As(err, &up) || up.Status != 429 || up.RetryAfter != 42 {
			t.Fatalf("expected UpstreamError with RetryAfter=42, got %#v (%v)", up, err)
		}
		redacted := RedactPublicFailure(&PublicTerminalError{up}, func(s string) string {
			return strings.ReplaceAll(s, "secret-key", "[REDACTED]")
		})
		var upRedacted *UpstreamError
		if !errors.As(redacted, &upRedacted) || !IsPublicTerminal(redacted) || upRedacted.RetryAfter != 42 || strings.Contains(string(upRedacted.Body), "secret-key") {
			t.Fatalf("RedactPublicFailure lost RetryAfter or failed redact: %#v", upRedacted)
		}
	})
}
