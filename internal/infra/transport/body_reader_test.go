package transport

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSessionKeepsRemainingLengthOfOrdinaryReader(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil || string(data) != "body" || r.ContentLength != 4 {
			t.Errorf("remaining body changed: %q len=%d err=%v", data, r.ContentLength, err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	session, err := NewNetworkClient(nil).CreateSession(5, "", "remaining-reader")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	reader := bytes.NewReader([]byte("oldbody"))
	_, _ = reader.Seek(3, io.SeekStart)
	response, err := session.Do(context.Background(), "POST", server.URL, nil, reader)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("unexpected status %d", response.StatusCode)
	}
}
