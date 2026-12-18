package express

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/fingerprint"
)

func TestSharedPriorityHeadersAcrossModesAndContinuation(t *testing.T) {
	for _, mode := range []string{
		config.ExpressHeadersDeepSeek,
		config.ExpressHeadersBrowser,
		config.ExpressHeadersForward,
		config.ExpressHeadersNone,
	} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			s, _, settings := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				for name, want := range map[string]string{
					"X-Vertex-AI-LLM-Request-Type":        "shared",
					"X-Vertex-AI-LLM-Shared-Request-Type": "priority",
				} {
					if got := r.Header.Values(name); !reflect.DeepEqual(got, []string{want}) {
						t.Errorf("attempt %d: %s = %v, want [%s]", calls, name, got, want)
					}
				}
				_, _ = io.WriteString(w, `{}`)
			})
			settings.UpstreamHeaderMode = mode
			incoming := http.Header{}
			incoming.Set("X-Vertex-AI-LLM-Request-Type", "dedicated")
			incoming.Set("X-Vertex-AI-LLM-Shared-Request-Type", "flex")
			for _, action := range []string{"generateContent", "streamGenerateContent"} {
				for segment := range 2 {
					resp, _, err := s.Open(context.Background(), Request{
						SingleAttempt: true, ContinuationSegment: segment,
						ResumeOn: Node{URI: "proxy-a", Name: "A"},
						Path:     "v1/projects/test/locations/global/publishers/google/models/test:" + action,
						Body:     payload(t, `{}`), Headers: incoming, ClientHeaders: incoming,
					})
					if err != nil {
						t.Fatal(err)
					}
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				}
			}
			if calls != 4 {
				t.Fatalf("upstream calls = %d, want 4", calls)
			}
			if incoming.Get("X-Vertex-AI-LLM-Request-Type") != "dedicated" || incoming.Get("X-Vertex-AI-LLM-Shared-Request-Type") != "flex" {
				t.Fatal("mutated incoming headers")
			}
		})
	}
}

func TestDeepSeekRandomProfilesStrictPairingAndNoKeepAlive(t *testing.T) {
	seenProfiles := map[string]bool{}
	s, _, settings := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		ua := r.Header.Get("User-Agent")
		client := r.Header.Get("X-Goog-Api-Client")
		if r.Header.Get("Connection") != "" {
			t.Errorf("unexpected Connection header: %q", r.Header.Get("Connection"))
		}
		matched := false
		for _, p := range dshHeaderProfiles {
			if ua == p.sdk+", "+p.dsh && client == p.sdk {
				matched = true
				seenProfiles[p.dsh] = true
				break
			}
		}
		if !matched {
			t.Errorf("unpaired UA/Client: UA=%q Client=%q", ua, client)
		}
		_, _ = io.WriteString(w, `{"candidates":[]}`)
	})
	settings.UpstreamHeaderMode = config.ExpressHeadersDeepSeek
	for range 96 {
		request(t, s)
	}
	if len(seenProfiles) != len(dshHeaderProfiles) {
		t.Fatalf("expected all %d DSH profiles to be sampled, got %d: %v", len(dshHeaderProfiles), len(seenProfiles), seenProfiles)
	}
}

func TestVerifyLoopbackHandshake_BrowserUTLSAndDeepSeekModes(t *testing.T) {
	t.Cleanup(func() { _, _ = fingerprint.Apply(fingerprint.Selection{}) })
	_, _ = fingerprint.Apply(fingerprint.Selection{
		Enabled: true,
		Mode:    fingerprint.ModePreset,
		Preset:  "chrome_158",
		Locale:  "en-US",
	})

	browserReport, err := VerifyLoopbackHandshake(context.Background(), config.ExpressSettings{
		Enabled:            true,
		UpstreamHeaderMode: config.ExpressHeadersBrowser,
	})
	if err != nil {
		t.Fatalf("VerifyLoopbackHandshake(browser): %v", err)
	}
	if !browserReport.OK || browserReport.Mode != config.ExpressHeadersBrowser {
		t.Fatalf("unexpected browser report: %+v", browserReport)
	}
	if browserReport.TLSVersion != "TLS 1.3" || browserReport.ALPN != "h2" || browserReport.CipherSuite == "" {
		t.Fatalf("expected TLS 1.3 + h2 handshake, got %+v", browserReport)
	}
	if !strings.Contains(browserReport.Headers["User-Agent"], "Chrome/158.0.0.0") ||
		!strings.Contains(browserReport.Headers["Sec-Ch-Ua"], `"158"`) ||
		browserReport.Headers["Sec-Fetch-Site"] != "cross-site" ||
		browserReport.Headers["Sec-Fetch-Mode"] != "cors" ||
		browserReport.Headers["Sec-Fetch-Dest"] != "empty" ||
		browserReport.Headers["Accept-Language"] != "en-US,en;q=0.9" {
		t.Fatalf("browser Client Hints headers mismatch: %+v", browserReport.Headers)
	}
	if _, leaked := browserReport.Headers["X-Goog-Api-Key"]; leaked {
		t.Fatal("VerifyLoopbackHandshake leaked X-Goog-Api-Key")
	}

	dshReport, err := VerifyLoopbackHandshake(context.Background(), config.ExpressSettings{
		Enabled:            true,
		UpstreamHeaderMode: config.ExpressHeadersDeepSeek,
	})
	if err != nil {
		t.Fatalf("VerifyLoopbackHandshake(deepseek): %v", err)
	}
	if !dshReport.OK || dshReport.TLSVersion != "TLS 1.3" || dshReport.ALPN != "h2" ||
		!strings.Contains(dshReport.Headers["User-Agent"], "deepseek-harness/") ||
		!strings.Contains(dshReport.Headers["X-Goog-Api-Client"], "google-genai-sdk/") {
		t.Fatalf("unexpected deepseek handshake report: %+v", dshReport)
	}
}

func TestGlobalEndpointOnlyModelForcesLocationsGlobal(t *testing.T) {
	var seenPath string
	s, _, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		_, _ = io.WriteString(w, `{"candidates":[]}`)
	})
	resp, _, err := s.Open(context.Background(), Request{
		SingleAttempt: true,
		Path:          "v1beta1/projects/my-proj/locations/us-central1/publishers/google/models/gemini-nano-banana-3:generateContent",
		Model:         "gemini-nano-banana-3",
		Action:        "generateContent",
		Body:          payload(t, `{}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	want := "/v1beta1/projects/my-proj/locations/global/publishers/google/models/gemini-nano-banana-3:generateContent"
	if seenPath != want {
		t.Fatalf("seenPath=%q, want %q", seenPath, want)
	}
}
