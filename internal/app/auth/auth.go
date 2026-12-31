package auth

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Wivvus/api/internal/email"
	"github.com/Wivvus/api/internal/metrics"
	"github.com/Wivvus/api/internal/middleware"
	"github.com/Wivvus/api/internal/models"
	"github.com/Wivvus/api/internal/storage"
	"github.com/Wivvus/api/internal/tokens"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

func ConfigureRouter(r *gin.Engine) {
	r.POST("/auth/register", register)
	r.POST("/auth/set-password", setPassword)
	r.POST("/auth/forgot-password", forgotPassword)
	r.POST("/auth/change-password", middleware.AuthRequired(), changePassword)
	r.POST("/auth/login", login)
	r.POST("/auth/google", googleAuth)
	r.POST("/auth/google/code", googleCodeAuth)
	r.POST("/user/avatar", middleware.AuthRequired(), uploadAvatar)
	r.GET("/user/events", middleware.AuthRequired(), getUserEvents)
	r.DELETE("/user", middleware.AuthRequired(), deleteAccount)
}

func register(c *gin.Context) {
	var body struct {
		Email string `json:"email" binding:"required"`
		Name  string `json:"name" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "email and name are required"})
		return
	}

	name, err := models.ValidateUserName(body.Name)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	address, ok := emailRequestAllowed(c, body.Email)
	if !ok {
		return
	}

	vr := &models.VerificationRepo{}
	token, err := vr.Create(address, name)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create verification token"})
		return
	}

	appURL := os.Getenv("APP_URL")
	link := fmt.Sprintf("%s/set-password?token=%s", appURL, token.Token)

	email.InBackground("sending a sign-up email", func() { sendVerification(address, link) })

	c.JSON(http.StatusOK, gin.H{"message": "Check your email to continue"})
}

func setPassword(c *gin.Context) {
	var body struct {
		Token    string `json:"token" binding:"required"`
		Password string `json:"password" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "token and password are required"})
		return
	}

	if len(body.Password) < 8 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "password must be at least 8 characters"})
		return
	}

	vr := &models.VerificationRepo{}
	vt, err := vr.FindValid(body.Token)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid or expired token"})
		return
	}
	if err != nil {
		log.Printf("failed to load verification token: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save account"})
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to hash password"})
		return
	}

	ur := &models.UserRepo{}
	user, err := ur.UpsertLocalPassword(vt.Email, string(hash), vt.Name)
	if err != nil {
		log.Printf("failed to save account when setting a password: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save account"})
		return
	}

	vr.MarkUsed(vt.ID)
	metrics.UserRegistered(user.ID, user.Email)

	jwt, err := tokens.Sign(user.ID, user.Email, user.Name)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to sign token"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"token": jwt,
		"user":  user.ToAPI(),
	})
}

func uploadAvatar(c *gin.Context) {
	user := c.MustGet("user").(*models.User)

	fileHeader, err := c.FormFile("avatar")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "avatar file is required"})
		return
	}

	if fileHeader.Size > 5*1024*1024 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "file must be under 5MB"})
		return
	}

	ct := fileHeader.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "image/") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "file must be an image"})
		return
	}

	file, err := fileHeader.Open()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read file"})
		return
	}
	defer file.Close()

	ext := filepath.Ext(fileHeader.Filename)
	filename := fmt.Sprintf("%d-%d%s", user.ID, time.Now().UnixMilli(), ext)

	url, err := storage.UploadAvatar(file, filename, ct)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to upload avatar"})
		return
	}

	ur := &models.UserRepo{}
	if err := ur.UpdateAvatar(user.ID, url); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save avatar"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"avatar_url": url})
}

