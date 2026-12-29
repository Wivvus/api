package auth

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wivvus/api/internal/dbtest"
	"github.com/Wivvus/api/internal/middleware"
	"github.com/Wivvus/api/internal/models"
	"github.com/Wivvus/api/internal/tokens"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const testPassword = "password"

// adminTest signs people in through the real routes, with zoe@example.com as the only admin.
type adminTest struct {
	*testing.T
	r      *gin.Engine
	db     *gorm.DB
	google func(changes jwt.MapClaims) string
}

func newAdminTest(t *testing.T) *adminTest {
	t.Helper()
	dsn := dbtest.PostgresDSN(t)
	db, err := gorm.Open(postgres.Open(dsn))
	if err != nil {
		t.Fatal(err)
	}
	restore := models.UseDB(nil)
	t.Cleanup(func() {
		restore()
		if sqlDB, err := db.DB(); err == nil {
			sqlDB.Close()
		}
	})
	models.ConnectDB(dsn)
	tokens.Init("test-secret")
	t.Setenv("ADMIN_EMAILS", "zoe@example.com")
	r, _, _, _ := useTestLimiter(t)
	r.GET("/test/admin", middleware.AuthRequired(), middleware.AdminRequired(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	return &adminTest{t, r, db, useGoogleTokens(t)}
}

func (t *adminTest) signIn(path, body string) (id uint, token string) {
	t.Helper()
	w := httptest.NewRecorder()
	t.r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	var response struct {
		Token string
		User  struct{ ID uint }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%s: got %d %s, want 200", path, w.Code, w.Body)
	}
	return response.User.ID, response.Token
}

func (t *adminTest) signInWithGoogle(changes jwt.MapClaims) (id uint, token string) {
	t.Helper()
	return t.signIn("/auth/google", `{"id_token":"`+t.google(changes)+`"}`)
}

func (t *adminTest) logIn(email string) (id uint, token string) {
	t.Helper()
	return t.signIn("/auth/login", `{"email":"`+email+`","password":"`+testPassword+`"}`)
}

// setPassword uses the link that is only sent to the address.
func (t *adminTest) setPassword(email string) (id uint, token string) {
	t.Helper()
	vr := &models.VerificationRepo{}
	link, err := vr.Create(email, "Zoe")
	if err != nil {
		t.Fatal(err)
	}
	return t.signIn("/auth/set-password", `{"token":"`+link.Token+`","password":"`+testPassword+`"}`)
}

// addOldGoogleUser adds an account as it was stored before the API knew whether Google
// confirmed the address.
func (t *adminTest) addOldGoogleUser(oauthID, email string) (token string) {
	t.Helper()
	user := &models.User{OauthID: oauthID, Email: email, Name: "Zoe", Provider: "google"}
	if err := t.db.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	if err := t.db.Exec("UPDATE users SET google_email_confirmed = NULL WHERE id = ?", user.ID).Error; err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Sign(user.ID, email, "Zoe")
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func (t *adminTest) check(name, provider, token string, want int) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/test/admin", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Auth-Provider", provider)
	w := httptest.NewRecorder()
	t.r.ServeHTTP(w, req)
	if w.Code != want {
		t.Errorf("%s: got %d %s, want %d", name, w.Code, w.Body, want)
	}
}

const (
	allowed = http.StatusNoContent
	refused = http.StatusForbidden
)

func TestGoogleAdmin(t *testing.T) {
	a := newAdminTest(t)
	id, token := a.signInWithGoogle(nil)
	a.check("our token", "local", token, allowed)
	a.check("Google's token", "google", a.google(nil), allowed)

	again, token := a.signInWithGoogle(nil)
	a.check("second sign-in", "local", token, allowed)
	if again != id {
		t.Errorf("the second sign-in got user %d, want %d", again, id)
	}

	if linked, token := a.setPassword("zoe@example.com"); linked != id {
		t.Errorf("the password went to user %d, want %d", linked, id)
	} else {
		a.check("after setting a password", "local", token, allowed)
	}
	_, token = a.logIn("zoe@example.com")
	a.check("logged in with the password", "local", token, allowed)

	_, token = a.signInWithGoogle(jwt.MapClaims{"sub": "other-id", "email": "ana@example.com"})
	a.check("someone else", "local", token, refused)
}

func TestPasswordAdmin(t *testing.T) {
	a := newAdminTest(t)
	_, token := a.setPassword("zoe@example.com")
	a.check("set a password", "local", token, allowed)
	_, token = a.logIn("zoe@example.com")
	a.check("logged in", "local", token, allowed)

	// Google sign-ins have their own account.
	_, google := a.signInWithGoogle(nil)
	a.check("second account with the address", "local", google, allowed)
	a.check("first account with the address", "local", token, allowed)
}

func TestOldGoogleAccountCountsAfterSigningInAgain(t *testing.T) {
	for _, withPassword := range []bool{false, true} {
		a := newAdminTest(t)
		token := a.addOldGoogleUser("google-id", "zoe@example.com")
		a.check("before", "local", token, refused)
		if withPassword {
			_, token = a.setPassword("zoe@example.com")
			a.check("after setting a password", "local", token, refused)
		}
		_, token = a.signInWithGoogle(nil)
		a.check("after signing in again", "local", token, allowed)
	}
}

func TestUnconfirmedGoogleAddressIsRefused(t *testing.T) {
	a := newAdminTest(t)
	old := a.addOldGoogleUser("google-id", "zoe@example.com")
	for name, changes := range map[string]jwt.MapClaims{
		"false":         {"email_verified": false},
		"text":          {"email_verified": "false"},
		"missing":       {"email_verified": nil},
		"null":          {"email_verified": jwt.MapClaims(nil)},
		"no address":    {"email": nil},
		"empty address": {"email": ""},
		"new account":   {"email_verified": false, "sub": "new-id"},
	} {
		w := httptest.NewRecorder()
		a.r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/google", strings.NewReader(`{"id_token":"`+a.google(changes)+`"}`)))
		if want := `{"error":"` + middleware.ErrEmailNotConfirmed.Error() + `"}`; w.Code != http.StatusUnauthorized || w.Body.String() != want {
			t.Errorf("%s: got %d %s, want 401 %s", name, w.Code, w.Body, want)
		}
		a.check(name+", as a token", "google", a.google(changes), http.StatusUnauthorized)
	}
	var users int64
	if err := a.db.Model(&models.User{}).Count(&users).Error; err != nil || users != 1 {
		t.Errorf("%d users and error %v, want only the old one", users, err)
	}
	a.check("old account", "local", old, refused)

	_, token := a.signInWithGoogle(jwt.MapClaims{"email_verified": "true"})
	a.check("confirmed, as text", "local", token, allowed)
}

// Setting a password doesn't change this.
func TestLinkedAccountCountsByGooglesConfirmation(t *testing.T) {
	a := newAdminTest(t)
	old := a.addOldGoogleUser("other-id", "zoe@example.com")
	_, token := a.setPassword("zoe@example.com")
	a.check("linked account, not confirmed", "local", old, refused)
	a.check("password", "local", token, refused)

	// Another account with the address counts by its own confirmation.
	_, token = a.signInWithGoogle(nil)
	a.check("confirmed account", "local", token, allowed)
	a.check("linked account, after that", "local", old, refused)
}

func TestAccountsWithTheSameAddressCountSeparately(t *testing.T) {
	a := newAdminTest(t)
	_, token := a.setPassword("zoe@example.com")
	old := a.addOldGoogleUser("other-id", "zoe@example.com")
	a.setPassword("zoe@example.com")
	a.check("password", "local", token, allowed)
	a.check("linked account, not confirmed", "local", old, refused)
}

func TestChangedGoogleAddress(t *testing.T) {
	a := newAdminTest(t)
	id, first := a.signInWithGoogle(nil)
	a.setPassword("zoe@example.com")
	a.check("before", "local", first, allowed)

	changed := jwt.MapClaims{"email": "ana@example.com"}
	again, token := a.signInWithGoogle(changed)
	if again != id {
		t.Errorf("signed in as user %d, want %d", again, id)
	}
	_, password := a.setPassword("zoe@example.com")
	for _, admins := range []string{"zoe@example.com", "ana@example.com"} {
		t.Setenv("ADMIN_EMAILS", admins)
		a.check(admins+": our token", "local", token, refused)
		a.check(admins+": earlier token", "local", first, refused)
		a.check(admins+": Google's token", "google", a.google(changed), refused)
		a.check(admins+": password", "local", password, refused)
	}

	t.Setenv("ADMIN_EMAILS", "zoe@example.com")
	_, token = a.signInWithGoogle(jwt.MapClaims{"email": "Zoe@example.com"})
	a.check("changed back", "local", token, allowed)
}

func TestGoogleSignInKeepsTheNameThatAnAdminGave(t *testing.T) {
	a := newAdminTest(t)
	id, _ := a.signInWithGoogle(nil)
	ur := &models.UserRepo{}
	if _, err := ur.RenameAsAdmin(&models.User{Name: "Yan"}, id, "Zoe Smith"); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		"/auth/google":      `{"id_token":"` + a.google(nil) + `"}`,
		"/auth/google/code": `{"code":"code","redirect_uri":"https://example.com"}`,
	} {
		w := httptest.NewRecorder()
		a.r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		var response struct {
			Token string
			User  models.UserAPIDecorator
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s: got %d %s, want 200", path, w.Code, w.Body)
		}
		claims, err := tokens.Verify(response.Token)
		if err != nil {
			t.Fatal(err)
		}
		if user := response.User; user.ID != id || user.Name != "Zoe Smith" || user.Email != "zoe@example.com" || claims.Name != "Zoe Smith" || claims.Email != "zoe@example.com" {
			t.Errorf("%s: got %+v with a token for %s (%s)", path, user, claims.Name, claims.Email)
		}
	}
	if user, err := ur.Lookup(fmt.Sprint(id)); err != nil || user.Name != "Zoe Smith" {
		t.Errorf("saved %+v, %v", user, err)
	}
}

