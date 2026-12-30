package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func (d *updateDrain) control(method string) updateDrainStatus {
	return d.controlMode(method, false)
}

func TestUpdateDrainWaitsForOutputThenCancelsQueuedRequests(t *testing.T) {
	drain := &updateDrain{}
	outputting, finishOutput, _ := drain.admit(context.Background())
	queued, finishQueued, _ := drain.admit(context.Background())
	if !claimUpdateOutput(outputting) {
		t.Fatal("failed to start output")
	}
	if got := drain.control(http.MethodPost); got != (updateDrainStatus{Active: 2, Output: 1, SupportsWaitForIdle: true}) {
		t.Fatal(got)
	}
	if queued.Err() != nil || outputting.Err() != nil {
		t.Fatal("drain interrupted requests while a stream was outputting")
	}
	finishOutput()
	if got := drain.control(http.MethodPost); got != (updateDrainStatus{Draining: true, Active: 1, SupportsWaitForIdle: true}) {
		t.Fatal(got)
	}
	if !errors.Is(context.Cause(queued), errUpdateDrain) || claimUpdateOutput(queued) {
		t.Fatal("a canceled request could still start output")
	}
	if _, _, admitted := drain.admit(context.Background()); admitted {
		t.Fatal("new request admitted during drain")
	}
	finishQueued()
	if got := drain.control(http.MethodGet); got != (updateDrainStatus{Draining: true, SupportsWaitForIdle: true}) {
		t.Fatal(got)
	}
	drain.control(http.MethodDelete)
	if _, done, admitted := drain.admit(context.Background()); !admitted {
		t.Fatal("admission stayed closed after releasing the drain")
	} else {
		done()
	}
}

func TestUpdateDrainIdleModeDoesNotCancelWaitingRequests(t *testing.T) {
	drain := &updateDrain{}
	adm := &AdminHandler{update: drain}
	post := func() updateDrainStatus {
		w := httptest.NewRecorder()
		adm.adminUpdateDrain(w, httptest.NewRequest(http.MethodPost, "/requests/update-drain?mode=idle", nil))
		var got updateDrainStatus
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
			t.Fatal(w.Code, err)
		}
		return got
	}
	ctx, finish, _ := drain.admit(context.Background())
	if got := post(); got.Draining || got.Active != 1 || got.Output != 0 || ctx.Err() != nil {
		t.Fatal(got, ctx.Err())
	}
	finish()
	if got := post(); !got.Draining || got.Active != 0 {
		t.Fatal(got)
	}
	if _, _, admitted := drain.admit(context.Background()); admitted {
		t.Fatal("admitted a request after entering idle drain")
	}
}

func TestUpdateDrainReturnsExactMessageWithAndWithoutHeartbeat(t *testing.T) {
	for _, heartbeat := range []bool{false, true} {
		drain := &updateDrain{}
		ctx, finish, _ := drain.admit(context.Background())
		w := httptest.NewRecorder()
		sw := newSSEWriter(w, "text/event-stream")
		if heartbeat {
			sw.write(": keep-alive\n\n")
		}
		drain.control(http.MethodPost)
		e := finishCanceledGeminiStream(w, sw, ctx, ctx, "")
		if e == nil || e.Code != http.StatusServiceUnavailable {
			t.Fatal(e)
		}
		finish()
		payload := w.Body.String()
		wantStatus := http.StatusServiceUnavailable
		if heartbeat {
			const prefix = ": keep-alive\n\ndata: "
			if !strings.HasPrefix(payload, prefix) {
				t.Fatal(payload)
			}
			payload = strings.TrimPrefix(payload, prefix)
			wantStatus = http.StatusOK
		}
		var body struct {
			Error struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(payload), &body); err != nil ||
			w.Code != wantStatus || body.Error.Code != http.StatusServiceUnavailable ||
			len(strings.Split(body.Error.Message, " | ")) != 3 ||
			!strings.HasPrefix(body.Error.Message, "HTTP 503 | ") ||
			!strings.Contains(body.Error.Message, updateDrainMessage) {
			t.Fatal(w.Code, payload, err)
		}
		if !heartbeat && w.Header().Get("Retry-After") != "3" {
			t.Fatalf("expected Retry-After: 3 on update drain, got %q", w.Header().Get("Retry-After"))
		}
	}
}
