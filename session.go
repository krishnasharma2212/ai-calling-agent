package main

import (
	"context"
	"encoding/base64"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// ---------------------------------------------------------------------------
// Calls: the live calls, keyed by Telnyx call_control_id
// ---------------------------------------------------------------------------

type Calls struct {
	cfg    Config
	booker *Booker
	mu     sync.Mutex
	m      map[string]*Call
}

func NewCalls(cfg Config, booker *Booker) *Calls {
	return &Calls{cfg: cfg, booker: booker, m: map[string]*Call{}}
}

func (cs *Calls) Count() int {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return len(cs.m)
}

func (cs *Calls) Create(id, from string) *Call {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Call{id: id, from: from, cfg: cs.cfg, ctx: ctx, cancel: cancel, log: slog.With("call", short(id))}
	c.tools = &ToolRunner{cfg: cs.cfg, booker: cs.booker, phone: from, log: c.log, now: time.Now}
	if cs.cfg.SMSFrom != "" {
		c.tools.sendSMS = func(to, text string) error { return telnyxSendSMS(cs.cfg, to, text) }
	}
	cs.mu.Lock()
	cs.m[id] = c
	cs.mu.Unlock()

	// Cost guard: no call runs longer than MAX_CALL_MINUTES.
	time.AfterFunc(time.Duration(cs.cfg.MaxCallMinutes)*time.Minute, func() {
		if c.ctx.Err() == nil {
			c.log.Warn("MAX_CALL_MINUTES reached, hanging up")
			_ = telnyxAction(cs.cfg, id, "hangup", nil)
			cs.End(id)
		}
	})
	return c
}

func (cs *Calls) Get(id string) *Call {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.m[id]
}

func (cs *Calls) End(id string) {
	cs.mu.Lock()
	c := cs.m[id]
	delete(cs.m, id)
	cs.mu.Unlock()
	if c != nil {
		c.Close()
	}
}

func (cs *Calls) EndAll() {
	cs.mu.Lock()
	ids := make([]string, 0, len(cs.m))
	for id := range cs.m {
		ids = append(ids, id)
	}
	cs.mu.Unlock()
	for _, id := range ids {
		cs.End(id)
	}
}

// ---------------------------------------------------------------------------
// Call: one phone call bridged to one Gemini Live session
// ---------------------------------------------------------------------------

type Call struct {
	id, from string
	cfg      Config
	ctx      context.Context
	cancel   context.CancelFunc
	log      *slog.Logger
	tools    *ToolRunner

	ws     *websocket.Conn // Telnyx media stream
	wsMu   sync.Mutex
	gemini *GeminiConn

	playoutEnd atomic.Int64 // unix nanos when the caller will have heard all audio sent so far
	actOnce    sync.Once
	closeOnce  sync.Once
}

func (c *Call) Close() {
	c.closeOnce.Do(func() {
		c.cancel()
		if c.ws != nil {
			c.ws.Close()
		}
		if c.gemini != nil {
			c.gemini.Close()
		}
	})
}

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin:     func(*http.Request) bool { return true }, // Telnyx isn't a browser
}

// HandleMediaStream is where Telnyx connects to stream the call's audio.
func HandleMediaStream(cfg Config, calls *Calls) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ws, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		ws.SetReadLimit(1 << 20)

		// Wait for the "start" event to learn which call this is.
		var callID string
		ws.SetReadDeadline(time.Now().Add(10 * time.Second))
		for callID == "" {
			var msg telnyxWSMsg
			if err := ws.ReadJSON(&msg); err != nil {
				return
			}
			if msg.Event == "start" && msg.Start != nil {
				callID = msg.Start.CallControlID
			}
		}
		ws.SetReadDeadline(time.Time{})

		c := calls.Get(callID)
		if c == nil {
			slog.Warn("media stream for an unknown call, closing", "call", short(callID))
			return
		}
		c.ws = ws
		defer calls.End(callID)

		now := time.Now().In(cfg.Loc)
		g, err := ConnectGemini(c.ctx, cfg, BuildSystemPrompt(cfg.Clinic, now, cfg.SMSFrom != ""))
		if err != nil {
			c.log.Error("gemini connect failed", "error", err)
			_ = telnyxAction(cfg, callID, "hangup", nil)
			return
		}
		c.gemini = g
		go func() { <-c.ctx.Done(); c.Close() }() // unblock both readers when either side ends
		if err := g.SendText("(The phone call has just connected. Say your first line now.)"); err != nil {
			c.log.Error("greeting failed", "error", err)
			return
		}
		c.log.Info("agent on the line", "from", c.from, "model", cfg.GeminiModel)

		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); c.callerToGemini() }()
		go func() { defer wg.Done(); c.geminiToCaller() }()
		wg.Wait()
	}
}

