package express

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestPublicResponseFailure429UsesHTTPStreakAndRotation(t *testing.T) {
	for _, embedded := range []bool{false, true} {
		t.Run(fmt.Sprint(embedded), func(t *testing.T) {
			pool := publicFixture(t, func(w http.ResponseWriter, _ *http.Request) {
				if !embedded {
					w.WriteHeader(429)
				}
				fmt.Fprint(w, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota"}}`)
			})
			route := pool.NewRequestRoute("parity-request", "project")
			defer route.Close()
			session := pool.NewRequestSession("project", route)
			defer session.Close()
			req := publicReq(t, "dummy-key")
			var selected []string
			for range 3 {
				resp, node, err := session.Open(context.Background(), req)
				selected = append(selected, node.URI)
				if embedded {
					if err != nil {
						t.Fatal(err)
					}
					raw, _ := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					err = session.ObserveResponseFailure(req, node, resp, ResponseFailure(429, raw, "dummy-key"), time.Second, true)
				}
				var up *UpstreamError
				if !errors.As(err, &up) || up.Status != 429 || IsPublicTerminal(err) {
					t.Fatal(err)
				}
			}
			if selected[0] != selected[1] || selected[1] == selected[2] || session.rateLimits != 3 || session.streak != 1 {
				t.Fatalf("nodes=%v total429=%d streak=%d", selected, session.rateLimits, session.streak)
			}
		})
	}
}

func TestEmbeddedErrorRetainsExitEvidenceAndDoesNotMutateResponse(t *testing.T) {
	for _, verified := range []bool{false, true} {
		t.Run(fmt.Sprint(verified), func(t *testing.T) {
			pool := publicFixture(t, func(http.ResponseWriter, *http.Request) {})
			blocked := 0
			pool.opts.BlockExit = func(string) { blocked++ }
			route := pool.NewRequestRoute("req-evidence", "supplied")
			defer route.Close()
			session := pool.NewRequestSession("supplied", route)
			defer session.Close()
			node, _ := route.current()
			req := publicReq(t, "dummy-key")
			outbound, _ := http.NewRequest(http.MethodPost, Endpoint, nil)
			resp := &http.Response{StatusCode: 200, Request: outbound}
			if verified {
				resp.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{}}}
			}
			err := session.ObserveResponseFailure(req, node, resp, ResponseFailure(403,
				[]byte(`{"error":{"code":403,"message":"Your client does not have permission to get URL /v1"}}`), "dummy-key"), time.Second, true)
			if err == nil || (blocked == 1) != verified || resp.StatusCode != 200 {
				t.Fatalf("blocked=%d verified=%t status=%d err=%v", blocked, verified, resp.StatusCode, err)
			}
		})
	}
}

func TestEmbedded404CannotCorrectAfterOutputOrOnContinuation(t *testing.T) {
	for _, continuation := range []bool{false, true} {
		t.Run(fmt.Sprint(continuation), func(t *testing.T) {
			pool := publicFixture(t, func(http.ResponseWriter, *http.Request) {})
			route := pool.NewRequestRoute("req-embed-404", "supplied")
			defer route.Close()
			session := pool.NewRequestSession("supplied", route)
			defer session.Close()
			node, _ := route.current()
			req := publicReq(t, "dummy-key")
			if continuation {
				req.ContinuationSegment = 1
			}
			err := session.ObserveResponseFailure(req, node, nil, ResponseFailure(404,
				[]byte(`{"error":{"code":404,"message":"missing projects/123456/locations/global/models/test"}}`), "dummy-key"), time.Second, continuation)
			if !IsPublicTerminal(err) || IsPublicImmediateRetry(err) || session.EffectiveProject() != "supplied" {
				t.Fatalf("project=%s err=%v", session.EffectiveProject(), err)
			}
		})
	}
}
