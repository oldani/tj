package core

import (
	"context"
	"sync"
)

type SchemaCheck func(ctx context.Context) (problem string, err error)

var (
	schemaMu     sync.Mutex
	schemaChecks []SchemaCheck
)

func RequireSchema(check SchemaCheck) {
	schemaMu.Lock()
	defer schemaMu.Unlock()
	schemaChecks = append(schemaChecks, check)
}

func SchemaChecks() []SchemaCheck {
	schemaMu.Lock()
	defer schemaMu.Unlock()
	return schemaChecks
}
