package email

import (
	"bytes"
	"io"
	"mime"
	"net"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// checkMessage parses raw and checks its exact set of headers, decoded subject and body.
func checkMessage(t *testing.T, raw []byte, from, to, subject, body string) {
	t.Helper()
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	decoded, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil {
		t.Fatalf("DecodeHeader: %v", err)
	}
	if decoded != subject {
		t.Errorf("subject = %q, want %q", decoded, subject)
	}
	want := map[string]string{
		"From":                      from,
		"To":                        to,
		"Subject":                   msg.Header.Get("Subject"),
		"Mime-Version":              "1.0",
		"Content-Type":              "text/plain; charset=utf-8",
		"Content-Transfer-Encoding": "8bit",
	}
	for name, value := range want {
		if got := msg.Header[name]; len(got) != 1 || got[0] != value {
			t.Errorf("%s = %q, want only %q", name, got, value)
		}
	}
	for name := range msg.Header {
		if _, ok := want[name]; !ok {
			t.Errorf("unexpected header %s", name)
		}
	}
	gotBody, err := io.ReadAll(msg.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(gotBody) != body {
		t.Errorf("body = %q, want %q", gotBody, body)
	}

	// The only line breaks are the ones between headers and those followed by a space inside a folded one.
	head, _, _ := strings.Cut(string(raw), "\r\n\r\n")
	fields := 0
	for _, line := range strings.Split(head, "\r\n") {
		if !strings.HasPrefix(line, " ") {
			fields++
		}
		if len(line) >= 998 {
			t.Errorf("header line is %d bytes", len(line))
		}
		for _, r := range line {
			if r < ' ' || r > '~' {
				t.Errorf("header line contains %q", r)
			}
		}
	}
	if fields != len(want) {
		t.Errorf("got %d header fields, want %d: %q", fields, len(want), head)
	}
}

func TestBuildMessageSubject(t *testing.T) {
	long := strings.Repeat("Käsespätzle 🏃 ", 40) + "run"
	tests := []struct {
		name, subject, want string
	}{
		{"ordinary", "Reminder: Sunday 10k (easy) starts in 12 hours", "Reminder: Sunday 10k (easy) starts in 12 hours"},
		{"accents", "How was Café à Málaga?", "How was Café à Málaga?"},
		{"emoji", "How was Night run 🏃‍♀️🌙?", "How was Night run 🏃‍♀️🌙?"},
		{"long", long, long},
		{"long two-byte characters", strings.Repeat("é", 1000), strings.Repeat("é", 1000)},
		{"long three-byte characters", strings.Repeat("日", 1000), strings.Repeat("日", 1000)},
		{"long four-byte characters", strings.Repeat("🏃", 1000), strings.Repeat("🏃", 1000)},
		{"looks like an encoded word", "How was =?utf-8?q?a=0D=0AX:_y?=?", "How was =?utf-8?q?a=0D=0AX:_y?=?"},
		{"long text like an encoded word", strings.Repeat("=?utf-8?q?a?= ", 100), strings.Repeat("=?utf-8?q?a?= ", 100)},
		{"CR", "Sunday\rrun", "Sunday run"},
		{"LF", "Sunday\nrun", "Sunday run"},
		{"CRLF then header-like line", "Sunday\r\nX-Extra: run", "Sunday X-Extra: run"},
		{"blank line then text", "Sunday\r\n\r\nrun", "Sunday run"},
		{"line break with accents", "Café\r\nX-Extra: run", "Café X-Extra: run"},
		{"other control characters", "a\x00b\tc\x1bd\x7fe\u0085f", "a b c d e f"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := "Hi Zoë,\n\nSee you there 🏃"
			raw := buildMessage("runs@example.com", "zoe@example.com", tt.subject, body)
			checkMessage(t, raw, "runs@example.com", "zoe@example.com", tt.want, body)
		})
	}
}

func TestBuildMessageLeavesASCIISubjectUnchanged(t *testing.T) {
	for _, subject := range []string{"How was Sunday 10k?", "Pace = 5:30? (a_b) ~ 100%", strings.Repeat("Sunday run ", 20) + "!"} {
		raw := buildMessage("runs@example.com", "zoe@example.com", subject, "Hi")
		if !strings.Contains(string(raw), "\r\nSubject: "+subject+"\r\n") {
			t.Errorf("subject %q was changed: %q", subject, raw)
		}
	}
}

func TestBuildMessageFoldsEncodedSubject(t *testing.T) {
	raw := buildMessage("runs@example.com", "zoe@example.com", strings.Repeat("aé日🏃", 50), "Hi")
	_, rest, _ := strings.Cut(string(raw), "\r\nSubject: ")
	subject, _, _ := strings.Cut(rest, "\r\nMIME-Version")
	lines := strings.Split("Subject: "+subject, "\r\n")
	if len(lines) < 2 {
		t.Fatalf("subject wasn't folded: %q", subject)
	}
	for i, line := range lines {
		if len(line) > 76 {
			t.Errorf("line %d is %d characters, want at most 76", i, len(line))
		}
		if i > 0 && !strings.HasPrefix(line, " =?") {
			t.Errorf("line %d = %q, want a space then an encoded word", i, line)
		}
	}
}

func TestBuildMessageAddresses(t *testing.T) {
	raw := buildMessage("runs@example.com\r\nX-Extra: a", "zoe@example.com\r\n\r\nb", "Hello", "Hi")
	checkMessage(t, raw, "runs@example.com X-Extra: a", "zoe@example.com b", "Hello", "Hi")
}

// receiveOne accepts a single message on a local listener and sends its content on the returned channel.
func receiveOne(t *testing.T) <-chan []byte {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	host, port, _ := net.SplitHostPort(l.Addr().String())
	t.Setenv("SMTP_HOST", host)
	t.Setenv("SMTP_PORT", port)
	t.Setenv("SMTP_USER", "")
	t.Setenv("SMTP_PASSWORD", "")
	t.Setenv("SMTP_FROM", "runs@example.com")

	received := make(chan []byte, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		c := textproto.NewConn(conn)
		c.PrintfLine("220 ready")
		for {
			line, err := c.ReadLine()
			if err != nil {
				return
			}
			switch {
			case line == "DATA":
				c.PrintfLine("354 go ahead")
				data, err := io.ReadAll(c.DotReader())
				if err != nil {
					return
				}
				received <- data
				c.PrintfLine("250 ok")
			case line == "QUIT":
				c.PrintfLine("221 bye")
				return
			default:
				c.PrintfLine("250 ok")
			}
		}
	}()
	return received
}

func TestSendFunctions(t *testing.T) {
	const to = "zoe@example.com"
	const eventName = "Café\r\nX-Extra: run"
	start := time.Date(2026, 5, 3, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name, subject string
		send          func() error
	}{
		{"event reminder", "Reminder: Café X-Extra: run starts in 12 hours", func() error {
			return SendEventReminder(to, "Zoë", "run", eventName, start, "https://example.com/run/1")
		}},
		{"rating reminder", "How was Café X-Extra: run?", func() error {
			return SendRatingReminder(to, "Zoë", "run", eventName, "André", "https://example.com/run/1/review")
		}},
		{"cancellation", "Cancelled: Café X-Extra: run", func() error {
			return SendEventCancelled(to, "Zoë", "run", eventName, start)
		}},
		{"password reset", "Reset your Wivvus password", func() error {
			return SendPasswordReset(to, "https://example.com/reset")
		}},
		{"verification", "Verify your email for Wivvus", func() error {
			return SendVerification(to, "https://example.com/verify")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			received := receiveOne(t)
			if err := tt.send(); err != nil {
				t.Fatal(err)
			}
			// DotReader turns CRLF into LF, so restore it before parsing.
			raw := strings.ReplaceAll(string(<-received), "\n", "\r\n")
			_, body, _ := strings.Cut(raw, "\r\n\r\n")
			if !strings.HasPrefix(body, "Hi") {
				t.Errorf("body starts with %.40q", body)
			}
			checkMessage(t, []byte(raw), "runs@example.com", to, tt.subject, body)
		})
	}
}

func TestSendVerificationBody(t *testing.T) {
	received := receiveOne(t)
	if err := SendVerification("zoe@example.com", "https://example.com/verify"); err != nil {
		t.Fatal(err)
	}
	_, body, _ := strings.Cut(string(<-received), "\n\n")
	if !strings.HasPrefix(body, "Hi,\n\nThanks for signing up") {
		t.Errorf("body starts with %.40q", body)
	}
	if !strings.Contains(body, "\n\nhttps://example.com/verify\n\n") {
		t.Errorf("body doesn't contain the link: %q", body)
	}
}

func TestEventBodies(t *testing.T) {
	start := time.Date(2026, 5, 3, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name, subject, want string
		send                func() error
	}{
		{"run reminder", "Reminder: Sunday 10k starts in 12 hours", `Hi Zoë,

This is a reminder that you're signed up for "Sunday 10k", which starts at Sunday 3 May 2026 at 09:00 UTC.

View the event: https://example.com/run/1

See you on the run!`, func() error {
			return SendEventReminder("zoe@example.com", "Zoë", "run", "Sunday 10k", start, "https://example.com/run/1")
		}},
		{"ride reminder", "Reminder: Hill loop starts in 12 hours", `Hi Zoë,

This is a reminder that you're signed up for "Hill loop", which starts at Sunday 3 May 2026 at 09:00 UTC.

View the event: https://example.com/ride/2

See you on the ride!`, func() error {
			return SendEventReminder("zoe@example.com", "Zoë", "ride", "Hill loop", start, "https://example.com/ride/2")
		}},
		{"cancelled run", "Cancelled: Sunday 10k", `Hi Zoë,

The run "Sunday 10k" on Sunday 3 May 2026 at 09:00 UTC has been cancelled, because Wivvus has removed it from the site.

Please don't go to the start. The organiser and everyone who had joined are being sent this email.`, func() error {
			return SendEventCancelled("zoe@example.com", "Zoë", "run", "Sunday 10k", start)
		}},
		{"cancelled ride", "Cancelled: Hill loop", `Hi Zoë,

The ride "Hill loop" on Sunday 3 May 2026 at 09:00 UTC has been cancelled, because Wivvus has removed it from the site.

Please don't go to the start. The organiser and everyone who had joined are being sent this email.`, func() error {
			return SendEventCancelled("zoe@example.com", "Zoë", "ride", "Hill loop", start)
		}},
		{"run rating", "How was Sunday 10k?", `Hi Zoë,

We hope you enjoyed André's Sunday 10k run! How did it go?

Leave a rating and optional comment here:
https://example.com/run/1/review

Your feedback helps other runners find great events.`, func() error {
			return SendRatingReminder("zoe@example.com", "Zoë", "run", "Sunday 10k", "André", "https://example.com/run/1/review")
		}},
		{"ride rating", "How was Hill loop?", `Hi Zoë,

We hope you enjoyed the Hill loop ride! How did it go?

Leave a rating and optional comment here:
https://example.com/ride/2/review

Your feedback helps other riders find great events.`, func() error {
			return SendRatingReminder("zoe@example.com", "Zoë", "ride", "Hill loop", "", "https://example.com/ride/2/review")
		}},
		{"padel reminder", "Reminder: Friday game starts in 12 hours", `Hi Zoë,

This is a reminder that you're signed up for "Friday game", which starts at Sunday 3 May 2026 at 09:00 UTC.

View the event: https://example.com/padel/3

See you on court!`, func() error {
			return SendEventReminder("zoe@example.com", "Zoë", "padel", "Friday game", start, "https://example.com/padel/3")
		}},
		{"cancelled padel", "Cancelled: Friday game", `Hi Zoë,

The padel event "Friday game" on Sunday 3 May 2026 at 09:00 UTC has been cancelled, because Wivvus has removed it from the site.

Please don't go to the court. The organiser and everyone who had joined are being sent this email.`, func() error {
			return SendEventCancelled("zoe@example.com", "Zoë", "padel", "Friday game", start)
		}},
		{"padel rating", "How was Friday game?", `Hi Zoë,

We hope you enjoyed Ana's Friday game padel event! How did it go?

Leave a rating and optional comment here:
https://example.com/padel/3/review

Your feedback helps other players find great events.`, func() error {
			return SendRatingReminder("zoe@example.com", "Zoë", "padel", "Friday game", "Ana", "https://example.com/padel/3/review")
		}},
		{"unknown sport reminder", "Reminder: Friday game starts in 12 hours", `Hi Zoë,

This is a reminder that you're signed up for "Friday game", which starts at Sunday 3 May 2026 at 09:00 UTC.

View the event: https://example.com/tennis/4

See you there!`, func() error {
			return SendEventReminder("zoe@example.com", "Zoë", "tennis", "Friday game", start, "https://example.com/tennis/4")
		}},
		{"cancelled unknown sport", "Cancelled: Friday game", `Hi Zoë,

The event "Friday game" on Sunday 3 May 2026 at 09:00 UTC has been cancelled, because Wivvus has removed it from the site.

Please don't go to the meeting point. The organiser and everyone who had joined are being sent this email.`, func() error {
			return SendEventCancelled("zoe@example.com", "Zoë", "tennis", "Friday game", start)
		}},
		{"unknown sport rating", "How was Friday game?", `Hi Zoë,

We hope you enjoyed the Friday game event! How did it go?

Leave a rating and optional comment here:
https://example.com/tennis/4/review

Your feedback helps other people find great events.`, func() error {
			return SendRatingReminder("zoe@example.com", "Zoë", "tennis", "Friday game", "", "https://example.com/tennis/4/review")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			received := receiveOne(t)
			if err := tt.send(); err != nil {
				t.Fatal(err)
			}
			headers, body, _ := strings.Cut(string(<-received), "\n\n")
			if !strings.Contains(headers, "\nSubject: "+tt.subject+"\n") {
				t.Errorf("no subject %q in %q", tt.subject, headers)
			}
			if got := strings.TrimSpace(body); got != tt.want {
				t.Errorf("body = %q, want %q", got, tt.want)
			}
		})
	}
}
