package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// ---------------------------------------------------------------------------
// Gemini Live API messages (only the fields this agent uses)
// ---------------------------------------------------------------------------

type geminiSetupMsg struct {
	Setup geminiSetup `json:"setup"`
}

type geminiSetup struct {
	Model                    string                `json:"model"`
	GenerationConfig         geminiGenConfig       `json:"generationConfig"`
	SystemInstruction        *geminiContent        `json:"systemInstruction,omitempty"`
	Tools                    []geminiTool          `json:"tools,omitempty"`
	RealtimeInputConfig      *geminiRealtimeConfig `json:"realtimeInputConfig,omitempty"`
	InputAudioTranscription  *struct{}             `json:"inputAudioTranscription,omitempty"`
	OutputAudioTranscription *struct{}             `json:"outputAudioTranscription,omitempty"`
}

type geminiGenConfig struct {
	ResponseModalities []string      `json:"responseModalities"`
	SpeechConfig       *geminiSpeech `json:"speechConfig,omitempty"`
}

type geminiSpeech struct {
	VoiceConfig struct {
		PrebuiltVoiceConfig struct {
			VoiceName string `json:"voiceName"`
		} `json:"prebuiltVoiceConfig"`
	} `json:"voiceConfig"`
}

type geminiRealtimeConfig struct {
	AutomaticActivityDetection struct {
		SilenceDurationMs        int    `json:"silenceDurationMs,omitempty"`
		PrefixPaddingMs          int    `json:"prefixPaddingMs,omitempty"`
		StartOfSpeechSensitivity string `json:"startOfSpeechSensitivity,omitempty"`
		EndOfSpeechSensitivity   string `json:"endOfSpeechSensitivity,omitempty"`
	} `json:"automaticActivityDetection"`
}

type geminiContent struct {
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text       string      `json:"text,omitempty"`
	InlineData *geminiBlob `json:"inlineData,omitempty"`
}

type geminiBlob struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type geminiTool struct {
	FunctionDeclarations []geminiFuncDecl `json:"functionDeclarations"`
}

type geminiFuncDecl struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters,omitempty"`
	// BLOCKING: the agent waits for our answer before it speaks again, so it
	// never promises a time before the calendar has said yes. (Gemini 4 Live's
	// default is NON_BLOCKING; BLOCKING works at the default thinking level.)
	Behavior string `json:"behavior,omitempty"`
}

type geminiFunctionCall struct {
	ID   string         `json:"id"`
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

type geminiFunctionResponse struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Response map[string]any `json:"response"`
}

type geminiTranscript struct {
	Text string `json:"text"`
}

type geminiResponse struct {
	SetupComplete *json.RawMessage `json:"setupComplete,omitempty"`
	ServerContent *struct {
		ModelTurn           *geminiContent    `json:"modelTurn,omitempty"`
		InputTranscription  *geminiTranscript `json:"inputTranscription,omitempty"`
		OutputTranscription *geminiTranscript `json:"outputTranscription,omitempty"`
		TurnComplete        bool              `json:"turnComplete,omitempty"`
		Interrupted         bool              `json:"interrupted,omitempty"`
	} `json:"serverContent,omitempty"`
	ToolCall *struct {
		FunctionCalls []geminiFunctionCall `json:"functionCalls"`
	} `json:"toolCall,omitempty"`
	GoAway *json.RawMessage `json:"goAway,omitempty"`
}

// ---------------------------------------------------------------------------
// Tools the agent can call
// ---------------------------------------------------------------------------

func toolDecls(clinic Clinic) []geminiTool {
	obj := func(props map[string]any, required ...string) map[string]any {
		m := map[string]any{"type": "OBJECT", "properties": props}
		if len(required) > 0 {
			m["required"] = required
		}
		return m
	}
	str := func(desc string) map[string]any { return map[string]any{"type": "STRING", "description": desc} }
	startDesc := "Start time as a full RFC3339 timestamp with the clinic's offset, e.g. 2026-12-16T17:00:00+05:30."

	decls := []geminiFuncDecl{
		{
			Name:        "check_slot",
			Description: "Check if an appointment time is free. Call this before promising any time. If it isn't free you get up to 3 alternatives; offer them.",
			Parameters:  obj(map[string]any{"start_time": str(startDesc)}, "start_time"),
		},
		{
			Name:        "book_appointment",
			Description: "Book the appointment once the caller has agreed to a free time. Call it only once per appointment. Then confirm the day, time and name out loud.",
			Parameters: obj(map[string]any{
				"start_time":   str(startDesc),
				"patient_name": str("The patient's name as the caller said it."),
				"reason":       str("What the visit is for, in a few words (e.g. 'daant mein dard', 'cleaning')."),
			}, "start_time", "patient_name"),
		},
		{
			Name:        "end_call",
			Description: "Hang up. Call this right after your goodbye line, once the caller has nothing else.",
			Parameters:  obj(map[string]any{"summary": str("One line: what happened on the call.")}),
		},
	}
	if clinic.HumanNumber != "" {
		decls = append(decls, geminiFuncDecl{
			Name:        "transfer_to_human",
			Description: "Connect the caller to the clinic staff. First say one short line like 'Ek second, main aapko staff se connect kar rahi hoon', then call this.",
			Parameters:  obj(map[string]any{"reason": str("Why they want a person, in a few words.")}),
		})
	}
	for i := range decls {
		decls[i].Behavior = "BLOCKING"
	}
	return []geminiTool{{FunctionDeclarations: decls}}
}

