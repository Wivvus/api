package auth

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// testClock only moves when a test changes it.
type testClock struct{ time time.Time }

func (c *testClock) now() time.Time          { return c.time }
func (c *testClock) advance(d time.Duration) { c.time = c.time.Add(d) }

func newTestLimiter() (*emailLimiter, *testClock) {
	clock := &testClock{time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)}
	return newEmailLimiter(clock.now), clock
}

func checkAllow(t *testing.T, l *emailLimiter, address, client string, wantRetry time.Duration, wantRefusedBy ...string) {
	t.Helper()
	refusedBy, retryAfter := l.allow(address, client)
	slices.Sort(refusedBy)
	if !slices.Equal(refusedBy, wantRefusedBy) || retryAfter != wantRetry {
		t.Fatalf("allow(%q, %q) = %v, %v, want %v, %v", address, client, refusedBy, retryAfter, wantRefusedBy, wantRetry)
	}
}

func TestAddressLimit(t *testing.T) {
	l, clock := newTestLimiter()
	for i := range maxEmailsPerAddress {
		checkAllow(t, l, "zoe@example.com", fmt.Sprintf("client %d", i), 0)
		clock.advance(10 * time.Minute)
	}
	checkAllow(t, l, "zoe@example.com", "another client", 30*time.Minute, "address")
	checkAllow(t, l, "ana@example.com", "another client", 0)

	// Each request expires an hour after it was made.
	clock.advance(30*time.Minute - 1)
	checkAllow(t, l, "zoe@example.com", "another client", 1, "address")
	clock.advance(1)
	checkAllow(t, l, "zoe@example.com", "another client", 0)
	checkAllow(t, l, "zoe@example.com", "another client", 10*time.Minute, "address")
}

func TestClientLimit(t *testing.T) {
	l, clock := newTestLimiter()
	for i := range maxEmailsPerClient {
		checkAllow(t, l, fmt.Sprintf("runner%d@example.com", i), "192.0.2.1", 0)
	}
	checkAllow(t, l, "zoe@example.com", "192.0.2.1", time.Hour, "client")
	checkAllow(t, l, "zoe@example.com", "192.0.2.2", 0)
	clock.advance(time.Hour)
	checkAllow(t, l, "zoe@example.com", "192.0.2.1", 0)
}

func TestNoClientLimitWithoutClient(t *testing.T) {
	l, _ := newTestLimiter()
	for i := range 2 * maxEmailsPerClient {
		checkAllow(t, l, fmt.Sprintf("runner%d@example.com", i), "", 0)
	}
	for range maxEmailsPerAddress {
		checkAllow(t, l, "zoe@example.com", "", 0)
	}
	checkAllow(t, l, "zoe@example.com", "", time.Hour, "address")
}

func TestRefusedRequestsDoNotCount(t *testing.T) {
	l, clock := newTestLimiter()
	for range maxEmailsPerAddress {
		checkAllow(t, l, "zoe@example.com", "192.0.2.1", 0)
	}
	clock.advance(time.Minute)
	// Refused by the address limit, so the client keeps the rest of its allowance.
	for range 2 * maxEmailsPerClient {
		checkAllow(t, l, "zoe@example.com", "192.0.2.1", 59*time.Minute, "address")
	}
	for i := range maxEmailsPerClient - maxEmailsPerAddress {
		checkAllow(t, l, fmt.Sprintf("runner%d@example.com", i), "192.0.2.1", 0)
	}
	// Refused by the client limit, so the address keeps its allowance.
	for range 2 * maxEmailsPerAddress {
		checkAllow(t, l, "ana@example.com", "192.0.2.1", 59*time.Minute, "client")
	}
	for range maxEmailsPerAddress {
		checkAllow(t, l, "ana@example.com", "192.0.2.2", 0)
	}
	// The longer of the two waits.
	checkAllow(t, l, "ana@example.com", "192.0.2.1", time.Hour, "address", "client")
}

func TestExpiredRequestsAreDropped(t *testing.T) {
	l, clock := newTestLimiter()
	for i := range 100 {
		checkAllow(t, l, fmt.Sprintf("runner%d@example.com", i), fmt.Sprintf("client %d", i), 0)
	}
	clock.advance(30 * time.Minute)
	checkAllow(t, l, "zoe@example.com", "", 0)
	if got := len(l.requests); got != 201 {
		t.Errorf("%d keys before expiry, want 201", got)
	}
	clock.advance(30 * time.Minute)
	checkAllow(t, l, "ana@example.com", "", 0)
	if got := len(l.requests); got != 2 {
		t.Errorf("%d keys after expiry, want 2", got)
	}
}

