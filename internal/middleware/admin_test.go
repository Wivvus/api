package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wivvus/api/internal/dbtest"
	"github.com/Wivvus/api/internal/models"
	"github.com/Wivvus/api/internal/tokens"
	"github.com/gin-gonic/gin"
)

func TestAdminSetting(t *testing.T) {
	for _, tt := range []struct {
		name, setting, email string
		want                 bool
	}{
		{"empty setting", "", "zoe@example.com", false},
		{"no address", "", "", false},
		{"no address and empty items", " , ,", "", false},
		{"only address", "zoe@example.com", "zoe@example.com", true},
		{"one of several", "ana@example.com,zoe@example.com,bo@example.com", "zoe@example.com", true},
		{"spaces and empty items", " ,ana@example.com ,\n zoe@example.com\t,", "zoe@example.com", true},
		{"case", "Zoe@Example.COM", "zOE@example.com", true},
		{"someone else", "ana@example.com", "zoe@example.com", false},
		{"part of the setting", "zoe@example.com.au,big-zoe@example.com", "zoe@example.com", false},
		{"part of the address", "zoe@example.co", "zoe@example.com", false},
		{"the whole setting", "ana@example.com,zoe@example.com", "ana@example.com,zoe@example.com", false},
		{"spaces in the address", "zoe@example.com", " zoe@example.com", false},
		{"Kelvin sign", "kim@example.com", "\u212aim@example.com", false},
		{"Kelvin sign in the setting", "\u212aim@example.com", "kim@example.com", false},
		{"long s", "sam@example.com", "\u017fam@example.com", false},
		{"same letters outside ASCII", "jos\u00e9@example.com", "Jos\u00e9@example.com", true},
		{"case outside ASCII", "jos\u00e9@example.com", "jos\u00c9@example.com", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ADMIN_EMAILS", tt.setting)
			if got := IsAdmin(&models.User{Email: tt.email, EmailVerified: true}); got != tt.want {
				t.Errorf("IsAdmin = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestAdminsHaveAConfirmedAddress(t *testing.T) {
	t.Setenv("ADMIN_EMAILS", "zoe@example.com")
	for _, tt := range []struct {
		name string
		user models.User
		want bool
	}{
		{"password", models.User{EmailVerified: true}, true},
		{"not confirmed", models.User{}, false},
		{"Google", models.User{OauthID: "google-id", GoogleEmailConfirmed: true}, true},
		{"Google, not confirmed", models.User{OauthID: "google-id"}, false},
		{"Google and a password", models.User{OauthID: "google-id", GoogleEmailConfirmed: true, EmailVerified: true}, true},
		{"Google, not confirmed, and a password", models.User{OauthID: "google-id", EmailVerified: true}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.user.Email = "zoe@example.com"
			if got := IsAdmin(&tt.user); got != tt.want {
				t.Errorf("IsAdmin = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestAdminRequired(t *testing.T) {
	dsn := dbtest.PostgresDSN(t)
	defer models.UseDB(nil)()
	models.ConnectDB(dsn)
	tokens.Init("test-secret")
	gin.SetMode(gin.TestMode)

	ur := models.UserRepo{}
	signUp := func(email string) (id uint, token string) {
		t.Helper()
		user, err := ur.UpsertLocalPassword(email, "hash", "Zoe")
		if err != nil {
			t.Fatal(err)
		}
		// What the token says doesn't matter.
		if token, err = tokens.Sign(user.ID, "zoe@example.com", "Zoe"); err != nil {
			t.Fatal(err)
		}
		return user.ID, token
	}
	zoeID, zoe := signUp("zoe@example.com")
	_, ana := signUp("ana@example.com")

	ran := false
	r := gin.New()
	r.GET("/admin", AuthRequired(), AdminRequired(), func(c *gin.Context) {
		ran = true
		c.Status(http.StatusNoContent)
	})
	r.GET("/without-auth", AdminRequired(), func(*gin.Context) { ran = true })
	check := func(name, path, token string, status int, body string) {
		t.Helper()
		ran = false
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("X-Auth-Provider", "local")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status || w.Body.String() != body {
			t.Errorf("%s: got %d %s, want %d %s", name, w.Code, w.Body, status, body)
		}
		if want := status == http.StatusNoContent; ran != want {
			t.Errorf("%s: the handler ran: %v, want %v", name, ran, want)
		}
	}
	const forbidden = `{"error":"admin access required"}`

	t.Setenv("ADMIN_EMAILS", "zoe@example.com")
	check("no login", "/admin", "", http.StatusUnauthorized, `{"error":"Authorization header required"}`)
	check("invalid login", "/admin", "abc", http.StatusUnauthorized, `{"error":"Invalid token"}`)
	check("someone else", "/admin", ana, http.StatusForbidden, forbidden)
	check("admin", "/admin", zoe, http.StatusNoContent, "")
	check("without AuthRequired", "/without-auth", zoe, http.StatusUnauthorized, `{"error":"login required"}`)

	t.Setenv("ADMIN_EMAILS", "ana@example.com")
	check("removed from the setting", "/admin", zoe, http.StatusForbidden, forbidden)
	check("added to the setting", "/admin", ana, http.StatusNoContent, "")
	t.Setenv("ADMIN_EMAILS", "")
	check("empty setting", "/admin", ana, http.StatusForbidden, forbidden)

	t.Setenv("ADMIN_EMAILS", "zoe@example.com")
	if _, err := ur.Delete(zoeID); err != nil {
		t.Fatal(err)
	}
	check("deleted account", "/admin", zoe, http.StatusUnauthorized, `{"error":"User not found"}`)
	_, again := signUp("zoe@example.com")
	check("new account", "/admin", again, http.StatusNoContent, "")
	check("deleted account with a successor", "/admin", zoe, http.StatusUnauthorized, `{"error":"User not found"}`)
}
