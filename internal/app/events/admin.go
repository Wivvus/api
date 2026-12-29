package events

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wivvus/api/internal/email"
	"github.com/Wivvus/api/internal/middleware"
	"github.com/Wivvus/api/internal/models"
	"github.com/Wivvus/api/internal/storage"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	adminPageSize    = 25
	maxAdminPageSize = 100
	maxSearchLength  = 100
)

// ConfigureAdminRouter adds the routes that let admins manage everyone's events. The group
// must only let admins through.
func ConfigureAdminRouter(admin *gin.RouterGroup) {
	admin.GET("/events", adminList)
	for _, sport := range []string{models.SportRun, models.SportRide} {
		event := middleware.EventRequired(sport)
		admin.PUT("/"+sport+"/:id", event, adminUpdate)
		admin.DELETE("/"+sport+"/:id", event, adminDelete)
	}
	ride := middleware.EventRequired(models.SportRide)
	admin.PUT("/ride/:id/gpx", ride, adminPutGPX)
	admin.DELETE("/ride/:id/gpx", ride, adminDeleteGPX)
}

type adminListQuery struct {
	filters       models.AdminEventFilters
	page, perPage int
}

func parseAdminListQuery(rawQuery string) (*adminListQuery, error) {
	// Otherwise parameters that can't be read would be ignored, and list too many events.
	params, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, errors.New("invalid query")
	}
	q := &adminListQuery{page: 1, perPage: adminPageSize}

	q.filters.Search = strings.TrimSpace(params.Get("q"))
	if !utf8.ValidString(q.filters.Search) || strings.ContainsRune(q.filters.Search, 0) {
		return nil, errors.New("q must be text")
	}
	if utf8.RuneCountInString(q.filters.Search) > maxSearchLength {
		return nil, fmt.Errorf("q must be %d characters or fewer", maxSearchLength)
	}

	switch sport := params.Get("sport"); sport {
	case "", "all":
	case models.SportRun, models.SportRide:
		q.filters.Sport = sport
	default:
		return nil, errors.New("sport must be one of all, run, ride")
	}

	for name, date := range map[string]**time.Time{"date_from": &q.filters.DateFrom, "date_to": &q.filters.DateTo} {
		if value := params.Get(name); value != "" {
			parsed, err := time.Parse(time.DateOnly, value)
			if err != nil {
				return nil, fmt.Errorf("%s must be a date like 2006-01-02", name)
			}
			*date = &parsed
		}
	}

	if value := params.Get("page"); value != "" {
		page, err := strconv.ParseUint(value, 10, 31)
		if err != nil || page == 0 {
			return nil, errors.New("page must be a positive number")
		}
		q.page = int(page)
	}
	if value := params.Get("per_page"); value != "" {
		perPage, err := strconv.ParseUint(value, 10, 31)
		if err != nil || perPage == 0 || perPage > maxAdminPageSize {
			return nil, fmt.Errorf("per_page must be between 1 and %d", maxAdminPageSize)
		}
		q.perPage = int(perPage)
	}
	return q, nil
}

func adminList(ctx *gin.Context) {
	q, err := parseAdminListQuery(ctx.Request.URL.RawQuery)
	if err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	er := models.EventRepo{}
	events, total, err := er.ForAdmin(q.filters, q.perPage, (q.page-1)*q.perPage)
	if err != nil {
		log.Printf("failed to list events for an admin: %v", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load events"})
		return
	}
	list := []*models.AdminEventAPI{}
	for _, event := range events {
		list = append(list, event.ToAPI())
	}
	ctx.JSON(http.StatusOK, gin.H{"events": list, "total": total, "page": q.page, "per_page": q.perPage})
}

func adminUpdate(ctx *gin.Context) {
	admin := ctx.MustGet("user").(*models.User)
	existing := ctx.MustGet("event").(*models.Event)

	body := readEvent(ctx, existing.Sport)
	if body == nil {
		return
	}
	body.Event.Model = existing.Model

	er := models.EventRepo{}
	err := er.UpdateAsAdmin(admin, &body.Event, body.Ride, body.Options)
	var invalid models.InvalidEditError
	if errors.As(err, &invalid) {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": invalid.Error()})
		return
	}
	respondToUpdate(ctx, &body.Event, err)
}

func adminDelete(ctx *gin.Context) {
	admin := ctx.MustGet("user").(*models.User)
	existing := ctx.MustGet("event").(*models.Event)

	er := models.EventRepo{}
	deletion, err := er.DeleteAsAdmin(admin, existing.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		ctx.JSON(http.StatusNotFound, gin.H{"error": "event not found"})
		return
	}
	if err != nil {
		log.Printf("failed to delete %s %d as an admin: %v", existing.Sport, existing.ID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete " + existing.Sport})
		return
	}
	storage.DeleteGPX(deletion.GPXKeys...)
	for _, recipient := range deletion.Recipients {
		email.InBackground("emailing about a cancelled event", func() { sendCancellation(deletion.Event, recipient) })
	}
	ctx.JSON(http.StatusOK, gin.H{"success": true, "emails": len(deletion.Recipients)})
}

// cancellationSlots limits how many people are emailed at once, so that a popular event
// doesn't overwhelm the mail server, but one slow email doesn't hold up all the others.
var cancellationSlots = make(chan struct{}, 4)

func sendCancellation(event *models.Event, to models.Recipient) {
	cancellationSlots <- struct{}{}
	defer func() { <-cancellationSlots }()
	err := email.SendWithRetries(func() error {
		return email.SendEventCancelled(to.Email, to.Name, event.Sport, event.Name, event.LocalStartTime())
	})
	if err != nil {
		log.Printf("failed to email user %d that %s %d was cancelled: %s", to.UserID, event.Sport, event.ID, email.FailureReason(err, to.Email))
	}
}

func adminPutGPX(ctx *gin.Context) {
	saveGPX(ctx, ctx.MustGet("event").(*models.Event), ctx.MustGet("user").(*models.User))
}

func adminDeleteGPX(ctx *gin.Context) {
	ride := ctx.MustGet("event").(*models.Event)
	if !replaceRoute(ctx, ctx.MustGet("user").(*models.User), ride.ID, "", nil, 0) {
		return
	}
	ctx.JSON(http.StatusOK, gin.H{"success": true})
}
