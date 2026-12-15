# AI Calling Agent

An AI that answers a clinic's phone, in Hindi and Hinglish.

It picks up, says it's an AI assistant, answers questions (timings, fees, address), checks the calendar, books an
appointment, and stops talking the moment the caller interrupts. It can also send an SMS confirmation and hand the
call to a human. Works at 2 AM too.

```
Caller ── phone ──▶ Telnyx ──audio──▶ this Go server ──audio──▶ Gemini 4 Live
                                         │
                                         ├─ clinic.json      (name, hours, doctors, fees, FAQs)
                                         ├─ Google Calendar  (optional) + bookings.csv
                                         └─ SMS confirmation (optional)
```

- **One small Go program**, no framework, no database. Runs on a laptop or a small cloud server.
- **Any business, no code changes**: put the clinic, salon or shop in `clinic.json`.
- **Barge-in**: when the caller talks over the agent, its audio is cut at once.
- **Safe defaults**: first line says it's an AI; no medical advice; emergencies go to 112; a cap on parallel calls and
  call length so a bug can't run up a bill.

Made by [@creativebykrishna](https://www.instagram.com/creativebykrishna/). Step-by-step guide, costs and a pitch script
for selling it to clinics: **https://www.krishnasharma.online/call**

---

## 1. Try it in 5 minutes (no phone needed)

You need [Go 1.25+](https://go.dev/dl/) and a free Gemini API key from https://aistudio.google.com/apikey.

```bash
git clone https://github.com/krishnasharma2212/ai-calling-agent
cd ai-calling-agent
cp .env.example .env               # then put your key in GEMINI_API_KEY
cp clinic.example.json clinic.json
go run . -demo
```

You play the caller. Type *"kal shaam 5 baje appointment mil jayega?"* and watch it check the slot and book.
The demo shows the agent's spoken reply as text; demo bookings go to `bookings.demo.csv`.

`go run . -check` prints the exact instructions the agent gets from your `clinic.json`, and what's set up.

## 2. Set up your clinic

Edit `clinic.json`:

| Field | Example | Notes |
|---|---|---|
| `name` | `"Sharma Dental Clinic"` | The example clinic is made up. Use the real one. |
| `assistant_name` | `"Anika"` | What the agent calls itself |
| `hours` | `"mon": "10:00-14:00, 17:00-20:00"`, `"sun": "closed"` | 24-hour clock. Bookings outside these hours are refused |
| `appointment_minutes` | `30` | Length of one slot |
| `doctors`, `services`, `faqs` | see the example | The agent only says what's written here. It never makes up prices |
| `human_number` | `"+919800000000"` | Optional. If set, "doctor se baat karni hai" transfers the call |
| `extra_rules` | `["Home visits nahi hote."]` | Extra instructions, one per line |

## 3. Connect a phone number (Telnyx)

1. Make a [Telnyx](https://telnyx.com) account, add balance, and buy a number.
2. In the Telnyx Portal, create a **Voice API (Call Control) application**. Webhook URL:
   `https://<PUBLIC_HOST>/webhook`. Assign your number to this application.
3. Copy your **API key** (and the **Public Key**, for `TELNYX_PUBLIC_KEY`) into `.env`.
4. Run the server where Telnyx can reach it:
   - On your laptop: `ngrok http 8080`, put the ngrok domain in `PUBLIC_HOST`, then `go run .`
   - On a server: `go build -o ai-calling-agent .` and run it behind HTTPS (Caddy or nginx), port 8080.
5. Call the number.

**Using the clinic's existing number**: the clinic keeps its number and turns on call forwarding (when busy, when not
answered, or always) to your Telnyx number. They change nothing else.

**An Indian number**: Indian virtual numbers need KYC and are not available from every global provider. Check
Telnyx's coverage for India first. If you use an Indian provider instead, pick one whose docs show **two-way audio
streaming over WebSocket**; only `telnyx.go` and the stream messages in `session.go` need changing.

**SMS confirmation** (optional): attach a messaging profile to your Telnyx number and set `SMS_FROM`.
SMS to Indian numbers is subject to DLT registration rules; test it before you promise it to a client.

## 4. Google Calendar (optional)

Without it, bookings are checked against and saved to `bookings.csv`. With it, they go on the clinic's calendar and the
agent also respects anything else already on that calendar.

1. [Google Cloud Console](https://console.cloud.google.com/) → new project → enable **Google Calendar API**.
2. **OAuth consent screen** → External → add yourself → **Publish app** (in "Testing", Google expires the login after 7 days).
3. **Credentials** → Create → OAuth client ID → **Desktop app** → download the JSON as `credentials.json` in this folder.
4. `go run . -google-auth` → sign in with the clinic's Google account → Allow. This saves `token.json`.

## 5. What it costs

You pay two bills, both per minute:

| | Price (read 15 Dec 2026) | Source |
|---|---|---|
| Gemini 4 Live, caller audio in | $0.005 / minute | [Google AI Studio pricing](https://aistudio.google.com/docs/pricing) |
| Gemini 4 Live, agent audio out | $0.018 / minute of agent speech | same |
| Phone minutes | depends on country and number type | [Telnyx pricing](https://telnyx.com/pricing) |

A 3-minute call where the agent talks for about half of it: 3 × $0.005 + 1.5 × $0.018 ≈ $0.04 ≈ ₹4 for Gemini, plus
the phone minutes. **Plan on roughly ₹1–2 per minute in total, and check your provider's current prices.** Put call minutes in
the client's monthly bill. `MAX_CALLS` and `MAX_CALL_MINUTES` cap the damage if something goes wrong.

## 6. Rules (read before you sell this)

- **The agent says it's an AI in its first sentence.** It's in `prompt.go` (`FirstLine`). Keep it.
- **Answering calls only.** This code never dials out. Don't use AI for cold calls to people who didn't ask; India
  (TRAI) and the US (TCPA) have strict rules on that.
- **No medical advice.** The prompt blocks diagnosis and medicine names and sends emergencies to 112. Test this with
  your client's real questions before going live.
- **Patient data.** `bookings.csv`, `token.json` and the logs (which include what callers said) hold names and phone
  numbers. Keep them private; don't commit them (`.gitignore` already excludes them).
- **No guarantees.** It's software that can mishear. Have the clinic check the first week of bookings.

## Files

| File | What it does |
|---|---|
| `main.go` | Starts the server; `-demo`, `-check`, `-google-auth` |
| `telnyx.go` | Call events (answer, hang up, transfer), webhook signature check, SMS |
| `session.go` | One call: caller audio ⇄ Gemini, barge-in, hang up after the last line plays |
| `gemini.go` | Gemini Live connection and the agent's tools |
| `tools.go` | `check_slot`, `book_appointment`, `transfer_to_human`, `end_call` |
| `booking.go` / `gcal.go` | Slots, opening hours, bookings.csv, Google Calendar |
| `prompt.go` | Builds the agent's instructions from `clinic.json` |
| `audio.go` | μ-law 8 kHz ⇄ PCM 16/24 kHz |
| `docs/PITCH.md` | How to pitch it to a clinic (Hinglish) |

Tests: `go test ./...` (includes a full simulated call: webhook → audio → tool calls → barge-in → hang-up).

## License

MIT. Use it, sell it, change it. A credit is appreciated, not required.
