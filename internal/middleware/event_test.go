package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestEventRequiredStopsWhenThereIsNoEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/ride/:id", EventRequired("ride"), func(*gin.Context) {
		t.Error("the handler ran without an event")
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ride/abc", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", w.Code)
	}
	if want := `{"error":"event not found"}`; w.Body.String() != want {
		t.Errorf("body = %s, want %s", w.Body, want)
	}
}
