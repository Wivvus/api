package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// EventRequired loads the event in the :id path parameter and sets it as "event"
// in the context. An event of a different sport is reported as not found, along
// with its actual sport so that clients can redirect to the right place.
func EventRequired(sport string) gin.HandlerFunc {
	return func(c *gin.Context) {
		event := FindEvent(c, sport)
		if event == nil {
			c.Abort()
			return
		}
		if event.Sport != sport {
			c.JSON(http.StatusNotFound, gin.H{"error": "event not found", "sport": event.Sport})
			c.Abort()
			return
		}
		c.Set("event", event)
		c.Next()
	}
}
