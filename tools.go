package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"
)

// Action is what the call should do after the agent finishes its current line.
type Action int32

const (
	ActionNone Action = iota
	ActionHangup
	ActionTransfer
)

// ToolRunner runs the agent's tool calls. Live calls and -demo share it, so the
// demo behaves exactly like a phone call.
type ToolRunner struct {
	cfg     Config
	booker  *Booker
	phone   string // caller's number, from Telnyx ("" in -demo)
	log     *slog.Logger
	sendSMS func(to, text string) error // nil = no SMS
	now     func() time.Time

	booked  atomic.Int32 // bookings made on this call (caps runaway repeat calls)
	pending atomic.Int32 // an Action
}

func (t *ToolRunner) Pending() Action { return Action(t.pending.Load()) }

// Run handles one batch of function calls and returns the responses for Gemini.
func (t *ToolRunner) Run(ctx context.Context, calls []geminiFunctionCall) []geminiFunctionResponse {
	var out []geminiFunctionResponse
	for _, c := range calls {
		t.log.Info("tool call", "name", c.Name, "args", c.Args)
		res := t.run(ctx, c)
		t.log.Info("tool result", "name", c.Name, "result", res)
		out = append(out, geminiFunctionResponse{ID: c.ID, Name: c.Name, Response: res})
	}
	return out
}

func (t *ToolRunner) run(ctx context.Context, c geminiFunctionCall) map[string]any {
	arg := func(k string) string { s, _ := c.Args[k].(string); return strings.TrimSpace(s) }
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	now := t.now().In(t.cfg.Loc)

	switch c.Name {
	case "check_slot":
		start, err := parseStart(arg("start_time"), t.cfg.Loc)
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		r, err := t.booker.Check(ctx, start, now)
		if err != nil {
			t.log.Error("check_slot failed", "error", err)
			return map[string]any{"error": "calendar not reachable right now; take the caller's name and preferred time as a message and say the staff will call back to confirm"}
		}
		return map[string]any{"result": r}

	case "book_appointment":
		if t.booked.Load() >= 2 {
			return map[string]any{"booked": false, "reason": "already booked twice on this call; ask the caller to call again for more"}
		}
		start, err := parseStart(arg("start_time"), t.cfg.Loc)
		if err != nil {
			return map[string]any{"booked": false, "error": err.Error()}
		}
		name := arg("patient_name")
		if name == "" {
			return map[string]any{"booked": false, "error": "ask the patient's name first"}
		}
		a, err := t.booker.Book(ctx, Appointment{Start: start, Name: name, Reason: arg("reason"), Phone: t.phone}, now)
		var taken errSlotTaken
		if errors.As(err, &taken) {
			r, _ := t.booker.Check(ctx, start, now)
			return map[string]any{"booked": false, "reason": taken.reason, "alternatives_spoken": r.AltSpoken, "alternatives": r.Alternatives}
		}
		if err != nil {
			t.log.Error("book_appointment failed", "error", err)
			return map[string]any{"booked": false, "error": "booking system error; take a message, the staff will call back to confirm"}
		}
		t.booked.Add(1)
		t.log.Info("BOOKED", "when", a.Start.Format(time.RFC3339), "name", a.Name, "phone", a.Phone)
		res := map[string]any{"booked": true, "time": spokenTime(a.Start), "patient_name": a.Name}
		if t.sendSMS != nil && t.phone != "" {
			msg := fmt.Sprintf("%s: %s ka appointment %s ko confirm hai. Badalna ho toh isi number pe call karein.",
				t.cfg.Clinic.Name, a.Name, a.Start.Format("2 Jan, 3:04 PM"))
			go func() {
				if err := t.sendSMS(t.phone, msg); err != nil {
					t.log.Warn("confirmation SMS failed", "error", err)
				}
			}()
			res["sms"] = "confirmation SMS is being sent"
		}
		return res

	case "transfer_to_human":
		if t.cfg.Clinic.HumanNumber == "" {
			return map[string]any{"ok": false, "error": "no staff number set; take a message instead"}
		}
		t.pending.Store(int32(ActionTransfer))
		return map[string]any{"ok": true, "note": "transferring after your current line; don't say anything else"}

	case "end_call":
		t.log.Info("call summary", "summary", arg("summary"))
		t.pending.Store(int32(ActionHangup))
		return map[string]any{"ok": true}
	}
	return map[string]any{"error": "unknown tool " + c.Name}
}
