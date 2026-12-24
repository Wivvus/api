package events

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/Wivvus/api/internal/metrics"
	"github.com/Wivvus/api/internal/middleware"
	"github.com/Wivvus/api/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func ConfigureRouter(r *gin.Engine) {
	r.POST("/run", middleware.AuthRequired(), create)
	r.GET("/runs", list)
	r.GET("/run/:id", get)
	r.PUT("/run/:id", middleware.AuthRequired(), update)
	r.DELETE("/run/:id", middleware.AuthRequired(), delete)
	r.GET("/run/:id/attendees", middleware.AuthRequired(), attendees)
	r.POST("/run/:id/attend", middleware.AuthRequired(), attend)
	r.DELETE("/run/:id/attend", middleware.AuthRequired(), drop)
}

func create(ctx *gin.Context) {
	user := ctx.MustGet("user").(*models.User)

	var body struct {
		models.Event
		Options        []string `json:"options"`
		StartTimeLocal string   `json:"start_time_local"`
		CreationKey    *string  `json:"creation_key"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if err := body.Event.ResolveTime(body.StartTimeLocal); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Always create a new event: a client-supplied ID would update an existing one.
	body.Event.Model = gorm.Model{}
	if err := models.ValidateEvent(&body.Event); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if err := models.ValidateCreationKey(body.CreationKey); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	body.Event.CreatorUserID = user.ID
	body.Event.CreationKey = body.CreationKey

	er := models.EventRepo{}
	created, err := er.CreateRun(&body.Event, body.Options)
	var repeatErr models.RepeatError
	if errors.As(err, &repeatErr) {
		ctx.JSON(http.StatusConflict, gin.H{"error": repeatErr.Error()})
		return
	}
	if err != nil {
		log.Printf("failed to create run for user %d: %v", user.ID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save run"})
		return
	}
	if created {
		metrics.EventCreated(user.ID, body.Event.ID)
	}

	ctx.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "event received succesfully",
		"event":   body.Event.ToAPI(),
	})
}

func get(ctx *gin.Context) {
	event := middleware.FindEvent(ctx)
	if event == nil {
		return
	}
	ctx.JSON(http.StatusOK, event.ToAPI())
}

func update(ctx *gin.Context) {
	user := ctx.MustGet("user").(*models.User)

	existing := middleware.FindEvent(ctx)
	if existing == nil {
		return
	}
	if existing.CreatorUserID != user.ID {
		ctx.JSON(http.StatusForbidden, gin.H{"error": "not the event creator"})
		return
	}
	if !existing.StartTime.IsZero() && existing.StartTime.Before(time.Now()) {
		ctx.JSON(http.StatusForbidden, gin.H{"error": "this run has already taken place"})
		return
	}

	var body struct {
		models.Event
		Options        []string `json:"options"`
		StartTimeLocal string   `json:"start_time_local"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if err := body.Event.ResolveTime(body.StartTimeLocal); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if err := models.ValidateEvent(&body.Event); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	body.Event.Model = existing.Model
	body.Event.CreatorUserID = existing.CreatorUserID
	er := models.EventRepo{}
	if err := er.UpdateRun(&body.Event, body.Options); errors.Is(err, gorm.ErrRecordNotFound) {
		ctx.JSON(http.StatusNotFound, gin.H{"error": "event not found"})
		return
	} else if err != nil {
		log.Printf("failed to update run %d: %v", existing.ID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save run"})
		return
	}

	ctx.JSON(http.StatusOK, body.Event.ToAPI())
}

func delete(ctx *gin.Context) {
	user := ctx.MustGet("user").(*models.User)

	existing := middleware.FindEvent(ctx)
	if existing == nil {
		return
	}
	if existing.CreatorUserID != user.ID {
		ctx.JSON(http.StatusForbidden, gin.H{"error": "not the event creator"})
		return
	}
	if !existing.StartTime.IsZero() && existing.StartTime.Before(time.Now()) {
		ctx.JSON(http.StatusForbidden, gin.H{"error": "this run has already taken place"})
		return
	}

	er := models.EventRepo{}
	if err := er.DeleteByID(ctx.Param("id")); err != nil {
		log.Printf("failed to delete event %d: %v", existing.ID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete run"})
		return
	}
	ctx.JSON(http.StatusOK, gin.H{"success": true})
}

func attendees(ctx *gin.Context) {
	user := ctx.MustGet("user").(*models.User)
	event := middleware.FindEvent(ctx)
	if event == nil {
		return
	}
	ar := models.AttendanceRepo{}
	ctx.JSON(http.StatusOK, models.AttendeesResponse{
		Attendees:   ar.AttendeesForEvent(event.ID),
		IsAttending: ar.IsAttending(event.ID, user.ID),
		MyOptionID:  ar.MyOptionID(event.ID, user.ID),
	})
}

func attend(ctx *gin.Context) {
	user := ctx.MustGet("user").(*models.User)
	event := middleware.FindEvent(ctx)
	if event == nil {
		return
	}
	if !event.StartTime.IsZero() && event.StartTime.Before(time.Now()) {
		ctx.JSON(http.StatusForbidden, gin.H{"error": "this run has already taken place"})
		return
	}

	var body struct {
		OptionID *uint `json:"option_id"`
	}
	ctx.ShouldBindJSON(&body)

	ar := models.AttendanceRepo{}
	if err := ar.Attend(event.ID, user.ID, body.OptionID); err != nil {
		log.Printf("failed to attend event %d for user %d: %v", event.ID, user.ID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to attend run"})
		return
	}
	ctx.JSON(http.StatusOK, gin.H{"success": true})
}

func drop(ctx *gin.Context) {
	user := ctx.MustGet("user").(*models.User)
	event := middleware.FindEvent(ctx)
	if event == nil {
		return
	}
	if !event.StartTime.IsZero() && event.StartTime.Before(time.Now()) {
		ctx.JSON(http.StatusForbidden, gin.H{"error": "this run has already taken place"})
		return
	}
	ar := models.AttendanceRepo{}
	if err := ar.Drop(event.ID, user.ID); err != nil {
		log.Printf("failed to drop event %d for user %d: %v", event.ID, user.ID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to drop run"})
		return
	}
	ctx.JSON(http.StatusOK, gin.H{"success": true})
}

func parseFilters(ctx *gin.Context) models.Filters {
	f := models.Filters{}
	if v, err := strconv.ParseFloat(ctx.Query("min_pace"), 64); err == nil {
		f.MinPace = v
	}
	if v, err := strconv.ParseFloat(ctx.Query("max_pace"), 64); err == nil {
		f.MaxPace = v
	}
	if v, err := strconv.ParseFloat(ctx.Query("min_length"), 64); err == nil {
		f.MinLength = v
	}
	if v, err := strconv.ParseFloat(ctx.Query("max_length"), 64); err == nil {
		f.MaxLength = v
	}
	if v, err := time.Parse("2006-01-02", ctx.Query("date_from")); err == nil {
		f.DateFrom = &v
	}
	return f
}

func list(ctx *gin.Context) {
	er := models.EventRepo{}
	f := parseFilters(ctx)

	latMin, errA := strconv.ParseFloat(ctx.Query("lat_min"), 64)
	latMax, errB := strconv.ParseFloat(ctx.Query("lat_max"), 64)
	lngMin, errC := strconv.ParseFloat(ctx.Query("lng_min"), 64)
	lngMax, errD := strconv.ParseFloat(ctx.Query("lng_max"), 64)

	var events models.Events
	var err error
	if errA == nil && errB == nil && errC == nil && errD == nil {
		bbox := models.BoundingBox{LatMin: latMin, LatMax: latMax, LngMin: lngMin, LngMax: lngMax}
		events, err = er.AllInBounds(bbox, f)
	} else {
		events, err = er.All(f)
	}
	if err != nil {
		log.Printf("failed to list runs: %v", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load runs"})
		return
	}

	ctx.JSON(http.StatusOK, events.ToAPI())
}
