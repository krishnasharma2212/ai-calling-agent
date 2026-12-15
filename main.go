// ai-calling-agent answers a business's phone with a Gemini Live voice agent:
// it talks in Hindi/Hinglish, answers questions from clinic.json, books
// appointments, stops the moment the caller interrupts, and hands over to a
// human on request. Telnyx carries the call; Gemini does the talking.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	check := flag.Bool("check", false, "check .env and clinic.json, print the agent's instructions, and exit")
	demo := flag.Bool("demo", false, "talk to the agent by typing (needs only GEMINI_API_KEY; no phone, no call charges)")
	googleAuth := flag.Bool("google-auth", false, "connect Google Calendar once (needs credentials.json)")
	flag.Parse()

	level := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	if *demo {
		level = slog.LevelWarn // the demo prints its own lines
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	if *googleAuth {
		if err := runGoogleAuth(); err != nil {
			fail(err)
		}
		return
	}

	cfg, err := loadConfig()
	if err != nil {
		fail(err)
	}

	switch {
	case *check:
		runCheck(cfg)
	case *demo:
		if err := cfg.requireKeys("GEMINI_API_KEY"); err != nil {
			fail(err)
		}
		if err := runDemo(cfg); err != nil {
			fail(err)
		}
	default:
		if err := cfg.requireKeys("GEMINI_API_KEY", "TELNYX_API_KEY", "PUBLIC_HOST"); err != nil {
			fail(err)
		}
		serve(cfg)
	}
}

func serve(cfg Config) {
	booker := NewBooker(cfg)
	calls := NewCalls(cfg, booker)

	mux := http.NewServeMux()
	mux.HandleFunc("/webhook", HandleWebhook(cfg, calls))
	mux.HandleFunc("/media-stream", HandleMediaStream(cfg, calls))
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })

	srv := &http.Server{Addr: ":" + cfg.Port, Handler: mux, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		<-sig
		slog.Info("shutting down")
		calls.EndAll()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}()

	if cfg.TelnyxPublicKey == "" {
		slog.Warn("TELNYX_PUBLIC_KEY not set: webhooks are not signature-checked")
	}
	slog.Info("ready", "clinic", cfg.Clinic.Name, "model", cfg.GeminiModel, "bookings", booker.Where(),
		"webhook", "https://"+cfg.PublicHost+"/webhook", "max_calls", cfg.MaxCalls)
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		fail(err)
	}
}

func runCheck(cfg Config) {
	now := time.Now().In(cfg.Loc)
	fmt.Println("=== Agent instructions (built from " + cfg.ClinicFile + ") ===")
	fmt.Println(BuildSystemPrompt(cfg.Clinic, now, cfg.SMSFrom != ""))
	fmt.Println("=== Settings ===")
	fmt.Println("Model:          ", cfg.GeminiModel, "(voice "+cfg.GeminiVoice+")")
	fmt.Println("Bookings go to: ", NewBooker(cfg).Where())
	fmt.Println("Confirmation SMS:", onOff(cfg.SMSFrom != ""))
	fmt.Println("Transfer to staff:", onOff(cfg.Clinic.HumanNumber != ""))
	fmt.Println("Webhook check:  ", onOff(cfg.TelnyxPublicKey != ""))
	for _, k := range []string{"GEMINI_API_KEY", "TELNYX_API_KEY", "PUBLIC_HOST"} {
		if cfg.requireKeys(k) != nil {
			fmt.Println("Missing:        ", k)
		}
	}
	if cfg.PublicHost != "" {
		fmt.Println("Telnyx webhook URL: https://" + cfg.PublicHost + "/webhook")
	}
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
