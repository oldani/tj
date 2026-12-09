package auth

import (
	"context"
	"slices"
	"strings"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/pg"
)

var usersColumns = []string{"id", "email", "password_hash"}

func init() { core.RequireSchema(checkUsers) }

func checkUsers(ctx context.Context) (string, error) {
	found, err := pg.Select[string](ctx, `SELECT column_name::text FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'users' AND column_name = ANY($1)`, usersColumns)
	if err != nil {
		return "", err
	}
	missing := slices.DeleteFunc(slices.Clone(usersColumns), func(c string) bool { return slices.Contains(found, c) })
	if len(missing) == 0 {
		return "", nil
	}
	return "tj/auth needs a users table with " + strings.Join(usersColumns, ", ") +
		"; missing " + strings.Join(missing, ", "), nil
}
