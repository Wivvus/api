package events

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wivvus/api/internal/dbtest"
	"github.com/Wivvus/api/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const testGPX = `<gpx><trk><trkseg><trkpt lat="41" lon="2"><ele>10</ele><time>2026-01-01T10:00:00Z</time></trkpt>` +
	`<trkpt lat="41.1" lon="2.1"><ele>60</ele></trkpt></trkseg></trk></gpx>`

func gpxContext(t *testing.T, field, contentType, file string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	body := &bytes.Buffer{}
	form := multipart.NewWriter(body)
	header := textproto.MIMEHeader{"Content-Disposition": {`form-data; name="` + field + `"; filename="../home.gpx"`}}
	if contentType != "" {
		header.Set("Content-Type", contentType)
	}
	part, err := form.CreatePart(header)
	if err != nil {
		t.Fatal(err)
	}
	part.Write([]byte(file))
	form.Close()
	ctx, w := testContext(http.MethodPut, "/", body.String())
	ctx.Request.Header.Set("Content-Type", form.FormDataContentType())
	return ctx, w
}

func TestParseGPX(t *testing.T) {
	const ok = `{"distance_km":13.9,"elevation_gain_m":50,"polyline":[[[41,2],[41.1,2.1]]]}`
	padded := func(size int) string { return testGPX + strings.Repeat(" ", size-len(testGPX)) }
	cases := []struct {
		name, field, contentType, file string
		status                         int
		want                           string
	}{
		{"no type", "gpx", "", testGPX, 200, ok},
		{"binary", "gpx", "application/octet-stream", testGPX, 200, ok},
		{"GPX", "gpx", "application/gpx+xml", testGPX, 200, ok},
		{"XML", "gpx", "text/xml; charset=utf-8", testGPX, 200, ok},
		{"photo", "gpx", "image/jpeg", testGPX, 400, `{"error":"file must be a GPX file"}`},
		{"other content", "gpx", "application/gpx+xml", "hello", 400, `{"error":"file is not valid GPX"}`},
		{"other field", "file", "", testGPX, 400, `{"error":"GPX file is required"}`},
		{"biggest", "gpx", "", padded(maxGPXSize), 200, ok},
		{"too big", "gpx", "", padded(maxGPXSize + 1), 413, `{"error":"GPX file must be 5 MB or smaller"}`},
		{"far too big", "gpx", "", padded(4 * maxGPXSize), 413, `{"error":"GPX file must be 5 MB or smaller"}`},
	}
	for _, c := range cases {
		ctx, w := gpxContext(t, c.field, c.contentType, c.file)
		parseGPX(ctx)
		if w.Code != c.status || w.Body.String() != c.want {
			t.Errorf("%s: got %d %s, want %d %s", c.name, w.Code, w.Body, c.status, c.want)
		}
	}

	ctx, w := testContext(http.MethodPost, "/gpx/parse", `{"gpx":"x"}`)
	parseGPX(ctx)
	if w.Code != http.StatusBadRequest {
		t.Errorf("no form: status = %d, want 400", w.Code)
	}
}

// An upload in progress must not stop others from being read.
func TestSlowUploadsDoNotTakeTurns(t *testing.T) {
	var uploads sync.WaitGroup
	var ends []func()
	for range cap(gpxParseSlots) + 1 {
		ctx, w := gpxContext(t, "gpx", "", testGPX)
		full, _ := io.ReadAll(ctx.Request.Body)
		reader, writer := io.Pipe()
		ctx.Request.Body = reader
		uploads.Go(func() {
			parseGPX(ctx)
			if w.Code != http.StatusOK {
				t.Errorf("slow upload: got %d %s", w.Code, w.Body)
			}
		})
		writer.Write(full[:len(full)/2]) // returns once it has been read
		ends = append(ends, func() { writer.Write(full[len(full)/2:]); writer.Close() })
	}

	ctx, w := gpxContext(t, "gpx", "", testGPX)
	parseGPX(ctx)
	if w.Code != http.StatusOK {
		t.Errorf("got %d %s, want 200", w.Code, w.Body)
	}
	for _, end := range ends {
		end()
	}
	uploads.Wait()
}

