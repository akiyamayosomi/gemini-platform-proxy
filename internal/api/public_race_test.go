package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type publicTestDialer struct{ transport.ProxyDialer }

func (publicTestDialer) CreateDialer(string, string) (func(context.Context, string, string) (net.Conn, error), func(), error) {
	return (&net.Dialer{}).DialContext, func() {}, nil
}
func publicAPI(t *testing.T, up http.HandlerFunc) *httptest.Server {
	t.Helper()
	return publicAPIWithNodes(t, 2, up)
}

func publicAPIWithNodes(t *testing.T, nodeCount int, up http.HandlerFunc) *httptest.Server {
	return publicAPIWithLocations(t, nodeCount, nil, up)
}

func publicAPIWithLocations(t *testing.T, nodeCount int, locations []string, up http.HandlerFunc) *httptest.Server {
	t.Helper()
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected call to private fallback upstream")
	}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		c.PublicService.Mode = "proxy"
		c.PersonalGatewayEnabled = config.BoolPtr(false)
		c.Express.Enabled = true
		c.Express.Locations = append([]string(nil), locations...)
		c.Express.RetryIntervalSeconds = 1
		c.Express.SwitchAfter429 = 2
	})
	target := httptest.NewServer(up)
	t.Cleanup(target.Close)
	nodes := make([]express.Node, nodeCount)
	for i := range nodes {
		name := string(rune('A' + i))
		nodes[i] = express.Node{URI: "proxy-" + strings.ToLower(name), Name: name}
	}
	pool := express.NewPublicPool(express.Options{
		Settings: func() config.ExpressSettings { return config.PublicExpressSettings(config.GetProvider()) },
		Endpoint: target.URL + "/v1/publishers/google/models/",
		Dialer:   publicTestDialer{},
		Nodes:    func() []express.Node { return nodes },
	}, "")
	server := httptest.NewServer(NewServer(ServerDeps{VC: fx.vc, Keys: fx.keys, Cfg: config.GetProvider(), Public: pool}).Handler())
	t.Cleanup(server.Close)
	return server
}
func publicTestToken(project, key string) string {
	return publicTestAccountsToken([]credentialAccount{{ProjectID: project, Key: key}})
}
func publicTestAccountsToken(accounts []credentialAccount) string {
	token, err := sealCredentialBundle(config.GetProvider().PublicService().PublicKey, accounts)
	if err != nil {
		panic(err)
	}
	return token
}
func publicTestRequest(method, address, project, key string, body io.Reader) *http.Request {
	req, _ := http.NewRequest(method, address, body)
	req.Header.Set("Authorization", "Bearer "+publicTestToken(project, key))
	return req
}

func TestPublicAPINativeRawPassthrough(t *testing.T) {
	for _, tc := range []struct {
		path, auth string
		stream     bool
	}{
		{"/express/no/v1beta/models/gemini-4-argon:generateContent", "visitor-studio", false},
		{"/express/no/v1/publishers/google/models/gemini-4-argon:streamGenerateContent?alt=sse", "visitor-vertex", true},
	} {
		t.Run(tc.path, func(t *testing.T) {
			raw := `{ "contents":[{"role":"user","parts":[{"text":"hello"}]}],"generationConfig":{"temperature":0.37,"futureOption":7},"unknown":{"preserve":true},"tools":[{"functionDeclarations":[{"name":"client_tool"}]}] }`
			calls := 0
			server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				b, _ := io.ReadAll(r.Body)
				if string(b) != raw {
					t.Errorf("no mode changed payload: %s", b)
				}
				expected := "visitor-studio"
				if tc.auth != "" {
					expected = tc.auth
				}
				if r.Header.Get("X-Goog-Api-Key") != expected || r.Header.Get("Authorization") != "" || r.URL.Query().Get("key") != "" {
					t.Error("wrong credentials")
				}
				if !strings.Contains(r.URL.Path, "/projects/friend/locations/global/") {
					t.Error(r.URL.Path)
				}
				response := `{"candidates":[{"content":{"role":"model","parts":[{"text":"answer"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":1,"totalTokenCount":3}}`
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: %s\n\n", response)
				} else {
					fmt.Fprint(w, response)
				}
			})
			req := publicTestRequest("POST", server.URL+tc.path, "friend", tc.auth, strings.NewReader(raw))
			if tc.auth != "" {
				req.Header.Set("Authorization", "Bearer "+publicTestToken("friend", tc.auth))
			}
			response, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			b, _ := io.ReadAll(response.Body)
			if response.StatusCode != 200 || !strings.Contains(string(b), "answer") || calls != 1 {
				t.Fatal(response.StatusCode, string(b), calls)
			}
		})
	}
}

