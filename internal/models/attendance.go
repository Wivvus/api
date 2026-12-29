package models

import (
	"errors"
	"time"

	"gorm.io/gorm"
)

type Attendance struct {
	EventID            uint  `gorm:"primaryKey"`
	UserID             uint  `gorm:"primaryKey"`
	EventOptionID      *uint `gorm:"default:null"`
	ReminderSent       bool
	RatingReminderSent bool
}

// ErrEventFull means that an event has as many people as its organiser allows.
var ErrEventFull = errors.New("event is full")

type AttendeeInfo struct {
	Name       string  `json:"name"`
	AvatarURL  string  `json:"avatar_url"`
	OptionText *string `json:"option_text,omitempty"`
}

type AttendeesResponse struct {
	Attendees   []*AttendeeInfo `json:"attendees"`
	IsAttending bool            `json:"is_attending"`
	MyOptionID  *uint           `json:"my_option_id"`
	// MaxAttendees belongs with the number of attendees, as the organiser may just have changed it.
	MaxAttendees *int `json:"max_attendees"`
}

type AttendanceRepo struct{}

// Attend adds an attendee, or changes the option of someone who already is one. It returns
// ErrEventFull if there is no place for someone new, gorm.ErrRecordNotFound if the event no
// longer exists, and ErrUserDeleted if the user doesn't.
func (a *AttendanceRepo) Attend(eventID, userID uint, optionID *uint) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := keepUser(tx, userID); err != nil {
			return err
		}
		// If the event is being deleted, this waits and then doesn't find it. Otherwise that
		// person would be missing from the emails about it. People also join one at a time, so
		// that two of them can't both take the last place.
		event, err := lockEvent(tx, eventID)
		if err != nil {
			return err
		}
		return attend(tx, event, userID, optionID)
	})
}

// attend does the work of Attend, for an event that is locked or new.
func attend(tx *gorm.DB, event *Event, userID uint, optionID *uint) error {
	reminderSent := !event.StartTime.IsZero() && event.StartTime.Before(time.Now().Add(12*time.Hour))

	var existing Attendance
	result := tx.Where("event_id = ? AND user_id = ?", event.ID, userID).First(&existing)
	if result.Error != nil {
		// Not found — create
		if event.MaxAttendees != nil {
			count, err := countForEvent(tx, event.ID)
			if err != nil {
				return err
			}
			if count >= int64(*event.MaxAttendees) {
				return ErrEventFull
			}
		}
		return tx.Create(&Attendance{
			EventID:       event.ID,
			UserID:        userID,
			EventOptionID: optionID,
			ReminderSent:  reminderSent,
		}).Error
	}
	// Found — update option
	return tx.Model(&existing).Update("event_option_id", optionID).Error
}

func (a *AttendanceRepo) AttendeesNeedingReminderForEvent(eventID uint) []*User {
	var users []*User
	db.Joins("JOIN attendances ON attendances.user_id = users.id AND attendances.event_id = ? AND attendances.reminder_sent = false", eventID).Find(&users)
	return users
}

func (a *AttendanceRepo) MarkReminderSent(eventID, userID uint) {
	db.Model(&Attendance{}).Where("event_id = ? AND user_id = ?", eventID, userID).Update("reminder_sent", true)
}

func (a *AttendanceRepo) AttendeesNeedingRatingReminderForEvent(eventID uint, creatorUserID uint) []*User {
	var users []*User
	db.Joins("JOIN attendances ON attendances.user_id = users.id AND attendances.event_id = ? AND attendances.rating_reminder_sent = false", eventID).
		Where("users.id != ?", creatorUserID).
		Find(&users)
	return users
}

func (a *AttendanceRepo) MarkRatingReminderSent(eventID, userID uint) {
	db.Model(&Attendance{}).Where("event_id = ? AND user_id = ?", eventID, userID).Update("rating_reminder_sent", true)
}

func (a *AttendanceRepo) Drop(eventID, userID uint) error {
	return db.Delete(&Attendance{}, "event_id = ? AND user_id = ?", eventID, userID).Error
}

func (a *AttendanceRepo) IsAttending(eventID, userID uint) bool {
	var count int64
	db.Model(&Attendance{}).Where("event_id = ? AND user_id = ?", eventID, userID).Count(&count)
	return count > 0
}

func (a *AttendanceRepo) CountForEvent(eventID uint) int64 {
	count, _ := countForEvent(db, eventID)
	return count
}

// countForEvent returns the number of people that is shown, and that a limit applies to.
func countForEvent(tx *gorm.DB, eventID uint) (count int64, err error) {
	err = tx.Model(&Attendance{}).Where("event_id = ?", eventID).Count(&count).Error
	return count, err
}

func (a *AttendanceRepo) MyOptionID(eventID, userID uint) *uint {
	var att Attendance
	if db.Where("event_id = ? AND user_id = ?", eventID, userID).First(&att).Error != nil {
		return nil
	}
	return att.EventOptionID
}

type attendeeRow struct {
	Name       string
	AvatarURL  string
	OptionText *string
}

func (a *AttendanceRepo) AttendeesForEvent(eventID uint) []*AttendeeInfo {
	var rows []attendeeRow
	db.Table("users").
		Select("users.name, users.avatar_url, event_options.text AS option_text").
		Joins("JOIN attendances ON attendances.user_id = users.id AND attendances.event_id = ?", eventID).
		Joins("LEFT JOIN event_options ON event_options.id = attendances.event_option_id").
		Scan(&rows)
	result := make([]*AttendeeInfo, len(rows))
	for i, r := range rows {
		result[i] = &AttendeeInfo{Name: r.Name, AvatarURL: r.AvatarURL, OptionText: r.OptionText}
	}
	return result
}
