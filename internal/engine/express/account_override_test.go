package express

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestAccountOverridePairsKeysProjectsAndKeepsIndependent429(t *testing.T) {
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		project := "a"
		if strings.Contains(r.URL.Path, "project-b") {
			project = "b"
		}
		if r.Header.Get("X-Goog-Api-Key") != "key-"+project || r.Header.Get("Authorization") != "" || r.URL.Query().Get("key") != "" {
			t.Error("incorrect upstream authentication")
		}
		w.WriteHeader(429)
		_, _ = w.Write([]byte(`{"error":{"message":"key-` + project + ` exhausted"}}`))
	})
	s.opts.DefaultAPIKey = ""
	for _, project := range []string{"a", "b", "a"} {
		r := Request{SingleAttempt: true, UpstreamAPIKey: "key-" + project, Path: "v1/projects/project-" + project + "/locations/global/publishers/google/models/test:generateContent", Model: "test", Action: "generateContent", Body: payload(t, `{}`)}
		_, _, err := s.Open(context.Background(), r)
		var up *UpstreamError
		if !errors.As(err, &up) || up.Status != 429 || strings.Contains(string(up.Body), "key-"+project) {
			t.Fatal("missing status or credential not redacted", err)
		}
	}
	counts := map[string]int{}
	for _, p := range testProjects(s) {
		counts[p.ProjectID] = p.Consecutive429
	}
	if counts["project-a"] != 2 || counts["project-b"] != 1 {
		t.Fatal("project counters mixed", counts)
	}
}