func googleAuth(c *gin.Context) {
	var body struct {
		IDToken string `json:"id_token" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id_token is required"})
		return
	}

	user, err := middleware.VerifyGoogleToken(c.Request.Context(), body.IDToken)
	if err != nil {
		googleSignInFailed(c, err)
		return
	}

	jwt, err := tokens.Sign(user.ID, user.Email, user.Name)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to sign token"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"token": jwt,
		"user":  user.ToAPI(),
	})
}

// googleSignInFailed responds to an error from middleware.VerifyGoogleToken.
func googleSignInFailed(c *gin.Context, err error) {
	if errors.Is(err, middleware.ErrDatabase) {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if errors.Is(err, middleware.ErrEmailNotConfirmed) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid Google token"})
}

func getUserEvents(c *gin.Context) {
	user := c.MustGet("user").(*models.User)
	er := models.EventRepo{}
	events, err := er.AllByCreator(user.ID)
	if err != nil {
		log.Printf("failed to list the events of user %d: %v", user.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load events"})
		return
	}
	answer, err := events.ToAPI()
	if err != nil {
		log.Printf("failed to load the events of user %d: %v", user.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load events"})
		return
	}
	c.JSON(http.StatusOK, answer)
}

func deleteAccount(c *gin.Context) {
	user := c.MustGet("user").(*models.User)
	ur := &models.UserRepo{}
	gpxKeys, err := ur.Delete(user.ID)
	if err != nil {
		log.Printf("failed to delete user %d: %v", user.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete account"})
		return
	}
	storage.DeleteGPX(gpxKeys...)
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func changePassword(c *gin.Context) {
	user := c.MustGet("user").(*models.User)

	var body struct {
		CurrentPassword string `json:"current_password" binding:"required"`
		NewPassword     string `json:"new_password" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "current_password and new_password are required"})
		return
	}

	if len(body.NewPassword) < 8 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "password must be at least 8 characters"})
		return
	}

	ur := &models.UserRepo{}
	existing, err := ur.FindByEmailWithPassword(user.Email)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no password set on this account"})
		return
	}
	if err != nil {
		log.Printf("failed to load user %d to change their password: %v", user.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load account"})
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(existing.PasswordHash), []byte(body.CurrentPassword)); err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "current password is incorrect"})
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(body.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to hash password"})
		return
	}

	existing.PasswordHash = string(hash)
	if err := ur.UpdatePassword(existing.ID, string(hash)); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update password"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "password updated"})
}

func forgotPassword(c *gin.Context) {
	var body struct {
		Email string `json:"email" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "email is required"})
		return
	}

	address, ok := emailRequestAllowed(c, body.Email)
	if !ok {
		return
	}

	// Everything that depends on the account happens in the background, so that neither
	// the response nor its timing reveals whether there is one.
	email.InBackground("sending a password reset", func() { sendPasswordReset(address) })

	c.JSON(http.StatusOK, gin.H{"message": "If an account exists, a reset email has been sent"})
}

// dummyHash is compared with the password when there is no account to check it against.
// It must have the same cost as the hashes of real passwords.
var dummyHash = []byte("$2a$10$aVvjzKFFeWEtzvovZLFXOuhtBG7gWmyBT2.lc6.rRoOC4/bANWFa2")

func login(c *gin.Context) {
	var body struct {
		Email    string `json:"email" binding:"required"`
		Password string `json:"password" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "email and password are required"})
		return
	}

	ur := &models.UserRepo{}
	user, err := ur.FindByEmailWithPassword(body.Email)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Only for the time it takes, so that every failed login takes about as long. The
		// result is ignored, because no password is right without an account.
		bcrypt.CompareHashAndPassword(dummyHash, []byte(body.Password))
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid email or password"})
		return
	}
	if err != nil {
		log.Printf("failed to load the account for a login: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load account"})
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(body.Password)); err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid email or password"})
		return
	}

	jwt, err := tokens.Sign(user.ID, user.Email, user.Name)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to sign token"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"token": jwt,
		"user":  user.ToAPI(),
	})
}

