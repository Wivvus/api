package auth

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wivvus/api/internal/models"
	"github.com/Wivvus/api/internal/tokens"
)

const (
	testCode   = "4/test-code"
	testSecret = "test-client-secret"
)

func signInWithCode(t *testing.T) (response *httptest.ResponseRecorder, logged string) {
	t.Helper()
	t.Setenv("GOOGLE_OAUTH_CLIENT_SECRET", testSecret)
	r, _, _, logs := useTestLimiter(t)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/google/code",
		strings.NewReader(`{"code":"`+testCode+`","redirect_uri":"https://example.com"}`)))
	return w, logs.String()
}

// useTransport answers all outgoing HTTP requests with f.
func useTransport(t *testing.T, f roundTripper) {
	previous := http.DefaultTransport
	http.DefaultTransport = f
	t.Cleanup(func() { http.DefaultTransport = previous })
}

func TestGoogleCodeSignIn(t *testing.T) {
	useFakeGoogle(t)
	tokens.Init("test-secret")
	defer models.UseDB(accountDB(t))()
	w, logged := signInWithCode(t)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"token":`) || logged != "" {
		t.Errorf("got %d %s and logged %q, want 200, a token and no log", w.Code, w.Body, logged)
	}
}

func TestFailedGoogleCodeExchange(t *testing.T) {
	const quoted = `"error_description":"` + testCode + ` ` + testSecret + `"`
	for _, tt := range []struct {
		name       string
		googleCode int // 0 if Google can't be reached
		googleBody string
		status     int
		wantLog    string
	}{
		{"code refused", 400, `{"error":"invalid_grant",` + quoted + `}`, 401,
			`google refused the code: google token exchange failed: status 400, error invalid_grant`},
		{"client refused", 401, `{"error":"invalid_client",` + quoted + `}`, 503, "status 401, error invalid_client"},
		{"too many requests", 429, `{"error":{"code":429,` + quoted + `}}`, 503, "status 429, error unrecognised"},
		{"server error", 500, `<p>` + testCode + ` ` + testSecret + `</p>`, 503, "status 500, error unrecognised"},
		{"request quoted as the error", 400, `{"error":"` + testCode + ` ` + testSecret + `"}`, 401, "status 400, error unrecognised"},
		{"no ID token", 200, `{"access_token":"` + testSecret + `"}`, 503, "no id_token in response"},
		{"unreachable", 0, "", 503, `"dial: connection refused"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			useTransport(t, func(req *http.Request) (*http.Response, error) {
				if tt.googleCode == 0 {
					return nil, &net.OpError{Op: "dial", Err: errors.New("connection refused")}
				}
				return &http.Response{StatusCode: tt.googleCode, Body: io.NopCloser(strings.NewReader(tt.googleBody)), Request: req}, nil
			})
			w, logged := signInWithCode(t)
			checkFailedExchange(t, w, logged, tt.status, tt.wantLog)
		})
	}
}

func TestGoogleCodeExchangeTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		useTransport(t, func(req *http.Request) (*http.Response, error) {
			select {
			case <-req.Context().Done():
				return nil, req.Context().Err()
			case <-time.After(time.Hour):
				return nil, errors.New("no timeout")
			}
		})
		start := time.Now()
		w, logged := signInWithCode(t)
		if took := time.Since(start); took != googleTimeout {
			t.Errorf("took %v, want %v", took, googleTimeout)
		}
		checkFailedExchange(t, w, logged, http.StatusServiceUnavailable, "the request to google timed out")
	})
}

// Errors from net/http can quote the response, so these use its real transport.
func TestAbnormalGoogleResponses(t *testing.T) {
	const quoted = testCode + "&" + testSecret
	const malformed = "the request to google failed, or its response was malformed"
	for _, tt := range []struct{ name, response, wantLog string }{
		{"redirect", "HTTP/1.1 302 Found\r\nLocation: https://example.com/?" + quoted + "\r\n\r\n", "status 302, error unrecognised"},
		{"redirect that repeats the request", "HTTP/1.1 307 Temporary Redirect\r\nLocation: https://example.com/?" + quoted + "\r\n\r\n", "status 307, error unrecognised"},
		{"invalid redirect", "HTTP/1.1 302 Found\r\nLocation: https://example.com:port/" + quoted + "\r\n\r\n", malformed},
		{"status line", quoted + "\r\n\r\n", malformed},
		{"status code", "HTTP/1.1 " + quoted + "\r\n\r\n", malformed},
		{"header", "HTTP/1.1 200 OK\r\n" + quoted + "\r\n\r\n", malformed},
		{"length", "HTTP/1.1 200 OK\r\nContent-Length: " + quoted + "\r\n\r\n", malformed},
		{"encoding", "HTTP/1.1 200 OK\r\nTransfer-Encoding: " + quoted + "\r\n\r\n", malformed},
		{"chunk", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n" + quoted + "\r\n", malformed},
		{"incomplete body", "HTTP/1.1 200 OK\r\nContent-Length: 1000\r\n\r\n" + quoted, malformed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			useTransport(t, func(req *http.Request) (*http.Response, error) {
				requests++
				return (&http.Transport{
					DisableKeepAlives: true,
					DialTLS: func(string, string) (net.Conn, error) {
						client, server := net.Pipe()
						go func() {
							defer server.Close()
							if req, err := http.ReadRequest(bufio.NewReader(server)); err == nil {
								io.Copy(io.Discard, req.Body)
								io.WriteString(server, tt.response)
							}
						}()
						return client, nil
					},
				}).RoundTrip(req)
			})
			w, logged := signInWithCode(t)
			checkFailedExchange(t, w, logged, http.StatusServiceUnavailable, tt.wantLog)
			if requests != 1 {
				t.Errorf("%d requests sent, want 1", requests)
			}
		})
	}
}

type endlessBody struct{ read int }

func (b *endlessBody) Read(p []byte) (int, error) {
	b.read += len(p)
	if b.read > 10*maxGoogleResponse {
		return 0, errors.New("no limit")
	}
	return len(p), nil
}

func TestGoogleResponseSizeIsLimited(t *testing.T) {
	body := &endlessBody{}
	useTransport(t, func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body), Request: req}, nil
	})
	w, logged := signInWithCode(t)
	checkFailedExchange(t, w, logged, http.StatusServiceUnavailable, "no id_token in response")
	if body.read > maxGoogleResponse {
		t.Errorf("read %d bytes, want at most %d", body.read, maxGoogleResponse)
	}
}

func checkFailedExchange(t *testing.T, w *httptest.ResponseRecorder, logged string, status int, wantLog string) {
	t.Helper()
	if want := `{"error":"couldn't confirm your Google account"}`; w.Code != status || w.Body.String() != want {
		t.Errorf("got %d %s, want %d %s", w.Code, w.Body, status, want)
	}
	if !strings.Contains(logged, wantLog) {
		t.Errorf("logged %q, want %q", logged, wantLog)
	}
	if strings.Contains(logged, testCode) || strings.Contains(logged, testSecret) {
		t.Errorf("logged the code or a secret: %q", logged)
	}
}
