package events

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/Wivvus/api/internal/metrics"
	"github.com/Wivvus/api/internal/middleware"
	"github.com/Wivvus/api/internal/models"
	"github.com/Wivvus/api/internal/storage"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func ConfigureRouter(r *gin.Engine) {
	for _, sport := range models.Sports {
		path := "/" + sport
		event := middleware.EventRequired(sport)
		r.POST(path, middleware.AuthRequired(), func(ctx *gin.Context) { create(ctx, sport) })
		r.GET(path+"/:id", event, get)
		r.PUT(path+"/:id", middleware.AuthRequired(), event, update)
		r.DELETE(path+"/:id", middleware.AuthRequired(), event, delete)
		r.GET(path+"/:id/attendees", middleware.AuthRequired(), event, attendees)
		r.POST(path+"/:id/attend", middleware.AuthRequired(), event, attend)
		r.DELETE(path+"/:id/attend", middleware.AuthRequired(), event, drop)
	}
	ride := middleware.EventRequired(models.SportRide)
	r.POST("/gpx/parse", middleware.AuthRequired(), parseGPX)
	r.PUT("/ride/:id/gpx", middleware.AuthRequired(), ride, putGPX)
	r.DELETE("/ride/:id/gpx", middleware.AuthRequired(), ride, deleteGPX)
	r.GET("/runs", func(ctx *gin.Context) { list(ctx, models.SportRun) })
	r.GET("/rides", func(ctx *gin.Context) { list(ctx, models.SportRide) })
	r.GET("/events", listAll)
}

type eventBody struct {
	models.Event
	Ride *models.RideDetails `json:"ride"` // rides only
	// PadelJSON is only read for padel, so that it can't make another sport's request invalid.
	PadelJSON      json.RawMessage      `json:"padel"`
	Padel          *models.PadelDetails `json:"-"` // padel only
	StartTimeLocal string               `json:"start_time_local"`
	CreationKey    *string              `json:"creation_key"` // only used when creating
	// SignUpOptions are ignored if there are options as well: websites from before Wivvus/web#82
	// always send those, and send back everything else that a response has, even if they don't know it.
	SignUpOptions json.RawMessage `json:"sign_up_options"`
	Options       json.RawMessage `json:"options"`       // only for those websites
	MaxAttendees  maxAttendees    `json:"max_attendees"` // only for those websites
	signUp        models.SignUp
}

func (b *eventBody) details() models.SportDetails {
	return models.SportDetails{Ride: b.Ride, Padel: b.Padel}
}

// maxAttendees tells a missing value from null, which removes the limit.
type maxAttendees struct {
	sent  bool
	value *int
}

func (m *maxAttendees) UnmarshalJSON(data []byte) error {
	*m = maxAttendees{sent: true}
	if json.Unmarshal(data, &m.value) != nil {
		return models.ErrInvalidMaxAttendees
	}
	return nil
}

// bindEvent reads and validates an event of the given sport from the request.
// If it returns nil, an error response has already been sent.
func bindEvent(ctx *gin.Context, sport string) *eventBody {
	body := readEvent(ctx, sport)
	if body == nil {
		return nil
	}
	if err := models.ValidateEvent(&body.Event, body.details(), body.signUp); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return nil
	}
	return body
}

// readEvent does the same as bindEvent, but leaves the validation to the caller.
func readEvent(ctx *gin.Context, sport string) *eventBody {
	body := &eventBody{}
	if err := ctx.ShouldBindJSON(body); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return nil
	}

	if err := body.Event.ResolveTime(body.StartTimeLocal); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return nil
	}

	// Never trust a client-supplied ID: it could refer to someone else's event.
	body.Event.Model = gorm.Model{}
	body.Event.Sport = sport
	if sport != models.SportRun {
		// Pace only applies to runs.
		body.Event.PaceMinKm = 0
		body.Event.AllPaces = false
	}
	if sport != models.SportRide {
		body.Ride = nil
	}
	if sport == models.SportPadel {
		body.Event.DistanceKm = 0
		if len(body.PadelJSON) > 0 {
			if err := json.Unmarshal(body.PadelJSON, &body.Padel); err != nil {
				ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return nil
			}
		}
	}
	if err := body.readSignUp(sport); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return nil
	}
	return body
}

func (b *eventBody) readSignUp(sport string) (err error) {
	if b.SignUpOptions != nil && b.Options == nil {
		b.signUp.Options, err = models.ReadSignUpOptions(b.SignUpOptions, sport)
		return err
	}

	b.Event.MaxAttendees = b.MaxAttendees.value
	b.signUp.Legacy.KeepMax = !b.MaxAttendees.sent
	if b.Options != nil {
		if err := json.Unmarshal(b.Options, &b.signUp.Legacy.Texts); err != nil {
			return err
		}
	}
	if b.Padel != nil {
		var sent struct {
			PricePerPlayer json.RawMessage `json:"price_per_player"`
		}
		if json.Unmarshal(b.PadelJSON, &sent) != nil || sent.PricePerPlayer == nil {
			return models.ErrPadelNoPrice
		}
	}
	return nil
}

