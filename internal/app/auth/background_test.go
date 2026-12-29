package auth

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/Wivvus/api/internal/dbtest"
	"github.com/Wivvus/api/internal/email"
	"github.com/Wivvus/api/internal/models"
	"gorm.io/gorm"
)

// useMailServer sends the emails of a test to a local server, which gives the
// replies to RCPT and to the message that reply returns. It closes the connection instead
// of giving an empty reply. Received messages are sent on the returned channel.
func useMailServer(t *testing.T, reply func(command string) string) <-chan string {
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
	t.Setenv("APP_URL", "https://example.com")

	messages := make(chan string, 10)
	handle := func(conn net.Conn) {
		defer conn.Close()
		c := textproto.NewConn(conn)
		c.PrintfLine("220 ready")
		for {
			line, err := c.ReadLine()
			if err != nil {
				return
			}
			answer := "250 ok"
			switch {
			case strings.HasPrefix(line, "RCPT"):
				answer = reply("RCPT")
			case line == "DATA":
				c.PrintfLine("354 go ahead")
				message, _ := c.ReadDotBytes()
				messages <- string(message)
				answer = reply("DATA")
			}
			if answer == "" {
				return
			}
			c.PrintfLine("%s", answer)
		}
	}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go handle(conn)
		}
	}()
	return messages
}

// recordSleeps makes retries immediate. Read the result once the work has finished.
func recordSleeps(t *testing.T) *[]time.Duration {
	t.Helper()
	slept := &[]time.Duration{}
	t.Cleanup(email.UseSleep(func(d time.Duration) { *slept = append(*slept, d) }))
	return slept
}

// accountDB returns a database in which every lookup finds the same user and writes succeed.
func accountDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := dbtest.Empty()
	err := errors.Join(
		db.Callback().Query().Replace("gorm:query", func(tx *gorm.DB) {
			*tx.Statement.Dest.(*models.User) = models.User{Model: gorm.Model{ID: 7}, Name: "Zoe", Email: "zoe@example.com"}
		}),
		db.Callback().Create().Replace("gorm:create", func(*gorm.DB) {}),
		db.Callback().Update().Replace("gorm:update", func(*gorm.DB) {}),
	)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestForgotPasswordGivesTheSameAnswer(t *testing.T) {
	for _, tt := range []struct {
		name       string
		db         *gorm.DB
		wantEmails int
		wantLog    string
	}{
		{"account", accountDB(t), 1, ""},
		{"no account", dbtest.Empty(), 0, ""},
		{"database error", dbtest.Unreachable(), 0, "failed to load the account for a password reset: "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, _, _, logs := useTestLimiter(t)
			defer models.UseDB(tt.db)()
			answered := make(chan struct{})
			messages := useMailServer(t, func(string) string {
				<-answered // so this test hangs if the answer waits for the email
				return "250 ok"
			})

			w := post(r, "/auth/forgot-password", "zoe@example.com", "192.0.2.1")
			close(answered)
			if want := `{"message":"If an account exists, a reset email has been sent"}`; w.Code != http.StatusOK || w.Body.String() != want {
				t.Errorf("got %d %s, want 200 %s", w.Code, w.Body, want)
			}

			email.WaitForBackground(context.Background())
			if len(messages) != tt.wantEmails {
				t.Fatalf("%d emails sent, want %d", len(messages), tt.wantEmails)
			}
			if tt.wantEmails > 0 {
				if message := <-messages; !strings.Contains(message, "https://example.com/set-password?token=") || !strings.Contains(message, "&reset=true") {
					t.Errorf("the email has no reset link: %s", message)
				}
			}
			if (logs.Len() > 0) != (tt.wantLog != "") || !strings.Contains(logs.String(), tt.wantLog) {
				t.Errorf("logged %q, want %q", logs, tt.wantLog)
			}
		})
	}
}

func TestRegisterSendsInTheBackground(t *testing.T) {
	r, _, _, _ := useTestLimiter(t)
	defer models.UseDB(accountDB(t))()
	answered := make(chan struct{})
	messages := useMailServer(t, func(string) string {
		<-answered
		return "250 ok"
	})
	w := post(r, "/auth/register", "zoe@example.com", "192.0.2.1")
	close(answered)
	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
	email.WaitForBackground(context.Background())
	if len(messages) != 1 {
		t.Errorf("%d emails sent, want 1", len(messages))
	}
}

func TestRegisterReportsDatabaseErrors(t *testing.T) {
	r, _, _, _ := useTestLimiter(t)
	defer models.UseDB(dbtest.Unreachable())()
	messages := useMailServer(t, func(string) string { return "250 ok" })
	if w := post(r, "/auth/register", "zoe@example.com", "192.0.2.1"); w.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", w.Code)
	}
	email.WaitForBackground(context.Background())
	if len(messages) != 0 {
		t.Error("an email was sent without a stored token")
	}
}

func TestFailedSendsAreLoggedWithoutPersonalDetails(t *testing.T) {
	for path, want := range map[string]string{
		"/auth/register":        "failed to send sign-up email: 550 <[recipient]> unknown user\n",
		"/auth/forgot-password": "failed to send reset email to user 7: 550 <[recipient]> unknown user\n",
	} {
		t.Run(path, func(t *testing.T) {
			r, _, _, logs := useTestLimiter(t)
			defer models.UseDB(accountDB(t))()
			useMailServer(t, func(string) string { return "550 <Zoe@example.com> unknown user" })
			slept := recordSleeps(t)
			if w := post(r, path, "zoe@example.com", "192.0.2.1"); w.Code != http.StatusOK {
				t.Errorf("status = %d, want 200", w.Code)
			}
			email.WaitForBackground(context.Background())
			if !strings.HasSuffix(logs.String(), want) || strings.Count(logs.String(), "\n") != 1 {
				t.Errorf("logged %q, want %q", logs, want)
			}
			if len(*slept) != 0 {
				t.Error("a permanent refusal was retried")
			}
		})
	}
}

// The server may have accepted the email, so sending it again could deliver it twice.
func TestUnconfirmedSendsAreNotRepeated(t *testing.T) {
	for path, want := range map[string]string{
		"/auth/register":        "failed to send sign-up email: the email may have been sent",
		"/auth/forgot-password": "failed to send reset email to user 7: the email may have been sent",
	} {
		t.Run(path, func(t *testing.T) {
			r, _, _, logs := useTestLimiter(t)
			defer models.UseDB(accountDB(t))()
			messages := useMailServer(t, func(command string) string {
				if command == "DATA" {
					return ""
				}
				return "250 ok"
			})
			recordSleeps(t)
			post(r, path, "zoe@example.com", "192.0.2.1")
			email.WaitForBackground(context.Background())
			if len(messages) != 1 {
				t.Errorf("sent %d times, want 1", len(messages))
			}
			if !strings.Contains(logs.String(), want) {
				t.Errorf("logged %q, want %q", logs, want)
			}
		})
	}
}