func TestPublicAPIFakeNonStreamKeepsWaitingAndDeliversOneFrame(t *testing.T) {
	releaseUpstream := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseUpstream) }) }
	defer release()
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		const want = "/v1beta1/projects/fake-test/locations/global/publishers/google/models/gemini-4-argon:generateContent"
		if r.URL.Path != want || r.URL.Query().Get("alt") != "" {
			t.Errorf("expected ordinary generateContent, got %s", r.URL.RequestURI())
		}
		select {
		case <-releaseUpstream:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"complete reply"}]},"finishReason":"STOP"}]}`)
		case <-r.Context().Done():
		}
	})
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	stats.Init(store)
	defer stats.Close()

	path := "/express/no/v1beta/models/" + url.PathEscape("假非流-gemini-4-argon") + ":streamGenerateContent?alt=sse"
	req := publicTestRequest(http.MethodPost, server.URL+path, "fake-test", "test-upstream-key",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"test"}]}]}`))
	client := &http.Client{Timeout: 28 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	stream := bufio.NewReader(resp.Body)
	comment, err := stream.ReadString('\n')
	if err != nil || comment != ": keep-alive\n" {
		t.Fatal(comment, err)
	}
	foundWaiting := false
	for _, request := range stats.ActiveRequests() {
		if request.UseID == "fake-test" {
			foundWaiting = !request.OutputStarted && request.TTFBMs == 0
			break
		}
	}
	if !foundWaiting {
		t.Fatal("heartbeat did not leave the request in its waiting state")
	}
	release()
	tail, err := io.ReadAll(stream)
	body := string(tail)
	if err != nil || strings.Count(body, "data: ") != 1 ||
		!strings.Contains(body, "complete reply") || !strings.Contains(body, `"finishReason":"STOP"`) {
		t.Fatal(body, err)
	}
}

