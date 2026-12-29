package auth

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wivvus/api/internal/dbtest"
	"github.com/Wivvus/api/internal/middleware"
	"github.com/Wivvus/api/internal/models"
	"github.com/Wivvus/api/internal/tokens"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"
)

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// useFakeGoogle answers all outgoing HTTP requests locally, and returns an ID token
// that is valid for the fake.
func useFakeGoogle(t *testing.T) string {
	t.Helper()
	return useGoogleTokens(t)(nil)
}

// useGoogleTokens is like useFakeGoogle, but returns a function that makes ID tokens
// with changes to the usual claims. A nil value leaves the claim out.
func useGoogleTokens(t *testing.T) func(changes jwt.MapClaims) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const issuer = "https://accounts.google.com"
	sign := func(changes jwt.MapClaims) string {
		t.Helper()
		claims := jwt.MapClaims{
			"iss": issuer, "aud": "test-client", "sub": "google-id", "exp": time.Now().Add(time.Hour).Unix(),
			"email": "zoe@example.com", "email_verified": true, "name": "Zoe",
		}
		for name, value := range changes {
			claims[name] = value
			if value == nil {
				delete(claims, name)
			}
		}
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = "test"
		idToken, err := token.SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return idToken
	}
	responses := map[string]any{
		issuer + "/.well-known/openid-configuration": gin.H{"issuer": issuer, "jwks_uri": issuer + "/keys"},
		issuer + "/keys": gin.H{"keys": []gin.H{{
			"kty": "RSA", "kid": "test", "alg": "RS256", "use": "sig", "e": "AQAB",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		}}},
		"https://oauth2.googleapis.com/token": gin.H{"id_token": sign(nil)},
	}
	previous := http.DefaultTransport
	http.DefaultTransport = roundTripper(func(req *http.Request) (*http.Response, error) {
		response, ok := responses[req.URL.String()]
		if !ok {
			return nil, fmt.Errorf("unexpected request to %s", req.URL)
		}
		body, err := json.Marshal(response)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(body)),
			Request:    req,
		}, err
	})
	t.Cleanup(func() { http.DefaultTransport = previous })
	if err := middleware.InitAuth("test-client"); err != nil {
		t.Fatal(err)
	}
	return sign
}

// A database error must not look like a problem with the token, password or account.
func TestSignInWithoutAccountOrDatabase(t *testing.T) {
	idToken := useFakeGoogle(t)
	tokens.Init("test-secret")
	localToken, err := tokens.Sign(7, "zoe@example.com", "Zoe")
	if err != nil {
		t.Fatal(err)
	}
	const loadFailed = `{"error":"failed to load account"}`
	tests := []struct {
		name, method, path, body string
		token, provider          string
		wantMissing              int // with a database that has no users
		wantMissingBody          string
		wantFailedBody           string
	}{
		{"local token", http.MethodGet, "/user/events", "", localToken, "local",
			http.StatusUnauthorized, `{"error":"User not found"}`, loadFailed},
		{"login", http.MethodPost, "/auth/login", `{"email":"zoe@example.com","password":"password"}`, "", "",
			http.StatusUnauthorized, `{"error":"invalid email or password"}`, loadFailed},
		{"set password", http.MethodPost, "/auth/set-password", `{"token":"abc","password":"password"}`, "", "",
			http.StatusBadRequest, `{"error":"invalid or expired token"}`, `{"error":"failed to save account"}`},
		// A first sign-in creates the account, so these have no response for a missing one.
		{"Google token", http.MethodGet, "/user/events", "", idToken, "", 0, "", loadFailed},
		{"Google sign-in", http.MethodPost, "/auth/google", `{"id_token":"` + idToken + `"}`, "", "", 0, "", loadFailed},
		{"Google code", http.MethodPost, "/auth/google/code", `{"code":"abc","redirect_uri":"https://example.com"}`, "", "", 0, "", loadFailed},
	}
	r, _, _, logs := useTestLimiter(t)
	for _, tt := range tests {
		check := func(t *testing.T, db *gorm.DB, status int, body string) {
			t.Helper()
			defer models.UseDB(db)()
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			if tt.token != "" {
				req.Header.Set("Authorization", "Bearer "+tt.token)
				req.Header.Set("X-Auth-Provider", tt.provider)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != status || w.Body.String() != body {
				t.Errorf("got %d %s, want %d %s", w.Code, w.Body, status, body)
			}
		}
		t.Run(tt.name, func(t *testing.T) {
			logs.Reset()
			if tt.wantMissing != 0 {
				check(t, dbtest.Empty(), tt.wantMissing, tt.wantMissingBody)
				if logs.Len() > 0 {
					t.Errorf("logged %q for a missing account", logs)
				}
			}
			check(t, dbtest.Unreachable(), http.StatusInternalServerError, tt.wantFailedBody)
			if !strings.Contains(logs.String(), dbtest.ErrUnreachable.Error()) {
				t.Errorf("the error wasn't logged: %q", logs)
			}
			if strings.Contains(logs.String(), "zoe@example.com") {
				t.Errorf("logged the address: %q", logs)
			}
		})
	}
}

func TestChangePasswordWithoutPasswordOrDatabase(t *testing.T) {
	useTestLimiter(t) // captures the logs
	for _, tt := range []struct {
		name, body string
		db         *gorm.DB
		status     int
	}{
		{"no password", `{"error":"no password set on this account"}`, dbtest.Empty(), http.StatusBadRequest},
		{"database error", `{"error":"failed to load account"}`, dbtest.Unreachable(), http.StatusInternalServerError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			defer models.UseDB(tt.db)()
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"current_password":"password","new_password":"password2"}`))
			c.Set("user", &models.User{Email: "zoe@example.com"})
			changePassword(c)
			if w.Code != tt.status || w.Body.String() != tt.body {
				t.Errorf("got %d %s, want %d %s", w.Code, w.Body, tt.status, tt.body)
			}
		})
	}
}

func TestUserEventsWithoutRunsOrDatabase(t *testing.T) {
	_, _, _, logs := useTestLimiter(t)
	for _, tt := range []struct {
		name, body string
		db         *gorm.DB
		status     int
		wantLog    string
	}{
		{"no runs", `[]`, dbtest.Empty(), http.StatusOK, ""},
		{"database error", `{"error":"failed to load events"}`, dbtest.Unreachable(), http.StatusInternalServerError,
			"failed to list the events of user 7: " + dbtest.ErrUnreachable.Error()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logs.Reset()
			defer models.UseDB(tt.db)()
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Set("user", &models.User{Model: gorm.Model{ID: 7}})
			getUserEvents(c)
			if w.Code != tt.status || w.Body.String() != tt.body {
				t.Errorf("got %d %s, want %d %s", w.Code, w.Body, tt.status, tt.body)
			}
			if (logs.Len() > 0) != (tt.wantLog != "") || !strings.Contains(logs.String(), tt.wantLog) {
				t.Errorf("logged %q, want %q", logs, tt.wantLog)
			}
		})
	}
}
