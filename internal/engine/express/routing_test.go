package express

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRoutingPriority(t *testing.T) {
	original := "v1beta1/projects/client-name/locations/us-central1/publishers/google/models/test:generateContent"
	target, err := resolveRouting(original, "")
	if err != nil || target.Path != "/"+original {
		t.Fatal("incoming resource changed", target, err)
	}
	target, err = resolveRouting(original, "123456")
	if err != nil || target.Path != "/v1beta1/projects/123456/locations/global/publishers/google/models/test:generateContent" {
		t.Fatal("404 fallback did not use global", target, err)
	}
}
func TestExtractProjectIDFromErrorOnly(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"error":{"message":"projects/123456/locations/us-central1/model"}}`, "123456"},
		{`{"error":{"message":"projects/user-name/locations/global/","details":[{"resource":"projects/987654/locations/global/"}]}}`, "987654"},
		{`{"error":{"message":"projects/my-user-project/locations/global/"}}`, "my-user-project"},
		{`{"candidates":[{"text":"projects/123456/locations/global/"}]}`, ""},
		{`not-json projects/123456/locations/global`, ""},
	} {
		if got := ExtractProjectID([]byte(tc.body)); got != tc.want {
			t.Fatalf("got %s, want %s", got, tc.want)
		}
	}
}
func TestAutomaticProjectDiscoveryPerRequestAndGlobalRetry(t *testing.T) {
	calls := 0
	raw := `{ "contents":[],"unknown":{"untouched":true} }`
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, _ := io.ReadAll(r.Body)
		if string(body) != raw {
			t.Error("body was rewritten")
		}
		if calls%2 == 1 {
			if r.URL.Path != "/v1/publishers/google/models/test:generateContent" {
				t.Error("unknown request reused another request's routing", r.URL.Path)
			}
			w.WriteHeader(404)
			_, _ = fmt.Fprint(w, `{"error":{"message":"projects/123456/locations/us-central1/ model not found"}}`)
			return
		}
		if r.URL.Path != "/v1/projects/123456/locations/global/publishers/google/models/test:generateContent" {
			t.Error("wrong fallback", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{}`)
	})
	var first Node
	s.wait = func(context.Context, time.Duration) error {
		t.Fatal("404 fallback was delayed by retry interval")
		return nil
	}
	for range 2 {
		resp, node, err := s.Open(context.Background(), Request{Model: "test", Action: "generateContent", Body: payload(t, raw)})
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if first.URI != "" && first != node {
			t.Fatal("project binding was not preserved")
		}
		first = node
	}
	if projects := testProjects(s); calls != 4 || len(projects) != 1 || projects[0].ProjectID != "123456" {
		t.Fatal("project discovery did not register binding", projects)
	}
}
func TestSecond404ReturnsModelNotFound(t *testing.T) {
	calls := 0
	s, _, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"error":{"message":"projects/123456/locations/global/ model unavailable","details":[{"reason":"MODEL_NOT_FOUND"}]}}`)
	})
	_, _, err := s.Open(context.Background(), Request{Model: "test", Action: "generateContent", Body: payload(t, `{}`)})
	var upstream *UpstreamError
	if calls != 2 || !errors.As(err, &upstream) || upstream.Status != 404 || !strings.Contains(string(upstream.Body), "请求的模型不存在") || !strings.Contains(string(upstream.Body), "MODEL_NOT_FOUND") {
		t.Fatal("404 did not terminate with useful error", calls, err)
	}
}
