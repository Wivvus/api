# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Git workflow

You may commit and push without asking for confirmation once the work is finished and the build and tests pass. Summarise what was done afterwards. Pushing to `main` deploys to the live site, so only push shippable work there. Never force-push without asking.

## Repositories

This project spans two repos that are developed together:
- **`/Wivvus/api`** — Go/Gin backend (this repo)
- **`/Wivvus/web`** — Angular 17 frontend (`/home/phil/proyectos/src/github.com/Wivvus/web`)

Issues and tasks are tracked in the **[Run Wivvus](https://github.com/orgs/Wivvus/projects/2)** GitHub project.

## Commands

### Running the API
```bash
# Load env vars and run:
source wivvus.env && go run cmd/api/main.go

# Build then run:
go build -o /tmp/wivvus-api ./cmd/api/ && source wivvus.env && /tmp/wivvus-api

# Build check only:
go build ./...

# Tests. Those that need a real Postgres are skipped unless TEST_PG_DSN is set;
# use a local database, in which each test creates and deletes its own schema:
go test ./...
TEST_PG_DSN="host=localhost user=postgres password=mypassword dbname=wivvus sslmode=disable" go test ./...

# Start Postgres via podman (if not already running):
make start-postgres
```

### Git remotes
Both repos use `upstream` as the remote name → `git push upstream main`

## Architecture

**Entry point:** `cmd/api/main.go` — initialises auth, JWT, DB, metrics, reminder scheduler, address lookups, then starts Gin on `:8080` (or `PORT`). On SIGTERM or SIGINT, `server.Serve` finishes the running requests and then the emails given to `email.InBackground`, for at most 90 seconds in total; App Platform kills the process after 120. The process must get the signal itself, so don't start it with `go run` where it matters. Keep `cmd/api` to this one file, apart from tests: it can be started with `go run cmd/api/main.go`, which compiles nothing else in the folder.

**Package layout under `internal/`:**

| Package | Responsibility |
|---------|---------------|
| `app/` | Wires together sub-routers from `auth`, `events`, `ratings`, and has the `/admin` group |
| `app/auth/` | `/auth/*` and `/user/*` routes — registration, login, Google OAuth, avatar upload, password management |
| `app/events/` | `/run/*`, `/ride/*`, `/padel/*` and `/events` routes — CRUD, attend/drop, attendees list. `admin.go` has the admin routes for events, and `admin_users.go` those for users |
| `app/ratings/` | `/event/:id/rate`, `/event/:id/ratings`, `/user/:id/ratings` |
| `models/` | GORM models + repo structs. `ConnectDB` runs `AutoMigrate`. Single package-level `db *gorm.DB` shared by all repos. |
| `middleware/` | `AuthRequired()` — verifies local JWT or Google OIDC token; sets `"user"` in gin context. `AdminRequired()` — goes after it on every admin route. `InitAuth` must be called at startup with `GOOGLE_OAUTH_CLIENT_ID`. |
| `tokens/` | HS256 JWT sign/verify, 30-day expiry |
| `gpx/` | Reads uploaded GPX files: distance, elevation gain and a simplified polyline |
| `storage/` | DigitalOcean Spaces (S3-compatible) for avatars (public) and rides' GPX files (private). Google avatars are lazily copied to Spaces on first authenticated request. |
| `reminders/` | Background goroutine sending email reminders 12 hours before events and rating-request emails 12 hours after |
| `geocoder/` | Background goroutine looking up the addresses of upcoming events' pins, one a minute |
| `email/` | Transactional email sending. Requests send with `InBackground`, which a shutdown waits for, and `SendWithRetries` |
| `server/` | `Serve` answers requests until the process is told to stop, then shuts down |
| `dbtest/` | Stand-in databases for tests, used with `models.UseDB` |
| `metrics/` | PostHog server-side event tracking |

**Models pattern:**
- Each domain type (`Event`, `User`, `Attendance`, `Rating`, etc.) has a `*Repo` struct with methods that accept/return plain structs
- `ToAPI()` methods produce API-safe decorator structs (e.g. `EventAPIDecorator`) that join related data — creator name/avatar, attendee count, creator rating, sign-up options
- Never expose GORM model fields (like `DeletedAt`) directly in API responses

**Auth flow:**
- Only the `Authorization` header counts. The web app keeps the login in a cookie for wivvus.com and its subdomains, which browsers can send here too: never accept it, as other websites could then make requests as the user
- Two token types share `AuthRequired()`: local JWT (`X-Auth-Provider: local` header) and Google OIDC tokens
- Google tokens are verified via `go-oidc` against `accounts.google.com`; the `verifier` is initialised once at startup
- Google OAuth2 code exchange: `POST /auth/google/code` with `{code, redirect_uri}` — exchanges for id_token then verifies it
- On first Google login after using a profile picture URL, the avatar is asynchronously copied to DO Spaces
- A Google account whose email address Google hasn't confirmed can't sign in
- The name of a Google account is only used for a new user. After that the stored name counts, also in the token, as an admin may have changed it

**Admin access:**
- Admins are the accounts with an email address in `ADMIN_EMAILS`, if it is confirmed (`User.EmailConfirmed`)
- `middleware.IsAdmin` is the only check. `/user/profile` uses it for `role` (`admin` or `user`), and `AdminRequired()` for the admin routes, always after `AuthRequired()`. Every admin route goes in the one `/admin` group in `app.ConfigureRouter`
- It uses the user in the database and the current setting on each request. Never put the role in a login token
- An account that is linked to Google counts from the next sign-in with Google after the API knows about confirmed addresses, and for as long as the address of the Google account is the one stored here. Setting a password doesn't change that

**Sports:** `run`, `ride` and `padel` (`models.Sports`), decided by the route.
- What only one sport has is in its own table and in an object with the name of the sport, in requests and responses: `ride` (`ride_details`) and `padel` (`padel_details`). `models.SportDetails` carries both. "Not a ride" doesn't mean a run: name the sport that something is for
- `padel` has these fields. A request that leaves out `all_levels` or `court_booked` is refused, never taken as no or as null. Values that don't apply are ignored and emptied, whatever they are. Padel has no distance, pace or GPX route
  - `all_levels`, or else `level_min` and `level_max`, from 1.0 to 7.0 with at most one decimal
  - `duration_minutes`, from 30 to 480
  - `court_booked`, and if so `court_venue` (where, required) and `court_name` (which court, optional)
  - `currency` (`padelCurrencies`), of the prices of all sign-up options. It is required if any of them has a price, and emptied otherwise
  - Levels and prices are numeric columns, so that they are exact. More decimals are refused, not rounded
- `GET /events` lists all sports, or the one in `sport`. `/runs` and `/rides` do the same for theirs. A filter only affects the sports that it applies to, and is ignored for the others: `min_pace` and `max_pace` runs, `min_speed`, `max_speed` and `ride_type` rides, `min_length` and `max_length` both of those, and `level` padel. The level is one number, which matches the events whose range includes it and those for all levels
- Error texts name an event with `models.EventNoun`

**Managing events as an admin** (`app/events/admin.go`, `models/admin_event.go`):
- `GET /admin/events` lists all events in pages, with `q`, `sport`, `date_from`, `date_to`, `page` and `per_page`. Dates are days on the event's own calendar. It must not return email addresses. `organiser` and `attendee` take a user's ID; `attendee` leaves out the events that they organise themselves
- `PUT` and `DELETE /admin/run/:id`, `/admin/ride/:id` and `/admin/padel/:id`, and `PUT` and `DELETE /admin/ride/:id/gpx`, also work for past events. The ordinary routes are only for the organiser, also when an admin uses them
- An edit can't change the organiser, sport or ID, and the start time must be in the future unless it stays the same
- Deleting an upcoming event emails its organiser and everyone attending, one email per address. Edits, and deleting a past event, email nobody
- `Attend` locks the event, so that nobody can join while it is being deleted and miss the email

**Sign-up options:** `sign_up_options` in requests and responses (`models/event_option.go`), all the ways to join an event, in order. There is always at least one. If there is only one, its `text` can be empty, and then its `id` is null.
- `max_attendees` is a maximum per option, or null for no limit: from 2 to 10,000 for the first, as the organiser takes it when creating the event, and from 1 for the others. There is no maximum for the whole event
- `price_per_player` is only for padel, and refused for other sports. It is above 0 and up to 1,000 with at most two decimals, or null. Null means that there is nothing to pay if a court is booked, and otherwise that the price isn't known
- A request that leaves out `text`, `max_attendees` or, for padel, `price_per_player` is refused, never taken as null
- An edit replaces all options. Those with an `id` keep their people, whatever their new text; without one, an existing option with exactly the same text is kept. The people of a removed option move to the first. An `id` that isn't of this event is refused. An edit removes nobody, also if an option is then over its maximum
- Someone who joins without choosing gets the first option, like the organiser on creating. Its ID is stored, so that they keep it when the options are reordered. An attendance only has no option if the option has no row, or in older data, where it counts towards the first (`chosenOption`); an edit stores the first option for those before it changes anything (`settleChoices`). `my_option_id` is the option that someone counts towards, and null if that has no ID. `attendee_count` is per option in `sign_up_options`, and for everyone in the event
- `Attend` checks the option and its maximum under an exclusive lock on the event, for new people and for those who switch. It returns a `FullError` (409) or `ErrOptionGone` (400), and then changes nothing
- The first option's maximum and price are stored in `events.max_attendees` and `padel_details.price_per_player`, and the others' in `event_options`. An option without a text has no row there. Always load options with `loadOptions`
- Never answer with options that couldn't be loaded: edit forms send them back, which would delete the real ones. `ToAPI` returns an error for that (500). The answer to a create or edit is loaded in the same transaction (`loadEventJoining`), so that a change that was saved is never answered with an error
- **Older websites** (from before Wivvus/web#82) use `options` (texts), `max_attendees` and `padel.price_per_player` instead, and send back everything else that a response has. So a request with `options` is read as theirs, and `sign_up_options` is then ignored: newer websites must leave out `options`. Their maximum is for the first option and their price for all. If the options were saved with their own maximum and price (`Event.PerOption`), such a request can only leave them as they are, and is otherwise refused with 409. `models/legacy_sign_up.go` has this code, and says what to do before removing it

**Managing users as an admin** (`app/events/admin_users.go`, `models/admin_user.go`):
- `POST /admin/users/search` lists all users in pages, with `page` and `per_page` in the address. The search is `q` in the body, because the address of each request is logged and people search by email address. Keep email addresses out of addresses and logs
- `GET /admin/user/:id` has the user and what deleting them affects. `PUT` changes only the name, with the rules for signing up. `logins` says what the account has (`password`, `google`), which `Provider` doesn't. Never return the hash or Google ID
- `DELETE /admin/user/:id` does the same as deleting your own account, and also emails the user and everyone attending about each of the user's upcoming events, as when an admin deletes the event. Deleting your own account emails nobody. An admin can't delete their own account here
- Deleting an account, in either way, also permanently deletes the ratings and comments it gave, so they no longer count in any average. Ratings that others gave to its events stay in the database, but aren't shown. At each start, `DeleteRatingsOfDeletedUsers` does the same for accounts that were deleted before this existed

**Locks:** to avoid deadlocks, a transaction locks at most one user, then events, then attendances (`deleteUser`). Anything that adds an event, attendance or rating calls `keepUser` first, so that a user who is being deleted leaves nothing behind.

**Record of admin changes:** the `admin_actions` table (`models.AdminAction`). There is no page to view it.
- Save it with `recordAdminAction` in the same transaction as the change, so that a change that can't be recorded isn't made. An edit that changes nothing isn't recorded
- `created_at`; `admin_user_id`, `admin_name` and `admin_email` as they were at the time, as the account may be deleted later
- `action` (`edit` or `delete`), `target_kind` (`run`, `ride`, `padel` or `user`; other kinds can be added), `target_id`, and `target_name` from before the change
- `changes`: JSON with only the changed fields, such as `{"name": {"old": "Hills", "new": "Flat"}}`. If anything about the `options` changed, both have all options with their `id`, `text`, `max_attendees` and `price_per_player`, without the values that are null. A GPX route is only `{"gpx_route": "added"}`, `"replaced"` or `"removed"`. For a deleted user it is the `events` deleted with them, each with `id`, `sport` and `name`. Never put a route, its file key, a user's email address, or who attends in it

**Database:**
- PostgreSQL via GORM
- Schema managed by `AutoMigrate` in `models.ConnectDB` — add new models there
- Soft deletes on `Event` and `User` (GORM's `DeletedAt`)

**Required env vars** (all in `wivvus.env`):
`GOOGLE_OAUTH_CLIENT_ID`, `GOOGLE_OAUTH_CLIENT_SECRET`, `JWT_SECRET`, `ALLOWED_ORIGINS`, `PG_HOST`, `PG_PORT`, `PG_USER`, `PG_PASSWORD`, `PG_DB`, `DO_SPACES_KEY`, `DO_SPACES_SECRET`, `DO_SPACES_BUCKET`, `DO_SPACES_REGION`, `DO_SPACES_ENDPOINT`, `APP_URL`

**Optional env vars:**
- `ADMIN_EMAILS` — the email addresses of the admins, separated by commas. Spaces and upper or lower case don't matter. Nobody is an admin when it isn't set.
- `GEOCODER_URL` — base URL of a Nominatim-compatible service, used to look up the addresses of events from their pins (e.g. `https://nominatim.openstreetmap.org`). Nothing is looked up when it isn't set. Leave it unset for local development. The public service must be used within its [usage policy](https://operations.osmfoundation.org/policies/nominatim/): keep the low request rate, and credit OpenStreetMap wherever addresses are shown.
