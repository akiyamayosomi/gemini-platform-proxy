package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestBundleDecoderValidationAndCapacity(t *testing.T) {
	privStr, pubStr, err := config.GeneratePublicServiceKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	otherPriv, otherPub, err := config.GeneratePublicServiceKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	encode := func(raw string) string {
		tok, err := sealCredentialBundleRaw(pubStr, []byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	for _, raw := range []string{
		`{}`,
		`{"v":2,"accounts":[{"project_id":"p","key":"k"}]}`,
		`{"v":1,"accounts":[]}`,
		`{"v":1,"access_key":"legacy","accounts":[{"project_id":"p","key":"k"}]}`,
		`{"v":1,"accounts":[{"project_id":"bad/id","key":"key"}]}`,
		`{"v":1,"accounts":[{"project_id":"good","key":"bad\nkey"}]}`,
		`{"v":1,"accounts":[{"project_id":"p","key":"k"}]} {}`,
		`{"v":1,"accounts":[{"project_id":"p","key":"k"}],"unknown":true}`,
	} {
		_, err := openCredentialBundle(privStr, encode(raw))
		if err == nil || errors.Is(err, errCredentialBundleAuth) {
			t.Fatalf("invalid inner payload %s should fail format validation (400), got err=%v", raw, err)
		}
	}
	if _, err := openCredentialBundle(privStr, "plain-key"); !errors.Is(err, errCredentialBundleAuth) {
		t.Fatalf("unpackaged key should fail auth: %v", err)
	}
	if _, err := openCredentialBundle(privStr, strings.Repeat("x", MaxCredentialBundleBytes+1)); err == nil || errors.Is(err, errCredentialBundleAuth) {
		t.Fatalf("oversize bundle should fail size limit: %v", err)
	}

	// 篡改密文 / IV / 临时公钥 / 换错私钥均应返回 errCredentialBundleAuth (401)
	validTok, err := sealCredentialBundle(pubStr, []credentialAccount{{ProjectID: "proj-a", Key: "key-a"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openCredentialBundle(otherPriv, validTok); !errors.Is(err, errCredentialBundleAuth) {
		t.Fatalf("wrong private key must fail GCM auth: %v", err)
	}
	wrongPubTok, err := sealCredentialBundle(otherPub, []credentialAccount{{ProjectID: "proj-a", Key: "key-a"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openCredentialBundle(privStr, wrongPubTok); !errors.Is(err, errCredentialBundleAuth) {
		t.Fatalf("bundle encrypted with rotated/other public key must fail GCM auth: %v", err)
	}
	rawPacket, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimPrefix(validTok, credentialBundlePrefix))
	if err != nil {
		t.Fatal(err)
	}
	for _, offset := range []int{0, 10, 66, len(rawPacket) - 1} {
		tampered := append([]byte(nil), rawPacket...)
		tampered[offset] ^= 0xff
		tamperedTok := credentialBundlePrefix + base64.RawURLEncoding.EncodeToString(tampered)
		if _, err := openCredentialBundle(privStr, tamperedTok); !errors.Is(err, errCredentialBundleAuth) {
			t.Fatalf("tampered packet at byte %d must fail auth: %v", offset, err)
		}
	}

	var accounts []credentialAccount
	for i := 0; i < 64; i++ {
		accounts = append(accounts, credentialAccount{ProjectID: "project", Key: strings.Repeat("x", 120) + fmt.Sprint(i)})
	}
	token, err := sealCredentialBundle(pubStr, accounts)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := openCredentialBundle(privStr, token)
	if err != nil || len(decoded.Accounts) != 64 || len(token) <= 8192 {
		t.Fatal("large header did not decode", len(token), err)
	}
	// 验证缓存返回的切片是独立只读副本，调用方篡改不会污染后续缓存命中结果。
	decoded.Accounts[0].ProjectID = "mutated-by-caller"
	decodedAgain, err := openCredentialBundle(privStr, token)
	if err != nil || decodedAgain.Accounts[0].ProjectID != "project" {
		t.Fatalf("cached slice was mutated by caller: %+v err=%v", decodedAgain, err)
	}

	accounts = append(accounts, credentialAccount{ProjectID: "project", Key: "extra-65th-key"})
	overToken, err := sealCredentialBundle(pubStr, accounts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openCredentialBundle(privStr, overToken); err == nil || errors.Is(err, errCredentialBundleAuth) {
		t.Fatal("bundle exceeding 64 accounts was accepted")
	}
	duplicate := encode(`{"v":1,"accounts":[{"project_id":"p","key":"k"},{"project_id":"p","key":"k"}]}`)
	decoded, err = openCredentialBundle(privStr, duplicate)
	if err != nil || len(decoded.Accounts) != 1 {
		t.Fatal("duplicate pair not removed")
	}
}
func TestBundleServiceAuthRequiredAndConflictingQueryRejected(t *testing.T) {
	server := publicAPI(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid auth reached Google") })
	_, otherPub, err := config.GeneratePublicServiceKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	wrongPubBundle, err := sealCredentialBundle(otherPub, []credentialAccount{{ProjectID: "friend", Key: "private-google-key"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, token string
		want        int
	}{
		{"/express/no/v1beta/models", "", 401},
		{"/express/no/v1beta/models?key=secret", "", 401},
		{"/express/no/v1beta/models?key=secret", publicTestToken("friend", "key"), 400},
		{"/express/no/v1beta/models", "bad", 401},
		{"/express/no/v1beta/models", "sk-test-key", 403},
		{"/express/no/v1beta/models", config.GetProvider().PublicService().PublicKey, 401},
		{"/express/no/v1beta/models", "vx1.eyJ2IjoxfQ", 401},
		{"/express/no/v1beta/models", wrongPubBundle, 401},
	} {
		req, _ := http.NewRequest("GET", server.URL+tc.path, nil)
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatalf("path=%s token=%q got %d, want %d", tc.path, tc.token, resp.StatusCode, tc.want)
		}
	}
}
func TestBundleAccountsRotateEveryAttemptAnd404CorrectionDoesNotReuseKey(t *testing.T) {
	for _, discovery := range []bool{false, true} {
		t.Run(fmt.Sprint(discovery), func(t *testing.T) {
			var sequence []string
			server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				key := r.Header.Get("X-Goog-Api-Key")
				sequence = append(sequence, key+":"+r.URL.Path)
				if len(sequence) == 1 && discovery {
					w.WriteHeader(404)
					fmt.Fprint(w, `{"error":{"code":404,"message":"projects/123456/locations/global not found"}}`)
					return
				}
				if len(sequence) < 3 {
					w.WriteHeader(429)
					fmt.Fprint(w, `{"error":{"code":429,"message":"quota"}}`)
					return
				}
				fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"text":"finished"}]},"finishReason":"STOP"}]}`)
			})
			token := publicTestAccountsToken([]credentialAccount{{ProjectID: "first-project", Key: "first-key"}, {ProjectID: "second-project", Key: "second-key"}})
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "POST", server.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
			req.Header.Set("Authorization", "Bearer "+token)
			response, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			raw, _ := io.ReadAll(response.Body)
			if response.StatusCode != 200 || !strings.Contains(string(raw), "finished") || len(sequence) != 3 {
				t.Fatal(response.StatusCode, sequence, string(raw))
			}
			firstKey := strings.SplitN(sequence[0], ":", 2)[0]
			secondKey := strings.SplitN(sequence[1], ":", 2)[0]
			projects := map[string]string{"first-key": "first-project", "second-key": "second-project"}
			if projects[firstKey] == "" || projects[secondKey] == "" || firstKey == secondKey || !strings.HasPrefix(sequence[2], firstKey+":") {
				t.Fatal("rotation changed key/project pairing", sequence)
			}
			wanted := "/projects/" + projects[firstKey] + "/locations/global/"
			if discovery {
				wanted = "/projects/123456/locations/global/"
			}
			if !strings.Contains(sequence[0], "/projects/"+projects[firstKey]+"/locations/global/") || !strings.Contains(sequence[2], wanted) || !strings.Contains(sequence[1], "/projects/"+projects[secondKey]+"/locations/global/") {
				t.Fatal(sequence)
			}
		})
	}
}
func TestBundleConfigurationPageKeepsDraftsLocalAndRejectsNonJSON(t *testing.T) {
	server := publicAPI(t, func(http.ResponseWriter, *http.Request) { t.Error("configuration page reached Google") })
	response, err := http.Get(server.URL + "/credentials")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 200 || !strings.Contains(string(raw), `id="remember"`) || !strings.Contains(response.Header.Get("Content-Security-Policy"), "connect-src 'self'") || response.Header.Get("Set-Cookie") != "" {
		t.Fatal("configuration page privacy contract changed")
	}
	script, err := http.Get(server.URL + "/credentials.js")
	if err != nil {
		t.Fatal(err)
	}
	scriptBody, err := io.ReadAll(script.Body)
	script.Body.Close()
	if err != nil || script.StatusCode != 200 || !strings.Contains(string(scriptBody), "window.localStorage") {
		t.Fatal("credential form must use browser-local storage")
	}
	req, _ := http.NewRequest("POST", server.URL+"/credentials", strings.NewReader("private-key"))
	response, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatal("configuration page accepted data upload", response.StatusCode)
	}
}
