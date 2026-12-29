package middleware

import (
	"net/http"
	"os"
	"strings"

	"github.com/Wivvus/api/internal/models"
	"github.com/gin-gonic/gin"
)

// IsAdmin reports whether the user is an admin: someone with a confirmed email address
// that is in the ADMIN_EMAILS environment variable, which separates them with commas.
// The user must come from the database in the current request.
func IsAdmin(user *models.User) bool {
	if user.Email == "" || !user.EmailConfirmed() {
		return false
	}
	for _, address := range strings.Split(os.Getenv("ADMIN_EMAILS"), ",") {
		if models.SameEmail(strings.TrimSpace(address), user.Email) {
			return true
		}
	}
	return false
}

// AdminRequired only lets admins through. It goes after AuthRequired, on every admin route.
func AdminRequired() gin.HandlerFunc {
	return func(c *gin.Context) {
		value, _ := c.Get("user")
		user, ok := value.(*models.User)
		if !ok || user == nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "login required"})
			c.Abort()
			return
		}
		if !IsAdmin(user) {
			c.JSON(http.StatusForbidden, gin.H{"error": "admin access required"})
			c.Abort()
			return
		}
		c.Next()
	}
}
