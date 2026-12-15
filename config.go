package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

// Config holds everything read from the environment (.env) plus the business
// details from clinic.json. Keys live in .env; the business lives in clinic.json,
// so you can set the agent up for a new clinic or shop without touching code.
type Config struct {
	Port             string
	PublicHost       string
	TelnyxAPIKey     string
	TelnyxPublicKey  string // optional: verifies that webhooks really come from Telnyx
	GeminiAPIKey     string
	GeminiModel      string
	GeminiVoice      string
	SMSFrom          string // optional: your Telnyx number, sends a booking confirmation SMS
	MaxCalls         int
	MaxCallMinutes   int
	ClinicFile       string
	GoogleCalendarID string
	BookingsFile     string

	Clinic Clinic
	Loc    *time.Location
}

func loadConfig() (Config, error) {
	_ = godotenv.Load() // best effort: a .env file next to the binary

	get := func(key, fallback string) string {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
		return fallback
	}
	getInt := func(key string, fallback int) int {
		if n, err := strconv.Atoi(get(key, "")); err == nil && n > 0 {
			return n
		}
		return fallback
	}

	cfg := Config{
		Port:             get("PORT", "8080"),
		PublicHost:       strings.TrimSuffix(strings.TrimPrefix(get("PUBLIC_HOST", ""), "https://"), "/"),
		TelnyxAPIKey:     get("TELNYX_API_KEY", ""),
		TelnyxPublicKey:  get("TELNYX_PUBLIC_KEY", ""),
		GeminiAPIKey:     get("GEMINI_API_KEY", ""),
		GeminiModel:      get("GEMINI_MODEL", "gemini-4-live"),
		GeminiVoice:      get("GEMINI_VOICE", "Kore"),
		SMSFrom:          get("SMS_FROM", ""),
		MaxCalls:         getInt("MAX_CALLS", 5),
		MaxCallMinutes:   getInt("MAX_CALL_MINUTES", 8),
		ClinicFile:       get("CLINIC_FILE", "clinic.json"),
		GoogleCalendarID: get("GOOGLE_CALENDAR_ID", "primary"),
		BookingsFile:     get("BOOKINGS_FILE", "bookings.csv"),
	}

	clinic, err := loadClinic(cfg.ClinicFile)
	if err != nil {
		return cfg, err
	}
	cfg.Clinic = clinic
	loc, err := time.LoadLocation(clinic.Timezone)
	if err != nil {
		return cfg, fmt.Errorf("%s: timezone %q: %w", cfg.ClinicFile, clinic.Timezone, err)
	}
	cfg.Loc = loc
	return cfg, nil
}

// requireKeys checks the keys a mode needs, so each mode fails early with a clear message.
func (c Config) requireKeys(keys ...string) error {
	var missing []string
	for _, k := range keys {
		var v string
		switch k {
		case "GEMINI_API_KEY":
			v = c.GeminiAPIKey
		case "TELNYX_API_KEY":
			v = c.TelnyxAPIKey
		case "PUBLIC_HOST":
			v = c.PublicHost
		}
		if v == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing in .env: %s (copy .env.example to .env and fill it in)", strings.Join(missing, ", "))
	}
	return nil
}

// ---------------------------------------------------------------------------
// clinic.json
// ---------------------------------------------------------------------------

type Clinic struct {
	Name               string            `json:"name"`
	AssistantName      string            `json:"assistant_name"`
	Language           string            `json:"language"`
	Timezone           string            `json:"timezone"`
	Address            string            `json:"address"`
	Hours              map[string]string `json:"hours"`
	AppointmentMinutes int               `json:"appointment_minutes"`
	Doctors            []Doctor          `json:"doctors"`
	Services           []Service         `json:"services"`
	FAQs               []FAQ             `json:"faqs"`
	HumanNumber        string            `json:"human_number"`
	ExtraRules         []string          `json:"extra_rules"`

	hours map[time.Weekday][]span // parsed Hours
}

