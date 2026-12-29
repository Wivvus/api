package models

import (
	"errors"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	UserExists = errors.New("User already exists")

	// ErrUserDeleted means that someone's account was deleted while they were doing something.
	// It is safe to send to the client.
	ErrUserDeleted = errors.New("User not found")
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
// UserExists and updates whether Google confirms the stored email address. The stored
// name and email address stay the same when those of the Google account change; user gets the
// stored name, but keeps the email address of the Google account.
func (u *UserRepo) Create(user *User) error {
	existing := &User{}
	err := db.Where("oauth_id = ?", user.OauthID).First(existing).Error
	if err == nil {
		user.Model = existing.Model
		user.Name = existing.Name // an admin may have changed it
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

// Delete deletes a user along with their events and the ratings they gave. It returns the keys of the
// events' stored GPX files, which are no longer used and should be deleted.
func (u *UserRepo) Delete(userID uint) (gpxKeys []string, err error) {
	err = db.Transaction(func(tx *gorm.DB) error {
		if _, _, err := lockUserAndEvents(tx, userID); errors.Is(err, gorm.ErrRecordNotFound) {
			return nil // it is already gone
		} else if err != nil {
			return err
		}
		gpxKeys, err = deleteUser(tx, userID)
		return err
	})
	return gpxKeys, err
}

// lockUserAndEvents loads a user and their events, to delete them with deleteUser. It returns
// gorm.ErrRecordNotFound if the user no longer exists.
//
// To avoid deadlocks, every transaction locks at most one user, then events, and then
// attendances. Someone who is creating or joining an event locks themselves with keepUser. So
// they have either finished once the user and events are locked here, and are found, or they
// find that the user or event is gone.
func lockUserAndEvents(tx *gorm.DB, userID uint) (user *User, events Events, err error) {
	if user, err = lockUser(tx, userID); err != nil {
		return nil, nil, err
	}
	err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("creator_user_id = ?", userID).Order("id").Find(&events).Error
	return user, events, err
}

// deleteUser does the work of Delete, after lockUserAndEvents.
func deleteUser(tx *gorm.DB, userID uint) (gpxKeys []string, err error) {
	if err := tx.Where("user_id = ?", userID).Delete(&Attendance{}).Error; err != nil {
		return nil, err
	}
	if err := tx.Where("user_id = ?", userID).Delete(&Rating{}).Error; err != nil {
		return nil, err
	}
	if gpxKeys, err = deleteEvents(tx, "creator_user_id = ?", userID); err != nil {
		return nil, err
	}
	return gpxKeys, tx.Delete(&User{}, userID).Error
}

// lockUser loads a user for a change. Other changes to them wait until the transaction ends.
func lockUser(tx *gorm.DB, userID uint) (*User, error) {
	user := &User{}
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(user, "id = ?", userID).Error
	return user, err
}

// keepUser stops a user from being deleted until the transaction ends. If they are being
// deleted, it waits and then returns ErrUserDeleted.
func keepUser(tx *gorm.DB, userID uint) error {
	err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id").First(&User{}, "id = ?", userID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrUserDeleted
	}
	return err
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
