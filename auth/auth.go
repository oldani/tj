// Package auth provides passwords, cookie sessions and API tokens. It ships no
// routes: the app's handlers/auth.go calls these functions.
//
// It relies on two app-owned tables: users(id uuid, email text unique,
// password_hash text) and sessions (see the scaffolded migration).
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/pg"
)

// CookieName is the session cookie.
const CookieName = "session"

const bcryptCost = 12

var (
	// ErrInvalidCredentials is returned by Attempt for an unknown email or a wrong password.
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	// ErrPasswordTooLong is returned by Hash for passwords over 72 bytes.
	ErrPasswordTooLong = errors.New("auth: password longer than 72 bytes")
	// ErrInvalidToken is returned for unknown, expired, revoked or reused tokens.
	ErrInvalidToken = errors.New("auth: invalid token")
)

// Hash hashes a password with bcrypt.
func Hash(password string) (string, error) {
	if len(password) > 72 {
		return "", ErrPasswordTooLong
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	return string(h), err
}

// Check reports whether password matches hash.
func Check(hash, password string) bool {
	if len(password) > 72 {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// dummyHash keeps Attempt's timing the same for unknown emails.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("tj-dummy-password"), bcryptCost)

// Attempt checks an email and password and returns the user's ID.
// Emails are compared after trimming and lowercasing.
func Attempt(ctx context.Context, email, password string) (uuid.UUID, error) {
	type row struct {
		ID           uuid.UUID
		PasswordHash string
	}
	u, err := pg.Get[row](ctx, `SELECT id, password_hash FROM users WHERE email = $1`, NormalizeEmail(email))
	if errors.Is(err, pgx.ErrNoRows) {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		return uuid.Nil, ErrInvalidCredentials
	}
	if err != nil {
		return uuid.Nil, err
	}
	if !Check(u.PasswordHash, password) {
		return uuid.Nil, ErrInvalidCredentials
	}
	return u.ID, nil
}

// NormalizeEmail trims and lowercases an email. Store emails normalized.
func NormalizeEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// Cookie sessions.

// Login starts a cookie session for userID, replacing the current one.
func Login(c *gin.Context, userID uuid.UUID) error {
	if old, err := c.Cookie(CookieName); err == nil && old != "" {
		if _, err := pg.Exec(c, `DELETE FROM sessions WHERE token_hash = $1`, hashToken(old)); err != nil {
			return err
		}
	}
	token, err := NewSession(c, userID)
	if err != nil {
		return err
	}
	setCookie(c, token, core.From(c).SessionTTL)
	return nil
}

// Logout ends the current cookie session.
func Logout(c *gin.Context) error {
	if token, err := c.Cookie(CookieName); err == nil && token != "" {
		if _, err := pg.Exec(c, `DELETE FROM sessions WHERE token_hash = $1`, hashToken(token)); err != nil {
			return err
		}
	}
	setCookie(c, "", -1)
	return nil
}

// NewSession creates a cookie session row and returns its token. Login is the
// normal entry point; this is for tests and custom flows.
func NewSession(ctx context.Context, userID uuid.UUID) (string, error) {
	// Housekeeping: drop this user's expired sessions and refresh tokens.
	if _, err := pg.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1 AND expires_at < now()`, userID); err != nil {
		return "", err
	}
	token := newToken()
	_, err := pg.Exec(ctx, `INSERT INTO sessions (user_id, kind, token_hash, expires_at)
		VALUES ($1, 'cookie', $2, now() + $3 * interval '1 second')`,
		userID, hashToken(token), seconds(core.From(ctx).SessionTTL))
	return token, err
}

// SetPassword replaces a user's password and, in the same transaction, ends
// every cookie session and refresh token of that user. Use it for password
// changes and resets; after it returns, call Login to keep the current browser
// signed in. Access JWTs already issued stay valid until they expire
// (AccessTokenTTL, 15 minutes by default).
func SetPassword(ctx context.Context, userID uuid.UUID, password string) error {
	hash, err := Hash(password)
	if err != nil {
		return err
	}
	return pg.Tx(ctx, func(ctx context.Context) error {
		n, err := pg.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, userID, hash)
		if err != nil {
			return err
		}
		if n == 0 {
			return pgx.ErrNoRows
		}
		return RevokeAll(ctx, userID)
	})
}

// RevokeAll ends every session and refresh token of a user, e.g. after a
// password change.
func RevokeAll(ctx context.Context, userID uuid.UUID) error {
	_, err := pg.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID)
	return err
}

func setCookie(c *gin.Context, token string, ttl time.Duration) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(ttl.Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

// sessionUser resolves a session cookie, sliding its expiry at most once a minute.
func sessionUser(c *gin.Context, token string) (uuid.UUID, bool) {
	ttl := core.From(c).SessionTTL
	type row struct {
		UserID    uuid.UUID
		ExpiresAt time.Time
	}
	s, err := pg.Get[row](c, `SELECT user_id, expires_at FROM sessions
		WHERE token_hash = $1 AND kind = 'cookie' AND expires_at > now()`, hashToken(token))
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			core.Logger(c).ErrorContext(c, "session lookup", "err", err)
		}
		return uuid.Nil, false
	}
	if time.Until(s.ExpiresAt) < ttl-time.Minute {
		_, err := pg.Exec(c, `UPDATE sessions SET expires_at = now() + $2 * interval '1 second', last_used_at = now()
			WHERE token_hash = $1`, hashToken(token), seconds(ttl))
		if err == nil {
			setCookie(c, token, ttl)
		}
	}
	return s.UserID, true
}

// Middleware.

// Authenticate rejects requests without a valid session cookie or bearer
// token with 401.
func Authenticate(c *gin.Context) {
	if _, ok := Identify(c); !ok {
		c.Header("Content-Type", "application/json; charset=utf-8")
		c.AbortWithStatus(http.StatusUnauthorized)
		_, _ = c.Writer.WriteString(`{"message":"Unauthenticated."}`)
		return
	}
	c.Next()
}

// Identify returns the current user, if any, without rejecting the request.
// A bearer token takes precedence over the session cookie.
func Identify(c *gin.Context) (uuid.UUID, bool) {
	if id, ok := core.UserID(c.Request.Context()); ok {
		return id, true
	}
	var id uuid.UUID
	var ok bool
	if bearer, found := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer "); found {
		id, ok = verifyAccessToken(c, strings.TrimSpace(bearer))
	} else if token, err := c.Cookie(CookieName); err == nil && token != "" {
		id, ok = sessionUser(c, token)
	}
	if ok {
		c.Request = c.Request.WithContext(core.WithUserID(c.Request.Context(), id))
	}
	return id, ok
}

// UserID returns the authenticated user. It panics when called outside
// Authenticate (or after a failed Identify).
func UserID(ctx context.Context) uuid.UUID {
	if c, ok := ctx.(*gin.Context); ok {
		ctx = c.Request.Context()
	}
	id, ok := core.UserID(ctx)
	if !ok {
		panic("auth.UserID: no authenticated user; use auth.Authenticate on this route")
	}
	return id
}

func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(t string) []byte {
	h := sha256.Sum256([]byte(t))
	return h[:]
}

func seconds(d time.Duration) int64 { return int64(d / time.Second) }
