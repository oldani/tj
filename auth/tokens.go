package auth

import (
	"context"
	"errors"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/pg"
)

type Tokens struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	TokenType    string `json:"tokenType"`
	ExpiresIn    int64  `json:"expiresIn"`
}

func IssueTokens(ctx context.Context, userID uuid.UUID) (Tokens, error) {
	family, err := uuid.NewV7()
	if err != nil {
		return Tokens{}, err
	}
	return issue(ctx, userID, family)
}

func Refresh(ctx context.Context, refreshToken string) (Tokens, error) {
	type row struct {
		UserID    uuid.UUID
		ExpiresAt time.Time
		RevokedAt *time.Time
	}
	var reused bool
	var tokens Tokens
	err := pg.Tx(ctx, func(ctx context.Context) error {
		family, err := lockFamily(ctx, refreshToken)
		if err != nil {
			return err
		}
		s, err := pg.Get[row](ctx, `SELECT user_id, expires_at, revoked_at FROM sessions
			WHERE token_hash = $1 AND kind = 'refresh'`, hashToken(refreshToken))
		if err != nil {
			return err
		}
		if s.RevokedAt != nil {

			reused = true
			return revokeFamily(ctx, family)
		}
		if time.Now().After(s.ExpiresAt) {
			return ErrInvalidToken
		}
		if _, err := pg.Exec(ctx, `UPDATE sessions SET revoked_at = now(), last_used_at = now()
			WHERE token_hash = $1`, hashToken(refreshToken)); err != nil {
			return err
		}
		tokens, err = issue(ctx, s.UserID, family)
		return err
	})
	if err != nil {
		return Tokens{}, err
	}
	if reused {
		return Tokens{}, ErrInvalidToken
	}
	return tokens, nil
}

func Revoke(ctx context.Context, refreshToken string) error {
	err := pg.Tx(ctx, func(ctx context.Context) error {
		family, err := lockFamily(ctx, refreshToken)
		if err != nil {
			return err
		}
		return revokeFamily(ctx, family)
	})
	if errors.Is(err, ErrInvalidToken) {
		return nil
	}
	return err
}

// Locks the family, not the token row: rotation and reuse of different tokens
// in one chain must serialize, or a revocation can miss a fresh successor.
func lockFamily(ctx context.Context, refreshToken string) (uuid.UUID, error) {
	family, err := pg.Get[uuid.UUID](ctx, `SELECT family_id FROM sessions
		WHERE token_hash = $1 AND kind = 'refresh'`, hashToken(refreshToken))
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrInvalidToken
	}
	if err != nil {
		return uuid.Nil, err
	}
	_, err = pg.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`, family)
	return family, err
}

func revokeFamily(ctx context.Context, family uuid.UUID) error {
	_, err := pg.Exec(ctx, `UPDATE sessions SET revoked_at = now()
		WHERE family_id = $1 AND revoked_at IS NULL`, family)
	return err
}

func issue(ctx context.Context, userID, family uuid.UUID) (Tokens, error) {
	s := core.From(ctx)
	refresh := newToken()
	if _, err := pg.Exec(ctx, `INSERT INTO sessions (user_id, kind, token_hash, family_id, expires_at)
		VALUES ($1, 'refresh', $2, $3, now() + $4 * interval '1 second')`,
		userID, hashToken(refresh), family, seconds(s.SessionTTL)); err != nil {
		return Tokens{}, err
	}
	now := time.Now()
	access, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Subject:   userID.String(),
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(s.AccessTokenTTL)),
	}).SignedString(s.Subkey("jwt"))
	if err != nil {
		return Tokens{}, err
	}
	return Tokens{
		AccessToken:  access,
		RefreshToken: refresh,
		TokenType:    "Bearer",
		ExpiresIn:    seconds(s.AccessTokenTTL),
	}, nil
}

func verifyAccessToken(c *gin.Context, token string) (uuid.UUID, bool) {
	key := core.From(c).Subkey("jwt")
	var claims jwt.RegisteredClaims
	_, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) { return key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithExpirationRequired())
	if err != nil {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(claims.Subject)
	return id, err == nil
}
