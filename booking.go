package main

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

// Appointment is one booking made on a call.
type Appointment struct {
	Start   time.Time
	End     time.Time
	Name    string
	Reason  string
	Phone   string
	EventID string // Google Calendar event ID, when the calendar is connected
}

// Calendar is where bookings go. Two implementations:
//   - googleCalendar: a real Google Calendar (run `-google-auth` once)
//   - nothing else: bookings.csv alone is used as the calendar
type Calendar interface {
	Busy(ctx context.Context, from, to time.Time) ([]interval, error)
	Create(ctx context.Context, a Appointment, clinic Clinic) (string, error)
	Name() string
}

type interval struct{ Start, End time.Time }

func (iv interval) overlaps(start, end time.Time) bool {
	return start.Before(iv.End) && end.After(iv.Start)
}

// Booker checks slots and books them. Every booking is also written to
// bookings.csv, so you always have a list even without Google Calendar.
type Booker struct {
	clinic Clinic
	loc    *time.Location
	cal    Calendar // nil = bookings.csv only
	file   string

	mu sync.Mutex // one check-then-book at a time, so two callers can't get the same slot
}

func NewBooker(cfg Config) *Booker {
	b := &Booker{clinic: cfg.Clinic, loc: cfg.Loc, file: cfg.BookingsFile}
	if googleConfigured() {
		b.cal = &googleCalendar{calendarID: cfg.GoogleCalendarID, tz: cfg.Clinic.Timezone}
	}
	return b
}

func (b *Booker) Where() string {
	if b.cal != nil {
		return b.cal.Name() + " + " + b.file
	}
	return b.file + " (Google Calendar not connected)"
}

func (b *Booker) duration() time.Duration {
	return time.Duration(b.clinic.AppointmentMinutes) * time.Minute
}

// SlotResult is what check_slot tells the model.
type SlotResult struct {
	Available    bool     `json:"available"`
	Reason       string   `json:"reason,omitempty"`
	Spoken       string   `json:"time,omitempty"`
	Alternatives []string `json:"alternatives,omitempty"` // RFC3339, nearest first
	AltSpoken    []string `json:"alternatives_spoken,omitempty"`
}

// Check reports whether start is bookable, and if not, offers the next 3 free slots.
func (b *Booker) Check(ctx context.Context, start time.Time, now time.Time) (SlotResult, error) {
	start = start.In(b.loc)
	res := SlotResult{Spoken: spokenTime(start)}
	reason, err := b.unavailable(ctx, start, now)
	if err != nil {
		return res, err
	}
	if reason == "" {
		res.Available = true
		return res, nil
	}
	res.Reason = reason
	alts, err := b.nextFree(ctx, start, now, 3)
	if err != nil {
		return res, err
	}
	for _, t := range alts {
		res.Alternatives = append(res.Alternatives, t.Format(time.RFC3339))
		res.AltSpoken = append(res.AltSpoken, spokenTime(t))
	}
	return res, nil
}

// Book books the slot if it is still free.
func (b *Booker) Book(ctx context.Context, a Appointment, now time.Time) (Appointment, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	a.Start = a.Start.In(b.loc)
	a.End = a.Start.Add(b.duration())
	reason, err := b.unavailable(ctx, a.Start, now)
	if err != nil {
		return a, err
	}
	if reason != "" {
		return a, errSlotTaken{reason}
	}
	if b.cal != nil {
		id, err := b.cal.Create(ctx, a, b.clinic)
		if err != nil {
			return a, fmt.Errorf("calendar: %w", err)
		}
		a.EventID = id
	}
	if err := b.appendCSV(a); err != nil {
		// The calendar already has it; don't fail the call over the CSV copy.
		slog.Error("could not write bookings file", "file", b.file, "error", err)
		if b.cal == nil {
			return a, err
		}
	}
	return a, nil
}

type errSlotTaken struct{ reason string }

func (e errSlotTaken) Error() string { return "slot not available: " + e.reason }

