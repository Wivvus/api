package middleware

import (
	"errors"
	"log"
	"net/http"

	"github.com/Wivvus/api/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// FindEvent loads the event in the :id path parameter. If it returns nil, an
// error response has already been sent.
func FindEvent(c *gin.Context) *models.Event {
	id := c.Param("id")
	er := models.EventRepo{}
	event, err := er.FindByID(id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "event not found"})
		return nil
	}
	if err != nil {
		log.Printf("failed to load event %s: %v", id, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load run"})
		return nil
	}
	return event
}
