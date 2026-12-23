package models

import "gorm.io/gorm"

type EventOption struct {
	ID        uint   `json:"id" gorm:"primaryKey;autoIncrement"`
	EventID   uint   `json:"event_id" gorm:"index"`
	Text      string `json:"text"`
	SortOrder int    `json:"sort_order"`
}

type EventOptionAPI struct {
	ID   uint   `json:"id"`
	Text string `json:"text"`
}

type EventOptionRepo struct{}

func (r *EventOptionRepo) ForEvent(eventID uint) []*EventOptionAPI {
	var opts []*EventOption
	db.Where("event_id = ?", eventID).Order("sort_order").Find(&opts)
	result := make([]*EventOptionAPI, len(opts))
	for i, o := range opts {
		result[i] = &EventOptionAPI{ID: o.ID, Text: o.Text}
	}
	return result
}

func (r *EventOptionRepo) ReplaceForEvent(eventID uint, texts []string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		return replaceOptions(tx, eventID, texts)
	})
}

func replaceOptions(tx *gorm.DB, eventID uint, texts []string) error {
	var existing []*EventOption
	if err := tx.Where("event_id = ?", eventID).Order("sort_order, id").Find(&existing).Error; err != nil {
		return err
	}
	options, removedIDs := matchOptions(existing, eventID, texts)
	if len(removedIDs) > 0 {
		if err := tx.Delete(&EventOption{}, removedIDs).Error; err != nil {
			return err
		}
	}
	var firstID *uint
	for _, opt := range options {
		if err := tx.Save(opt).Error; err != nil {
			return err
		}
		if firstID == nil {
			firstID = &opt.ID
		}
	}
	// Remap attendances whose option was deleted to the first remaining option (or NULL if none).
	// Attendances with no option chosen are left alone.
	return tx.Model(&Attendance{}).
		Where("event_id = ? AND event_option_id IS NOT NULL", eventID).
		Where("event_option_id NOT IN (?)", tx.Model(&EventOption{}).Select("id").Where("event_id = ?", eventID)).
		Update("event_option_id", firstID).Error
}

// matchOptions returns the options an event should have for texts, in order, and the IDs of
// existing options no longer wanted. An existing option is reused when its text matches
// exactly, so it keeps its ID; repeated texts are matched one for one. New options have no ID.
func matchOptions(existing []*EventOption, eventID uint, texts []string) (options []*EventOption, removedIDs []uint) {
	byText := map[string][]*EventOption{}
	for _, opt := range existing {
		byText[opt.Text] = append(byText[opt.Text], opt)
	}
	for i, text := range texts {
		if text == "" {
			continue
		}
		opt := &EventOption{EventID: eventID, Text: text}
		if matches := byText[text]; len(matches) > 0 {
			opt = matches[0]
			byText[text] = matches[1:]
		}
		opt.SortOrder = i
		options = append(options, opt)
	}
	for _, unused := range byText {
		for _, opt := range unused {
			removedIDs = append(removedIDs, opt.ID)
		}
	}
	return options, removedIDs
}
