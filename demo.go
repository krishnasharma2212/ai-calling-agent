package main

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"time"
)

// runDemo lets you test the agent by typing: same prompt, same tools, same
// booking logic as a phone call, but no Telnyx and no per-minute call cost.
// The agent's spoken reply is shown as text (Gemini's transcript of its own voice).
// Demo bookings go to bookings.demo.csv, never to the real calendar.
func runDemo(cfg Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	demoCfg := cfg
	demoCfg.BookingsFile = "bookings.demo.csv"
	booker := &Booker{clinic: cfg.Clinic, loc: cfg.Loc, file: demoCfg.BookingsFile} // CSV only
	tools := &ToolRunner{cfg: demoCfg, booker: booker, log: slog.Default(), now: time.Now}

	fmt.Printf("\n%s — text demo (model %s)\n", cfg.Clinic.Name, cfg.GeminiModel)
	fmt.Println("You are the caller. Type in Hindi, Hinglish or English and press Enter. /quit to stop.")
	fmt.Println("Demo bookings are saved to bookings.demo.csv.")

	g, err := ConnectGemini(ctx, demoCfg, BuildSystemPrompt(cfg.Clinic, time.Now().In(cfg.Loc), false))
	if err != nil {
		return err
	}
	defer g.Close()

	turnDone := make(chan struct{}, 1)
	readErr := make(chan error, 1)
	go func() {
		started := false
		for {
			resp, err := g.ReadMessage()
			if err != nil {
				readErr <- err
				return
			}
			if resp.ToolCall != nil {
				for _, c := range resp.ToolCall.FunctionCalls {
					fmt.Printf("\n   [tool] %s %v\n", c.Name, c.Args)
				}
				out := tools.Run(ctx, resp.ToolCall.FunctionCalls)
				for _, r := range out {
					fmt.Printf("   [result] %v\n", r.Response)
				}
				if err := g.SendToolResponse(out); err != nil {
					readErr <- err
					return
				}
			}
			sc := resp.ServerContent
			if sc == nil {
				continue
			}
			if sc.OutputTranscription != nil && sc.OutputTranscription.Text != "" {
				if !started {
					fmt.Print("\nAgent: ")
					started = true
				}
				fmt.Print(sc.OutputTranscription.Text)
			}
			if sc.TurnComplete {
				if started {
					fmt.Println()
				}
				started = false
				select {
				case turnDone <- struct{}{}:
				default:
				}
			}
		}
	}()

	wait := func() error {
		select {
		case <-turnDone:
		case err := <-readErr:
			return fmt.Errorf("gemini closed the session: %w", err)
		case <-ctx.Done():
			return nil
		case <-time.After(60 * time.Second):
			fmt.Println("\n(no reply in 60 s)")
		}
		// Let a tool-call follow-up turn finish too.
		for {
			select {
			case <-turnDone:
			case <-time.After(1500 * time.Millisecond):
				return nil
			}
		}
	}

	if err := g.SendText("(The phone call has just connected. Say your first line now.)"); err != nil {
		return err
	}
	if err := wait(); err != nil {
		return err
	}

	in := bufio.NewScanner(os.Stdin)
	for {
		if tools.Pending() == ActionHangup {
			fmt.Println("\n(The agent hung up.)")
			return nil
		}
		if tools.Pending() == ActionTransfer {
			fmt.Println("\n(The call would now be transferred to", cfg.Clinic.HumanNumber+".)")
			return nil
		}
		fmt.Print("\nYou: ")
		if !in.Scan() {
			return nil
		}
		line := strings.TrimSpace(in.Text())
		if line == "" {
			continue
		}
		if line == "/quit" {
			return nil
		}
		if err := g.SendText(line); err != nil {
			return err
		}
		if err := wait(); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
	}
}
