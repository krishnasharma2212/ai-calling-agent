package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testClinic(t *testing.T) (Clinic, *time.Location) {
	t.Helper()
	b, err := os.ReadFile("clinic.example.json")
	if err != nil {
		t.Fatal(err)
	}
	c, err := parseClinic(b, "clinic.example.json")
	if err != nil {
		t.Fatal(err)
	}
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		t.Fatal(err)
	}
	return c, loc
}

func TestExampleClinicParses(t *testing.T) {
	c, loc := testClinic(t)
	mon := time.Date(2026, 12, 14, 10, 0, 0, 0, loc) // a Monday
	if !c.IsOpen(mon, 30*time.Minute) {
		t.Error("Monday 10:00 should be open")
	}
	if c.IsOpen(mon.Add(3*time.Hour+45*time.Minute), 30*time.Minute) {
		t.Error("Monday 13:45 + 30 min runs past 14:00, should be closed")
	}
	if c.IsOpen(mon.AddDate(0, 0, 6), 30*time.Minute) {
		t.Error("Sunday should be closed")
	}
}

func TestBadHours(t *testing.T) {
	for _, h := range []string{`{"mon":"10-14"}`, `{"funday":"10:00-12:00"}`, `{"mon":"14:00-10:00"}`} {
		_, err := parseClinic([]byte(`{"name":"X","hours":`+h+`}`), "x.json")
		if err == nil {
			t.Errorf("hours %s: expected an error", h)
		}
	}
}

func TestPromptSaysItIsAnAI(t *testing.T) {
	c, loc := testClinic(t)
	p := BuildSystemPrompt(c, time.Date(2026, 12, 15, 21, 0, 0, 0, loc), true)
	for _, want := range []string{c.FirstLine(), "AI assistant", "112", "Tuesday, 15 December 2026", "confirmation SMS", "₹300"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt is missing %q", want)
		}
	}
	if !strings.Contains(c.FirstLine(), "AI") {
		t.Error("first line must say it's an AI")
	}
}

func TestParseStart(t *testing.T) {
	_, loc := testClinic(t)
	a, err := parseStart("2026-12-16T17:00:00+05:30", loc)
	if err != nil {
		t.Fatal(err)
	}
	b, err := parseStart("2026-12-16T17:00", loc)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Equal(b) {
		t.Errorf("%v != %v", a, b)
	}
	if _, err := parseStart("kal shaam", loc); err == nil {
		t.Error("expected an error")
	}
}

func TestBookingWithCSV(t *testing.T) {
	c, loc := testClinic(t)
	file := filepath.Join(t.TempDir(), "bookings.csv")
	b := &Booker{clinic: c, loc: loc, file: file}
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 21, 0, 0, 0, loc)  // Tuesday 9 PM
	slot := time.Date(2026, 12, 16, 17, 0, 0, 0, loc) // Wednesday 5 PM

	r, err := b.Check(ctx, slot, now)
	if err != nil || !r.Available {
		t.Fatalf("slot should be free: %+v %v", r, err)
	}
	if _, err := b.Book(ctx, Appointment{Start: slot, Name: "=Ravi", Reason: "daant dard", Phone: "+919800000000"}, now); err != nil {
		t.Fatal(err)
	}
	r, err = b.Check(ctx, slot.Add(15*time.Minute), now) // overlaps the 30-minute booking
	if err != nil || r.Available {
		t.Fatalf("overlapping slot should be taken: %+v %v", r, err)
	}
	if len(r.Alternatives) != 3 || r.Alternatives[0] != "2026-12-16T17:30:00+05:30" {
		t.Errorf("alternatives = %v", r.Alternatives)
	}
	if _, err := b.Book(ctx, Appointment{Start: slot, Name: "Asha"}, now); err == nil {
		t.Error("double booking should fail")
	}
	r, _ = b.Check(ctx, time.Date(2026, 12, 20, 11, 0, 0, 0, loc), now) // Sunday
	if r.Available || r.Reason != "the clinic is closed at that time" {
		t.Errorf("Sunday: %+v", r)
	}
	r, _ = b.Check(ctx, now.Add(-time.Hour), now)
	if r.Available {
		t.Error("past time should not be bookable")
	}
	data, _ := os.ReadFile(file)
	if !strings.Contains(string(data), "'=Ravi") {
		t.Errorf("name should be escaped for Excel:\n%s", data)
	}
}