// callerToGemini: Telnyx μ-law 8 kHz → PCM16 16 kHz → Gemini.
func (c *Call) callerToGemini() {
	defer c.cancel()
	for c.ctx.Err() == nil {
		var msg telnyxWSMsg
		if err := c.ws.ReadJSON(&msg); err != nil {
			return
		}
		switch msg.Event {
		case "media":
			if msg.Media == nil || msg.Media.Payload == "" || msg.Media.Track == "outbound" {
				continue
			}
			mulaw, err := base64.StdEncoding.DecodeString(msg.Media.Payload)
			if err != nil {
				continue
			}
			if err := c.gemini.SendAudio(base64.StdEncoding.EncodeToString(MulawToLinear16k(mulaw))); err != nil {
				if c.ctx.Err() == nil {
					c.log.Error("gemini send failed", "error", err)
				}
				return
			}
		case "stop":
			return
		}
	}
}

// geminiToCaller: Gemini audio + tool calls → the caller.
func (c *Call) geminiToCaller() {
	defer c.cancel()
	var heard, said strings.Builder
	for c.ctx.Err() == nil {
		resp, err := c.gemini.ReadMessage()
		if err != nil {
			if c.ctx.Err() == nil {
				c.log.Info("gemini closed", "error", err)
			}
			return
		}
		if resp.GoAway != nil {
			c.log.Warn("gemini asked to end the session soon")
		}
		if resp.ToolCall != nil {
			calls := resp.ToolCall.FunctionCalls
			go func() {
				out := c.tools.Run(c.ctx, calls)
				if err := c.gemini.SendToolResponse(out); err != nil && c.ctx.Err() == nil {
					c.log.Warn("tool response failed", "error", err)
				}
				if c.tools.Pending() != ActionNone {
					// Safety net in case the model never closes its turn.
					time.AfterFunc(10*time.Second, c.doPendingAction)
				}
			}()
		}
		sc := resp.ServerContent
		if sc == nil {
			continue
		}
		if sc.InputTranscription != nil {
			heard.WriteString(sc.InputTranscription.Text)
		}
		if sc.OutputTranscription != nil {
			said.WriteString(sc.OutputTranscription.Text)
		}
		if sc.Interrupted {
			// The caller started talking: drop whatever is still queued to play.
			c.playoutEnd.Store(time.Now().UnixNano())
			c.sendTelnyx(map[string]any{"event": "clear"})
			c.log.Info("caller interrupted, agent stopped")
		}
		if sc.ModelTurn != nil {
			for _, p := range sc.ModelTurn.Parts {
				if p.InlineData == nil || p.InlineData.Data == "" {
					continue
				}
				pcm, err := base64.StdEncoding.DecodeString(p.InlineData.Data)
				if err != nil {
					continue
				}
				mulaw := LinearToMulaw(pcm, ParseRate(p.InlineData.MimeType))
				c.addPlayout(len(mulaw))
				c.sendTelnyx(map[string]any{"event": "media", "media": map[string]string{"payload": base64.StdEncoding.EncodeToString(mulaw)}})
			}
		}
		if sc.TurnComplete {
			if s := strings.TrimSpace(heard.String()); s != "" {
				c.log.Info("caller", "said", s)
			}
			if s := strings.TrimSpace(said.String()); s != "" {
				c.log.Info("agent", "said", s)
			}
			heard.Reset()
			said.Reset()
			if c.tools.Pending() != ActionNone {
				wait := time.Until(time.Unix(0, c.playoutEnd.Load())) + 600*time.Millisecond
				time.AfterFunc(max(wait, 0), c.doPendingAction)
			}
		}
	}
}

// addPlayout advances the estimate of when the caller finishes hearing our audio (μ-law 8 kHz = 8000 bytes/s).
func (c *Call) addPlayout(n int) {
	d := int64(time.Duration(n) * time.Second / 8000)
	for {
		old := c.playoutEnd.Load()
		base := max(old, time.Now().UnixNano())
		if c.playoutEnd.CompareAndSwap(old, base+d) {
			return
		}
	}
}

// doPendingAction hangs up or transfers once the agent's last line has played.
func (c *Call) doPendingAction() {
	c.actOnce.Do(func() {
		switch c.tools.Pending() {
		case ActionHangup:
			c.log.Info("agent hung up")
			_ = telnyxAction(c.cfg, c.id, "hangup", nil)
		case ActionTransfer:
			c.log.Info("transferring to staff", "to", c.cfg.Clinic.HumanNumber)
			_ = telnyxAction(c.cfg, c.id, "streaming_stop", nil)
			if err := telnyxAction(c.cfg, c.id, "transfer", map[string]any{"to": c.cfg.Clinic.HumanNumber}); err != nil {
				c.log.Error("transfer failed", "error", err)
			}
		}
		c.cancel()
	})
}

func (c *Call) sendTelnyx(v any) {
	c.wsMu.Lock()
	defer c.wsMu.Unlock()
	c.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := c.ws.WriteJSON(v); err != nil && c.ctx.Err() == nil {
		c.log.Warn("telnyx write failed", "error", err)
		c.cancel()
	}
}