// ---------------------------------------------------------------------------
// Connection
// ---------------------------------------------------------------------------

var geminiLiveURL = "wss://generativelanguage.googleapis.com/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"

type GeminiConn struct {
	ws  *websocket.Conn
	wmu sync.Mutex // gorilla allows one writer at a time
	log *slog.Logger
}

func ConnectGemini(ctx context.Context, cfg Config, systemPrompt string) (*GeminiConn, error) {
	u := geminiLiveURL + "?key=" + url.QueryEscape(cfg.GeminiAPIKey)
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	ws, resp, err := dialer.DialContext(ctx, u, nil)
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("gemini dial: %s", resp.Status)
		}
		return nil, fmt.Errorf("gemini dial: %w", err)
	}
	ws.SetReadLimit(16 << 20)
	g := &GeminiConn{ws: ws, log: slog.With("component", "gemini")}

	setup := geminiSetup{
		Model: "models/" + cfg.GeminiModel,
		GenerationConfig: geminiGenConfig{
			ResponseModalities: []string{"AUDIO"},
			SpeechConfig:       &geminiSpeech{},
		},
		SystemInstruction:        &geminiContent{Parts: []geminiPart{{Text: systemPrompt}}},
		Tools:                    toolDecls(cfg.Clinic),
		InputAudioTranscription:  &struct{}{},
		OutputAudioTranscription: &struct{}{},
		RealtimeInputConfig:      &geminiRealtimeConfig{},
	}
	setup.GenerationConfig.SpeechConfig.VoiceConfig.PrebuiltVoiceConfig.VoiceName = cfg.GeminiVoice
	vad := &setup.RealtimeInputConfig.AutomaticActivityDetection
	vad.SilenceDurationMs = 400 // how long the caller is quiet before the agent answers
	vad.PrefixPaddingMs = 20
	vad.StartOfSpeechSensitivity = "START_SENSITIVITY_LOW" // line noise shouldn't cut the agent off
	vad.EndOfSpeechSensitivity = "END_SENSITIVITY_HIGH"

	if err := g.write(geminiSetupMsg{Setup: setup}); err != nil {
		ws.Close()
		return nil, err
	}
	ws.SetReadDeadline(time.Now().Add(15 * time.Second))
	_, raw, err := ws.ReadMessage()
	ws.SetReadDeadline(time.Time{})
	if err != nil {
		ws.Close()
		if ce, ok := err.(*websocket.CloseError); ok {
			return nil, fmt.Errorf("gemini refused the session: %s (check GEMINI_MODEL and your API key)", ce.Text)
		}
		return nil, fmt.Errorf("gemini setup: %w", err)
	}
	var r geminiResponse
	if json.Unmarshal(raw, &r) != nil || r.SetupComplete == nil {
		ws.Close()
		return nil, fmt.Errorf("gemini: expected setupComplete, got %.300s", raw)
	}
	return g, nil
}

func (g *GeminiConn) write(v any) error {
	g.wmu.Lock()
	defer g.wmu.Unlock()
	g.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return g.ws.WriteJSON(v)
}

// SendAudio sends one base64 PCM16 16 kHz chunk of the caller's voice.
func (g *GeminiConn) SendAudio(b64 string) error {
	var m struct {
		RealtimeInput struct {
			Audio geminiBlob `json:"audio"`
		} `json:"realtimeInput"`
	}
	m.RealtimeInput.Audio = geminiBlob{MimeType: "audio/pcm;rate=16000", Data: b64}
	return g.write(m)
}

// SendText sends a text turn (used to start the greeting, and by -demo for typed lines).
func (g *GeminiConn) SendText(text string) error {
	var m struct {
		RealtimeInput struct {
			Text string `json:"text"`
		} `json:"realtimeInput"`
	}
	m.RealtimeInput.Text = text
	return g.write(m)
}

func (g *GeminiConn) SendToolResponse(rs []geminiFunctionResponse) error {
	var m struct {
		ToolResponse struct {
			FunctionResponses []geminiFunctionResponse `json:"functionResponses"`
		} `json:"toolResponse"`
	}
	m.ToolResponse.FunctionResponses = rs
	return g.write(m)
}

func (g *GeminiConn) ReadMessage() (geminiResponse, error) {
	var r geminiResponse
	_, raw, err := g.ws.ReadMessage()
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(raw, &r)
	return r, err
}

func (g *GeminiConn) Close() {
	g.wmu.Lock()
	_ = g.ws.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	g.wmu.Unlock()
	g.ws.Close()
}

// ParseRate reads the sample rate from a MIME type like "audio/pcm;rate=24000".
func ParseRate(mime string) int {
	for _, part := range strings.Split(mime, ";") {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok && strings.TrimSpace(k) == "rate" {
			if r, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && r > 0 {
				return r
			}
		}
	}
	return 24000
}
