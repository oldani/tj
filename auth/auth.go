package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/oldani/tj/api"
	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/pg"
)

const CookieName = "session"

const bcryptCost = 12

var (
	ErrInvalidCredentials = errors.New("auth: invalid credentials")

	ErrPasswordTooLong = errors.New("auth: password longer than 72 bytes")

	ErrInvalidToken error = &api.HTTPError{Status: http.StatusUnauthorized, Message: "Invalid refresh token."}
)

func Hash(password string) (string, error) {
	if len(password) > 72 {
		return "", ErrPasswordTooLong
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	return string(h), err
}

func Check(hash, password string) bool {
	if len(password) > 72 {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

var dummyHash = sync.OnceValue(func() []byte {
	h, _ := bcrypt.GenerateFromPassword([]byte("unknown email"), bcryptCost)
	return h
})

func Attempt(ctx context.Context, email, password string) (uuid.UUID, error) {
	type row struct {
		ID           uuid.UUID
		PasswordHash string
	}
	u, err := pg.Get[row](ctx, `SELECT id, password_hash FROM users WHERE email = $1`, NormalizeEmail(email))
	if errors.Is(err, pgx.ErrNoRows) {
		_ = bcrypt.CompareHashAndPassword(dummyHash(), []byte(password))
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

func NormalizeEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

func Login(c *gin.Context, userID uuid.UUID) error {
	if old, err := c.Cookie(CookieName); err == nil && old != "" {
		if _, err := pg.Exec(c, `DELETE FROM tj_sessions WHERE token_hash = $1`, hashToken(old)); err != nil {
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

func Logout(c *gin.Context) error {
	if token, err := c.Cookie(CookieName); err == nil && token != "" {
		if _, err := pg.Exec(c, `DELETE FROM tj_sessions WHERE token_hash = $1`, hashToken(token)); err != nil {
			return err
		}
	}
	setCookie(c, "", -1)
	return nil
}

const pruneSessions = `DELETE FROM tj_sessions s WHERE NOT EXISTS (SELECT 1 FROM users u WHERE u.id = s.user_id)
	OR s.expires_at < now() AND (s.kind = 'cookie' OR NOT EXISTS (
	SELECT 1 FROM tj_sessions f WHERE f.family_id = s.family_id AND f.revoked_at IS NULL AND f.expires_at > now()))`

func PruneSessions(ctx context.Context) (int64, error) {
	return pg.Exec(ctx, pruneSessions)
}

func NewSession(ctx context.Context, userID uuid.UUID) (string, error) {
	if _, err := pg.Exec(ctx, pruneSessions+` AND s.user_id = $1`, userID); err != nil {
		return "", err
	}
	token := newToken()
	_, err := pg.Exec(ctx, `INSERT INTO tj_sessions (user_id, kind, token_hash, expires_at)
		VALUES ($1, 'cookie', $2, now() + $3 * interval '1 second')`,
		userID, hashToken(token), seconds(core.From(ctx).SessionTTL))
	return token, err
}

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

func RevokeAll(ctx context.Context, userID uuid.UUID) error {
	_, err := pg.Exec(ctx, `DELETE FROM tj_sessions WHERE user_id = $1`, userID)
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

func sessionUser(c *gin.Context, token string) (uuid.UUID, bool) {
	ttl := core.From(c).SessionTTL
	type row struct {
		UserID    uuid.UUID
		ExpiresAt time.Time
	}
	s, err := pg.Get[row](c, `SELECT s.user_id, s.expires_at FROM tj_sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.kind = 'cookie' AND s.expires_at > now()`, hashToken(token))
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			core.Logger(c).ErrorContext(c, "session lookup", "err", err)
		}
		return uuid.Nil, false
	}
	if time.Until(s.ExpiresAt) < ttl-time.Minute {
		_, err := pg.Exec(c, `UPDATE tj_sessions SET expires_at = now() + $2 * interval '1 second', last_used_at = now()
			WHERE token_hash = $1`, hashToken(token), seconds(ttl))
		if err == nil {
			setCookie(c, token, ttl)
		}
	}
	return s.UserID, true
}

func Authenticate(c *gin.Context) {
	if _, ok := Identify(c); !ok {
		api.Abort(http.StatusUnauthorized, "Unauthenticated.").Render(c)
		c.Abort()
		return
	}
	c.Next()
}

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
