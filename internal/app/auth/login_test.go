package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wivvus/api/internal/dbtest"
	"github.com/Wivvus/api/internal/models"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

// loginWithoutAccount attempts a login with a database that has no users.
func loginWithoutAccount(t *testing.T, r *gin.Engine) {
	t.Helper()
	defer models.UseDB(dbtest.Empty())()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/login",
		strings.NewReader(`{"email":"zoe@example.com","password":"password"}`)))
	if want := `{"error":"invalid email or password"}`; w.Code != http.StatusUnauthorized || w.Body.String() != want {
		t.Errorf("got %d %s, want 401 %s", w.Code, w.Body, want)
	}
}

func TestLoginWithoutAccountTakesAsLongAsAWrongPassword(t *testing.T) {
	if cost, err := bcrypt.Cost(dummyHash); err != nil || cost != bcrypt.DefaultCost {
		t.Errorf("the dummy hash has cost %d and error %v, want cost %d", cost, err, bcrypt.DefaultCost)
	}

	// The fastest of a few comparisons, and a wide margin, so that a busy machine doesn't matter.
	comparison := time.Hour
	for range 3 {
		start := time.Now()
		bcrypt.CompareHashAndPassword(dummyHash, []byte("password"))
		comparison = min(comparison, time.Since(start))
	}
	r, _, _, _ := useTestLimiter(t)
	start := time.Now()
	loginWithoutAccount(t, r)
	if took := time.Since(start); took < comparison/4 {
		t.Errorf("took %v, but comparing a password takes %v", took, comparison)
	}
}

func TestLoginNeverSucceedsWithTheDummyPassword(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	original := dummyHash
	dummyHash = hash
	defer func() { dummyHash = original }()
	r, _, _, _ := useTestLimiter(t)
	loginWithoutAccount(t, r)
}
