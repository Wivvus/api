package email

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"regexp"
	"time"
)

const (
	// sendTimeout limits a send from connecting to the end of the message.
	sendTimeout = 30 * time.Second
	// acceptTimeout limits the wait for the server to accept the message, which can be
	// slow. It is the minimum in RFC 5321, section 4.5.3.2.6: giving up sooner risks
	// sending an email again that was delivered.
	acceptTimeout = 10 * time.Minute
)

// ErrUnconfirmed means that the message was sent, but that the server didn't say whether
// it accepted it. Sending it again could deliver it twice. Usually the server has the whole
// message, but not always: the connection may have dropped before all of it arrived, or
// before the final dot could be written. The error is also the same if a refusal of several
// lines was cut off.
var ErrUnconfirmed = errors.New("the email may have been sent, as the mail server didn't confirm it")

// sendMail replaces smtp.SendMail, which has no timeout, for one recipient. It differs in
// two other ways: it ignores errors after the server has accepted the message, and it
// fails if there are credentials but the server doesn't offer AUTH, where smtp.SendMail
// can send without them. The error is ErrUnconfirmed if the outcome isn't known.
func sendMail(addr string, auth smtp.Auth, from, to string, msg []byte) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(sendTimeout)
	conn, err := (&net.Dialer{Deadline: deadline}).Dial("tcp", addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	return deliver(conn, deadline, host, auth, from, to, msg)
}

// deliver sends the message over conn. The deadline is for the end of the message.
func deliver(conn net.Conn, deadline time.Time, host string, auth smtp.Auth, from, to string, msg []byte) error {
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	if err := c.Hello("localhost"); err != nil {
		return err
	}
	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return err
		}
	}
	if auth != nil {
		if ok, _ := c.Extension("AUTH"); !ok {
			return errors.New("smtp: server doesn't support AUTH")
		}
		if err := c.Auth(auth); err != nil {
			return err
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	// Close would ignore an error from sending the rest of the message.
	if err := c.Text.W.Flush(); err != nil {
		return err
	}

	// The server may accept the message from here on, whether or not its reply arrives.
	if err := conn.SetDeadline(time.Now().Add(acceptTimeout)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		var reply *textproto.Error
		if errors.As(err, &reply) && reply.Code >= 400 {
			return err
		}
		return fmt.Errorf("%w: %w", ErrUnconfirmed, err)
	}
	conn.SetDeadline(time.Now().Add(sendTimeout))
	c.Quit()
	return nil
}

// IsPermanent reports whether the mail server refused an email in a way that sending it
// again won't change.
func IsPermanent(err error) bool {
	var reply *textproto.Error
	return errors.As(err, &reply) && reply.Code >= 500
}

// FailureReason returns the error text without the recipient's address, which mail servers often quote.
func FailureReason(err error, address string) string {
	if address == "" {
		return err.Error()
	}
	// Servers don't always keep the address's original case.
	return regexp.MustCompile("(?i)"+regexp.QuoteMeta(address)).ReplaceAllLiteralString(err.Error(), "[recipient]")
}
