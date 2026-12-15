package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

// Telnyx does the phone side: it answers the number, streams the caller's audio
// to /media-stream over a WebSocket, and plays back what we send. Call events
// (incoming, answered, hangup) arrive at /webhook.

type telnyxWebhook struct {
	Data struct {
		EventType string          `json:"event_type"`
		Payload   json.RawMessage `json:"payload"`
	} `json:"data"`
}

type telnyxCallPayload struct {
	CallControlID string `json:"call_control_id"`
	From          string `json:"from"`
	To            string `json:"to"`
	Direction     string `json:"direction"`
}

// Media-stream WebSocket messages.
type telnyxWSMsg struct {
	Event    string `json:"event"`
	StreamID string `json:"stream_id,omitempty"`
	Start    *struct {
		StreamID      string `json:"stream_id"`
		CallControlID string `json:"call_control_id"`
	} `json:"start,omitempty"`
	Media *struct {
		Track   string `json:"track,omitempty"`
		Payload string `json:"payload"`
	} `json:"media,omitempty"`
}

func HandleWebhook(cfg Config, calls *Calls) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if cfg.TelnyxPublicKey != "" {
			if err := verifyTelnyxSignature(cfg.TelnyxPublicKey, r.Header, body, time.Now()); err != nil {
				slog.Warn("webhook rejected", "error", err)
				http.Error(w, "bad signature", http.StatusUnauthorized)
				return
			}
		}
		var evt telnyxWebhook
		if err := json.Unmarshal(body, &evt); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		var p telnyxCallPayload
		_ = json.Unmarshal(evt.Data.Payload, &p)
		log := slog.With("event", evt.Data.EventType, "call", short(p.CallControlID))

		switch evt.Data.EventType {
		case "call.initiated":
			if p.Direction != "" && p.Direction != "incoming" {
				break // this agent only answers calls; it never dials out
			}
			if calls.Count() >= cfg.MaxCalls {
				log.Warn("busy: MAX_CALLS reached, rejecting", "max", cfg.MaxCalls)
				go telnyxAction(cfg, p.CallControlID, "reject", map[string]any{"cause": "USER_BUSY"})
				break
			}
			log.Info("incoming call", "from", p.From, "to", p.To)
			go func() {
				if err := telnyxAction(cfg, p.CallControlID, "answer", nil); err != nil {
					log.Error("answer failed", "error", err)
				}
			}()

		case "call.answered":
			calls.Create(p.CallControlID, p.From)
			go func() {
				if err := telnyxStreamingStart(cfg, p.CallControlID); err != nil {
					log.Error("streaming_start failed", "error", err)
					calls.End(p.CallControlID)
				}
			}()

		case "call.hangup":
			log.Info("call ended")
			calls.End(p.CallControlID)
		}
		w.WriteHeader(http.StatusOK)
	}
}

// verifyTelnyxSignature checks Telnyx's ed25519 signature over "timestamp|body".
// Set TELNYX_PUBLIC_KEY (Portal → Keys & Credentials → Public Key) to turn it on.
func verifyTelnyxSignature(pubB64 string, h http.Header, body []byte, now time.Time) error {
	pub, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("TELNYX_PUBLIC_KEY is not a base64 ed25519 key")
	}
	sig, err := base64.StdEncoding.DecodeString(h.Get("telnyx-signature-ed25519"))
	if err != nil || len(sig) == 0 {
		return fmt.Errorf("missing signature")
	}
	ts := h.Get("telnyx-timestamp")
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return fmt.Errorf("missing timestamp")
	}
	if d := now.Sub(time.Unix(sec, 0)); d > 5*time.Minute || d < -5*time.Minute {
		return fmt.Errorf("timestamp too old")
	}
	msg := append([]byte(ts+"|"), body...)
	if !ed25519.Verify(ed25519.PublicKey(pub), msg, sig) {
		return fmt.Errorf("signature does not match")
	}
	return nil
}

// ---------------------------------------------------------------------------
// Call Control API
// ---------------------------------------------------------------------------

var telnyxAPI = "https://api.telnyx.com/v2"

var httpClient = &http.Client{Timeout: 15 * time.Second}

func telnyxStreamingStart(cfg Config, callControlID string) error {
	return telnyxAction(cfg, callControlID, "streaming_start", map[string]any{
		"stream_url":                         "wss://" + cfg.PublicHost + "/media-stream",
		"stream_track":                       "inbound_track",
		"stream_codec":                       "PCMU",
		"stream_bidirectional_mode":          "rtp",
		"stream_bidirectional_codec":         "PCMU",
		"stream_bidirectional_sampling_rate": 8000,
		"stream_bidirectional_target_legs":   "self",
	})
}

func telnyxAction(cfg Config, callControlID, action string, body any) error {
	if body == nil {
		body = map[string]any{}
	}
	return telnyxPost(cfg, fmt.Sprintf("/calls/%s/actions/%s", callControlID, action), body)
}

// telnyxSendSMS sends the booking confirmation. SMS_FROM must be a Telnyx number
// with a messaging profile attached.
func telnyxSendSMS(cfg Config, to, text string) error {
	return telnyxPost(cfg, "/messages", map[string]any{"from": cfg.SMSFrom, "to": to, "text": text})
}

func telnyxPost(cfg Config, path string, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, telnyxAPI+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.TelnyxAPIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("telnyx %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		rb, _ := io.ReadAll(io.LimitReader(resp.Body, 2000))
		return fmt.Errorf("telnyx %s: %d %s", path, resp.StatusCode, rb)
	}
	return nil
}

func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
