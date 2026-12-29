package models

import (
	"errors"
	"strings"

	"gorm.io/gorm"
)

var (
	UserExists = errors.New("User already exists")
)

type User struct {
	gorm.Model
	OauthID       string
	Name          string
	Email         string
	AvatarURL     string
	PasswordHash  string
	EmailVerified bool   // the password was set through a link sent to Email
	Provider      string // "google", "local"

	// Google confirmed Email at the last sign-in with the Google account in OauthID.
	GoogleEmailConfirmed bool
}

// EmailConfirmed reports whether the account's email address is confirmed. An account
// linked to Google counts by Google's confirmation, and any other by the emailed link.
func (u *User) EmailConfirmed() bool {
	if u.OauthID != "" {
		return u.GoogleEmailConfirmed
	}
	return u.EmailVerified
}

// SameEmail compares addresses, ignoring case only for ASCII letters: Unicode case
// folding also matches some different letters.
func SameEmail(a, b string) bool {
	return lowerASCII(a) == lowerASCII(b)
}

func lowerASCII(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

type UserAPIDecorator struct {
	ID        uint   `json:"id"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	AvatarURL string `json:"avatar_url"`
}

func (u *User) ToAPI() *UserAPIDecorator {
	return &UserAPIDecorator{
		ID:        u.ID,
		Name:      u.Name,
		Email:     u.Email,
		AvatarURL: u.AvatarURL,
	}
}

type UserRepo struct {
}

// Lookup returns gorm.ErrRecordNotFound if the ID is invalid or the user doesn't
// exist. Any other error means that the lookup itself failed.
func (u *UserRepo) Lookup(id string) (*User, error) {
	userID, err := parseID(id)
	if err != nil {
		return nil, gorm.ErrRecordNotFound
	}
	user := &User{}
	if err := db.First(user, "id = ?", userID).Error; err != nil {
		return nil, err
	}
	return user, nil
}

// FindByID returns an empty user if there is none or the lookup failed. Use Lookup
// where the difference matters.
func (u *UserRepo) FindByID(id string) *User {
	user, err := u.Lookup(id)
	if err != nil {
		return &User{}
	}
	return user
}

func (u *UserRepo) FindByEmail(email string) *User {
	user := &User{}
	db.First(user, "email = ?", email)
	return user
}

// Create saves a user who signs in with Google. If there is one already, it returns
// UserExists and updates whether Google confirms the stored email address, which stays
// the same when the one of the Google account changes.
func (u *UserRepo) Create(user *User) error {
	existing := &User{}
	err := db.Where("oauth_id = ?", user.OauthID).First(existing).Error
	if err == nil {
		user.Model = existing.Model
		user.AvatarURL = existing.AvatarURL
		user.GoogleEmailConfirmed = user.GoogleEmailConfirmed && SameEmail(user.Email, existing.Email)
		if user.GoogleEmailConfirmed != existing.GoogleEmailConfirmed {
			err := db.Model(&User{}).Where("id = ?", existing.ID).Update("google_email_confirmed", user.GoogleEmailConfirmed).Error
			if err != nil {
				return err
			}
		}
		return UserExists
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return db.Create(user).Error
}

func (u *UserRepo) FindByEmailAny(email string) (*User, error) {
	user := &User{}
	err := db.Where("email = ?", email).First(user).Error
	return user, err
}

// UpsertLocalPassword sets a password on an existing user (account linking) or creates a new local user.
func (u *UserRepo) UpsertLocalPassword(email string, hash string, name string) (*User, error) {
	existing := &User{}
	err := db.Where("email = ?", email).First(existing).Error
	if err == nil {
		// Account exists (could be Google) — just add the password
		return existing, db.Model(existing).Updates(User{PasswordHash: hash, EmailVerified: true}).Error
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	// No existing account — create a new local one
	user := &User{
		Name:          name,
		Email:         email,
		PasswordHash:  hash,
		EmailVerified: true,
		Provider:      "local",
	}
	return user, db.Create(user).Error
}

// Delete deletes a user along with their events. It returns the keys of the
// events' stored GPX files, which are no longer used and should be deleted.
func (u *UserRepo) Delete(userID uint) (gpxKeys []string, err error) {
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ?", userID).Delete(&Attendance{}).Error; err != nil {
			return err
		}
		if gpxKeys, err = deleteEvents(tx, "creator_user_id = ?", userID); err != nil {
			return err
		}
		return tx.Delete(&User{}, userID).Error
	})
	return gpxKeys, err
}

func (u *UserRepo) UpdateAvatar(userID uint, url string) error {
	return db.Model(&User{}).Where("id = ?", userID).Update("avatar_url", url).Error
}

func (u *UserRepo) UpdatePassword(userID uint, hash string) error {
	return db.Model(&User{}).Where("id = ?", userID).Update("password_hash", hash).Error
}

func (u *UserRepo) FindByEmailWithPassword(email string) (*User, error) {
	user := &User{}
	err := db.Where("email = ? AND password_hash != ''", email).First(user).Error
	return user, err
}
