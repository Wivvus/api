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

**Entry point:** `cmd/api/main.go` — initialises auth, JWT, DB, metrics, reminder scheduler, address lookups, then starts Gin on `:8080`.

**Package layout under `internal/`:**

| Package | Responsibility |
|---------|---------------|
| `app/` | Wires together sub-routers from `auth`, `events`, `ratings` |
| `app/auth/` | `/auth/*` and `/user/*` routes — registration, login, Google OAuth, avatar upload, password management |
| `app/events/` | `/event/*` and `/events` routes — CRUD, attend/drop, attendees list |
| `app/ratings/` | `/event/:id/rate`, `/event/:id/ratings`, `/user/:id/ratings` |
| `models/` | GORM models + repo structs. `ConnectDB` runs `AutoMigrate`. Single package-level `db *gorm.DB` shared by all repos. |
| `middleware/` | `AuthRequired()` — verifies local JWT or Google OIDC token; sets `"user"` in gin context. `AdminRequired()` — goes after it on every admin route. `InitAuth` must be called at startup with `GOOGLE_OAUTH_CLIENT_ID`. |
| `tokens/` | HS256 JWT sign/verify, 30-day expiry |
| `gpx/` | Reads uploaded GPX files: distance, elevation gain and a simplified polyline |
| `storage/` | DigitalOcean Spaces (S3-compatible) for avatars (public) and rides' GPX files (private). Google avatars are lazily copied to Spaces on first authenticated request. |
| `reminders/` | Background goroutine sending email reminders 12 hours before events and rating-request emails 12 hours after |
| `geocoder/` | Background goroutine looking up the addresses of upcoming events' pins, one a minute |
| `email/` | Transactional email sending |
| `dbtest/` | Stand-in databases for tests, used with `models.UseDB` |
| `metrics/` | PostHog server-side event tracking |

**Models pattern:**
- Each domain type (`Event`, `User`, `Attendance`, `Rating`, `EventOption`, etc.) has a `*Repo` struct with methods that accept/return plain structs
- `ToAPI()` methods produce API-safe decorator structs (e.g. `EventAPIDecorator`) that join related data — creator name/avatar, attendee count, creator rating, options
- Never expose GORM model fields (like `DeletedAt`) directly in API responses

**Auth flow:**
- Only the `Authorization` header counts. The web app keeps the login in a cookie for wivvus.com and its subdomains, which browsers can send here too: never accept it, as other websites could then make requests as the user
- Two token types share `AuthRequired()`: local JWT (`X-Auth-Provider: local` header) and Google OIDC tokens
- Google tokens are verified via `go-oidc` against `accounts.google.com`; the `verifier` is initialised once at startup
- Google OAuth2 code exchange: `POST /auth/google/code` with `{code, redirect_uri}` — exchanges for id_token then verifies it
- On first Google login after using a profile picture URL, the avatar is asynchronously copied to DO Spaces
- A Google account whose email address Google hasn't confirmed can't sign in

**Admin access:**
- Admins are the accounts with an email address in `ADMIN_EMAILS`, if it is confirmed (`User.EmailConfirmed`)
- `middleware.IsAdmin` is the only check. `/user/profile` uses it for `role` (`admin` or `user`), and `AdminRequired()` for the admin routes, always after `AuthRequired()`:
  ```go
  admin := r.Group("/admin", middleware.AuthRequired(), middleware.AdminRequired())
  ```
- It uses the user in the database and the current setting on each request. Never put the role in a login token
- An account that is linked to Google counts from the next sign-in with Google after the API knows about confirmed addresses, and for as long as the address of the Google account is the one stored here. Setting a password doesn't change that

**Database:**
- PostgreSQL via GORM
- Schema managed by `AutoMigrate` in `models.ConnectDB` — add new models there
- Soft deletes on `Event` and `User` (GORM's `DeletedAt`)

**Required env vars** (all in `wivvus.env`):
`GOOGLE_OAUTH_CLIENT_ID`, `GOOGLE_OAUTH_CLIENT_SECRET`, `JWT_SECRET`, `ALLOWED_ORIGINS`, `PG_HOST`, `PG_PORT`, `PG_USER`, `PG_PASSWORD`, `PG_DB`, `DO_SPACES_KEY`, `DO_SPACES_SECRET`, `DO_SPACES_BUCKET`, `DO_SPACES_REGION`, `DO_SPACES_ENDPOINT`, `APP_URL`

**Optional env vars:**
- `ADMIN_EMAILS` — the email addresses of the admins, separated by commas. Spaces and upper or lower case don't matter. Nobody is an admin when it isn't set.
- `GEOCODER_URL` — base URL of a Nominatim-compatible service, used to look up the addresses of runs and rides from their pins (e.g. `https://nominatim.openstreetmap.org`). Nothing is looked up when it isn't set. Leave it unset for local development. The public service must be used within its [usage policy](https://operations.osmfoundation.org/policies/nominatim/): keep the low request rate, and credit OpenStreetMap wherever addresses are shown.
