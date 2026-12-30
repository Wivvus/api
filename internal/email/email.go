package email

import (
	"encoding/base64"
	"fmt"
	"net/smtp"
	"os"
	"regexp"
	"strings"
	"time"
)

var controlChars = regexp.MustCompile(`\p{Cc}+`)

// headerValue keeps a header value on one line by replacing each run of control characters with a space.
func headerValue(s string) string {
	return controlChars.ReplaceAllString(s, " ")
}

// encodeSubject leaves printable ASCII as it is, and otherwise returns encoded words folded one per line.
// The mime package's encoder doesn't fold, or encode ASCII text that already looks like an encoded word.
func encodeSubject(s string) string {
	s = headerValue(s)
	if !strings.Contains(s, "=?") && !strings.ContainsFunc(s, func(r rune) bool { return r > '~' }) {
		return s
	}
	const maxBytes = 39 // per word, which keeps every line within the 76 characters RFC 2047 allows
	var words []string
	start := 0
	for i, r := range s {
		if i+len(string(r))-start > maxBytes {
			words = append(words, encodedWord(s[start:i]))
			start = i
		}
	}
	return strings.Join(append(words, encodedWord(s[start:])), "\r\n ")
}

func encodedWord(s string) string {
	return "=?utf-8?b?" + base64.StdEncoding.EncodeToString([]byte(s)) + "?="
}

// buildMessage returns a plain-text UTF-8 email. Every send function should build its message here.
func buildMessage(from, to, subject, body string) []byte {
	return []byte(fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\n"+
		"MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n%s",
		headerValue(from), headerValue(to), encodeSubject(subject), body))
}

// SendEventReminder emails a reminder; sport is "run", "ride" or "padel", and startTime should already be in the event's timezone.
func SendEventReminder(toEmail, name, sport, eventName string, startTime time.Time, eventURL string) error {
	host := os.Getenv("SMTP_HOST")
	port := os.Getenv("SMTP_PORT")
	user := os.Getenv("SMTP_USER")
	pass := os.Getenv("SMTP_PASSWORD")
	from := os.Getenv("SMTP_FROM")

	if from == "" {
		from = user
	}

	subject := fmt.Sprintf("Reminder: %s starts in 12 hours", eventName)
	body := fmt.Sprintf(`Hi %s,

This is a reminder that you're signed up for "%s", which starts at %s.

View the event: %s

See you %s!`, name, eventName, startTime.Format("Monday 2 January 2006 at 15:04 MST"), eventURL, wordsFor(sport).seeYou)

	msg := buildMessage(from, toEmail, subject, body)

	addr := host + ":" + port
	var auth smtp.Auth
	if user != "" && pass != "" {
		auth = smtp.PlainAuth("", user, pass, host)
	}

	return sendMail(addr, auth, from, toEmail, msg)
}

// SendRatingReminder asks for a rating; sport is "run", "ride" or "padel".
func SendRatingReminder(toEmail, name, sport, eventName, creatorName, eventURL string) error {
	host := os.Getenv("SMTP_HOST")
	port := os.Getenv("SMTP_PORT")
	user := os.Getenv("SMTP_USER")
	pass := os.Getenv("SMTP_PASSWORD")
	from := os.Getenv("SMTP_FROM")

	if from == "" {
		from = user
	}

	subject := fmt.Sprintf("How was %s?", eventName)
	ownerPossessive := "the"
	if creatorName != "" {
		ownerPossessive = creatorName + "'s"
	}
	words := wordsFor(sport)
	body := fmt.Sprintf(`Hi %s,

We hope you enjoyed %s %s %s! How did it go?

Leave a rating and optional comment here:
%s

Your feedback helps other %s find great events.`, name, ownerPossessive, eventName, words.noun, eventURL, words.participants)

	msg := buildMessage(from, toEmail, subject, body)

	addr := host + ":" + port
	var auth smtp.Auth
	if user != "" && pass != "" {
		auth = smtp.PlainAuth("", user, pass, host)
	}

	return sendMail(addr, auth, from, toEmail, msg)
}

// SendEventCancelled says that Wivvus has removed an event; sport is "run", "ride" or "padel", and startTime should already be in the event's timezone.
func SendEventCancelled(toEmail, name, sport, eventName string, startTime time.Time) error {
	host := os.Getenv("SMTP_HOST")
	port := os.Getenv("SMTP_PORT")
	user := os.Getenv("SMTP_USER")
	pass := os.Getenv("SMTP_PASSWORD")
	from := os.Getenv("SMTP_FROM")

	if from == "" {
		from = user
	}

	subject := fmt.Sprintf("Cancelled: %s", eventName)
	words := wordsFor(sport)
	body := fmt.Sprintf(`Hi %s,

The %s "%s" on %s has been cancelled, because Wivvus has removed it from the site.

Please don't go to %s. The organiser and everyone who had joined are being sent this email.`, name, words.noun, eventName, startTime.Format("Monday 2 January 2006 at 15:04 MST"), words.place)

	msg := buildMessage(from, toEmail, subject, body)

	addr := host + ":" + port
	var auth smtp.Auth
	if user != "" && pass != "" {
		auth = smtp.PlainAuth("", user, pass, host)
	}

	return sendMail(addr, auth, from, toEmail, msg)
}

func SendPasswordReset(toEmail, link string) error {
	host := os.Getenv("SMTP_HOST")
	port := os.Getenv("SMTP_PORT")
	user := os.Getenv("SMTP_USER")
	pass := os.Getenv("SMTP_PASSWORD")
	from := os.Getenv("SMTP_FROM")

	if from == "" {
		from = user
	}

	subject := "Reset your Wivvus password"
	body := fmt.Sprintf(`Hi,

You requested a password reset for your Wivvus account. Click the link below to set a new password:

%s

This link expires in 24 hours.

If you didn't request this, you can ignore this email.`, link)

	msg := buildMessage(from, toEmail, subject, body)

	addr := host + ":" + port
	var auth smtp.Auth
	if user != "" && pass != "" {
		auth = smtp.PlainAuth("", user, pass, host)
	}

	return sendMail(addr, auth, from, toEmail, msg)
}

// SendVerification doesn't take the name given at sign-up, because the address isn't known to be theirs yet.
func SendVerification(toEmail, verificationLink string) error {
	host := os.Getenv("SMTP_HOST")
	port := os.Getenv("SMTP_PORT")
	user := os.Getenv("SMTP_USER")
	pass := os.Getenv("SMTP_PASSWORD")
	from := os.Getenv("SMTP_FROM")

	if from == "" {
		from = user
	}

	subject := "Verify your email for Wivvus"
	body := fmt.Sprintf(`Hi,

Thanks for signing up for Wivvus. Please verify your email and set your password by clicking the link below:

%s

This link expires in 24 hours.

If you didn't create an account, you can ignore this email.`, verificationLink)

	msg := buildMessage(from, toEmail, subject, body)

	addr := host + ":" + port
	var auth smtp.Auth
	if user != "" && pass != "" {
		auth = smtp.PlainAuth("", user, pass, host)
	}

	return sendMail(addr, auth, from, toEmail, msg)
}
