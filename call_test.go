package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// TestFullCall plays one whole phone call against a fake Telnyx and a fake
// Gemini: webhook → stream → greeting audio → caller audio → check_slot →
// caller interrupts → end_call → hangup.
func TestFullCall(t *testing.T) {
	c, loc := testClinic(t)
	cfg := Config{
		Clinic: c, Loc: loc, GeminiModel: "gemini-4-live", GeminiVoice: "Kore", GeminiAPIKey: "test",
		TelnyxAPIKey: "test", PublicHost: "example.test", MaxCalls: 2, MaxCallMinutes: 1,
		BookingsFile: filepath.Join(t.TempDir(), "bookings.csv"),
	}

	// Fake Telnyx REST API: records the actions we take.
	var mu sync.Mutex
	var actions []string
	telnyx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		actions = append(actions, r.URL.Path)
		mu.Unlock()
		w.Write([]byte(`{}`))
	}))
	defer telnyx.Close()
	telnyxAPI = telnyx.URL

	// Fake Gemini Live.
	gotSetup := make(chan geminiSetup, 1)
	gotTool := make(chan geminiFunctionResponse, 4)
	gemini := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		var setup geminiSetupMsg
		if ws.ReadJSON(&setup) != nil {
			return
		}
		gotSetup <- setup.Setup
		ws.WriteJSON(map[string]any{"setupComplete": map[string]any{}})

		audio := base64.StdEncoding.EncodeToString(make([]byte, 4800)) // 100 ms of 24 kHz PCM16
		speak := func() {
			ws.WriteJSON(map[string]any{"serverContent": map[string]any{
				"modelTurn":           map[string]any{"parts": []any{map[string]any{"inlineData": map[string]any{"mimeType": "audio/pcm;rate=24000", "data": audio}}}},
				"outputTranscription": map[string]any{"text": "Namaste"},
			}})
		}
		done := func() { ws.WriteJSON(map[string]any{"serverContent": map[string]any{"turnComplete": true}}) }

		step := 0
		for {
			_, raw, err := ws.ReadMessage()
			if err != nil {
				return
			}
			var m map[string]json.RawMessage
			json.Unmarshal(raw, &m)
			if tr, ok := m["toolResponse"]; ok {
				var x struct {
					FunctionResponses []geminiFunctionResponse `json:"functionResponses"`
				}
				json.Unmarshal(tr, &x)
				for _, fr := range x.FunctionResponses {
					gotTool <- fr
				}
			}
			switch {
			case step == 0 && bytes.Contains(raw, []byte(`"text"`)): // greeting request
				speak()
				done()
				step = 1
			case step == 1 && bytes.Contains(raw, []byte(`"audio"`)): // caller spoke
				ws.WriteJSON(map[string]any{"toolCall": map[string]any{"functionCalls": []any{
					map[string]any{"id": "t1", "name": "check_slot", "args": map[string]any{"start_time": "2026-12-16T17:00:00+05:30"}},
				}}})
				step = 2
			case step == 2 && m["toolResponse"] != nil:
				speak()
				ws.WriteJSON(map[string]any{"serverContent": map[string]any{"interrupted": true}})
				ws.WriteJSON(map[string]any{"toolCall": map[string]any{"functionCalls": []any{
					map[string]any{"id": "t2", "name": "end_call", "args": map[string]any{"summary": "test"}},
				}}})
				step = 3
			case step == 3 && m["toolResponse"] != nil:
				speak()
				done()
				step = 4
			}
		}
	}))
	defer gemini.Close()
	geminiLiveURL = "ws" + strings.TrimPrefix(gemini.URL, "http")

	booker := &Booker{clinic: c, loc: loc, file: cfg.BookingsFile}
	calls := NewCalls(cfg, booker)
	mux := http.NewServeMux()
	mux.HandleFunc("/webhook", HandleWebhook(cfg, calls))
	mux.HandleFunc("/media-stream", HandleMediaStream(cfg, calls))
	app := httptest.NewServer(mux)
	defer app.Close()

	// 1. Telnyx says the call was answered.
	body := `{"data":{"event_type":"call.answered","payload":{"call_control_id":"cc-1","from":"+919800000000","to":"+15550000000"}}}`
	resp, err := http.Post(app.URL+"/webhook", "application/json", strings.NewReader(body))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("webhook: %v %v", err, resp)
	}

	// 2. Telnyx opens the media stream.
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(app.URL, "http")+"/media-stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.WriteJSON(map[string]any{"event": "connected"})
	ws.WriteJSON(map[string]any{"event": "start", "start": map[string]any{"call_control_id": "cc-1", "stream_id": "s1"}})

	setup := <-gotSetup
	if setup.Model != "models/gemini-4-live" || !strings.Contains(setup.SystemInstruction.Parts[0].Text, c.FirstLine()) {
		t.Fatalf("bad setup: model=%s", setup.Model)
	}
	if len(setup.Tools) != 1 || setup.Tools[0].FunctionDeclarations[0].Behavior != "BLOCKING" {
		t.Fatalf("tools not declared as BLOCKING: %+v", setup.Tools)
	}

	// 3. Read what we play to the caller; send caller audio once the greeting arrives.
	var media, clears int
	ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	sentAudio := false
	for {
		var m map[string]any
		if err := ws.ReadJSON(&m); err != nil {
			break // the server closes the stream after hanging up
		}
		switch m["event"] {
		case "media":
			media++
			if !sentAudio {
				sentAudio = true
				ws.WriteJSON(map[string]any{"event": "media", "media": map[string]any{"track": "inbound", "payload": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xFF}, 160))}})
			}
		case "clear":
			clears++
		}
	}

	if media < 3 || clears != 1 {
		t.Errorf("media=%d clears=%d, want >=3 media and 1 clear (barge-in)", media, clears)
	}
	fr := <-gotTool
	if fr.Name != "check_slot" {
		t.Errorf("first tool response = %s", fr.Name)
	}
	if r, ok := fr.Response["result"].(map[string]any); !ok || r["time"] == nil {
		t.Errorf("check_slot result = %#v", fr.Response)
	}
	if fr := <-gotTool; fr.Name != "end_call" {
		t.Errorf("second tool response = %s", fr.Name)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		joined := strings.Join(actions, " ")
		mu.Unlock()
		if strings.Contains(joined, "/calls/cc-1/actions/hangup") {
			if !strings.Contains(joined, "/calls/cc-1/actions/streaming_start") {
				t.Error("streaming_start was not called")
			}
			for i := 0; i < 40 && calls.Count() != 0; i++ {
				time.Sleep(50 * time.Millisecond)
			}
			if calls.Count() != 0 {
				t.Error("call still registered after hangup")
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("agent never hung up; actions: %v", actions)
}