func TestConcurrentRequests(t *testing.T) {
	tests := []struct {
		name    string
		address func(i int) string
		want    int
	}{
		{"one address", func(int) string { return "zoe@example.com" }, maxEmailsPerAddress},
		{"one client", func(i int) string { return fmt.Sprintf("runner%d@example.com", i) }, maxEmailsPerClient},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l, _ := newTestLimiter()
			const requests = 100
			allowed := make(chan bool, requests)
			var wg sync.WaitGroup
			for i := range requests {
				wg.Go(func() {
					refusedBy, _ := l.allow(tt.address(i), "192.0.2.1")
					allowed <- len(refusedBy) == 0
				})
			}
			wg.Wait()
			close(allowed)
			got := 0
			for ok := range allowed {
				if ok {
					got++
				}
			}
			if got != tt.want {
				t.Errorf("%d requests allowed, want %d", got, tt.want)
			}
		})
	}
}

func TestEmailKey(t *testing.T) {
	tests := map[string]string{
		"zoe@example.com":           "zoe@example.com",
		"Zoe@Example.COM":           "zoe@example.com",
		"zoe+runs@example.com":      "zoe@example.com",
		"zoe+runs+more@example.com": "zoe@example.com",
		"+zoe@example.com":          "+zoe@example.com",
		"z.oe@example.com":          "z.oe@example.com",
		"zoe@gmail.com":             "zoe@gmail.com",
		"Z.o.e+runs@GoogleMail.com": "zoe@gmail.com",
		"z.oe@mail.gmail.com":       "z.oe@mail.gmail.com",
		"zoe@ｅxample.com":           "zoe@example.com",
		"zoe@example。com":           "zoe@example.com",
		"zoe@exam\u00adple.com":     "zoe@example.com",
		"z.oe@ｇmail.com":            "zoe@gmail.com",
		"zoe@bücher.de":             "zoe@xn--bcher-kva.de",
		"zoe@BÜCHER.de":             "zoe@xn--bcher-kva.de",
		"zoe@xn--bcher-kva.de":      "zoe@xn--bcher-kva.de",
		"zoe@XN--Bcher-KVA.de":      "zoe@xn--bcher-kva.de",
		"zoe@r3---runs.example.com": "zoe@r3---runs.example.com",
	}
	for address, want := range tests {
		if got, ok := emailKey(address); !ok || got != want {
			t.Errorf("emailKey(%q) = %q, %v, want %q, true", address, got, ok, want)
		}
	}
}

func TestClientKey(t *testing.T) {
	tests := map[string]string{
		"192.0.2.1":               "192.0.2.1",
		" 192.0.2.1 ":             "192.0.2.1",
		"::ffff:192.0.2.1":        "192.0.2.1",
		"2001:db8:1:2::1":         "2001:db8:1:2::/64",
		"2001:DB8:1:2:ffff:0:0:9": "2001:db8:1:2::/64",
		"2001:db8:1:3::1":         "2001:db8:1:3::/64",
		"fe80::1%eth0":            "fe80::/64",
		"":                        "",
		"unknown":                 "",
		"192.0.2.1, 198.51.100.1": "",
		"192.0.2.1:443":           "",
	}
	for header, want := range tests {
		if got := clientKey(header); got != want {
			t.Errorf("clientKey(%q) = %q, want %q", header, got, want)
		}
	}
}

// useTestLimiter replaces the limiter that the handlers use, and returns a router and the log output.
func useTestLimiter(t *testing.T) (*gin.Engine, *emailLimiter, *testClock, *bytes.Buffer) {
	t.Helper()
	l, clock := newTestLimiter()
	previous := accountEmails
	accountEmails = l
	logs := &bytes.Buffer{}
	previousOutput := log.Writer()
	log.SetOutput(logs)
	t.Cleanup(func() {
		accountEmails = previous
		log.SetOutput(previousOutput)
	})
	gin.SetMode(gin.TestMode)
	r := gin.New()
	ConfigureRouter(r)
	return r, l, clock, logs
}

