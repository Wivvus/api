// Package geocoder looks up the addresses of events' map pins in the background,
// using a Nominatim-compatible service.
package geocoder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wivvus/api/internal/models"
	"gorm.io/gorm"
)

const (
	interval        = time.Minute
	retryDelay      = time.Hour
	requestTimeout  = 10 * time.Second
	maxResponseSize = 64 << 10
	maxPartLength   = 200 // characters
	userAgent       = "Wivvus (+https://wivvus.com)"
)

// errRefused means that the service doesn't want more requests for now.
var errRefused = errors.New("refused by the service")

var countryCodePattern = regexp.MustCompile("^[A-Z]{2}$")

type geocoder struct {
	baseURL     string
	pausedUntil time.Time
}

// Start looks up at most one address a minute. It does nothing if GEOCODER_URL
// isn't set.
func Start() {
	g := fromEnv()
	if g == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			g.run()
		}
	}()
}

func fromEnv() *geocoder {
	baseURL := os.Getenv("GEOCODER_URL")
	if baseURL == "" {
		return nil
	}
	return &geocoder{baseURL: strings.TrimRight(baseURL, "/")}
}

// run looks up the address of one event's pin, if any event needs it.
func (g *geocoder) run() {
	if time.Now().Before(g.pausedUntil) {
		return
	}
	ar := models.PinAddressRepo{}
	event, err := ar.NextEvent()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return
	}
	if err != nil {
		log.Printf("failed to find an event that needs an address: %v", err)
		return
	}

	// Set the retry time before asking, so that no kind of failure can cause
	// the same pin to be asked for again straight away.
	retryAt := time.Now().Add(retryDelay)
	pin := event.Location
	if err := ar.Save(&models.PinAddress{Lat: pin.Lat, Long: pin.Long, RetryAt: &retryAt}); err != nil {
		log.Printf("failed to start the address lookup for event %d: %v", event.ID, err)
		return
	}

	address, err := g.lookUp(pin)
	if err != nil {
		log.Printf("failed to look up the address for event %d: %v", event.ID, err)
		if errors.Is(err, errRefused) {
			g.pausedUntil = retryAt
		}
		return
	}
	if err := ar.Save(address); err != nil {
		log.Printf("failed to save the address for event %d: %v", event.ID, err)
	}
}

// lookUp returns an address without any details if the service has none for the pin.
func (g *geocoder) lookUp(pin models.Location) (*models.PinAddress, error) {
	query := url.Values{
		"format":         {"jsonv2"},
		"lat":            {strconv.FormatFloat(pin.Lat, 'f', -1, 64)},
		"lon":            {strconv.FormatFloat(pin.Long, 'f', -1, 64)},
		"addressdetails": {"1"},
		"layer":          {"address"},
		"zoom":           {"17"}, // street level
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.baseURL+"/reverse?"+query.Encode(), nil)
	if err != nil {
		return nil, withoutURL(err)
	}
	req.Header.Set("User-Agent", userAgent)
	// Unlike an http.Client, a transport never follows redirects, which could send
	// the coordinates to another host, and doesn't quote invalid ones in its errors.
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden, http.StatusTooManyRequests:
		return nil, fmt.Errorf("%w: status %d", errRefused, res.StatusCode)
	default:
		return nil, fmt.Errorf("unexpected status %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponseSize))
	if err != nil {
		return nil, err
	}
	address, err := parseAddress(body)
	if err != nil {
		return nil, err
	}
	address.Lat, address.Long = pin.Lat, pin.Long
	return address, nil
}

// withoutURL keeps the request's URL, which has the coordinates, out of the logs.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

// parseAddress reads a reverse geocoding response. House numbers are ignored on
// purpose: pins are approximate, so a number could point at someone's home.
func parseAddress(body []byte) (*models.PinAddress, error) {
	var res struct {
		Error   any `json:"error"`
		Address *struct {
			Road         string `json:"road"`
			Pedestrian   string `json:"pedestrian"`
			Footway      string `json:"footway"`
			Path         string `json:"path"`
			Postcode     string `json:"postcode"`
			City         string `json:"city"`
			Town         string `json:"town"`
			Village      string `json:"village"`
			Municipality string `json:"municipality"`
			Hamlet       string `json:"hamlet"`
			State        string `json:"state"`
			Province     string `json:"province"`
			County       string `json:"county"`
			CountryCode  string `json:"country_code"`
		} `json:"address"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, fmt.Errorf("invalid response: %w", err)
	}
	// Nominatim reports a pin with no address as a text error, and failures as
	// an object with a code and a message.
	if _, notFound := res.Error.(string); notFound {
		return &models.PinAddress{}, nil
	}
	if res.Error != nil || res.Address == nil {
		return nil, errors.New("response has no address")
	}
	a := res.Address
	countryCode := strings.ToUpper(a.CountryCode)
	if !countryCodePattern.MatchString(countryCode) {
		countryCode = ""
	}
	address := &models.PinAddress{
		Street:      firstOf(a.Road, a.Pedestrian, a.Footway, a.Path),
		Postcode:    a.Postcode,
		City:        firstOf(a.City, a.Town, a.Village, a.Municipality, a.Hamlet),
		Region:      firstOf(a.State, a.Province, a.County),
		CountryCode: countryCode,
	}
	for _, part := range []string{address.Street, address.Postcode, address.City, address.Region} {
		if utf8.RuneCountInString(part) > maxPartLength {
			return nil, errors.New("response has an address part that is too long")
		}
	}
	return address, nil
}

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
