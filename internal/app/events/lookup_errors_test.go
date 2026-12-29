package events

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wivvus/api/internal/dbtest"
	"github.com/Wivvus/api/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// The web app's 404 and 503 pages depend on these responses.
func TestFailedLookups(t *testing.T) {
	const box = "?lat_min=51&lat_max=52&lng_min=-1&lng_max=1"
	tests := []struct {
		name, path string
		db         *gorm.DB
		status     int
		body       string
	}{
		{"invalid ID", "/run/abc", dbtest.Unreachable(), http.StatusNotFound, `{"error":"event not found"}`},
		{"missing run", "/run/7", dbtest.Empty(), http.StatusNotFound, `{"error":"event not found"}`},
		{"run with a database error", "/run/7", dbtest.Unreachable(), http.StatusInternalServerError, `{"error":"failed to load run"}`},
		{"no runs", "/runs", dbtest.Empty(), http.StatusOK, `[]`},
		{"runs with a database error", "/runs", dbtest.Unreachable(), http.StatusInternalServerError, `{"error":"failed to load runs"}`},
		{"padel event with a database error", "/padel/7", dbtest.Unreachable(), http.StatusInternalServerError, `{"error":"failed to load padel event"}`},
		{"padel events with a database error", "/events?sport=padel", dbtest.Unreachable(), http.StatusInternalServerError, `{"error":"failed to load padel events"}`},
		{"rides with a database error", "/rides", dbtest.Unreachable(), http.StatusInternalServerError, `{"error":"failed to load rides"}`},
		{"runs in an area with a database error", "/runs" + box, dbtest.Unreachable(), http.StatusInternalServerError, `{"error":"failed to load runs"}`},
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	ConfigureRouter(r)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer models.UseDB(tt.db)()
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tt.path, nil))
			if w.Code != tt.status {
				t.Errorf("status = %d, want %d", w.Code, tt.status)
			}
			if w.Body.String() != tt.body {
				t.Errorf("body = %s, want %s", w.Body, tt.body)
			}
		})
	}
}