func post(r *gin.Engine, path, address, connectingIP string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"email": address, "name": "Zoe"})
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("X-Forwarded-For", "198.51.100.1")
	if connectingIP != "" {
		req.Header.Set("do-connecting-ip", connectingIP)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// Requests over a limit must be refused before anything is looked up, stored or sent, so
// these need no database or mail server.
func TestHandlersRefuseRequestsOverALimit(t *testing.T) {
	for _, path := range []string{"/auth/register", "/auth/forgot-password"} {
		for _, kind := range []string{"address", "client"} {
			t.Run(path+" "+kind, func(t *testing.T) {
				r, l, clock, logs := useTestLimiter(t)
				if kind == "address" {
					for range maxEmailsPerAddress {
						checkAllow(t, l, "zoe@example.com", "", 0)
					}
				} else {
					for i := range maxEmailsPerClient {
						checkAllow(t, l, fmt.Sprintf("runner%d@example.com", i), "2001:db8:1:2::/64", 0)
					}
				}
				clock.advance(500 * time.Millisecond)

				w := post(r, path, "Zoe+runs@example.com", "2001:db8:1:2::1")
				if w.Code != http.StatusTooManyRequests {
					t.Errorf("status = %d, want %d", w.Code, http.StatusTooManyRequests)
				}
				if got := w.Header().Get("Retry-After"); got != "3600" {
					t.Errorf("Retry-After = %q, want 3600", got)
				}
				if want := `{"error":"` + emailLimitMessage + `"}`; w.Body.String() != want {
					t.Errorf("body = %s, want %s", w.Body, want)
				}
				_, logged, _ := strings.Cut(logs.String(), "account")
				if want := " email limit reached: " + kind + " limit on " + path + "\n"; logged != want {
					t.Errorf("logged %q, want %q", logged, want)
				}
			})
		}
	}
}

func TestMissingClientIsLoggedOnce(t *testing.T) {
	r, l, _, logs := useTestLimiter(t)
	// The address is over its limit, so that the requests need no database.
	for range maxEmailsPerAddress {
		checkAllow(t, l, "zoe@example.com", "", 0)
	}
	const warning = "no valid do-connecting-ip header"
	post(r, "/auth/register", "zoe@example.com", "192.0.2.1")
	if strings.Contains(logs.String(), warning) {
		t.Errorf("logged a warning for a valid header: %s", logs)
	}
	post(r, "/auth/register", "zoe@example.com", "not-an-ip")
	post(r, "/auth/forgot-password", "zoe@example.com", "")
	if got := strings.Count(logs.String(), warning); got != 1 {
		t.Errorf("logged the warning %d times, want 1: %s", got, logs)
	}
	if strings.Contains(logs.String(), "not-an-ip") {
		t.Errorf("logged the header's value: %s", logs)
	}
}

func TestHandlersRefuseUnusualAddresses(t *testing.T) {
	addresses := []string{
		"@r0.example:zoe@example.com",
		"zoe@example.com> ORCPT=rfc822;0",
		`"zoe"@example.com`,
		`"z\oe"@example.com`,
		"zoe@example.com.",
		"Zoe <zoe@example.com>",
		"<zoe@example.com>",
		"zoe@example.com,ana@example.com",
		"zoe(runs)@example.com",
		"zoe @example.com",
		"zoe@example.com\r\nana@example.com",
		"zoe@[192.0.2.1]",
		"zoe@[IPv6:2001:db8::1]",
		"zoe@xn--a.com",
		"zoe@exa_mple.com",
		"zoe@example.com。",
		"zoe@\u00ad.example.com",
		"zoe@" + strings.Repeat("a", 64) + ".com",
		"zoe",
		"@example.com",
		" ",
	}
	for _, path := range []string{"/auth/register", "/auth/forgot-password"} {
		r, l, _, _ := useTestLimiter(t)
		for _, address := range addresses {
			w := post(r, path, address, "192.0.2.1")
			if w.Code != http.StatusBadRequest {
				t.Errorf("%s %q: status = %d, want %d", path, address, w.Code, http.StatusBadRequest)
			}
			if want := `{"error":"Please enter a valid email address"}`; w.Body.String() != want {
				t.Errorf("%s %q: body = %s, want %s", path, address, w.Body, want)
			}
		}
		if len(l.requests) != 0 {
			t.Errorf("%s: a rejected address was counted", path)
		}
	}
}

func TestEmailRequestAllowedAcceptsPlainAddresses(t *testing.T) {
	useTestLimiter(t)
	tests := map[string]string{
		"zoe@example.com":         "zoe@example.com",
		"Zoe+runs@example.com":    "Zoe+runs@example.com",
		"o'brien@example.com":     "o'brien@example.com",
		"zoe@bücher.de":           "zoe@bücher.de",
		"  Z.oe@googlemail.com\n": "Z.oe@googlemail.com",
	}
	for address, want := range tests {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
		got, ok := emailRequestAllowed(c, address)
		if !ok || got != want {
			t.Errorf("emailRequestAllowed(%q) = %q, %v, want %q, true: %s", address, got, ok, want, w.Body)
		}
	}
}

func TestHandlersRefuseLongAddresses(t *testing.T) {
	for _, path := range []string{"/auth/register", "/auth/forgot-password"} {
		r, l, _, _ := useTestLimiter(t)
		w := post(r, path, strings.Repeat("a", maxEmailLength-len("@example.com")+1)+"@example.com", "192.0.2.1")
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want %d", path, w.Code, http.StatusBadRequest)
		}
		if want := `{"error":"email address is too long"}`; w.Body.String() != want {
			t.Errorf("%s: body = %s, want %s", path, w.Body, want)
		}
		if len(l.requests) != 0 {
			t.Errorf("%s: the request was counted", path)
		}
	}
}
