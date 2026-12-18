package express

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestResolveTargetPreservesGlobalResources(t *testing.T) {
	for _, version := range []string{"v1", "v1beta1"} {
		t.Run(version, func(t *testing.T) {
			path := version + "/projects/client-project/locations/global/publishers/google/models/gemini-4-argon:streamGenerateContent"
			target, err := ResolveTarget(path, "fallback-project")
			if err != nil || target.Path != "/"+path || target.Model != "gemini-4-argon" {
				t.Fatalf("resource was rewritten: %+v %v", target, err)
			}
		})
	}
	for _, prefix := range []string{"v1/publishers/google/models/", "v1beta1/publishers/google/models/", "v1beta/models/", "v1/models/"} {
		t.Run(prefix, func(t *testing.T) {
			target, err := ResolveTarget(prefix+"gemini-4-argon:generateContent", "123456789012")
			if err != nil || !strings.Contains(target.Path, "/projects/123456789012/locations/global/") {
				t.Fatal("shorthand must explicitly use global", target, err)
			}
		})
	}
}
func TestResolveTargetRejectsMalformedPaths(t *testing.T) {
	for _, path := range []string{
		"v1/projects/p/locations/global/publishers/google/models/../../secret:generateContent",
		"https://example.com/v1/publishers/google/models/test:generateContent",
	} {
		t.Run(path, func(t *testing.T) {
			if _, err := ResolveTarget(path, ""); err == nil {
				t.Fatal("unsafe or implicit region accepted")
			}
		})
	}
	if target, err := ResolveTarget("v1/publishers/google/models/test:generateContent", ""); err != nil || target.ProjectID != "" || target.Path != "/v1/publishers/google/models/test:generateContent" {
		t.Fatal("default must preserve shorthand", target, err)
	}
}
func TestGlobalPathAndErrorDetailObservedWithoutChangingBody(t *testing.T) {
	calls := 0
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1beta1/projects/client-project/locations/global/publishers/google/models/test:generateContent" {
			t.Error("project/location/version changed", r.URL.Path)
		}
		if calls == 1 {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":{"code":404,"status":"NOT_FOUND","message":"Publisher model not found in locations/global"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.wait = func(_ context.Context, _ time.Duration) error {
		t.Fatal("404 path correction must not enter retry backoff")
		return nil
	}
	onAttempt := func(_ Node, status, _ int) {
		if status != 404 {
			return
		}
		if !strings.Contains(testProjects(s)[0].LastError, "NOT_FOUND") || !strings.Contains(testProjects(s)[0].LastError, "locations/global") {
			t.Fatal("upstream reason missing")
		}
	}
	resp, _, err := s.Open(ctx, Request{RequestID: "test-id", Model: "test", Action: "generateContent", Path: "v1beta1/projects/client-project/locations/global/publishers/google/models/test:generateContent", Body: payload(t, `{}`), OnAttempt: onAttempt})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(b) != `{"ok":true}` {
		t.Fatal("response mutated")
	}
	if p := findProject(t, s, "client-project"); p.Attempts != 2 || p.LastStatus != 200 {
		t.Fatalf("unexpected project state: %+v", p)
	}
}
func TestErrorSummaryRedactsCredentials(t *testing.T) {
	body := []byte(`{"error":{"status":"INVALID_ARGUMENT","message":"key secret-value https://host/?key=hidden Bearer private-token sk-localkey AQ.private"}}`)
	msg := errorSummary(400, body, nil, "secret-value")
	for _, secret := range []string{"secret-value", "key=hidden", "private-token", "sk-localkey", "AQ.private"} {
		if strings.Contains(msg, secret) {
			t.Fatalf("secret leaked: %s", msg)
		}
	}
	if !strings.Contains(msg, "INVALID_ARGUMENT") {
		t.Fatal("error type lost")
	}
}