func TestToolRunnerBooksOnce(t *testing.T) {
	c, loc := testClinic(t)
	cfg := Config{Clinic: c, Loc: loc}
	b := &Booker{clinic: c, loc: loc, file: filepath.Join(t.TempDir(), "b.csv")}
	now := time.Date(2026, 12, 15, 21, 0, 0, 0, loc)
	tr := &ToolRunner{cfg: cfg, booker: b, now: func() time.Time { return now }, log: discardLogger()}
	out := tr.Run(context.Background(), []geminiFunctionCall{
		{ID: "1", Name: "book_appointment", Args: map[string]any{"start_time": "2026-12-16T17:00:00+05:30", "patient_name": "Ravi"}},
		{ID: "2", Name: "book_appointment", Args: map[string]any{"start_time": "2026-12-16T17:00:00+05:30", "patient_name": "Ravi"}},
		{ID: "3", Name: "end_call", Args: map[string]any{}},
	})
	if out[0].Response["booked"] != true || out[1].Response["booked"] != false {
		t.Errorf("first should book, second should be refused: %v / %v", out[0].Response, out[1].Response)
	}
	if tr.Pending() != ActionHangup {
		t.Error("end_call should set hangup")
	}
}

func TestMulawRoundTrip(t *testing.T) {
	// A 440 Hz tone at 24 kHz → μ-law 8 kHz → PCM 16 kHz should keep its shape.
	const n = 2400
	pcm := make([]byte, n*2)
	for i := range n {
		v := int16(12000 * math.Sin(2*math.Pi*440*float64(i)/24000))
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(v))
	}
	mu := LinearToMulaw(pcm, 24000)
	if len(mu) != n/3 {
		t.Fatalf("len = %d", len(mu))
	}
	back := MulawToLinear16k(mu)
	if len(back) != len(mu)*4 {
		t.Fatalf("len = %d", len(back))
	}
	var peak int16
	for i := 0; i < len(back); i += 2 {
		if s := int16(binary.LittleEndian.Uint16(back[i:])); s > peak {
			peak = s
		}
	}
	if peak < 10000 || peak > 13000 {
		t.Errorf("peak after round trip = %d, want ~12000", peak)
	}
	if encodeMulaw(-32768) == 0 && encodeMulaw(32767) == 0 {
		t.Error("extremes should encode")
	}
}

func TestTelnyxSignature(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	body := []byte(`{"data":{"event_type":"call.initiated"}}`)
	now := time.Now()
	ts := strconv.FormatInt(now.Unix(), 10)
	h := http.Header{}
	h.Set("telnyx-timestamp", ts)
	h.Set("telnyx-signature-ed25519", base64.StdEncoding.EncodeToString(ed25519.Sign(priv, append([]byte(ts+"|"), body...))))
	key := base64.StdEncoding.EncodeToString(pub)
	if err := verifyTelnyxSignature(key, h, body, now); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if err := verifyTelnyxSignature(key, h, []byte(`{"tampered":1}`), now); err == nil {
		t.Error("tampered body accepted")
	}
	if err := verifyTelnyxSignature(key, h, body, now.Add(10*time.Minute)); err == nil {
		t.Error("old timestamp accepted")
	}
}

func TestParseRate(t *testing.T) {
	if ParseRate("audio/pcm;rate=16000") != 16000 || ParseRate("audio/pcm") != 24000 {
		t.Error("ParseRate")
	}
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
