package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPublicLocationRotationNativeAndOpenAI(t *testing.T) {
	for _, openAI := range []bool{false, true} {
		t.Run(fmt.Sprint(openAI), func(t *testing.T) {
			var paths, keys []string
			locations := []string{"global", "us", "europe-west1"}
			server := publicAPIWithLocations(t, 3, locations, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				paths = append(paths, r.URL.Path)
				keys = append(keys, r.Header.Get("X-Goog-Api-Key"))
				if len(paths) < 4 {
					w.WriteHeader(429)
					fmt.Fprint(w, `{"error":{"code":429,"message":"quota"}}`)
					return
				}
				fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"text":"region-ok"}]},"finishReason":"STOP"}]}`)
			})
			path := "/express/no/v1beta/models/gemini-4-argon:generateContent"
			body := `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`
			if openAI {
				path = "/express/yes/v1/chat/completions"
				body = `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hello"}]}`
			}
			req, _ := http.NewRequest(http.MethodPost, server.URL+path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+publicTestAccountsToken([]credentialAccount{{ProjectID: "a-project", Key: "key-a"}, {ProjectID: "b-project", Key: "key-b"}}))
			client := server.Client()
			client.Timeout = 10 * time.Second
			response, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			raw, _ := io.ReadAll(response.Body)
			if response.StatusCode != 200 || !strings.Contains(string(raw), "region-ok") || len(paths) != 4 {
				t.Fatalf("status=%d calls=%d body=%s", response.StatusCode, len(paths), raw)
			}
			first := -1
			for i, location := range locations {
				if strings.Contains(paths[0], "/locations/"+location+"/") {
					first = i
				}
			}
			if first < 0 {
				t.Fatal(paths)
			}
			for i, path := range paths {
				project := map[string]string{"key-a": "a-project", "key-b": "b-project"}[keys[i]]
				if !strings.Contains(path, "/locations/"+locations[(first+i)%len(locations)]+"/") || project == "" || !strings.Contains(path, "/projects/"+project+"/") || (i > 0 && keys[i] == keys[i-1]) {
					t.Fatalf("attempt %d changed rotation or key/project pairing: %s", i, path)
				}
			}
		})
	}
}

func TestPublicContinuationPinsRandomLocation(t *testing.T) {
	var firstPath, firstKey string
	calls := 0
	_, server, _ := newPublicContinuationServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if calls == 1 {
			firstPath, firstKey = r.URL.Path, r.Header.Get("X-Goog-Api-Key")
			fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"first\"}]}}]}\n\n")
			fmt.Fprint(w, "data: {\"candidates\":[{\"finishReason\":\"CONTINUATION\",\"continuationToken\":\"test-region-checkpoint\"}]}\n\n")
			return
		}
		if r.URL.Path != firstPath || r.Header.Get("X-Goog-Api-Key") != firstKey || body["continuationToken"] != "test-region-checkpoint" {
			t.Error("continuation changed the original location, credential or checkpoint")
		}
		fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"second\"}]},\"finishReason\":\"STOP\"}]}\n\n")
	}, "us", "global", "europe-west1")
	response, err := server.Client().Do(publicTestRequest(http.MethodPost, server.URL+"/express/no/v1beta/models/gemini-4-argon:streamGenerateContent", "region-user", "dummy-key", strings.NewReader(`{"contents":[{"parts":[{"text":"hello"}]}]}`)))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	if response.StatusCode != 200 || calls != 2 || !strings.Contains(string(raw), "first") || !strings.Contains(string(raw), "second") {
		t.Fatalf("status=%d calls=%d body=%s", response.StatusCode, calls, raw)
	}
}