type Doctor struct {
	Name      string `json:"name"`
	Specialty string `json:"specialty"`
	Days      string `json:"days"`
}

type Service struct {
	Name  string `json:"name"`
	Price string `json:"price"`
}

type FAQ struct {
	Q string `json:"q"`
	A string `json:"a"`
}

// span is an opening window in minutes after midnight, [From, To).
type span struct{ From, To int }

var weekdayKeys = map[string]time.Weekday{
	"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday,
	"thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday,
}

func loadClinic(path string) (Clinic, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Clinic{}, fmt.Errorf("read %s: %w (copy clinic.example.json to clinic.json)", path, err)
	}
	return parseClinic(b, path)
}

func parseClinic(b []byte, path string) (Clinic, error) {
	var c Clinic
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	if c.Name == "" {
		return c, fmt.Errorf("%s: \"name\" is empty", path)
	}
	if c.AssistantName == "" {
		c.AssistantName = "Anika"
	}
	if c.Language == "" {
		c.Language = "Hinglish (Hindi mixed with simple English, like people talk on the phone in India)"
	}
	if c.Timezone == "" {
		c.Timezone = "Asia/Kolkata"
	}
	if c.AppointmentMinutes <= 0 {
		c.AppointmentMinutes = 15
	}
	c.hours = map[time.Weekday][]span{}
	for key, val := range c.Hours {
		k := strings.ToLower(strings.TrimSpace(key))
		if len(k) > 3 {
			k = k[:3] // "monday" → "mon"
		}
		day, ok := weekdayKeys[k]
		if !ok {
			return c, fmt.Errorf("%s: hours: unknown day %q (use mon, tue, wed, thu, fri, sat, sun)", path, key)
		}
		spans, err := parseSpans(val)
		if err != nil {
			return c, fmt.Errorf("%s: hours.%s: %w", path, key, err)
		}
		c.hours[day] = spans
	}
	return c, nil
}

// parseSpans reads "10:00-14:00, 17:00-20:00" or "closed".
func parseSpans(s string) ([]span, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" || s == "closed" || s == "band" {
		return nil, nil
	}
	var out []span
	for _, part := range strings.Split(s, ",") {
		a, b, ok := strings.Cut(strings.TrimSpace(part), "-")
		if !ok {
			return nil, fmt.Errorf("%q: want HH:MM-HH:MM", part)
		}
		from, err := parseClock(a)
		if err != nil {
			return nil, err
		}
		to, err := parseClock(b)
		if err != nil {
			return nil, err
		}
		if to <= from {
			return nil, fmt.Errorf("%q: closing time must be after opening time", part)
		}
		out = append(out, span{from, to})
	}
	return out, nil
}

func parseClock(s string) (int, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("%q: want 24-hour HH:MM", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// IsOpen reports whether [start, start+dur) falls inside one opening window.
func (c Clinic) IsOpen(start time.Time, dur time.Duration) bool {
	from := start.Hour()*60 + start.Minute()
	to := from + int(dur/time.Minute)
	for _, sp := range c.hours[start.Weekday()] {
		if from >= sp.From && to <= sp.To {
			return true
		}
	}
	return false
}

// HoursText renders the opening hours for the prompt, Monday first.
func (c Clinic) HoursText() string {
	order := []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday}
	var lines []string
	for _, d := range order {
		spans := c.hours[d]
		if len(spans) == 0 {
			lines = append(lines, d.String()+": closed")
			continue
		}
		var parts []string
		for _, sp := range spans {
			parts = append(parts, fmt.Sprintf("%s to %s", clock12(sp.From), clock12(sp.To)))
		}
		lines = append(lines, d.String()+": "+strings.Join(parts, " and "))
	}
	return strings.Join(lines, "\n")
}

func clock12(min int) string {
	t := time.Date(2000, 1, 1, min/60, min%60, 0, 0, time.UTC)
	return t.Format("3:04 PM")
}
