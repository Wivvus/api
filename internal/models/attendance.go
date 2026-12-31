package models

import (
	"fmt"
	"time"

	"gorm.io/gorm"
)

type Attendance struct {
	EventID            uint  `gorm:"primaryKey"`
	UserID             uint  `gorm:"primaryKey"`
	EventOptionID      *uint `gorm:"default:null"` // see chosenOption
	ReminderSent       bool
	RatingReminderSent bool
}

// FullError means that an option has as many people as its organiser allows. It is safe to send
// to the client.
type FullError string

func (e FullError) Error() string { return string(e) }

type AttendeeInfo struct {
	Name       string  `json:"name"`
	AvatarURL  string  `json:"avatar_url"`
	OptionText *string `json:"option_text,omitempty"`
}

type AttendeesResponse struct {
	Attendees   []*AttendeeInfo `json:"attendees"`
	IsAttending bool            `json:"is_attending"`
	MyOptionID  *uint           `json:"my_option_id"` // null if not attending, or if the option has no ID
	// SignUpOptions belong with the attendees, as the organiser may just have changed them.
	SignUpOptions []*SignUpOptionAPI `json:"sign_up_options"`
	MaxAttendees  *int               `json:"max_attendees"` // see legacyMaxOnPage
}

type AttendanceRepo struct{}

// Attend adds an attendee, or changes the option of someone who already is one. Without an
// option, they take the first one. If it returns an error, nothing has changed: a FullError if
// the option has no place for someone else, ErrOptionGone if it isn't one of the event's,
// gorm.ErrRecordNotFound if the event no longer exists, and ErrUserDeleted if the user doesn't.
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

	options, err := loadOptions(tx, event, nil)
	if err != nil {
		return err
	}
	position, found := chosenOption(options, optionID)
	if !found {
		return ErrOptionGone
	}
	chosen := options[position].storedID()
	var existing Attendance
	result := tx.Where("event_id = ? AND user_id = ?", event.ID, userID).First(&existing)
	current := -1
	if result.Error == nil {
		current, _ = chosenOption(options, existing.EventOptionID)
	}
	if limit := options[position].MaxAttendees; limit != nil && position != current {
		counts, err := countPerOption(tx, event.ID, options)
		if err != nil {
			return err
		}
		if counts[position] >= int64(*limit) {
			if len(options) == 1 {
				return FullError("this " + EventNoun(event.Sport) + " is full")
			}
			return FullError(fmt.Sprintf("\"%s\" is full", options[position].Text))
		}
	}
	if result.Error != nil {
		// Not found — create
		return tx.Create(&Attendance{
			EventID:       event.ID,
			UserID:        userID,
			EventOptionID: chosen,
			ReminderSent:  reminderSent,
		}).Error
	}
	// Found — update option
	return tx.Model(&existing).Update("event_option_id", chosen).Error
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

func (a *AttendanceRepo) CountForEvent(eventID uint) (count int64) {
	db.Model(&Attendance{}).Where("event_id = ?", eventID).Count(&count)
	return count
}

// ForEvent returns who attends an event, and what that means for the user.
func (a *AttendanceRepo) ForEvent(event *Event, userID uint) (*AttendeesResponse, error) {
	joining, err := loadEventJoining(db, event)
	if err != nil {
		return nil, err
	}
	attendees, err := attendeesForEvent(event.ID)
	if err != nil {
		return nil, err
	}
	var own []*Attendance
	if err := db.Where("event_id = ? AND user_id = ?", event.ID, userID).Find(&own).Error; err != nil {
		return nil, err
	}
	answer := &AttendeesResponse{
		Attendees:     attendees,
		IsAttending:   len(own) > 0,
		SignUpOptions: joining.optionsAPI(),
		MaxAttendees:  legacyMaxOnPage(event, joining.options, joining.counts),
	}
	if answer.IsAttending {
		position, _ := chosenOption(joining.options, own[0].EventOptionID)
		answer.MyOptionID = joining.options[position].storedID()
	}
	return answer, nil
}

type attendeeRow struct {
	Name       string
	AvatarURL  string
	OptionText *string
}

func attendeesForEvent(eventID uint) ([]*AttendeeInfo, error) {
	var rows []attendeeRow
	err := db.Table("users").
		Select("users.name, users.avatar_url, event_options.text AS option_text").
		Joins("JOIN attendances ON attendances.user_id = users.id AND attendances.event_id = ?", eventID).
		Joins("LEFT JOIN event_options ON event_options.id = attendances.event_option_id AND event_options.event_id = attendances.event_id").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to load attendees: %w", err)
	}
	result := make([]*AttendeeInfo, len(rows))
	for i, r := range rows {
		result[i] = &AttendeeInfo{Name: r.Name, AvatarURL: r.AvatarURL, OptionText: r.OptionText}
	}
	return result, nil
}
