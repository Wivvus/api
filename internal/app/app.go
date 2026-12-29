package app

import (
	"github.com/Wivvus/api/internal/app/auth"
	"github.com/Wivvus/api/internal/app/events"
	"github.com/Wivvus/api/internal/app/ratings"
	"github.com/Wivvus/api/internal/middleware"
	"github.com/gin-gonic/gin"
)

func ConfigureRouter(r *gin.Engine) {
	auth.ConfigureRouter(r)
	events.ConfigureRouter(r)
	ratings.ConfigureRouter(r)

	// Every admin route goes in this group, which checks for admin access.
	admin := r.Group("/admin", middleware.AuthRequired(), middleware.AdminRequired())
	events.ConfigureAdminRouter(admin)
}
