package events

import (
	"errors"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Wivvus/api/internal/gpx"
	"github.com/Wivvus/api/internal/models"
	"github.com/Wivvus/api/internal/storage"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	maxGPXSize     = 5 << 20
	maxGPXFormSize = maxGPXSize + 64<<10 // leaves room for the rest of the form
)

// gpxParseSlots limits how many files are parsed at once, as each can take up to
// about 100 MB of memory. Requests wait up to gpxParseWait for their turn.
var (
	gpxParseSlots = make(chan struct{}, 2)
	gpxParseWait  = 20 * time.Second
)

type gpxResponse struct {
	DistanceKm     float64      `json:"distance_km"`
	ElevationGainM float64      `json:"elevation_gain_m"`
	Polyline       gpx.Polyline `json:"polyline"`
}

func newGPXResponse(route *gpx.Route) gpxResponse {
	return gpxResponse{
		DistanceKm:     route.DistanceKm,
		ElevationGainM: route.ElevationGainM,
		Polyline:       route.Polyline,
	}
}

// receiveGPX saves the file in the request's "gpx" form field to a temporary file,
// so that uploads take up little memory however many there are and however slow
// their clients. The caller must close the file. If it is nil, an error response
// has already been sent.
func receiveGPX(ctx *gin.Context) *os.File {
	// The file is deleted straight away, but can be used until it is closed. That
	// way it is never left behind, whatever happens.
	file, err := os.CreateTemp("", "gpx-*")
	if err == nil {
		err = os.Remove(file.Name())
	}
	if err != nil {
		log.Printf("failed to create a temporary GPX file: %v", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read GPX file"})
		return nil
	}

	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, maxGPXFormSize)
	contentType, size, err := copyGPX(file, ctx.Request)
	var (
		tooLarge  *http.MaxBytesError
		fileError *fs.PathError
	)
	switch {
	case errors.As(err, &tooLarge) || size > maxGPXSize:
		ctx.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "GPX file must be 5 MB or smaller"})
	case errors.As(err, &fileError):
		log.Printf("failed to save an uploaded GPX file: %v", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read GPX file"})
	case err != nil:
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "GPX file is required"})
	case !maybeGPX(contentType):
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "file must be a GPX file"})
	default:
		return file
	}
	file.Close()
	return nil
}

// copyGPX copies the first file in the request's "gpx" form field, and returns its
// type and size. It reads the whole request, because Go only notices that a client
// has disconnected after that.
func copyGPX(file *os.File, req *http.Request) (contentType string, size int64, err error) {
	form, err := req.MultipartReader()
	if err != nil {
		return "", 0, err
	}
	found := false
	for {
		part, err := form.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", 0, err
		}
		if found || part.FormName() != "gpx" || part.FileName() == "" {
			continue
		}
		found = true
		contentType = part.Header.Get("Content-Type")
		if size, err = io.Copy(file, part); err != nil {
			return "", 0, err
		}
	}
	if !found {
		return "", 0, http.ErrMissingFile
	}
	_, err = io.Copy(io.Discard, req.Body)
	return contentType, size, err
}

// readGPX parses an uploaded GPX file once it is its turn. If it returns nil, an
// error response has already been sent.
func readGPX(ctx *gin.Context, file *os.File) *gpx.Route {
	timeout := time.NewTimer(gpxParseWait)
	defer timeout.Stop()
	select {
	case gpxParseSlots <- struct{}{}:
		defer func() { <-gpxParseSlots }()
	case <-ctx.Request.Context().Done(): // the client has gone, so nobody sees the response
		ctx.Status(http.StatusServiceUnavailable)
		return nil
	case <-timeout.C:
		ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "too many GPX files are being read, please try again in a minute"})
		return nil
	}

	if _, err := file.Seek(0, io.SeekStart); err != nil {
		log.Printf("failed to read an uploaded GPX file: %v", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read GPX file"})
		return nil
	}
	route, err := gpx.Parse(file)
	if err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return nil
	}
	return route
}