// refuseOptions sends an error response and returns true if the error is about the options.
func refuseOptions(ctx *gin.Context, err error) bool {
	switch {
	case errors.Is(err, models.ErrUnknownOption):
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, models.ErrOptionsPerOption):
		ctx.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	default:
		return false
	}
	return true
}

// rejectPast sends an error response and returns true if the event has already
// taken place.
func rejectPast(ctx *gin.Context, event *models.Event) bool {
	if event.StartTime.IsZero() || !event.StartTime.Before(time.Now()) {
		return false
	}
	ctx.JSON(http.StatusForbidden, gin.H{"error": "this " + models.EventNoun(event.Sport) + " has already taken place"})
	return true
}

func create(ctx *gin.Context, sport string) {
	user := ctx.MustGet("user").(*models.User)

	body := bindEvent(ctx, sport)
	if body == nil {
		return
	}
	if err := models.ValidateCreationKey(body.CreationKey); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	body.Event.CreatorUserID = user.ID
	body.Event.CreationKey = body.CreationKey

	er := models.EventRepo{}
	answer, created, err := er.Create(&body.Event, body.details(), body.signUp)
	var repeatErr models.RepeatError
	if errors.As(err, &repeatErr) {
		ctx.JSON(http.StatusConflict, gin.H{"error": repeatErr.Error()})
		return
	}
	if errors.Is(err, models.ErrUserDeleted) {
		ctx.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
		return
	}
	if refuseOptions(ctx, err) {
		return
	}
	if err != nil {
		log.Printf("failed to create %s for user %d: %v", sport, user.ID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save " + models.EventNoun(sport)})
		return
	}
	if created {
		metrics.EventCreated(user.ID, body.Event.ID, sport)
	}

	ctx.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "event received succesfully",
		"event":   answer,
	})
}

