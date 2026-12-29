package middleware

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/Wivvus/api/internal/models"
	"github.com/Wivvus/api/internal/storage"
	"github.com/Wivvus/api/internal/tokens"
	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var (
	verifier *oidc.IDTokenVerifier
)

// ErrDatabase means that a token is valid but its user couldn't be loaded or saved.
// It has already been logged, and is safe to send to the client.
var ErrDatabase = errors.New("failed to load account")

// ErrEmailNotConfirmed means that Google hasn't confirmed the email address of a Google
// account. It is safe to send to the client.
var ErrEmailNotConfirmed = errors.New("the email address of your Google account isn't confirmed")

func InitAuth(clientID string) error {
	provider, err := oidc.NewProvider(context.Background(), "https://accounts.google.com")
	if err != nil {
		return err
	}

	verifier = provider.Verifier(&oidc.Config{
		ClientID: clientID,
	})

	return nil
}

func AuthRequired() gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Authorization header required"})
			c.Abort()
			return
		}

		tokenString := strings.TrimPrefix(authHeader, "Bearer ")
		if tokenString == authHeader {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid authorization format"})
			c.Abort()
			return
		}

		provider := c.GetHeader("X-Auth-Provider")

		var user *models.User
		var err error

		if provider == "local" {
			user, err = verifyLocalToken(tokenString)
		} else {
			user, err = verifyGoogleToken(c.Request.Context(), tokenString)
		}

		if errors.Is(err, ErrDatabase) {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			c.Abort()
			return
		}
		if err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
			c.Abort()
			return
		}

		spacesHost := fmt.Sprintf("%s.%s.digitaloceanspaces.com", os.Getenv("DO_SPACES_BUCKET"), os.Getenv("DO_SPACES_REGION"))
		if user.AvatarURL != "" && !strings.Contains(user.AvatarURL, spacesHost) {
			ur := &models.UserRepo{}
			go copyAvatarToSpaces(user, ur)
		}

		c.Set("user", user)
		c.Next()
	}
}

// VerifyGoogleToken returns the token's user, creating it on the first sign-in. The
// error is ErrDatabase if that fails, and ErrEmailNotConfirmed if Google hasn't confirmed
// the email address. Any other error means the token isn't valid.
func VerifyGoogleToken(ctx context.Context, tokenString string) (*models.User, error) {
	return verifyGoogleToken(ctx, tokenString)
}

func verifyGoogleToken(ctx context.Context, tokenString string) (*models.User, error) {
	idToken, err := verifier.Verify(ctx, tokenString)
	if err != nil {
		return nil, errors.New("Invalid token")
	}

	var claims struct {
		Email         string `json:"email"`
		EmailVerified any    `json:"email_verified"` // a boolean, but some of Google's APIs send it as text
		Name          string `json:"name"`
		Picture       string `json:"picture"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return nil, errors.New("Failed to parse claims")
	}
	if claims.Email == "" || (claims.EmailVerified != true && claims.EmailVerified != "true") {
		return nil, ErrEmailNotConfirmed
	}

	user := &models.User{
		OauthID:   idToken.Subject,
		Name:      claims.Name,
		Email:     claims.Email,
		AvatarURL: claims.Picture,
		Provider:  "google",

		GoogleEmailConfirmed: true,
	}

	ur := &models.UserRepo{}
	err = ur.Create(user)
	if err != nil && !errors.Is(models.UserExists, err) {
		log.Printf("failed to load or create Google user: %v", err)
		return nil, ErrDatabase
	}

	return user, nil
}

func copyAvatarToSpaces(user *models.User, ur *models.UserRepo) {
	filename := fmt.Sprintf("%d-avatar.jpg", user.ID)
	url, err := storage.CopyFromURL(user.AvatarURL, filename)
	if err != nil {
		return
	}
	ur.UpdateAvatar(user.ID, url)
	user.AvatarURL = url
}

func verifyLocalToken(tokenString string) (*models.User, error) {
	claims, err := tokens.Verify(tokenString)
	if err != nil {
		return nil, errors.New("Invalid token")
	}

	ur := &models.UserRepo{}
	user, err := ur.Lookup(claims.Subject)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errors.New("User not found")
	}
	if err != nil {
		log.Printf("failed to load user %s: %v", claims.Subject, err)
		return nil, ErrDatabase
	}
	return user, nil
}
