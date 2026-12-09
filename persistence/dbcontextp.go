package persistence

import (
	"context"
	"database/sql/driver"
	"database/sql"
	"sync"
	"valluvapp/core"
)

var (
	dbPoolMap = make(map[string]*sql.DB)
	dbPoolMu  sync.RWMutex
)

type connWrapper struct {
	driver.Connector
	initCommands func(ctx context.Context) []string
}

func (c connWrapper) Connect(ctx context.Context) (driver.Conn, error) {
	if _, ok := core.GetTenantConfig(ctx); !ok {
		ctx = core.GetSysContext()
	}
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}

	// Execute session initialization statement on the raw physical connection

	for _, stmt := range c.initCommands(ctx) {
		if execer, ok := conn.(driver.ExecerContext); ok {
			_, err := execer.ExecContext(ctx, stmt, nil)
			if err != nil {
				conn.Close()
				return nil, err
			}
		}
	}

	return conn, nil
}

func createDatabaseContextForSpec(connSpec string, maxOpenConns int) (*DBContext, core.Err) {
	validatedSpec, driverName, dialectName, cerr := core.ValidateDBSpec(connSpec)
	if cerr != nil {
		return nil, cerr
	}
	dialect, err := NewDialectForName(dialectName)
	if err != nil {
		return nil, err
	}

	db, poolErr := GetOrCreateDBPool(dialect, validatedSpec)
	if poolErr != nil {
		return nil, core.AsErr(ErrConnectionFail, poolErr)
	}
	if maxOpenConns > 0 {
		db.SetMaxOpenConns(maxOpenConns)
	}

	return &DBContext{
		DB:         db,
		Dialect:    dialect,
		DriverName: driverName,
		Engine:     NewRepositoryEngine(dialect),
	}, nil
}