func get(ctx *gin.Context) {
	event := ctx.MustGet("event").(*models.Event)
	answer, err := event.ToAPI()
	if err != nil {
		log.Printf("failed to load %s %d: %v", event.Sport, event.ID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load " + models.EventNoun(event.Sport)})
		return
	}
	ctx.JSON(http.StatusOK, answer)
}

func update(ctx *gin.Context) {
	user := ctx.MustGet("user").(*models.User)
	existing := ctx.MustGet("event").(*models.Event)

	if existing.CreatorUserID != user.ID {
		ctx.JSON(http.StatusForbidden, gin.H{"error": "not the event creator"})
		return
	}
	if rejectPast(ctx, existing) {
		return
	}

	body := bindEvent(ctx, existing.Sport)
	if body == nil {
		return
	}
	body.Event.Model = existing.Model
	body.Event.CreatorUserID = existing.CreatorUserID

	er := models.EventRepo{}
	answer, err := er.Update(&body.Event, body.details(), body.signUp)
	respondToUpdate(ctx, &body.Event, answer, err)
}

func respondToUpdate(ctx *gin.Context, event *models.Event, answer *models.EventAPIDecorator, err error) {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		ctx.JSON(http.StatusNotFound, gin.H{"error": "event not found"})
		return
	}
	if refuseOptions(ctx, err) {
		return
	}
	if err != nil {
		log.Printf("failed to update %s %d: %v", event.Sport, event.ID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save " + models.EventNoun(event.Sport)})
		return
	}
	ctx.JSON(http.StatusOK, answer)
}

func delete(ctx *gin.Context) {
	user := ctx.MustGet("user").(*models.User)
	existing := ctx.MustGet("event").(*models.Event)

	if existing.CreatorUserID != user.ID {
		ctx.JSON(http.StatusForbidden, gin.H{"error": "not the event creator"})
		return
	}
	if rejectPast(ctx, existing) {
		return
	}

	er := models.EventRepo{}
	gpxKeys, err := er.DeleteByID(strconv.FormatUint(uint64(existing.ID), 10))
	if err != nil {
		log.Printf("failed to delete event %d: %v", existing.ID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete " + models.EventNoun(existing.Sport)})
		return
	}
	storage.DeleteGPX(gpxKeys...)
	ctx.JSON(http.StatusOK, gin.H{"success": true})
}

func attendees(ctx *gin.Context) {
	user := ctx.MustGet("user").(*models.User)
	event := ctx.MustGet("event").(*models.Event)
	ar := models.AttendanceRepo{}
	answer, err := ar.ForEvent(event, user.ID)
	if err != nil {
		log.Printf("failed to load who attends event %d: %v", event.ID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load who attends"})
		return
	}
	ctx.JSON(http.StatusOK, answer)
}

func attend(ctx *gin.Context) {
	user := ctx.MustGet("user").(*models.User)
	event := ctx.MustGet("event").(*models.Event)
	if rejectPast(ctx, event) {
		return
	}

	var body struct {
		OptionID *uint `json:"option_id"`
	}
	// No body at all is the same as no option.
	if err := ctx.ShouldBindJSON(&body); err != nil && !errors.Is(err, io.EOF) {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "the option must be the ID of one of the options, or empty"})
		return
	}

	ar := models.AttendanceRepo{}
	// Attending again only changes the chosen option.
	alreadyAttending := ar.IsAttending(event.ID, user.ID)
	var full models.FullError
	if err := ar.Attend(event.ID, user.ID, body.OptionID); errors.Is(err, gorm.ErrRecordNotFound) {
		ctx.JSON(http.StatusNotFound, gin.H{"error": "event not found"})
		return
	} else if errors.As(err, &full) {
		ctx.JSON(http.StatusConflict, gin.H{"error": full.Error()})
		return
	} else if errors.Is(err, models.ErrOptionGone) {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	} else if errors.Is(err, models.ErrUserDeleted) {
		ctx.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
		return
	} else if err != nil {
		log.Printf("failed to attend event %d for user %d: %v", event.ID, user.ID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to attend " + models.EventNoun(event.Sport)})
		return
	}
	if !alreadyAttending {
		metrics.EventAttended(user.ID, event.ID, event.Sport)
	}
	ctx.JSON(http.StatusOK, gin.H{"success": true})
}

func drop(ctx *gin.Context) {
	user := ctx.MustGet("user").(*models.User)
	event := ctx.MustGet("event").(*models.Event)
	if rejectPast(ctx, event) {
		return
	}
	ar := models.AttendanceRepo{}
	if err := ar.Drop(event.ID, user.ID); err != nil {
		log.Printf("failed to drop event %d for user %d: %v", event.ID, user.ID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to drop " + models.EventNoun(event.Sport)})
		return
	}
	ctx.JSON(http.StatusOK, gin.H{"success": true})
}

// parseFilters reads the listing filters that apply to the given sport, or to
// all sports if it is empty. Filters for another sport are ignored.
func parseFilters(ctx *gin.Context, sport string) (models.Filters, error) {
	f := models.Filters{Sport: sport}
	includes := func(s string) bool { return sport == "" || sport == s }
	if includes(models.SportRun) {
		if v, err := strconv.ParseFloat(ctx.Query("min_pace"), 64); err == nil {
			f.MinPace = v
		}
		if v, err := strconv.ParseFloat(ctx.Query("max_pace"), 64); err == nil {
			f.MaxPace = v
		}
	}
	if includes(models.SportRide) {
		if v, err := strconv.ParseFloat(ctx.Query("min_speed"), 64); err == nil {
			f.MinSpeed = v
		}
		if v, err := strconv.ParseFloat(ctx.Query("max_speed"), 64); err == nil {
			f.MaxSpeed = v
		}
		f.RideType = ctx.Query("ride_type")
		if f.RideType != "" && !models.IsRideType(f.RideType) {
			return f, errors.New("ride_type must be one of road, gravel, mtb, social, commute")
		}
	}
	if includes(models.SportPadel) {
		if level := ctx.Query("level"); level != "" {
			v, err := strconv.ParseFloat(level, 64)
			if err != nil || !models.IsPadelLevel(v) {
				return f, errors.New("level must be a number from 1.0 to 7.0, with at most one decimal")
			}
			f.Level = v
		}
	}
	if sport != models.SportPadel {
		if v, err := strconv.ParseFloat(ctx.Query("min_length"), 64); err == nil {
			f.MinLength = v
		}
		if v, err := strconv.ParseFloat(ctx.Query("max_length"), 64); err == nil {
			f.MaxLength = v
		}
	}
	if v, err := time.Parse("2006-01-02", ctx.Query("date_from")); err == nil {
		f.DateFrom = &v
	}
	return f, nil
}

// listAll lists every sport, or the one given in the sport query parameter.
func listAll(ctx *gin.Context) {
	switch sport := ctx.Query("sport"); {
	case sport == "" || sport == "all":
		list(ctx, "")
	case slices.Contains(models.Sports, sport):
		list(ctx, sport)
	default:
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "sport must be one of all, " + models.SportNames})
	}
}

// list lists upcoming events of the given sport, or of all sports if it is empty.
func list(ctx *gin.Context, sport string) {
	er := models.EventRepo{}
	f, err := parseFilters(ctx, sport)
	if err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	latMin, errA := strconv.ParseFloat(ctx.Query("lat_min"), 64)
	latMax, errB := strconv.ParseFloat(ctx.Query("lat_max"), 64)
	lngMin, errC := strconv.ParseFloat(ctx.Query("lng_min"), 64)
	lngMax, errD := strconv.ParseFloat(ctx.Query("lng_max"), 64)

	var events models.Events
	if errA == nil && errB == nil && errC == nil && errD == nil {
		bbox := models.BoundingBox{LatMin: latMin, LatMax: latMax, LngMin: lngMin, LngMax: lngMax}
		events, err = er.AllInBounds(bbox, f)
	} else {
		events, err = er.All(f)
	}
	var answer []*models.EventAPIDecorator
	if err == nil {
		answer, err = events.ToAPI()
	}
	if err != nil {
		what := "events"
		if sport != "" {
			what = models.EventNoun(sport) + "s"
		}
		log.Printf("failed to list %s: %v", what, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load " + what})
		return
	}

	ctx.JSON(http.StatusOK, answer)
}
