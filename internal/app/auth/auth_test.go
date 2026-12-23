package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// A rejected name must be refused before anything is stored or sent, so this needs no database or mail server.
func TestRegisterRejectsInvalidName(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	ConfigureRouter(r)

	req := httptest.NewRequest(http.MethodPost, "/auth/register",
		strings.NewReader(`{"email":"zoe@example.com","name":"Visit example.com"}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", w.Code, http.StatusBadRequest)
	}
	if want := `{"error":"name can't contain a web address"}`; w.Body.String() != want {
		t.Errorf("body = %s, want %s", w.Body, want)
	}
}
