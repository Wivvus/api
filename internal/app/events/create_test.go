package events

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wivvus/api/internal/dbtest"
	"github.com/Wivvus/api/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const testKey = "0123456789abcdef"

func createRun(ctx *gin.Context)   { create(ctx, models.SportRun) }
func createRide(ctx *gin.Context)  { create(ctx, models.SportRide) }
func createPadel(ctx *gin.Context) { create(ctx, models.SportPadel) }

// updateSaved does what the router does before calling update.
func updateSaved(ctx *gin.Context) {
	er := models.EventRepo{}
	event, err := er.FindByID(ctx.Param("id"))
	if err != nil {
		panic(err)
	}
	ctx.Set("event", event)
	update(ctx)
}

// send calls a handler as user 1 with a valid run, ride or padel event, plus the given JSON fields.
func send(handler gin.HandlerFunc, id, fields string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	body := `{"name":"Hill reps","start_time_local":"2099-06-01T09:00","location":{"lat":51.5,"long":-0.1},"ride":{"ride_type":"road"},` +
		`"padel":{"all_levels":true,"duration_minutes":90,"court_booked":false,"price_per_player":null}` + fields + `}`
	ctx.Request = httptest.NewRequest(http.MethodPost, "/run", strings.NewReader(body))
	ctx.Params = gin.Params{{Key: "id", Value: id}}
	ctx.Set("user", &models.User{Model: gorm.Model{ID: 1}})
	handler(ctx)
	return w
}

func TestCreateChecksKey(t *testing.T) {
	defer models.UseDB(dbtest.Unreachable())()
	// A valid request gets as far as the database.
	tests := map[string]int{
		``:                                   http.StatusInternalServerError,
		`,"creation_key":null`:               http.StatusInternalServerError,
		`,"creation_key":"` + testKey + `"`:  http.StatusInternalServerError,
		`,"creation_key":""`:                 http.StatusBadRequest,
		`,"creation_key":"short"`:            http.StatusBadRequest,
		`,"creation_key":1234567890123456`:   http.StatusBadRequest,
		`,"creation_key":"` + testKey + `!"`: http.StatusBadRequest,
	}
	for fields, status := range tests {
		for sport, handler := range map[string]gin.HandlerFunc{"run": createRun, "ride": createRide, "padel": createPadel} {
			if w := send(handler, "", fields); w.Code != status {
				t.Errorf("%s %q: status = %d, want %d (%s)", sport, fields, w.Code, status, w.Body)
			}
		}
	}
}

func TestRepeatedCreate(t *testing.T) {
	t.Run("run", func(t *testing.T) { testRepeatedCreate(t, createRun, createRide) })
	t.Run("ride", func(t *testing.T) { testRepeatedCreate(t, createRide, createPadel) })
	t.Run("padel", func(t *testing.T) { testRepeatedCreate(t, createPadel, createRun) })
}

func testRepeatedCreate(t *testing.T, create, createOther gin.HandlerFunc) {
	dsn := dbtest.PostgresDSN(t)
	defer models.UseDB(nil)()
	models.ConnectDB(dsn)
	ur := models.UserRepo{}
	if err := ur.Create(&models.User{OauthID: "google-id"}); err != nil {
		t.Fatal(err)
	}
	const key = `,"creation_key":"` + testKey + `"`

	id := func(w *httptest.ResponseRecorder) string {
		t.Helper()
		var body struct{ Event struct{ ID json.Number } }
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", w.Code, w.Body)
		}
		return body.Event.ID.String()
	}
	first := send(create, "", key)
	again := send(create, "", key)
	if id(first) != id(again) || first.Body.String() != again.Body.String() {
		t.Errorf("responses differ: %s and %s", first.Body, again.Body)
	}
	if strings.Contains(first.Body.String(), testKey) {
		t.Errorf("response includes the key: %s", first.Body)
	}

	if w := send(createOther, "", key); w.Code != http.StatusConflict {
		t.Errorf("the other sport: status = %d: %s", w.Code, w.Body)
	}

	// Updating ignores keys, so the original one still finds the run.
	if w := send(updateSaved, id(first), `,"creation_key":"another-key-0123"`); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "0123") {
		t.Errorf("update: status = %d: %s", w.Code, w.Body)
	}
	w := send(create, "", key)
	if want := `{"error":"` + models.ErrRepeatEdited.Error() + `"}`; w.Code != http.StatusConflict || w.Body.String() != want {
		t.Errorf("repeat after an edit: status = %d, body = %s, want 409 %s", w.Code, w.Body, want)
	}
}