// unavailable returns "" if the slot is free, otherwise why not.
func (b *Booker) unavailable(ctx context.Context, start, now time.Time) (string, error) {
	end := start.Add(b.duration())
	switch {
	case start.Before(now.Add(10 * time.Minute)):
		return "that time has already passed or is too soon", nil
	case start.After(now.AddDate(0, 0, 60)):
		return "bookings open only 60 days ahead", nil
	case !b.clinic.IsOpen(start, b.duration()):
		return "the clinic is closed at that time", nil
	}
	busy, err := b.busy(ctx, start, end)
	if err != nil {
		return "", err
	}
	for _, iv := range busy {
		if iv.overlaps(start, end) {
			return "that slot is already booked", nil
		}
	}
	return "", nil
}

// nextFree walks forward in appointment-sized steps and returns up to n free slots.
func (b *Booker) nextFree(ctx context.Context, after, now time.Time, n int) ([]time.Time, error) {
	step := b.duration()
	from := after
	if from.Before(now) {
		from = now
	}
	// Round up to the next step boundary within the hour (10:07 → 10:15 for 15-minute slots).
	from = from.Truncate(time.Minute)
	if m := from.Minute() % b.clinic.AppointmentMinutes; m != 0 || from.Second() != 0 {
		from = from.Add(time.Duration(b.clinic.AppointmentMinutes-m) * time.Minute)
	}
	to := from.AddDate(0, 0, 14)
	busy, err := b.busy(ctx, from, to)
	if err != nil {
		return nil, err
	}
	var out []time.Time
	for t := from; t.Before(to) && len(out) < n; t = t.Add(step) {
		if t.Before(now.Add(10*time.Minute)) || !b.clinic.IsOpen(t, step) {
			continue
		}
		free := true
		for _, iv := range busy {
			if iv.overlaps(t, t.Add(step)) {
				free = false
				break
			}
		}
		if free {
			out = append(out, t)
		}
	}
	return out, nil
}

func (b *Booker) busy(ctx context.Context, from, to time.Time) ([]interval, error) {
	if b.cal != nil {
		return b.cal.Busy(ctx, from, to)
	}
	return b.csvBusy(from, to)
}

// ---------------------------------------------------------------------------
// bookings.csv
// ---------------------------------------------------------------------------

var csvHeader = []string{"start", "end", "name", "reason", "phone", "calendar_event", "booked_at"}

func (b *Booker) appendCSV(a Appointment) error {
	_, statErr := os.Stat(b.file)
	f, err := os.OpenFile(b.file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	if errors.Is(statErr, os.ErrNotExist) {
		_ = w.Write(csvHeader)
	}
	_ = w.Write([]string{
		a.Start.Format(time.RFC3339), a.End.Format(time.RFC3339), csvSafe(a.Name), csvSafe(a.Reason),
		csvSafe(a.Phone), a.EventID, time.Now().In(b.loc).Format(time.RFC3339),
	})
	w.Flush()
	return w.Error()
}

// csvSafe stops a caller's words from being read as a formula when the file is opened in Excel.
func csvSafe(s string) string {
	s = strings.TrimSpace(s)
	if s != "" && strings.ContainsAny(s[:1], "=+-@\t\r") {
		return "'" + s
	}
	return s
}

func (b *Booker) csvBusy(from, to time.Time) ([]interval, error) {
	f, err := os.Open(b.file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", b.file, err)
	}
	var out []interval
	for i, r := range rows {
		if i == 0 || len(r) < 2 {
			continue
		}
		s, err1 := time.Parse(time.RFC3339, r[0])
		e, err2 := time.Parse(time.RFC3339, r[1])
		if err1 != nil || err2 != nil {
			continue
		}
		iv := interval{s, e}
		if iv.overlaps(from, to) {
			out = append(out, iv)
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Time helpers
// ---------------------------------------------------------------------------

// parseStart accepts RFC3339 ("2026-12-16T17:00:00+05:30") or a local time without
// an offset ("2026-12-16T17:00"), which is read in the clinic's timezone.
func parseStart(s string, loc *time.Location) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.In(loc), nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("can't read time %q, want e.g. 2026-12-16T17:00:00+05:30", s)
}

// spokenTime is a plain description the model can read out, e.g. "Wednesday 16 December, 5:00 PM".
func spokenTime(t time.Time) string {
	return t.Format("Monday 2 January, 3:04 PM")
}
