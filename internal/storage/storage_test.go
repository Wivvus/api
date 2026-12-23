package storage

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// fakeSpaces makes the tests use a local server instead of the real storage. It
// returns the requests that the server receives.
func fakeSpaces(t *testing.T, handler http.HandlerFunc) <-chan string {
	t.Helper()
	requests := make(chan string, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler(w, r)
		requests <- r.Method + " " + r.URL.Path
	}))
	t.Cleanup(server.Close)
	t.Setenv("DO_SPACES_ENDPOINT", server.URL)
	t.Setenv("DO_SPACES_REGION", "test")
	t.Setenv("DO_SPACES_BUCKET", "bucket")
	t.Setenv("DO_SPACES_KEY", "key")
	t.Setenv("DO_SPACES_SECRET", "secret")
	return requests
}

func expectRequest(t *testing.T, requests <-chan string, want string) {
	t.Helper()
	select {
	case got := <-requests:
		if got != want {
			t.Errorf("request = %s, want %s", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Errorf("no request, want %s", want)
	}
}

func TestGPXFilesArePrivate(t *testing.T) {
	requests := fakeSpaces(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			if acl := r.Header.Get("X-Amz-Acl"); acl != "private" {
				t.Errorf("ACL = %q, want private", acl)
			}
			if body, _ := io.ReadAll(r.Body); string(body) != "<gpx/>" {
				t.Errorf("body = %q", body)
			}
		}
	})

	first, err := UploadGPX(strings.NewReader("<gpx/>"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := UploadGPX(strings.NewReader("<gpx/>"))
	if err != nil {
		t.Fatal(err)
	}
	if pattern := regexp.MustCompile(`^gpx/[A-Z2-7]{26,}\.gpx$`); !pattern.MatchString(first) || first == second {
		t.Errorf("keys are not random: %q, %q", first, second)
	}
	DeleteGPX(first, second)
	for _, want := range []string{"PUT /bucket/" + first, "PUT /bucket/" + second, "DELETE /bucket/" + first, "DELETE /bucket/" + second} {
		expectRequest(t, requests, want)
	}
}

// A failed upload may have been stored even so.
func TestFailedUploadIsDeleted(t *testing.T) {
	requests := fakeSpaces(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			w.WriteHeader(http.StatusForbidden)
		}
	})
	key, err := UploadGPX(strings.NewReader("<gpx/>"))
	if err == nil || key != "" {
		t.Fatalf("key = %q, err = %v, want an error", key, err)
	}
	key = regexp.MustCompile(`^gpx/\w+\.gpx`).FindString(err.Error())
	if key == "" {
		t.Errorf("error doesn't start with the key: %v", err)
	}
	expectRequest(t, requests, "PUT /bucket/"+key)
	expectRequest(t, requests, "DELETE /bucket/"+key)
}

func TestDeleteGPXDoesNotWait(t *testing.T) {
	hang := make(chan struct{})
	requests := fakeSpaces(t, func(http.ResponseWriter, *http.Request) { <-hang })
	start := time.Now()
	DeleteGPX("gpx/a.gpx")
	if took := time.Since(start); took > time.Second {
		t.Errorf("took %v", took)
	}
	close(hang)
	expectRequest(t, requests, "DELETE /bucket/gpx/a.gpx")
}
