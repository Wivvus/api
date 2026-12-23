package email

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"os"
	"testing"
	"testing/synctest"
	"time"
)

// deliverTo sends an email to a server that handles its end of the connection with
// handle, and returns the error and how long it took. Call it in a synctest bubble, where
// waiting takes no real time.
func deliverTo(handle func(*textproto.Conn)) (time.Duration, error) {
	client, server := net.Pipe()
	defer client.Close()
	go func() {
		defer server.Close()
		handle(textproto.NewConn(server))
	}()
	start := time.Now()
	err := deliver(client, start.Add(sendTimeout), "mail.example.com", nil, "runs@example.com", "zoe@example.com", []byte("Hi"))
	return time.Since(start), err
}

// receiveUntilData accepts everything up to and including DATA, but doesn't read the message.
func receiveUntilData(c *textproto.Conn) {
	c.PrintfLine("220 ready")
	for {
		line, err := c.ReadLine()
		if err != nil {
			return
		}
		if line == "DATA" {
			c.PrintfLine("354 go ahead")
			return
		}
		c.PrintfLine("250 ok")
	}
}

// receive accepts everything up to and including the message, but doesn't reply to it.
func receive(c *textproto.Conn) {
	receiveUntilData(c)
	c.ReadDotBytes()
}

func ignore(c *textproto.Conn) { io.Copy(io.Discard, c.R) }

func TestDeliver(t *testing.T) {
	for _, tt := range []struct {
		name        string
		handle      func(*textproto.Conn)
		wantTime    time.Duration
		wantErr     error  // checked with errors.Is
		wantText    string // for errors that are replies
		unconfirmed bool
	}{
		{name: "no reply at all", handle: ignore, wantTime: sendTimeout, wantErr: os.ErrDeadlineExceeded},
		{name: "dropped before the message", handle: func(c *textproto.Conn) {
			c.PrintfLine("220 ready")
			c.ReadLine()
		}, wantErr: io.ErrClosedPipe},
		{name: "dropped before the message body", handle: receiveUntilData, wantErr: io.ErrClosedPipe},
		{name: "late acceptance", handle: func(c *textproto.Conn) {
			receive(c)
			time.Sleep(acceptTimeout - time.Second)
			c.PrintfLine("250 ok")
			c.ReadLine()
			c.PrintfLine("221 bye")
		}, wantTime: acceptTimeout - time.Second},
		{name: "no reply to the message", handle: func(c *textproto.Conn) {
			receive(c)
			ignore(c)
		}, wantTime: acceptTimeout, wantErr: os.ErrDeadlineExceeded, unconfirmed: true},
		{name: "dropped after the message", handle: receive, wantErr: io.EOF, unconfirmed: true},
		{name: "message refused for now", handle: func(c *textproto.Conn) {
			receive(c)
			c.PrintfLine("451 try again later")
		}, wantText: "451 try again later"},
		{name: "message refused", handle: func(c *textproto.Conn) {
			receive(c)
			c.PrintfLine("554 refused")
		}, wantText: "554 refused"},
		// Reporting an accepted email as failed would get it sent twice.
		{name: "dropped after acceptance", handle: func(c *textproto.Conn) {
			receive(c)
			c.PrintfLine("250 ok")
		}},
		{name: "no reply to QUIT", handle: func(c *textproto.Conn) {
			receive(c)
			c.PrintfLine("250 ok")
			ignore(c)
		}, wantTime: sendTimeout},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				took, err := deliverTo(tt.handle)
				switch {
				case tt.wantText != "":
					if err == nil || err.Error() != tt.wantText {
						t.Errorf("error = %v, want %s", err, tt.wantText)
					}
				case !errors.Is(err, tt.wantErr):
					t.Errorf("error = %v, want %v", err, tt.wantErr)
				}
				if got := errors.Is(err, ErrUnconfirmed); got != tt.unconfirmed {
					t.Errorf("unconfirmed = %v, want %v: %v", got, tt.unconfirmed, err)
				}
				if took != tt.wantTime {
					t.Errorf("took %v, want %v", took, tt.wantTime)
				}
			})
		})
	}
}

func TestIsPermanent(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want bool
	}{
		{&textproto.Error{Code: 550, Msg: "unknown user"}, true},
		{fmt.Errorf("sending: %w", &textproto.Error{Code: 535, Msg: "bad credentials"}), true},
		{&textproto.Error{Code: 451, Msg: "try again later"}, false},
		{errors.New("connection refused"), false},
	} {
		if got := IsPermanent(tt.err); got != tt.want {
			t.Errorf("IsPermanent(%v) = %v, want %v", tt.err, got, tt.want)
		}
	}
}