// googleCodeAuth exchanges an OAuth2 authorization code for a Wivvus JWT.
// Used by the redirect-based Google sign-in flow (works in all browsers including Telegram).
func googleCodeAuth(c *gin.Context) {
	var body struct {
		Code        string `json:"code" binding:"required"`
		RedirectURI string `json:"redirect_uri" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "code and redirect_uri are required"})
		return
	}

	idToken, err := exchangeGoogleCode(body.Code, body.RedirectURI)
	if err != nil {
		log.Printf("failed to exchange a Google sign-in code: %v", err)
		status := http.StatusServiceUnavailable
		if errors.Is(err, errCodeRefused) {
			status = http.StatusUnauthorized
		}
		c.JSON(status, gin.H{"error": "couldn't confirm your Google account"})
		return
	}

	user, err := middleware.VerifyGoogleToken(c.Request.Context(), idToken)
	if err != nil {
		googleSignInFailed(c, err)
		return
	}

	jwt, err := tokens.Sign(user.ID, user.Email, user.Name)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to sign token"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"token": jwt,
		"user":  user.ToAPI(),
	})
}

// googleTimeout limits the whole code exchange, including reading the response.
const googleTimeout = 10 * time.Second

// maxGoogleResponse is far more than a normal response needs.
const maxGoogleResponse = 1 << 20

// googleErrorCodes are the errors that are logged by name: those in RFC 6749, section 5.2,
// and one of Google's own.
var googleErrorCodes = []string{
	"invalid_request", "invalid_client", "invalid_grant", "unauthorized_client",
	"unsupported_grant_type", "invalid_scope", "redirect_uri_mismatch",
}

// errCodeRefused means that Google answered, but didn't accept the code.
var errCodeRefused = errors.New("google refused the code")

// exchangeGoogleCode returns an ID token. Its errors are safe to log: they never quote the
// response, which could include the code, the client secret or a token.
func exchangeGoogleCode(code, redirectURI string) (string, error) {
	data := url.Values{}
	data.Set("code", code)
	data.Set("client_id", os.Getenv("GOOGLE_OAUTH_CLIENT_ID"))
	data.Set("client_secret", os.Getenv("GOOGLE_OAUTH_CLIENT_SECRET"))
	data.Set("redirect_uri", redirectURI)
	data.Set("grant_type", "authorization_code")

	client := &http.Client{
		Timeout: googleTimeout,
		// Following a redirect could send the code and the client secret somewhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.PostForm("https://oauth2.googleapis.com/token", data)
	if err != nil {
		return "", googleRequestError(err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxGoogleResponse))
	if err != nil {
		return "", googleRequestError(err)
	}

	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		json.Unmarshal(body, &failure)
		if !slices.Contains(googleErrorCodes, failure.Error) {
			failure.Error = "unrecognised"
		}
		err := fmt.Errorf("google token exchange failed: status %d, error %s", resp.StatusCode, failure.Error)
		if resp.StatusCode == http.StatusBadRequest {
			return "", fmt.Errorf("%w: %w", errCodeRefused, err)
		}
		return "", err
	}

	var result struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &result); err != nil || result.IDToken == "" {
		return "", fmt.Errorf("no id_token in response")
	}

	return result.IDToken, nil
}

// googleRequestError returns a loggable version of an error from net/http, which can quote
// parts of a malformed response. Only connection errors, which can't, keep their detail.
func googleRequestError(err error) error {
	var connection *net.OpError
	var certificate *tls.CertificateVerificationError
	var timeout net.Error
	switch {
	case errors.As(err, &connection):
		return fmt.Errorf("couldn't connect to google, or lost the connection: %.200q", connection.Error())
	case errors.As(err, &certificate):
		return fmt.Errorf("couldn't verify google's certificate: %.200q", certificate.Error())
	case errors.As(err, &timeout) && timeout.Timeout():
		return errors.New("the request to google timed out")
	}
	return errors.New("the request to google failed, or its response was malformed")
}
