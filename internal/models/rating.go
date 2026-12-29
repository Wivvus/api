package models

import (
	"log"

	"gorm.io/gorm"
)

type Rating struct {
	EventID uint   `gorm:"primaryKey"`
	UserID  uint   `gorm:"primaryKey"`
	Score   int    `json:"score"`
	Comment string `json:"comment"`
}

type RatingInfo struct {
	UserName  string `json:"user_name"`
	AvatarURL string `json:"avatar_url"`
	Score     int    `json:"score"`
	Comment   string `json:"comment,omitempty"`
}

type RatingRepo struct{}

// Upsert returns ErrUserDeleted if the user no longer exists.
func (r *RatingRepo) Upsert(rating *Rating) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := keepUser(tx, rating.UserID); err != nil {
			return err
		}
		return tx.Save(rating).Error
	})
}

// DeleteRatingsOfDeletedUsers permanently deletes the ratings of users who were deleted before
// that also deleted their ratings.
func DeleteRatingsOfDeletedUsers() {
	result := db.Exec("DELETE FROM ratings WHERE user_id IN (SELECT id FROM users WHERE deleted_at IS NOT NULL)")
	if result.Error != nil {
		log.Printf("failed to delete the ratings of deleted users: %v", result.Error)
	} else if result.RowsAffected > 0 {
		log.Printf("deleted %d ratings of deleted users", result.RowsAffected)
	}
}

func (r *RatingRepo) FindByEventAndUser(eventID, userID uint) *Rating {
	rating := &Rating{}
	if db.Where("event_id = ? AND user_id = ?", eventID, userID).First(rating).Error != nil {
		return nil
	}
	return rating
}

func (r *RatingRepo) ForEvent(eventID uint) []*RatingInfo {
	results := []*RatingInfo{}
	db.Model(&Rating{}).
		Select("users.name as user_name, users.avatar_url, ratings.score, ratings.comment").
		Joins("JOIN users ON users.id = ratings.user_id").
		Where("ratings.event_id = ?", eventID).
		Scan(&results)
	return results
}

func (r *RatingRepo) AverageForCreator(creatorUserID uint) *float64 {
	var avg *float64
	db.Model(&Rating{}).
		Select("AVG(ratings.score)").
		Joins("JOIN events ON events.id = ratings.event_id").
		Where("events.creator_user_id = ? AND events.deleted_at IS NULL", creatorUserID).
		Scan(&avg)
	return avg
}

func (r *RatingRepo) AverageForEvent(eventID uint) *float64 {
	var avg *float64
	db.Model(&Rating{}).Select("AVG(score)").Where("event_id = ?", eventID).Scan(&avg)
	return avg
}

type RatingInfoWithEvent struct {
	EventName string `json:"event_name"`
	EventID   uint   `json:"event_id"`
	UserName  string `json:"user_name"`
	AvatarURL string `json:"avatar_url"`
	Score     int    `json:"score"`
	Comment   string `json:"comment,omitempty"`
}

func (r *RatingRepo) ForCreator(creatorUserID uint) []*RatingInfoWithEvent {
	results := []*RatingInfoWithEvent{}
	db.Model(&Rating{}).
		Select("events.name as event_name, events.id as event_id, users.name as user_name, users.avatar_url, ratings.score, ratings.comment").
		Joins("JOIN users ON users.id = ratings.user_id").
		Joins("JOIN events ON events.id = ratings.event_id").
		Where("events.creator_user_id = ? AND events.deleted_at IS NULL", creatorUserID).
		Order("events.start_time DESC").
		Scan(&results)
	return results
}
