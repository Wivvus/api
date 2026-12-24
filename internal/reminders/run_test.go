package reminders

import (
	"errors"
	"io"
	"log"
	"net"
	"net/textproto"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wivvus/api/internal/dbtest"
	"github.com/Wivvus/api/internal/models"
	"gorm.io/gorm"
)

// useRunDB uses a database with one run that is due both a reminder and a rating email
// for one runner, until each is marked as sent.
func useRunDB(t *testing.T) {
	t.Helper()
	db := dbtest.Empty()
	reminded, askedToRate := false, false
	err := errors.Join(
		db.Callback().Query().Replace("gorm:query", func(tx *gorm.DB) {
			switch dest := tx.Statement.Dest.(type) {
			case *models.Events:
				*dest = models.Events{{Model: gorm.Model{ID: 3}, Sport: models.SportRun, Name: "Park run", StartTime: time.Now()}}
			case *[]*models.User:
				marked := reminded
				if strings.Contains(tx.Statement.Joins[0].Name, "rating_reminder_sent") {
					marked = askedToRate
				}
				if !marked {
					*dest = []*models.User{{Model: gorm.Model{ID: 7}, Name: "Zoe", Email: "zoe@example.com"}}
				}
			}
		}),
		db.Callback().Update().Replace("gorm:update", func(tx *gorm.DB) {
			columns := tx.Statement.Dest.(map[string]any)
			reminded = reminded || columns["reminder_sent"] == true
			askedToRate = askedToRate || columns["rating_reminder_sent"] == true
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(models.UseDB(db))
}

// useMailServer sends emails to a local server, which gives the replies to RCPT and to
// the message, or closes the connection if the reply is empty. It returns a count of the
// connections, one for each attempt to send an email.
func useMailServer(t *testing.T, rcptReply, messageReply string) *atomic.Int32 {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	host, port, _ := net.SplitHostPort(l.Addr().String())
	for name, value := range map[string]string{
		"SMTP_HOST": host, "SMTP_PORT": port, "SMTP_USER": "", "SMTP_PASSWORD": "", "SMTP_FROM": "runs@example.com",
	} {
		t.Setenv(name, value)
	}

	attempts := &atomic.Int32{}
	handle := func(conn net.Conn) {
		defer conn.Close()
		c := textproto.NewConn(conn)
		c.PrintfLine("220 ready")
		for {
			line, err := c.ReadLine()
			if err != nil {
				return
			}
			reply := "250 ok"
			switch {
			case strings.HasPrefix(line, "RCPT"):
				reply = rcptReply
			case line == "DATA":
				c.PrintfLine("354 go ahead")
				c.ReadDotBytes()
				reply = messageReply
			}
			if reply == "" {
				return
			}
			c.PrintfLine("%s", reply)
		}
	}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			attempts.Add(1)
			go handle(conn)
		}
	}()
	return attempts
}

func TestOnlyUnsentEmailsAreRetried(t *testing.T) {
	previousOutput := log.Writer()
	log.SetOutput(io.Discard)
	defer log.SetOutput(previousOutput)
	for _, tt := range []struct {
		name, rcptReply, messageReply string
		want                          int32 // attempts in two runs, for the reminder and the rating email together
	}{
		{"accepted", "250 ok", "250 ok", 2},
		{"dropped after the message", "250 ok", "", 2},
		{"dropped before the message", "", "", 4},
		{"message refused", "250 ok", "451 try again later", 4},
		{"recipient refused", "550 unknown user", "", 4},
	} {
		t.Run(tt.name, func(t *testing.T) {
			useRunDB(t)
			attempts := useMailServer(t, tt.rcptReply, tt.messageReply)
			run()
			if got := attempts.Load(); got != 2 {
				t.Fatalf("%d attempts in the first run, want 2", got)
			}
			run()
			if got := attempts.Load(); got != tt.want {
				t.Errorf("%d attempts in two runs, want %d", got, tt.want)
			}
		})
	}
}
