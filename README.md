<a href="https://www.krishnasharma.online/call"><img src=".github/assets/banner.jpg" alt="A clinic reception desk at 2 AM, lit by one lamp, with the phone off the hook. The clinic is closed. The phone still gets answered." width="100%"></a>

<h1 align="center">AI Calling Agent</h1>

<p align="center">
An AI receptionist that picks up a clinic's phone in Hindi and Hinglish, checks the calendar, books the appointment,<br>and stops talking the moment the caller interrupts.
</p>

<p align="center">
  <img alt="Go 1.25+" src="https://img.shields.io/badge/Go-1.25+-1f2a22?style=flat-square&logo=go&logoColor=e2ba72">
  <img alt="Gemini 4 Live" src="https://img.shields.io/badge/voice-Gemini_4_Live-1f2a22?style=flat-square&logo=googlegemini&logoColor=e2ba72">
  <img alt="Telnyx" src="https://img.shields.io/badge/phone-Telnyx-1f2a22?style=flat-square">
  <a href="LICENSE"><img alt="MIT license" src="https://img.shields.io/badge/license-MIT-1f2a22?style=flat-square"></a>
</p>

<p align="center">
  <a href="#try-it-in-5-minutes-no-phone-needed"><b>Try it by typing</b></a> ·
  <a href="#put-it-on-a-real-phone-number">Connect a number</a> ·
  <a href="#what-it-costs">Costs</a> ·
  <a href="https://www.krishnasharma.online/call">Step-by-step guide</a>
</p>

---

## What a call sounds like

> **Anika** &nbsp; Namaste, Sharma Dental Clinic mein aapka swagat hai. Main Anika hoon, clinic ki AI assistant. Bataiye, main aapki kya madad kar sakti hoon?
>
> **Caller** &nbsp; Kal shaam 5 baje appointment mil jayega?
>
> &nbsp;&nbsp;&nbsp;&nbsp;`check_slot` → free
>
> **Anika** &nbsp; Haan ji, kal shaam 5 baje free hai. Aapka naam bata dijiye?
>
> **Caller** &nbsp; Rohit. Aur fees kit...
>
> **Anika** &nbsp; *(stops at once, listens)*

<sub>Example call. The first line is word for word what the code says; the clinic and the caller are made up.</sub>

## Why it holds up on a real line

| What it does | How |
|---|---|
| **You can interrupt it** | When the caller talks over the agent, its audio is cut immediately. |
| **It can't invent a price** | The agent only knows what is in `clinic.json`. For anything else it offers to take a message. |
| **It checks before it promises** | `check_slot` runs before any time is offered, and bookings outside opening hours are refused. |
| **It says it's an AI** | In the first sentence, every call. |
| **It can't run up a bill** | Caps on parallel calls and on minutes per call. |
| **It's small** | One Go program. No framework, no database. Runs on a laptop or a small server. |

```mermaid
flowchart LR
    C(["Caller"]) <-->|phone| T["Telnyx"]
    T <-->|"live audio"| S["This Go server"]
    S <-->|"live audio"| G["Gemini 4 Live"]
    S --- J["clinic.json<br/>hours, doctors, fees, FAQs"]
    S --> B["bookings.csv<br/>or Google Calendar"]
    S -.->|optional| M["SMS confirmation"]
    S -.->|optional| H["Transfer to a human"]
```

## Try it in 5 minutes, no phone needed

You need [Go 1.25+](https://go.dev/dl/) and a free Gemini API key from <https://aistudio.google.com/apikey>.

```bash
git clone https://github.com/krishnasharma2212/ai-calling-agent
cd ai-calling-agent
cp .env.example .env               # put your key in GEMINI_API_KEY
cp clinic.example.json clinic.json
go run . -demo
```

You play the caller. Type *"kal shaam 5 baje appointment mil jayega?"* and watch it check the slot and book.
The agent's spoken reply is shown as text, and demo bookings go to `bookings.demo.csv`.

`go run . -check` prints the exact instructions the agent gets from your `clinic.json`, plus what is still missing:

```text
=== Settings ===
Model:           gemini-4-live (voice Kore)
Bookings go to:  bookings.csv (Google Calendar not connected)
Confirmation SMS: off
Transfer to staff: off
Webhook check:   off
Missing:         TELNYX_API_KEY
Missing:         PUBLIC_HOST
```

## Make it your clinic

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

## Put it on a real phone number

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

<details>
<summary><b>Optional: put bookings on Google Calendar</b></summary>

<br>

Without it, bookings are checked against and saved to `bookings.csv`. With it, they go on the clinic's calendar and the
agent also respects anything else already on that calendar.

1. [Google Cloud Console](https://console.cloud.google.com/) → new project → enable **Google Calendar API**.
2. **OAuth consent screen** → External → add yourself → **Publish app** (in "Testing", Google expires the login after 7 days).
3. **Credentials** → Create → OAuth client ID → **Desktop app** → download the JSON as `credentials.json` in this folder.
4. `go run . -google-auth` → sign in with the clinic's Google account → Allow. This saves `token.json`.

</details>

## What it costs

You pay two bills, both per minute:

| | Price (read 15 Dec 2026) | Source |
|---|---|---|
| Gemini 4 Live, caller audio in | $0.005 / minute | [Google AI Studio pricing](https://aistudio.google.com/docs/pricing) |
| Gemini 4 Live, agent audio out | $0.018 / minute of agent speech | same |
| Phone minutes | depends on country and number type | [Telnyx pricing](https://telnyx.com/pricing) |

A 3-minute call where the agent talks for about half of it: 3 × $0.005 + 1.5 × $0.018 ≈ $0.04 ≈ ₹4 for Gemini, plus
the phone minutes. **Plan on roughly ₹1–2 per minute in total, and check your provider's current prices.** Put call minutes in
the client's monthly bill. `MAX_CALLS` and `MAX_CALL_MINUTES` cap the damage if something goes wrong.

## Rules to read before you sell this

- **The agent says it's an AI in its first sentence.** It's in `prompt.go` (`FirstLine`). Keep it.
- **Answering calls only.** This code never dials out. Don't use AI for cold calls to people who didn't ask; India
  (TRAI) and the US (TCPA) have strict rules on that.
- **No medical advice.** The prompt blocks diagnosis and medicine names and sends emergencies to 112. Test this with
  your client's real questions before going live.
- **Patient data.** `bookings.csv`, `token.json` and the logs (which include what callers said) hold names and phone
  numbers. Keep them private; don't commit them (`.gitignore` already excludes them).
- **No guarantees.** It's software that can mishear. Have the clinic check the first week of bookings.

## Inside the code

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

```bash
go test ./...
```

The tests include a full simulated call: webhook, audio, tool calls, barge-in, hang-up.

## License

[MIT](LICENSE). Use it, sell it, change it. A credit is appreciated, not required.

<sub>Made by <a href="https://www.krishnasharma.online">Krishna Sharma</a> (<a href="https://www.instagram.com/creativebykrishna/">@creativebykrishna</a>). Banner photo generated with Google Flow (Nano Banana 3). The text on it is set in HTML.</sub>
