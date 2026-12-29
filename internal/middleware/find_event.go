package middleware

import (
	"errors"
	"log"
	"net/http"

	"github.com/Wivvus/api/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// FindEvent loads the event in the :id path parameter, whatever its sport; the
// given one only words the error. If it returns nil, an error response has
// already been sent.
func FindEvent(c *gin.Context, sport string) *models.Event {
	id := c.Param("id")
	er := models.EventRepo{}
	event, err := er.FindByID(id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "event not found"})
		return nil
	}
	if err != nil {
		log.Printf("failed to load event %s: %v", id, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load " + models.EventNoun(sport)})
		return nil
	}
	return event
}
