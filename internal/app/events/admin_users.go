package events

import (
	"errors"
	"log"
	"net/http"
	"net/url"

	"github.com/Wivvus/api/internal/email"
	"github.com/Wivvus/api/internal/models"
	"github.com/Wivvus/api/internal/storage"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// These routes are in this package because they share their lists with those of the events,
// and because deleting a user cancels events.
func configureAdminUserRouter(admin *gin.RouterGroup) {
	// The search is in the body, as it can be an email address and addresses of requests are logged.
	admin.POST("/users/search", adminSearchUsers)
	admin.GET("/user/:id", adminGetUser)
	admin.PUT("/user/:id", adminRenameUser)
	admin.DELETE("/user/:id", adminDeleteUser)
}

func adminSearchUsers(ctx *gin.Context) {
	params, err := url.ParseQuery(ctx.Request.URL.RawQuery)
	if err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "invalid query"})
		return
	}
	paging, err := parseAdminPaging(params)
	if err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var body struct {
		Q string `json:"q"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "invalid search"})
		return
	}
	search, err := parseAdminSearch(body.Q)
	if err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	ur := models.UserRepo{}
	users, total, err := ur.ForAdmin(search, paging.perPage, paging.offset())
	if err != nil {
		log.Printf("failed to list users for an admin: %v", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load users"})
		return
	}
	list := []*models.AdminUserAPI{}
	for _, user := range users {
		list = append(list, user.ToAdminAPI())
	}
	ctx.JSON(http.StatusOK, gin.H{"users": list, "total": total, "page": paging.page, "per_page": paging.perPage})
}

// findUser loads the user in the :id path parameter. If it returns nil, an error response
// has already been sent.
func findUser(ctx *gin.Context) *models.User {
	ur := models.UserRepo{}
	user, err := ur.Lookup(ctx.Param("id"))
	if err != nil {
		respondToUserError(ctx, err, "load")
		return nil
	}
	return user
}

// respondToUserError sends the response for an error while doing something with the user in
// the :id path parameter.
func respondToUserError(ctx *gin.Context, err error, action string) {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		ctx.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
	case errors.Is(err, models.ErrOwnAccount):
		ctx.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	default:
		log.Printf("failed to %s user %q as an admin: %v", action, ctx.Param("id"), err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to " + action + " user"})
	}
}

func adminGetUser(ctx *gin.Context) {
	user := findUser(ctx)
	if user == nil {
		return
	}
	ur := models.UserRepo{}
	counts, err := ur.AdminCounts(user.ID)
	if err != nil {
		respondToUserError(ctx, err, "load")
		return
	}
	ctx.JSON(http.StatusOK, struct {
		*models.AdminUserAPI
		*models.AdminUserCounts
		OwnAccount bool `json:"own_account"` // the admin's own, which they can't delete here
	}{user.ToAdminAPI(), counts, user.ID == ctx.MustGet("user").(*models.User).ID})
}

func adminRenameUser(ctx *gin.Context) {
	user := findUser(ctx)
	if user == nil {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "name is required"})
		return
	}
	name, err := models.ValidateUserName(body.Name)
	if err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ur := models.UserRepo{}
	user, err = ur.RenameAsAdmin(ctx.MustGet("user").(*models.User), user.ID, name)
	if err != nil {
		respondToUserError(ctx, err, "save")
		return
	}
	ctx.JSON(http.StatusOK, user.ToAdminAPI())
}

func adminDeleteUser(ctx *gin.Context) {
	user := findUser(ctx)
	if user == nil {
		return
	}
	ur := models.UserRepo{}
	deletion, err := ur.DeleteAsAdmin(ctx.MustGet("user").(*models.User), user.ID)
	if err != nil {
		respondToUserError(ctx, err, "delete")
		return
	}
	storage.DeleteGPX(deletion.GPXKeys...)
	emails := 0
	for _, cancelled := range deletion.Cancelled {
		emails += len(cancelled.Recipients)
		for _, recipient := range cancelled.Recipients {
			email.InBackground("emailing about a cancelled event", func() { sendCancellation(cancelled.Event, recipient) })
		}
	}
	ctx.JSON(http.StatusOK, gin.H{"success": true, "emails": emails})
}
