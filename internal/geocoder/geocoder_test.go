package geocoder

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wivvus/api/internal/models"
)

func TestParseAddress(t *testing.T) {
	tests := []struct {
		name, body string
		want       models.PinAddress
	}{
		{"city, without the house number",
			`{"address":{"house_number":"401","road":"Carrer de Mallorca","city":"Barcelona","state":"Catalunya","postcode":"08013","country":"España","country_code":"es"}}`,
			models.PinAddress{Street: "Carrer de Mallorca", Postcode: "08013", City: "Barcelona", Region: "Catalunya", CountryCode: "ES"}},
		{"town and pedestrian street",
			`{"address":{"pedestrian":"High Street","town":"Keswick","county":"Cumbria","country_code":"gb"}}`,
			models.PinAddress{Street: "High Street", City: "Keswick", Region: "Cumbria", CountryCode: "GB"}},
		{"village and province",
			`{"address":{"village":"Rupit","province":"Barcelona","country_code":"es"}}`,
			models.PinAddress{City: "Rupit", Region: "Barcelona", CountryCode: "ES"}},
		{"municipality", `{"address":{"municipality":"Härryda"}}`, models.PinAddress{City: "Härryda"}},
		{"hamlet", `{"address":{"hamlet":"Watendlath"}}`, models.PinAddress{City: "Watendlath"}},
		{"municipality before hamlet", `{"address":{"municipality":"Härryda","hamlet":"Hällingsjö"}}`, models.PinAddress{City: "Härryda"}},
		{"longest part allowed", `{"address":{"city":"` + strings.Repeat("ñ", 200) + `"}}`, models.PinAddress{City: strings.Repeat("ñ", 200)}},
		{"state before county", `{"address":{"state":"England","county":"Kent"}}`, models.PinAddress{Region: "England"}},
		{"invalid country code", `{"address":{"city":"Barcelona","country_code":"esp"}}`, models.PinAddress{City: "Barcelona"}},
		{"no known parts", `{"address":{"sea":"North Sea"}}`, models.PinAddress{}},
		{"not found", `{"error":"Unable to geocode"}`, models.PinAddress{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseAddress([]byte(tt.body))
			if err != nil {
				t.Fatal(err)
			}
			if *got != tt.want {
				t.Errorf("got %+v, want %+v", *got, tt.want)
			}
		})
	}
}

// These must be retried rather than stored as "no address".
func TestParseAddressRejectsUnusableResponses(t *testing.T) {
	for _, body := range []string{
		"", "<html></html>", "[]", "{}", `{"address":null}`,
		`{"address":{"road":"Cut o`,
		`{"address":{"road":"` + strings.Repeat("a", 201) + `","city":"Barcelona"}}`,
		`{"address":{"postcode":"` + strings.Repeat("1", 201) + `"}}`,
		`{"address":{"city":"` + strings.Repeat("ñ", 201) + `"}}`,
		`{"address":{"state":"` + strings.Repeat("a", 201) + `"}}`,
		`{"error":{"code":500,"message":"Internal error"}}`,
	} {
		if got, err := parseAddress([]byte(body)); err == nil {
			t.Errorf("parseAddress(%q) = %+v, want an error", body, *got)
		}
	}
}

func TestLookUpRequest(t *testing.T) {
	var got *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.Write([]byte(`{"address":{"city":"Barcelona"}}`))
	}))
	defer server.Close()
	t.Setenv("GEOCODER_URL", server.URL+"/")

	address, err := fromEnv().lookUp(models.Location{Lat: 41.4036, Long: -0.00001})
	if err != nil {
		t.Fatal(err)
	}
	if want := (models.PinAddress{Lat: 41.4036, Long: -0.00001, City: "Barcelona"}); *address != want {
		t.Errorf("address = %+v, want %+v", *address, want)
	}
	if want := "/reverse?addressdetails=1&format=jsonv2&lat=41.4036&layer=address&lon=-0.00001&zoom=17"; got.URL.String() != want {
		t.Errorf("URL = %s, want %s", got.URL, want)
	}
	if ua := got.UserAgent(); ua != userAgent {
		t.Errorf("User-Agent = %q, want %q", ua, userAgent)
	}
}

func TestLookUpFailures(t *testing.T) {
	tests := []struct {
		status  int
		refused bool
	}{
		{http.StatusForbidden, true},
		{http.StatusTooManyRequests, true},
		{http.StatusNotFound, false},
		{http.StatusInternalServerError, false},
	}
	for _, tt := range tests {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tt.status)
			w.Write([]byte(`{"error":"Unable to geocode"}`))
		}))
		t.Setenv("GEOCODER_URL", server.URL)
		_, err := fromEnv().lookUp(models.Location{Lat: 1, Long: 2})
		server.Close()
		if err == nil || errors.Is(err, errRefused) != tt.refused {
			t.Errorf("status %d: error = %v, want refused = %v", tt.status, err, tt.refused)
		}
	}
}

func TestLookUpKeepsCoordinatesOutOfErrors(t *testing.T) {
	t.Setenv("GEOCODER_URL", "http://127.0.0.1:1")
	_, err := fromEnv().lookUp(models.Location{Lat: 41.4036, Long: 2.1744})
	if err == nil || strings.Contains(err.Error(), "41.4036") {
		t.Errorf("error = %v, want one without the coordinates", err)
	}
}

func TestLookUpDoesNotFollowRedirects(t *testing.T) {
	for _, location := range []string{"/elsewhere?lat=41.4036", "http://[bad?lat=41.4036"} {
		requests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusFound)
		}))
		t.Setenv("GEOCODER_URL", server.URL)
		_, err := fromEnv().lookUp(models.Location{Lat: 41.4036, Long: 2.1744})
		server.Close()
		if err == nil || err.Error() != "unexpected status 302" {
			t.Errorf("Location %q: error = %v, want unexpected status 302", location, err)
		}
		if requests != 1 {
			t.Errorf("Location %q: got %d requests, want 1", location, requests)
		}
	}
}

func TestNoLookupsWithoutAURL(t *testing.T) {
	t.Setenv("GEOCODER_URL", "")
	if g := fromEnv(); g != nil {
		t.Errorf("got %+v, want nil", g)
	}
}