func TestPublicAPIAdjustmentsAndClosedPaths(t *testing.T) {
	calls := 0
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		b, _ := io.ReadAll(r.Body)
		toolName := syntheticToolNameFrom(t, variablesOf(t, b))
		if toolName == "" || !strings.Contains(string(b), "maxOutputTokens") {
			t.Error("policy not applied", string(b))
		}
		fmt.Fprintf(w, `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":%q,"args":{"content":"tool answer"}}}]},"finishReason":"STOP"}]}`, toolName)
	})
	for _, mode := range []string{"/yes"} {
		req := publicTestRequest("POST", server.URL+"/express"+mode+"/v1beta/models/"+url.PathEscape("抗截断-gemini-4-argon")+":generateContent", "visitor", "own-key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != 200 || !strings.Contains(string(b), "tool answer") {
			t.Fatal(response.StatusCode, string(b))
		}
	}
	for _, path := range []string{"/", "/v1beta/models/gemini-4-argon:generateContent", "/v1/chat/completions", "/express/v1beta/models/gemini-4-argon:generateContent", "/express/friend/maybe/v1beta/models/gemini-4-argon:generateContent"} {
		req, _ := http.NewRequest("POST", server.URL+path, strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
		response, _ := http.DefaultClient.Do(req)
		response.Body.Close()
		if response.StatusCode != 404 {
			t.Error(path, response.StatusCode)
		}
	}
	req := publicTestRequest("POST", server.URL+"/express/no/v1beta/models/"+url.PathEscape("抗截断-gemini-4-argon")+":generateContent", "friend", "key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	resp, _ := http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != 400 || calls != 1 {
		t.Fatal(resp.StatusCode, calls)
	}
}
func TestPublicAPITerminalErrorIsReturned(t *testing.T) {
	calls := 0
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"API key not valid"}}`)
	})
	req := publicTestRequest("POST", server.URL+"/express/no/v1beta/models/gemini-4-argon:streamGenerateContent", "friend", "bad-key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	ctx, cancel := context.WithTimeout(context.Background(), 3e9)
	defer cancel()
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 400 || calls != 1 || !strings.Contains(string(b), "API key not valid") {
		t.Fatal(resp.StatusCode, calls, string(b))
	}
}
func TestPublicAPIRecordsSuppliedIdentityAndProjectDiscovery(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := db.NewUsageStore(database)
	stats.Init(store)
	defer stats.Close()
	calls := 0
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"code":404,"message":"projects/123456/locations/global not found"}}`)
			return
		}
		fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	})
	req := publicTestRequest("POST", server.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", "entered-by-friend", "very-private-visitor-key", strings.NewReader(`{"userId":"forged-username","contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	req.Header.Set("X-User-Id", "another-forged-user")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	stats.Close()
	page, err := store.History(1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].UseID != "entered-by-friend" || page.Items[0].APIKeyName != "public-arena" || page.Items[0].PersonalDirect {
		t.Fatal(page)
	}
	raw, _ := json.Marshal(page.Items[0])
	if strings.Contains(string(raw), "very-private-visitor-key") {
		t.Fatal("key leaked into history")
	}
	if !strings.Contains(page.Items[0].ToolTransportAudit, `"discovered_project":"123456"`) || !strings.Contains(page.Items[0].ToolTransportAudit, `"corrected":true`) {
		t.Fatal(page.Items[0].ToolTransportAudit)
	}
}
func TestPublicAPIConcurrentStreamsNeverCrossAndCancelIsLocal(t *testing.T) {
	cancelStarted := make(chan struct{})
	var attemptMu sync.Mutex
	attempts := map[string]int{}
	firstKeys := map[string]string{}
	server := publicAPIWithNodes(t, 65, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var request struct {
			Contents []struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"contents"`
		}
		if json.Unmarshal(b, &request) != nil || len(request.Contents) == 0 {
			w.WriteHeader(400)
			return
		}
		marker := request.Contents[0].Parts[0].Text
		attemptMu.Lock()
		attempts[marker]++
		attempt := attempts[marker]
		key := r.Header.Get("X-Goog-Api-Key")
		if attempt == 1 {
			firstKeys[marker] = key
		}
		firstKey := firstKeys[marker]
		attemptMu.Unlock()
		expectedKey := firstKey
		if attempt%2 == 0 {
			expectedKey = "key-a-" + marker
			if firstKey == expectedKey {
				expectedKey = "key-b-" + marker
			}
		}
		if (firstKey != "key-a-"+marker && firstKey != "key-b-"+marker) || key != expectedKey {
			t.Error("upstream key/prompt crossed")
			w.WriteHeader(400)
			return
		}
		project := "shared-project-a"
		if key == "key-b-"+marker {
			project = "shared-project-b"
		}
		if !strings.Contains(r.URL.Path, "/projects/"+project+"/") {
			t.Error("upstream key/project pairing crossed")
			w.WriteHeader(400)
			return
		}
		if marker == "cancel" {
			close(cancelStarted)
			<-r.Context().Done()
			return
		}
		if attempt == 1 {
			w.WriteHeader(429)
			fmt.Fprint(w, `{"error":{"code":429,"message":"quota"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if toolName := syntheticToolNameFrom(t, variablesOf(t, b)); toolName != "" {
			fmt.Fprintf(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"functionCall\":{\"name\":%q,\"args\":{\"content\":%q}}}]}}]}\n\n", toolName, marker)
		} else {
			fmt.Fprintf(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":%q}]}}]}\n\n", marker)
		}
		w.(http.Flusher).Flush()
		time.Sleep(time.Millisecond * 5)
		fmt.Fprint(w, "data: {\"candidates\":[{\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"totalTokenCount\":1}}\n\n")
	})
	send := func(ctx context.Context, marker, mode string) (string, error) {
		raw := fmt.Sprintf(`{"contents":[{"role":"user","parts":[{"text":%q}]}]}`, marker)
		req, _ := http.NewRequestWithContext(ctx, "POST", server.URL+"/express/"+mode+"/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse", strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+publicTestAccountsToken([]credentialAccount{{ProjectID: "shared-project-a", Key: "key-a-" + marker}, {ProjectID: "shared-project-b", Key: "key-b-" + marker}}))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			return string(b), fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return string(b), err
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	canceled := make(chan error, 1)
	go func() { _, err := send(canceledCtx, "cancel", "no"); canceled <- err }()
	select {
	case <-cancelStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("cancel fixture did not start")
	}
	ctx, stop := context.WithTimeout(context.Background(), 8*time.Second)
	defer stop()
	var wg sync.WaitGroup
	markerRE := regexp.MustCompile(`reply=[0-9]{8};`)
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			marker := fmt.Sprintf("reply=%08d;", i)
			mode := "no"
			if i%2 == 1 {
				mode = "yes"
			}
			body, err := send(ctx, marker, mode)
			if err != nil {
				t.Error(err)
				return
			}
			matches := markerRE.FindAllString(body, -1)
			if len(matches) != 1 || matches[0] != marker {
				t.Errorf("response crossed for %s: %s", marker, body)
			}
		}(i)
	}
	cancel()
	select {
	case err := <-canceled:
		if err == nil {
			t.Error("canceled request succeeded")
		}
	case <-time.After(time.Second):
		t.Error("cancellation stuck")
	}
	wg.Wait()
}
func TestPublicAPIStudioModelListRemainsInsideProjectScope(t *testing.T) {
	server := publicAPI(t, func(http.ResponseWriter, *http.Request) { t.Error("listing models must not call Google") })
	response, err := http.DefaultClient.Do(publicTestRequest("GET", server.URL+"/express/no/v1beta/models", "friend", "visitor-key", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body struct {
		Models []struct {
			Name    string   `json:"name"`
			Methods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if json.NewDecoder(response.Body).Decode(&body) != nil || response.StatusCode != 200 || len(body.Models) == 0 {
		t.Fatal("Studio cannot retrieve model list", response.StatusCode)
	}
	for _, model := range body.Models {
		if strings.Contains(model.Name, "抗截断-") {
			t.Fatal("no mode listed forbidden model", model.Name)
		}
		if len(model.Methods) == 0 {
			t.Fatal("model missing supported methods")
		}
	}
}
func TestPublicRaceWaitUsesRacingTimeoutAndRetriesBeforeLegacyDeadline(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		current := attempts
		mu.Unlock()
		if current == 1 {
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"recovered\"}]},\"finishReason\":\"STOP\"}]}\n\n")
	})
	ex := config.GetProvider().ExpressSettings()
	ex.AttemptWaitTimeoutSeconds = 1
	if err := config.WriteSettings(map[string]any{"express": ex}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := publicTestRequest("POST", server.URL+"/express/no/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse", "test-project", "test-key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	response, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	mu.Lock()
	count := attempts
	mu.Unlock()
	if response.StatusCode != 200 || !strings.Contains(string(raw), "recovered") || count != 2 {
		t.Fatalf("status=%d attempts=%d body=%s", response.StatusCode, count, raw)
	}
}

func TestPublicAPISingleSourceAttemptWaitTimeout(t *testing.T) {
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/gemini-4-carbon:streamGenerateContent") {
			t.Error("request did not reach the Carbon endpoint")
		}
		delay := time.NewTimer(1250 * time.Millisecond)
		defer delay.Stop()
		select {
		case <-r.Context().Done():
			return
		case <-delay.C:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"carbon response\"}]},\"finishReason\":\"STOP\"}]}\n\n")
		}
	})
	ex := config.GetProvider().ExpressSettings()
	ex.AttemptWaitTimeoutSeconds = 4
	if err := config.WriteSettings(map[string]any{"express": ex}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	req := publicTestRequest("POST", server.URL+"/express/no/v1beta/models/gemini-4-carbon:streamGenerateContent?alt=sse", "test-project", "test-key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 200 || !strings.Contains(string(body), "carbon response") {
		t.Fatalf("status=%d err=%v body=%s", resp.StatusCode, err, body)
	}
}

func TestPublicNonStreamingSkipsQueueTimeout(t *testing.T) {
	for _, mode := range []string{"no", "yes"} {
		t.Run(mode, func(t *testing.T) {
			var calls int
			var mu sync.Mutex
			modelPath := "gemini-4-carbon"
			if mode == "yes" {
				modelPath = url.PathEscape("抗截断-gemini-4-carbon")
			}
			server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				calls++
				mu.Unlock()
				reqBytes, _ := io.ReadAll(r.Body)
				stream := strings.HasSuffix(r.URL.Path, ":streamGenerateContent")
				if stream != (mode == "yes") {
					t.Error("unexpected upstream response mode")
				}
				select {
				case <-r.Context().Done():
					return
				case <-time.After(1250 * time.Millisecond):
				}
				if stream {
					toolName := syntheticToolNameFrom(t, variablesOf(t, reqBytes))
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"name\":%q,\"args\":{\"content\":\"completed\"}}}]},\"finishReason\":\"STOP\"}]}\n\n", toolName)
				} else {
					fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"completed"}]},"finishReason":"STOP"}]}`)
				}
			})
			ex := config.GetProvider().ExpressSettings()
			ex.AttemptWaitTimeoutSeconds = 1
			if err := config.WriteSettings(map[string]any{"express": ex}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			req := publicTestRequest("POST", server.URL+"/express/"+mode+"/v1beta/models/"+modelPath+":generateContent", "test-project", "test-key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
			resp, err := http.DefaultClient.Do(req.WithContext(ctx))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			mu.Lock()
			count := calls
			mu.Unlock()
			if err != nil || resp.StatusCode != 200 || count != 1 || !strings.Contains(string(body), "completed") {
				t.Fatalf("status=%d calls=%d err=%v body=%s", resp.StatusCode, count, err, body)
			}
		})
	}
}

func TestPublicStreamingQueueOverride(t *testing.T) {
	for _, tc := range []struct{ path, model string }{
		{"/no/cs0", "gemini-4-argon"},
		{"/no/cs1/cs4/high/future", "gemini-4-carbon"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, "/"+tc.model+":streamGenerateContent") {
					t.Error("URL options leaked into the upstream path")
				}
				select {
				case <-r.Context().Done():
					return
				case <-time.After(1250 * time.Millisecond):
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"completed\"}]},\"finishReason\":\"STOP\"}]}\n\n")
			})
			ex := config.GetProvider().ExpressSettings()
			ex.AttemptWaitTimeoutSeconds = 1
			if err := config.WriteSettings(map[string]any{"express": ex}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			req := publicTestRequest("POST", server.URL+"/express"+tc.path+"/v1beta/models/"+tc.model+":streamGenerateContent", "test-project", "test-key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
			resp, err := http.DefaultClient.Do(req.WithContext(ctx))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != 200 || !strings.Contains(string(body), "completed") {
				t.Fatalf("status=%d err=%v body=%s", resp.StatusCode, err, body)
			}
		})
	}
}

func TestPublicQueueTimeoutParsing(t *testing.T) {
	for _, value := range []string{"cs", "cs-1", "cs1.5", "cs+3", "cs9223372037"} {
		if _, ok := parsePublicQueueTimeout(value); ok {
			t.Errorf("accepted %q", value)
		}
	}
	if got, ok := parsePublicQueueTimeout("cs120"); !ok || got != 120*time.Second {
		t.Fatalf("duration=%v valid=%v", got, ok)
	}
}

func TestPrivateExpressAliasWorksWhilePublicDisabled(t *testing.T) {
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Goog-Api-Key") != "visitor-key" {
			t.Error("alias lost upstream credentials")
		}
		fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"text":"alias reply"}]},"finishReason":"STOP"}]}`)
	})
	if err := config.WriteSettings(map[string]any{"express": map[string]any{"enabled": false, "private_enabled": true, "private_path": "express1"}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		want int
		auth bool
	}{
		{"/express/yes/v1beta/models", 503, true},
		{"/express1/yes/v1beta/models", 200, true},
		{"/express1/yes/v1beta/models", 401, false},
	} {
		req := publicTestRequest("GET", server.URL+tc.path, "friend", "visitor-key", nil)
		if !tc.auth {
			req.Header.Del("Authorization")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatalf("%s = %d, want %d", tc.path, resp.StatusCode, tc.want)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	req := publicTestRequest("POST", server.URL+"/express1/yes/v1beta/models/gemini-4-argon:generateContent", "friend", "visitor-key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "alias reply") {
		t.Fatalf("status=%d body=%s", resp.StatusCode, raw)
	}
}

func TestPrivateExpressPathAndSwitchApplyImmediately(t *testing.T) {
	server := publicAPI(t, func(http.ResponseWriter, *http.Request) { t.Error("model list must not call Google") })
	for _, tc := range []struct {
		enabled         bool
		path, requested string
		want            int
	}{
		{true, "private-test", "express1", 404},
		{true, "private-test", "private-test", 200},
		{false, "private-test", "private-test", 404},
	} {
		if err := config.WriteSettings(map[string]any{"express": map[string]any{"enabled": false, "private_enabled": tc.enabled, "private_path": tc.path}}); err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(publicTestRequest("GET", server.URL+"/"+tc.requested+"/yes/v1beta/models", "friend", "visitor-key", nil))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatalf("%+v got %d", tc, resp.StatusCode)
		}
	}
}

func TestPublicAPILocationAppliesAcrossProjectCorrection(t *testing.T) {
	calls := 0
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if !strings.Contains(r.URL.Path, "/locations/us-central1/") {
			t.Error("configured location lost", r.URL.Path)
		}
		if calls == 1 {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"code":404,"message":"projects/123456789/locations/global/publishers/google/models/test not found"}}`)
			return
		}
		if !strings.Contains(r.URL.Path, "/projects/123456789/") {
			t.Error("project correction lost")
		}
		fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"text":"regional response"}]},"finishReason":"STOP"}]}`)
	})
	ex := config.GetProvider().ExpressSettings()
	ex.Enabled = true
	ex.Location = "us-central1"
	ex.Locations = []string{"us-central1"}
	if err := config.WriteSettings(map[string]any{"express": ex}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := publicTestRequest("POST", server.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", "friend", "visitor-key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || calls != 2 || !strings.Contains(string(raw), "regional response") {
		t.Fatalf("calls=%d status=%d body=%s", calls, resp.StatusCode, raw)
	}
}