// maybeGPX rejects files that are clearly something else, such as photos. Browsers
// rarely know the type of a GPX file, so only parsing it can really tell.
func maybeGPX(contentType string) bool {
	if contentType == "" {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && (mediaType == "application/octet-stream" ||
		strings.HasPrefix(mediaType, "text/") ||
		strings.Contains(mediaType, "xml") ||
		strings.Contains(mediaType, "gpx"))
}

// parseGPX summarises a GPX file without storing it, so that a form can be filled
// in before its ride exists.
func parseGPX(ctx *gin.Context) {
	file := receiveGPX(ctx)
	if file == nil {
		return
	}
	defer file.Close()
	if route := readGPX(ctx, file); route != nil {
		ctx.JSON(http.StatusOK, newGPXResponse(route))
	}
}

// isCreator sends an error response and returns false if the ride isn't the user's.
func isCreator(ctx *gin.Context, ride *models.Event) bool {
	if ride.CreatorUserID != ctx.MustGet("user").(*models.User).ID {
		ctx.JSON(http.StatusForbidden, gin.H{"error": "not the event creator"})
		return false
	}
	return true
}

// putGPX adds or replaces the ride's GPX file. The new file is stored before the
// ride refers to it, and the old one is deleted after, so that the ride never
// refers to a missing file. If the route is removed in the meantime, it stays removed.
func putGPX(ctx *gin.Context) {
	ride := ctx.MustGet("event").(*models.Event)
	if !isCreator(ctx, ride) || rejectPast(ctx, ride) {
		return
	}
	saveGPX(ctx, ride, nil)
}

// saveGPX does the work of putGPX once the user is known to be allowed to do it. admin is
// only set if that is because they are an admin, as in replaceRoute.
func saveGPX(ctx *gin.Context, ride *models.Event, admin *models.User) {
	rr := models.RideDetailsRepo{}
	removals, err := rr.RouteRemovals(ride.ID)
	if err != nil {
		log.Printf("failed to load the GPX route removals of ride %d: %v", ride.ID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save GPX file"})
		return
	}
	file := receiveGPX(ctx)
	if file == nil {
		return
	}
	defer file.Close()
	route := readGPX(ctx, file)
	if route == nil {
		return
	}

	_, err = file.Seek(0, io.SeekStart)
	key := ""
	if err == nil {
		key, err = storage.UploadGPX(file)
	}
	if err != nil {
		log.Printf("failed to store the GPX file for ride %d: %v", ride.ID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save GPX file"})
		return
	}
	if !replaceRoute(ctx, admin, ride.ID, key, route.Polyline, removals) {
		return
	}
	ctx.JSON(http.StatusOK, newGPXResponse(route))
}

// deleteGPX also works after the ride has taken place, unlike other changes,
// because the route can show where someone lives.
func deleteGPX(ctx *gin.Context) {
	ride := ctx.MustGet("event").(*models.Event)
	if !isCreator(ctx, ride) || !replaceRoute(ctx, nil, ride.ID, "", nil, 0) {
		return
	}
	ctx.JSON(http.StatusOK, gin.H{"success": true})
}

// replaceRoute saves the ride's new GPX file, or none if the key is empty, and
// deletes the file that is no longer used. removals is only needed for a new file, as
// in models.RideDetailsRepo.ReplaceRoute. If it returns false, an error response has
// already been sent. admin is set if they are making the change as an admin, to record it.
func replaceRoute(ctx *gin.Context, admin *models.User, rideID uint, key string, polyline gpx.Polyline, removals int) bool {
	rr := models.RideDetailsRepo{}
	var oldKey string
	var err error
	if admin != nil {
		oldKey, err = rr.ReplaceRouteAsAdmin(admin, rideID, key, polyline, removals)
	} else {
		oldKey, err = rr.ReplaceRoute(rideID, key, polyline, removals)
	}
	notFound := errors.Is(err, gorm.ErrRecordNotFound)
	removed := errors.Is(err, models.ErrRouteRemoved)
	if err != nil && key != "" {
		// If the connection was lost, the change may have been saved even so.
		saved, checkErr := false, error(nil)
		if !notFound && !removed {
			saved, checkErr = rr.HasRoute(rideID, key)
		}
		switch {
		case checkErr != nil:
			log.Printf("kept GPX file %s, as ride %d may be using it: %v", key, rideID, checkErr)
		case saved:
			err = nil
		default:
			storage.DeleteGPX(key)
		}
	}
	if notFound {
		ctx.JSON(http.StatusNotFound, gin.H{"error": "event not found"})
		return false
	}
	if removed {
		ctx.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return false
	}
	if err != nil {
		log.Printf("failed to save the GPX route for ride %d: %v", rideID, err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save GPX file"})
		return false
	}
	if oldKey != "" {
		storage.DeleteGPX(oldKey)
	}
	return true
}
