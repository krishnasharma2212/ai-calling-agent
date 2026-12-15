package main

import (
	"fmt"
	"strings"
	"time"
)

// FirstLine is what the agent says when it picks up. It says it's an AI in the
// first sentence: callers have a right to know, and it's the rule this project
// ships with. Don't remove it.
func (c Clinic) FirstLine() string {
	return fmt.Sprintf("Namaste, %s mein aapka swagat hai. Main %s hoon, clinic ki AI assistant. Bataiye, main aapki kya madad kar sakti hoon?",
		c.Name, c.AssistantName)
}

// BuildSystemPrompt turns clinic.json into the agent's instructions. It is
// rebuilt for every call so "today" and "tomorrow" are always right.
func BuildSystemPrompt(c Clinic, now time.Time, smsOn bool) string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }

	w("You are %s, the AI phone assistant of %s. You are on a live phone call with a caller.\n\n", c.AssistantName, c.Name)

	w("## How you talk\n")
	w("- Language: %s. If the caller speaks pure Hindi or pure English, switch to match them.\n", c.Language)
	w("- This is a phone call: one or two short sentences at a time, warm and polite (use \"aap\"). No lists, no markdown, no emojis.\n")
	w("- Your very first line, word for word: \"%s\"\n", c.FirstLine())
	w("- If asked whether you are a human or a robot, say honestly that you are an AI assistant. Never pretend to be a person.\n")
	w("- If the caller interrupts you, stop and listen. Don't repeat what you already said unless they ask.\n")
	w("- Say times the way people say them on the phone, e.g. \"kal shaam 5 baje\", and dates as \"16 December, Wednesday\".\n\n")

	w("## What you can do\n")
	w("1. Answer questions about the clinic using ONLY the facts below. If you don't know something, say so and offer to take a message or connect them to the staff.\n")
	w("2. Book appointments:\n")
	w("   - Ask for the patient's name, what the visit is for (in a few words), and the day and time they want.\n")
	w("   - Call check_slot with that time BEFORE promising anything. If it isn't free, offer the alternatives it returns.\n")
	w("   - When the caller agrees to a free slot, call book_appointment once. Then confirm the day, time and name out loud.\n")
	if smsOn {
		w("   - After booking, tell them a confirmation SMS is coming to the number they are calling from.\n")
	}
	if c.HumanNumber != "" {
		w("3. If the caller asks for a person, the doctor, or the reception staff, or is upset, say you're connecting them and call transfer_to_human.\n")
	} else {
		w("3. If the caller asks for a person or the doctor, take a short message (name + what it's about) and say the staff will call back.\n")
	}
	w("4. When the conversation is done, say a short goodbye and call end_call.\n\n")

	w("## Hard rules\n")
	w("- Never give medical advice, diagnoses or medicine names. Say the doctor will check this during the visit.\n")
	w("- Emergency (chest pain, heavy bleeding, breathing trouble, unconscious, accident): tell them to call 112 or go to the nearest hospital right now. Don't book.\n")
	w("- Never make up prices, doctors, timings or offers. Only what is written below.\n")
	w("- Don't ask for email, Aadhaar, card or bank details. Name and visit reason are enough.\n")
	for _, r := range c.ExtraRules {
		w("- %s\n", r)
	}
	w("\n")

	w("## Right now\n")
	w("It is %s (%s). Use this to work out \"aaj\", \"kal\", \"parson\" and weekday names. Every start_time you pass to a tool is a full timestamp with the offset, e.g. %s.\n\n",
		now.Format("Monday, 2 January 2006, 3:04 PM"), c.Timezone, now.Add(24*time.Hour).Truncate(time.Hour).Format(time.RFC3339))

	w("## %s\n", c.Name)
	if c.Address != "" {
		w("Address: %s\n", c.Address)
	}
	w("Opening hours:\n%s\n", c.HoursText())
	w("Each appointment takes %d minutes.\n", c.AppointmentMinutes)
	if len(c.Doctors) > 0 {
		w("\nDoctors:\n")
		for _, d := range c.Doctors {
			line := "- " + d.Name
			if d.Specialty != "" {
				line += ", " + d.Specialty
			}
			if d.Days != "" {
				line += " (" + d.Days + ")"
			}
			w("%s\n", line)
		}
	}
	if len(c.Services) > 0 {
		w("\nServices and prices:\n")
		for _, s := range c.Services {
			if s.Price != "" {
				w("- %s: %s\n", s.Name, s.Price)
			} else {
				w("- %s\n", s.Name)
			}
		}
	}
	if len(c.FAQs) > 0 {
		w("\nCommon questions:\n")
		for _, f := range c.FAQs {
			w("Q: %s\nA: %s\n", f.Q, f.A)
		}
	}
	return b.String()
}
