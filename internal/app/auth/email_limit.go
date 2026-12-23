package auth

import (
	"log"
	"math"
	"net/http"
	"net/mail"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/net/idna"
)

const (
	maxEmailsPerAddress = 3
	maxEmailsPerClient  = 10
	emailLimitWindow    = time.Hour

	emailLimitSweepInterval = time.Minute
	maxEmailLength          = 254 // bytes, the longest address that SMTP can deliver to
)

// The hour here is emailLimitWindow.
const emailLimitMessage = "Too many emails requested. Check your inbox and spam folder, or try again in an hour."

// domainProfile converts the ways of writing a domain to one ASCII form. Unlike
// idna.Lookup, it accepts hyphens anywhere, since real domains have them in places that
// the standard reserves, and checks the length of each part.
var domainProfile = idna.New(
	idna.MapForLookup(),
	idna.BidiRule(),
	idna.CheckHyphens(false),
	idna.VerifyDNSLength(true),
)

// accountEmails counts sign-up and password reset requests together.
var accountEmails = newEmailLimiter(time.Now)

type emailLimitKey struct {
	kind  string // "address" or "client"
	value string
}

// emailLimiter counts the account emails requested in the last hour. The counts are
// kept in memory, so each instance of the API has its own and a restart clears them.
type emailLimiter struct {
	now func() time.Time

	warnNoClient sync.Once

	mu        sync.Mutex
	requests  map[emailLimitKey][]time.Time // oldest first
	lastSweep time.Time
}

func newEmailLimiter(now func() time.Time) *emailLimiter {
	return &emailLimiter{now: now, requests: map[emailLimitKey][]time.Time{}, lastSweep: now()}
}

// allow records a request and returns no kinds, or returns the kinds of limit that
// refuse it and how long they will do so. Refused requests aren't recorded. The
// client limit is skipped if client is empty.
func (l *emailLimiter) allow(address, client string) (refusedBy []string, retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.sweep(now)

	limits := map[emailLimitKey]int{{"address", address}: maxEmailsPerAddress}
	if client != "" {
		limits[emailLimitKey{"client", client}] = maxEmailsPerClient
	}
	for key, limit := range limits {
		times := l.requests[key]
		for len(times) > 0 && expired(times[0], now) {
			times = times[1:]
		}
		if len(times) >= limit {
			refusedBy = append(refusedBy, key.kind)
			retryAfter = max(retryAfter, times[0].Add(emailLimitWindow).Sub(now))
		}
		if len(times) > 0 {
			l.requests[key] = times
		}
	}
	if len(refusedBy) > 0 {
		return refusedBy, retryAfter
	}
	for key := range limits {
		l.requests[key] = append(l.requests[key], now)
	}
	return nil, 0
}

// sweep drops the keys that have no requests left in the window.
func (l *emailLimiter) sweep(now time.Time) {
	if now.Sub(l.lastSweep) < emailLimitSweepInterval {
		return
	}
	l.lastSweep = now
	for key, times := range l.requests {
		if expired(times[len(times)-1], now) {
			delete(l.requests, key)
		}
	}
}

func expired(t, now time.Time) bool {
	return now.Sub(t) >= emailLimitWindow
}

// emailRequestAllowed reports whether an account email may be requested for address,
// and responds to the request if not. It returns the trimmed address, which is the one
// to use. Call it before looking up the account, so that the response can't reveal
// whether there is one.
func emailRequestAllowed(c *gin.Context, address string) (string, bool) {
	address = strings.TrimSpace(address)
	if len(address) > maxEmailLength {
		c.JSON(http.StatusBadRequest, gin.H{"error": "email address is too long"})
		return "", false
	}
	key, ok := emailKey(address)
	if !ok || !isPlainAddress(address) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Please enter a valid email address"})
		return "", false
	}
	client := clientKey(c.GetHeader("do-connecting-ip"))
	if client == "" {
		accountEmails.warnNoClient.Do(func() {
			log.Print("account email limit: no valid do-connecting-ip header, so requests aren't limited per client")
		})
	}
	refusedBy, retryAfter := accountEmails.allow(key, client)
	if len(refusedBy) == 0 {
		return address, true
	}
	for _, kind := range refusedBy {
		log.Printf("account email limit reached: %s limit on %s", kind, c.FullPath())
	}
	c.Header("Retry-After", strconv.Itoa(int(math.Ceil(retryAfter.Seconds()))))
	c.JSON(http.StatusTooManyRequests, gin.H{"error": emailLimitMessage})
	return "", false
}

// isPlainAddress reports whether address is a single address in its simplest form. Mail
// servers accept other spellings of the same address, such as with quotes, a name or a
// route, and each would be counted separately.
func isPlainAddress(address string) bool {
	parsed, err := mail.ParseAddress(address)
	return err == nil && parsed.Address == address && !strings.Contains(address, "@[")
}

// emailKey returns the same key for variants of an address that usually share an
// inbox, or false if the domain isn't valid. It is only for counting: emails go to the
// address as it was given.
func emailKey(address string) (string, bool) {
	local, domain, _ := strings.Cut(strings.ToLower(address), "@")
	domain, err := domainProfile.ToASCII(domain)
	// Some characters turn into a final dot, which would be another spelling.
	if err != nil || strings.HasSuffix(domain, ".") {
		return "", false
	}
	if plus := strings.Index(local, "+"); plus > 0 {
		local = local[:plus]
	}
	// Gmail ignores dots, and has two domains for the same inboxes.
	if domain == "gmail.com" || domain == "googlemail.com" {
		local, domain = strings.ReplaceAll(local, ".", ""), "gmail.com"
	}
	return local + "@" + domain, true
}

// clientKey takes the client's address from App Platform's do-connecting-ip header.
// Other sources aren't safe to use: X-Forwarded-For can be set by the client, and the
// connection comes from a proxy that all clients share. It returns an empty key if
// there is no valid address. IPv6 clients usually have a whole /64, so it is one key.
func clientKey(header string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(header))
	if err != nil {
		return ""
	}
	addr = addr.Unmap().WithZone("")
	if addr.Is4() {
		return addr.String()
	}
	return netip.PrefixFrom(addr, 64).Masked().String()
}
