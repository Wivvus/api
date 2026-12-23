package email

import (
	"fmt"
	"net/smtp"
	"os"
	"time"
)

// SendEventReminder emails a reminder; startTime should already be in the event's timezone.
func SendEventReminder(toEmail, name, eventName string, startTime time.Time, eventURL string) error {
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

See you on the run!`, name, eventName, startTime.Format("Monday 2 January 2006 at 15:04 MST"), eventURL)

	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\n\r\n%s", from, toEmail, subject, body)

	addr := host + ":" + port
	var auth smtp.Auth
	if user != "" && pass != "" {
		auth = smtp.PlainAuth("", user, pass, host)
	}

	return smtp.SendMail(addr, auth, from, []string{toEmail}, []byte(msg))
}

func SendRatingReminder(toEmail, name, eventName, creatorName, eventURL string) error {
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
	body := fmt.Sprintf(`Hi %s,

We hope you enjoyed %s %s run! How did it go?

Leave a rating and optional comment here:
%s

Your feedback helps other runners find great events.`, name, ownerPossessive, eventName, eventURL)

	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\n\r\n%s", from, toEmail, subject, body)

	addr := host + ":" + port
	var auth smtp.Auth
	if user != "" && pass != "" {
		auth = smtp.PlainAuth("", user, pass, host)
	}

	return smtp.SendMail(addr, auth, from, []string{toEmail}, []byte(msg))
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

	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\n\r\n%s", from, toEmail, subject, body)

	addr := host + ":" + port
	var auth smtp.Auth
	if user != "" && pass != "" {
		auth = smtp.PlainAuth("", user, pass, host)
	}

	return smtp.SendMail(addr, auth, from, []string{toEmail}, []byte(msg))
}

func SendVerification(toEmail, name, verificationLink string) error {
	host := os.Getenv("SMTP_HOST")
	port := os.Getenv("SMTP_PORT")
	user := os.Getenv("SMTP_USER")
	pass := os.Getenv("SMTP_PASSWORD")
	from := os.Getenv("SMTP_FROM")

	if from == "" {
		from = user
	}

	subject := "Verify your email for Wivvus"
	body := fmt.Sprintf(`Hi %s,

Thanks for signing up for Wivvus. Please verify your email and set your password by clicking the link below:

%s

This link expires in 24 hours.

If you didn't create an account, you can ignore this email.`, name, verificationLink)

	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\n\r\n%s", from, toEmail, subject, body)

	addr := host + ":" + port
	var auth smtp.Auth
	if user != "" && pass != "" {
		auth = smtp.PlainAuth("", user, pass, host)
	}

	return smtp.SendMail(addr, auth, from, []string{toEmail}, []byte(msg))
}
