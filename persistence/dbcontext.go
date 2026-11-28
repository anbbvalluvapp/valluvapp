package persistence

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"slices"
	"sync"
	"time"
	"valluvapp/core"
	"valluvapp/dmodelcore"
)

type DBContext struct {
	DB         *sql.DB
	Dialect    Dialect
	DriverName string
	Engine     *RepositoryEngine
	Schema     *dmodelcore.Schema
}

type DBConfig struct {
	Driver         string
	DataSourceName string
}

var SUPPORTED_DRIVERS = []string{"pgx", "mysql"}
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

func OpenDB(dialect Dialect, config DBConfig) (*sql.DB, error) {
	driverName := config.Driver
	if driverName == "" || !slices.Contains(SUPPORTED_DRIVERS, driverName) {
		switch dialect.Name() {
		case "postgres":
			driverName = "pgx"
		case "mariadb":
			fallthrough
		case "mysql":
			driverName = "mysql"
		default:
			return nil, core.AsErr(ErrDialectUnsupported, fmt.Sprintf("Unsupported dialect %q", dialect.Name()))
		}
	}

	db, err := sql.Open(driverName, config.DataSourceName)
	if err != nil {
		return nil, err
	}

	if driverContext, ok := db.Driver().(driver.DriverContext); !ok {
		return nil, fmt.Errorf("Error obtaining driver context for %s", dialect.Name())
	} else {
		connector, err := driverContext.OpenConnector(config.DataSourceName)
		if err != nil {
			return nil, err
		}
		wrapped := connWrapper{
			Connector:    connector,
			initCommands: dialect.GetInitCommands,
		}
		db.Close()
		db = sql.OpenDB(wrapped)
	}

	return db, nil
}

// CloseAllDBPools closes all cached database connection pools gracefully.
func CloseAllDBPools() {
	dbPoolMu.Lock()
	defer dbPoolMu.Unlock()

	for connStr, db := range dbPoolMap {
		if db != nil {
			db.Close() // Sends a graceful TCP FIN packet to MariaDB
		}
		delete(dbPoolMap, connStr)
	}
}

// GetOrCreateDBPool caches and returns the underlying thread-safe *sql.DB connection pool.
func GetOrCreateDBPool(dialect Dialect, dbConnStr string) (*sql.DB, error) {
	dbPoolMu.RLock()
	db, ok := dbPoolMap[dbConnStr]
	dbPoolMu.RUnlock()
	if ok && db != nil && db.Ping() == nil {
		return db, nil
	}

	dbPoolMu.Lock()
	defer dbPoolMu.Unlock()
	if db, ok = dbPoolMap[dbConnStr]; ok && db != nil && db.Ping() == nil {
		return db, nil
	}

	dbCfg := DBConfig{DataSourceName: dbConnStr}
	newDB, err := OpenDB(dialect, dbCfg)
	if err != nil {
		return nil, err
	}

	// Configure pool parameters
	newDB.SetMaxOpenConns(25)
	newDB.SetMaxIdleConns(5)
	newDB.SetConnMaxLifetime(5 * time.Minute)

	dbPoolMap[dbConnStr] = newDB
	return newDB, nil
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

// NewDialectForName constructs a concrete Dialect implementation for the given normalized dialect name.
func NewDialectForName(dialectName string) (Dialect, core.Err) {
	switch dialectName {
	case core.POSTGRES_DIALECT:
		return NewPostgresDialect(), nil
	case core.MARIADB_DIALECT:
		return NewMariaDBDialect(), nil
	case core.MYSQL_DIALECT:
		return NewMySQLDialect(), nil
	default:
		return nil, core.AsErr(core.ErrUnsupportedDatabase, dialectName)
	}
}

func CreateDatabaseContext() (*DBContext, core.Err) {
	config := core.GetSysContext().GetConfig()
	return createDatabaseContextForSpec(config.GetOLTPConnectString(), 0)
}

// CreateOLAPDatabaseContext returns a DBContext connected to VAPP_OLAP_DBCS if configured,
// or reuses the OLTP database pool when OLAP shares the same database.
func CreateOLAPDatabaseContext() (*DBContext, core.Err) {
	config := core.GetSysContext().GetConfig()
	return createDatabaseContextForSpec(config.GetOLAPConnectString(), 0)
}

var (
	DatabaseKey     = core.TypedContextKey[*DBContext]{Name: "database"}
	OLAPDatabaseKey = core.TypedContextKey[*DBContext]{Name: "olapDatabase"}
)

// GetDatabase retrieves the OLTP DBContext instance from the context.
// if not found, gets it using db details in syscontext
func GetDatabase(ctx context.Context) (*DBContext, core.Err) {
	if dbctx, ok := core.GetValue(ctx, DatabaseKey); ok && dbctx != nil {
		return dbctx, nil
	}
	return CreateDatabaseContext()
}

// GetOLAPDatabase retrieves the OLAP DBContext instance from the context,
// falling back to CreateOLAPDatabaseContext (which shares OLTP if VAPP_OLAP_* is unset).
func GetOLAPDatabase(ctx context.Context) (*DBContext, core.Err) {
	if dbctx, ok := core.GetValue(ctx, OLAPDatabaseKey); ok && dbctx != nil {
		return dbctx, nil
	}
	return CreateOLAPDatabaseContext()
}

// QueryReadOnly executes a parameterized query inside a read-only transaction with a bounded
// timeout and row cap, returning column names, normalized row maps, truncation flag, and duration in ms.
func (d *DBContext) QueryReadOnly(ctx context.Context, query string, args []any, maxRows int, timeout time.Duration) ([]string, []map[string]any, bool, int64, error) {
	if d == nil || d.DB == nil {
		return nil, nil, false, 0, fmt.Errorf("database context not initialized")
	}
	if maxRows <= 0 {
		maxRows = 500
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	qCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	tx, err := d.DB.BeginTx(qCtx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, false, 0, fmt.Errorf("begin read-only tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(qCtx, query, args...)
	if err != nil {
		return nil, nil, false, 0, err
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return nil, nil, false, 0, err
	}

	resultRows := make([]map[string]any, 0, 64)
	truncated := false
	for rows.Next() {
		if len(resultRows) >= maxRows {
			truncated = true
			break
		}
		rawVals := make([]any, len(cols))
		valPtrs := make([]any, len(cols))
		for i := range rawVals {
			valPtrs[i] = &rawVals[i]
		}
		if scanErr := rows.Scan(valPtrs...); scanErr != nil {
			return nil, nil, false, 0, scanErr
		}
		rowMap := make(map[string]any, len(cols))
		for i, col := range cols {
			switch val := rawVals[i].(type) {
			case nil:
				rowMap[col] = nil
			case []byte:
				rowMap[col] = string(val)
			case time.Time:
				rowMap[col] = val.Format(time.RFC3339)
			default:
				rowMap[col] = val
			}
		}
		resultRows = append(resultRows, rowMap)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, false, 0, err
	}

	return cols, resultRows, truncated, time.Since(start).Milliseconds(), nil
}
