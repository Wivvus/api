package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wivvus/api/internal/models"
	"github.com/gin-gonic/gin"
)

func TestProfileRole(t *testing.T) {
	gin.SetMode(gin.TestMode)
	zoe := &models.User{Email: "zoe@example.com", Name: "Zoe", EmailVerified: true}
	for _, tt := range []struct {
		name, admins string
		user         *models.User
		role         string
	}{
		{"no admins", "", zoe, "user"},
		{"admin", "ana@example.com, zoe@example.com", zoe, "admin"},
		{"someone else", "ana@example.com", zoe, "user"},
		{"address not confirmed", "zoe@example.com", &models.User{Email: "zoe@example.com", Name: "Zoe"}, "user"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ADMIN_EMAILS", tt.admins)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Set("user", tt.user)
			getUserProfile(c)
			// All there is: nothing says who the admins are.
			want := `{"email":"zoe@example.com","name":"Zoe","picture":"","role":"` + tt.role + `"}`
			if w.Code != http.StatusOK || w.Body.String() != want {
				t.Errorf("got %d %s, want 200 %s", w.Code, w.Body, want)
			}
		})
	}
}
