package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wivvus/api/internal/dbtest"
	"github.com/Wivvus/api/internal/models"
	"github.com/Wivvus/api/internal/tokens"
	"github.com/gin-gonic/gin"
)

func TestAdminRoutesAreOnlyForAdmins(t *testing.T) {
	dsn := dbtest.PostgresDSN(t)
	defer models.UseDB(nil)()
	models.ConnectDB(dsn)
	tokens.Init("test-secret")
	t.Setenv("ADMIN_EMAILS", "zoe@example.com")
	ur := models.UserRepo{}
	logIn := func(email string) string {
		user, err := ur.UpsertLocalPassword(email, "hash", "Name")
		if err != nil {
			t.Fatal(err)
		}
		token, err := tokens.Sign(user.ID, email, "Name")
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	zoe, ana := logIn("zoe@example.com"), logIn("ana@example.com")

	gin.SetMode(gin.TestMode)
	r := gin.New()
	ConfigureRouter(r)
	status := func(method, path, token string) int {
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("X-Auth-Provider", "local")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}

	found := map[string]bool{}
	for _, route := range r.Routes() {
		if !strings.HasPrefix(route.Path, "/admin") {
			continue
		}
		name, path := route.Method+" "+route.Path, strings.ReplaceAll(route.Path, ":id", "99")
		found[name] = true
		if got := status(route.Method, path, ""); got != http.StatusUnauthorized {
			t.Errorf("%s as a visitor: status = %d, want 401", name, got)
		}
		if got := status(route.Method, path, ana); got != http.StatusForbidden {
			t.Errorf("%s as someone else: status = %d, want 403", name, got)
		}
		want := http.StatusNotFound // there are no events, and no such user
		if path == "/admin/events" || path == "/admin/users/search" {
			want = http.StatusOK
		}
		if got := status(route.Method, path, zoe); got != want {
			t.Errorf("%s as an admin: status = %d, want %d", name, got, want)
		}
	}
	for _, name := range []string{
		"GET /admin/events", "PUT /admin/run/:id", "PUT /admin/ride/:id", "DELETE /admin/run/:id", "DELETE /admin/ride/:id",
		"PUT /admin/ride/:id/gpx", "DELETE /admin/ride/:id/gpx",
		"POST /admin/users/search", "GET /admin/user/:id", "PUT /admin/user/:id", "DELETE /admin/user/:id",
	} {
		if !found[name] {
			t.Errorf("there is no route %s", name)
		}
	}
}
