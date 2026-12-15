package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/calendar/v3"
	"google.golang.org/api/option"
)

// Google Calendar (optional). One-time setup: put your OAuth client file in
// credentials.json and run `ai-calling-agent -google-auth`. That opens a browser,
// you click Allow, and token.json is saved. From then on every booking lands on
// the calendar. Without it, bookings go to bookings.csv only.
//
// Google keeps the refresh token alive only if the OAuth consent screen is
// "In production". In "Testing" it expires after 7 days. See README.

const (
	googleCredentialsFile = "credentials.json"
	googleTokenFile       = "token.json"
	googleAuthPort        = "8090"
)

func googleConfigured() bool {
	_, err := os.Stat(googleTokenFile)
	return err == nil
}

func googleOAuthConfig() (*oauth2.Config, error) {
	b, err := os.ReadFile(googleCredentialsFile)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w (download it from Google Cloud Console, see README)", googleCredentialsFile, err)
	}
	cfg, err := google.ConfigFromJSON(b, calendar.CalendarEventsScope, calendar.CalendarReadonlyScope)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", googleCredentialsFile, err)
	}
	return cfg, nil
}

// runGoogleAuth does the one-time browser consent and saves token.json.
func runGoogleAuth() error {
	cfg, err := googleOAuthConfig()
	if err != nil {
		return err
	}
	cfg.RedirectURL = "http://localhost:" + googleAuthPort + "/"

	ln, err := net.Listen("tcp", "127.0.0.1:"+googleAuthPort)
	if err != nil {
		return fmt.Errorf("port %s is busy: %w", googleAuthPort, err)
	}
	stateBytes := make([]byte, 16)
	_, _ = rand.Read(stateBytes)
	state := hex.EncodeToString(stateBytes)

	codeCh := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("state") != state {
			http.Error(w, "state mismatch", http.StatusBadRequest)
			return
		}
		if e := r.URL.Query().Get("error"); e != "" {
			fmt.Fprintf(w, "Google said: %s. You can close this tab.", e)
			codeCh <- ""
			return
		}
		fmt.Fprint(w, "Connected to Google Calendar. You can close this tab.")
		codeCh <- r.URL.Query().Get("code")
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	defer srv.Close()

	url := cfg.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.ApprovalForce)
	fmt.Println("\nConnect Google Calendar")
	fmt.Println("1. Open this link and sign in with the Google account that owns the clinic's calendar:")
	fmt.Println("\n   " + url + "\n")
	fmt.Println("2. Click Allow. (\"Google hasn't verified this app\" → Advanced → Go to <your app>: it's your own app.)")
	fmt.Println("\nWaiting...")

	var code string
	select {
	case code = <-codeCh:
	case <-time.After(5 * time.Minute):
		return fmt.Errorf("timed out after 5 minutes")
	}
	if code == "" {
		return fmt.Errorf("no authorization code received")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tok, err := cfg.Exchange(ctx, code)
	if err != nil {
		return fmt.Errorf("token exchange: %w", err)
	}
	if tok.RefreshToken == "" {
		fmt.Println("Warning: Google sent no refresh token. Remove the app at https://myaccount.google.com/permissions and run -google-auth again.")
	}
	f, err := os.OpenFile(googleTokenFile, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := json.NewEncoder(f).Encode(tok); err != nil {
		return err
	}
	fmt.Println("\nSaved " + googleTokenFile + ". Bookings will now go on the calendar.")
	return nil
}

type googleCalendar struct {
	calendarID string
	tz         string
	svc        *calendar.Service
}

func (g *googleCalendar) Name() string { return "Google Calendar (" + g.calendarID + ")" }

func (g *googleCalendar) service(ctx context.Context) (*calendar.Service, error) {
	if g.svc != nil {
		return g.svc, nil
	}
	cfg, err := googleOAuthConfig()
	if err != nil {
		return nil, err
	}
	f, err := os.Open(googleTokenFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var tok oauth2.Token
	if err := json.NewDecoder(f).Decode(&tok); err != nil {
		return nil, fmt.Errorf("%s: %w", googleTokenFile, err)
	}
	// Background context: the token source outlives this request and refreshes itself.
	svc, err := calendar.NewService(ctx, option.WithHTTPClient(cfg.Client(context.Background(), &tok)))
	if err != nil {
		return nil, err
	}
	g.svc = svc
	return svc, nil
}

func (g *googleCalendar) Busy(ctx context.Context, from, to time.Time) ([]interval, error) {
	svc, err := g.service(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := svc.Freebusy.Query(&calendar.FreeBusyRequest{
		TimeMin: from.Format(time.RFC3339),
		TimeMax: to.Format(time.RFC3339),
		Items:   []*calendar.FreeBusyRequestItem{{Id: g.calendarID}},
	}).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("freebusy: %w", err)
	}
	cal, ok := resp.Calendars[g.calendarID]
	if !ok {
		return nil, fmt.Errorf("freebusy: calendar %q not in response", g.calendarID)
	}
	if len(cal.Errors) > 0 {
		return nil, fmt.Errorf("freebusy: %s", cal.Errors[0].Reason)
	}
	var out []interval
	for _, p := range cal.Busy {
		s, err1 := time.Parse(time.RFC3339, p.Start)
		e, err2 := time.Parse(time.RFC3339, p.End)
		if err1 == nil && err2 == nil {
			out = append(out, interval{s, e})
		}
	}
	return out, nil
}

func (g *googleCalendar) Create(ctx context.Context, a Appointment, clinic Clinic) (string, error) {
	svc, err := g.service(ctx)
	if err != nil {
		return "", err
	}
	desc := fmt.Sprintf("Patient: %s\nPhone: %s\nReason: %s\n\nBooked on a phone call by %s, the clinic's AI assistant.",
		a.Name, orDash(a.Phone), orDash(a.Reason), clinic.AssistantName)
	ev, err := svc.Events.Insert(g.calendarID, &calendar.Event{
		Summary:     "Appointment: " + a.Name,
		Description: desc,
		Start:       &calendar.EventDateTime{DateTime: a.Start.Format(time.RFC3339), TimeZone: g.tz},
		End:         &calendar.EventDateTime{DateTime: a.End.Format(time.RFC3339), TimeZone: g.tz},
	}).Context(ctx).Do()
	if err != nil {
		return "", err
	}
	return ev.Id, nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