func TestWaitingToReadGPX(t *testing.T) {
	for range cap(gpxParseSlots) {
		gpxParseSlots <- struct{}{}
	}
	defer func() {
		for range cap(gpxParseSlots) {
			<-gpxParseSlots
		}
	}()

	// If the client disconnects, it stops at once.
	ctx, _ := gpxContext(t, "gpx", "", testGPX)
	disconnected, cancel := context.WithCancel(context.Background())
	cancel()
	ctx.Request = ctx.Request.WithContext(disconnected)
	start := time.Now()
	parseGPX(ctx)
	if took := time.Since(start); took > gpxParseWait/2 {
		t.Errorf("waited %v for a client that had disconnected", took)
	}

	original := gpxParseWait
	gpxParseWait = 10 * time.Millisecond
	defer func() { gpxParseWait = original }()
	ctx, w := gpxContext(t, "gpx", "", testGPX)
	parseGPX(ctx)
	if want := `{"error":"too many GPX files are being read, please try again in a minute"}`; w.Code != http.StatusServiceUnavailable || w.Body.String() != want {
		t.Errorf("got %d %s, want 503 %s", w.Code, w.Body, want)
	}
}

// None of these may reach the database or the storage.
func TestChangingGPXIsRefused(t *testing.T) {
	future, past := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
	cases := []struct {
		name    string
		handler gin.HandlerFunc
		user    uint
		start   time.Time
		want    string
	}{
		{"put by someone else", putGPX, 2, future, `{"error":"not the event creator"}`},
		{"delete by someone else", deleteGPX, 2, future, `{"error":"not the event creator"}`},
		{"delete by someone else from a past ride", deleteGPX, 2, past, `{"error":"not the event creator"}`},
		{"put on a past ride", putGPX, 1, past, `{"error":"this ride has already taken place"}`},
	}
	for _, c := range cases {
		ctx, w := gpxContext(t, "gpx", "", testGPX)
		ctx.Set("user", &models.User{Model: modelWithID(c.user)})
		ctx.Set("event", &models.Event{Model: modelWithID(7), Sport: models.SportRide, CreatorUserID: 1, StartTime: c.start})
		c.handler(ctx)
		if w.Code != http.StatusForbidden || w.Body.String() != c.want {
			t.Errorf("%s: got %d %s", c.name, w.Code, w.Body)
		}
	}
}

// The database doesn't allow changes here, so this also shows that a file that
// can't be stored doesn't change the ride.
func TestPutGPXWhenStorageFails(t *testing.T) {
	defer models.UseDB(dbtest.Empty())()
	uploads := 0
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uploads++
		w.WriteHeader(http.StatusForbidden)
	}))
	defer storage.Close()
	t.Setenv("DO_SPACES_ENDPOINT", storage.URL)
	t.Setenv("DO_SPACES_REGION", "test")
	t.Setenv("DO_SPACES_BUCKET", "bucket")
	t.Setenv("DO_SPACES_KEY", "key")
	t.Setenv("DO_SPACES_SECRET", "secret")

	ctx, w := gpxContext(t, "gpx", "", testGPX)
	ctx.Set("user", &models.User{Model: modelWithID(1)})
	ctx.Set("event", &models.Event{Model: modelWithID(7), Sport: models.SportRide, CreatorUserID: 1, StartTime: time.Now().Add(time.Hour)})
	putGPX(ctx)
	if want := `{"error":"failed to save GPX file"}`; w.Code != http.StatusInternalServerError || w.Body.String() != want {
		t.Errorf("got %d %s, want 500 %s", w.Code, w.Body, want)
	}
	if uploads == 0 {
		t.Error("the file was never sent to the storage")
	}
}

// The file must not be received or stored if a removal couldn't be noticed later.
func TestPutGPXWhenDatabaseFails(t *testing.T) {
	defer models.UseDB(dbtest.Unreachable())()
	ctx, w := gpxContext(t, "gpx", "", testGPX)
	size := ctx.Request.ContentLength
	ctx.Set("user", &models.User{Model: modelWithID(1)})
	ctx.Set("event", &models.Event{Model: modelWithID(7), Sport: models.SportRide, CreatorUserID: 1, StartTime: time.Now().Add(time.Hour)})
	putGPX(ctx)
	if want := `{"error":"failed to save GPX file"}`; w.Code != http.StatusInternalServerError || w.Body.String() != want {
		t.Errorf("got %d %s, want 500 %s", w.Code, w.Body, want)
	}
	if left, _ := io.Copy(io.Discard, ctx.Request.Body); left != size {
		t.Errorf("%d of %d bytes were left unread", left, size)
	}
}

func modelWithID(id uint) gorm.Model { return gorm.Model{ID: id} }