func TestLoginsStopWorkingWhenAnAdminDeletesTheAccount(t *testing.T) {
	a := newAdminTest(t)
	id, google := a.signInWithGoogle(nil)
	_, linked := a.setPassword("zoe@example.com")
	_, password := a.logIn("zoe@example.com")
	ur := &models.UserRepo{}
	if _, err := ur.DeleteAsAdmin(&models.User{Name: "Yan"}, id); err != nil {
		t.Fatal(err)
	}
	for name, token := range map[string]string{"Google": google, "setting a password": linked, "password": password} {
		a.check(name, "local", token, http.StatusUnauthorized)
	}
	w := httptest.NewRecorder()
	a.r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/login", strings.NewReader(`{"email":"zoe@example.com","password":"`+testPassword+`"}`)))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("logging in again: got %d %s, want 401", w.Code, w.Body)
	}
}

func TestDeletedGoogleAccount(t *testing.T) {
	a := newAdminTest(t)
	id, token := a.signInWithGoogle(nil)
	ur := &models.UserRepo{}
	if _, err := ur.Delete(id); err != nil {
		t.Fatal(err)
	}
	a.check("deleted", "local", token, http.StatusUnauthorized)
	again, token := a.signInWithGoogle(nil)
	if again == id {
		t.Error("signed in to the deleted account")
	}
	a.check("new account", "local", token, allowed)
}
