package models

import (
	"errors"
	"time"

	"gorm.io/gorm"
)

const targetUser = "user"

// ErrOwnAccount means that an admin tried to delete their own account as an admin. It is
// safe to send to the client.
var ErrOwnAccount = errors.New("you can't delete your own account here")

// AdminUserAPI is a user in the admin panel.
type AdminUserAPI struct {
	ID       uint      `json:"id"`
	Name     string    `json:"name"`
	Email    string    `json:"email"`
	Logins   []string  `json:"logins"` // "password", "google" or both
	JoinedAt time.Time `json:"joined_at"`
}

// ToAdminAPI works out the logins from what the account has. Provider only says how it was
// created, and a password can be added later.
func (u *User) ToAdminAPI() *AdminUserAPI {
	logins := []string{}
	if u.PasswordHash != "" {
		logins = append(logins, "password")
	}
	if u.OauthID != "" {
		logins = append(logins, "google")
	}
	return &AdminUserAPI{ID: u.ID, Name: u.Name, Email: u.Email, Logins: logins, JoinedAt: u.CreatedAt}
}

// AdminUserCounts says what deleting a user affects. Deleted events don't count.
type AdminUserCounts struct {
	Organising         int64 `json:"organising"` // events, including past ones
	OrganisingUpcoming int64 `json:"organising_upcoming"`
	// OrganisingAttendees counts everyone else at each of those events.
	OrganisingAttendees int64 `json:"organising_attendees"`
	Attending           int64 `json:"attending"`     // events of others, including past ones
	RatingsGiven        int64 `json:"ratings_given"` // to events of others
}

// ForAdmin returns a page of all users, with the newest accounts first, and how many there
// are on all pages. Accounts created at the same time are in order of ID. The search is in
// their names and email addresses.
func (u *UserRepo) ForAdmin(search string, limit, offset int) (users []*User, total int64, err error) {
	q := db.Model(&User{})
	if search != "" {
		pattern := containing(search)
		q = q.Where(`(name ILIKE ? ESCAPE '\' OR email ILIKE ? ESCAPE '\')`, pattern, pattern)
	}
	q = q.Session(&gorm.Session{})
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err = q.Order("created_at DESC, id").Limit(limit).Offset(offset).Find(&users).Error
	return users, total, err
}

func (u *UserRepo) AdminCounts(userID uint) (*AdminUserCounts, error) {
	counts := &AdminUserCounts{}
	err := db.Raw(`
		WITH organised AS (SELECT id, start_time FROM events WHERE creator_user_id = @user AND deleted_at IS NULL),
			others AS (SELECT id FROM events WHERE creator_user_id <> @user AND deleted_at IS NULL)
		SELECT
			(SELECT COUNT(*) FROM organised) AS organising,
			(SELECT COUNT(*) FROM organised WHERE start_time > @now) AS organising_upcoming,
			(SELECT COUNT(*) FROM attendances WHERE event_id IN (SELECT id FROM organised) AND user_id <> @user) AS organising_attendees,
			(SELECT COUNT(*) FROM attendances WHERE event_id IN (SELECT id FROM others) AND user_id = @user) AS attending,
			(SELECT COUNT(*) FROM ratings WHERE event_id IN (SELECT id FROM others) AND user_id = @user) AS ratings_given`,
		map[string]any{"user": userID, "now": time.Now()}).Scan(counts).Error
	return counts, err
}

// RenameAsAdmin changes a user's name, which must be valid, and records it. If the name
// stays the same, nothing is saved. It returns gorm.ErrRecordNotFound if the user no longer
// exists.
func (u *UserRepo) RenameAsAdmin(admin *User, userID uint, name string) (*User, error) {
	var user *User
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		if user, err = lockUser(tx, userID); err != nil || user.Name == name {
			return err
		}
		old := user.Name
		if err := tx.Model(user).Update("name", name).Error; err != nil {
			return err
		}
		return recordAdminAction(tx, admin, AdminEdited, targetUser, userID, old, AdminChanges{"name": AdminChange{Old: old, New: name}})
	})
	if err != nil {
		return nil, err
	}
	return user, nil
}

// UserDeletion is what is left to do after an admin has deleted a user.
type UserDeletion struct {
	// Cancelled are the user's upcoming events, with whom to email: the user and everyone
	// attending. The GPX files are in GPXKeys instead.
	Cancelled []*Deletion
	// GPXKeys are of the stored GPX files of all their events, which are no longer used and
	// should be deleted.
	GPXKeys []string
}

// deletedEvent is how the record of a deleted user lists their events.
type deletedEvent struct {
	ID    uint   `json:"id"`
	Sport string `json:"sport"`
	Name  string `json:"name"`
}

// DeleteAsAdmin does the same as Delete, and records it. It returns gorm.ErrRecordNotFound
// if the user no longer exists, also when they are being deleted at the same time, and
// ErrOwnAccount if it is the admin.
func (u *UserRepo) DeleteAsAdmin(admin *User, userID uint) (*UserDeletion, error) {
	if userID == admin.ID {
		return nil, ErrOwnAccount
	}
	deletion := &UserDeletion{}
	err := db.Transaction(func(tx *gorm.DB) error {
		user, events, err := lockUserAndEvents(tx, userID)
		if err != nil {
			return err
		}
		changes, deleted := AdminChanges{}, []deletedEvent{}
		for _, event := range events {
			deleted = append(deleted, deletedEvent{ID: event.ID, Sport: event.Sport, Name: event.Name})
			if !event.StartTime.After(time.Now()) {
				continue
			}
			// Before the user is deleted, as they are one of them.
			to, err := recipients(tx, event)
			if err != nil {
				return err
			}
			deletion.Cancelled = append(deletion.Cancelled, &Deletion{Event: event, Recipients: to})
		}
		if deletion.GPXKeys, err = deleteUser(tx, userID); err != nil {
			return err
		}
		if len(deleted) > 0 {
			changes["events"] = deleted
		}
		return recordAdminAction(tx, admin, AdminDeleted, targetUser, userID, user.Name, changes)
	})
	if err != nil {
		return nil, err
	}
	return deletion, nil
}
