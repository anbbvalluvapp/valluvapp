// Package persistence provides database dialect implementations and execution engines.
// dmariadb.go defines MariaDBDialect, extending MySQLDialect with MariaDB-specific SQL capabilities.
package persistence

import (
	"fmt"
	"reflect"
	"strings"

	"valluvapp/core"
	"valluvapp/dmodelcore"
)

// MariaDBDialect provides MariaDB-specific SQL dialect generation and execution behavior.
// It embeds MySQLDialect to inherit all MySQL-compatible DDL/OLAP SQL helpers (inline indexes,
// DATETIME/DATE_FORMAT/TIMESTAMPDIFF expressions, identifier quoting, triggers) and shares the
// "mysql" OLAP catalog dialect family, overriding only MariaDB-specific SQLType (UUID) and BuildUpsert.
type MariaDBDialect struct {
	MySQLDialect
}

// NewMariaDBDialect creates and initializes a MariaDBDialect instance.
func NewMariaDBDialect() *MariaDBDialect {
	d := &MariaDBDialect{}
	// Wire ANSI dialect to point to the MariaDB instance for polymorphic method resolution
	d.ANSIDialect = NewANSIDialect(d)
	return d
}

// Name returns the driver/dialect identifier.
func (d *MariaDBDialect) Name() string {
	return "mariadb"
}

// SQLType maps Go reflection types and column metadata to MariaDB-compatible SQL column types.
// Overrides MySQLDialect solely to provide native MariaDB UUID support (MariaDB 10.7+).
func (d *MariaDBDialect) SQLType(col dmodelcore.Column, isPK bool, isFK bool) string {
	t := col.GoType
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	// Intercept explicit UUID column/type names for MariaDB 10.7+ native support
	if t.Kind() == reflect.String {
		if strings.EqualFold(col.ColumnName, "uuid") || strings.EqualFold(t.Name(), "UUID") {
			return "UUID"
		}
	} else if t.Kind() == reflect.Array {
		if t.Elem().Kind() == reflect.Uint8 && t.Len() == 16 {
			return "UUID"
		}
	}

	// Delegate all other type resolution (including JSON, dates, etc.) to the embedded MySQLDialect
	return d.MySQLDialect.SQLType(col, isPK, isFK)
}

// BuildUpsert constructs an INSERT ... ON DUPLICATE KEY UPDATE query using MariaDB syntax.
// Unlike MySQL 8.0.19+, MariaDB does not support the "AS new" alias and uses VALUES(col).
func (d *MariaDBDialect) BuildUpsert(table string, cols []string, pkCols []string) (string, bool) {
	quotedCols := make([]string, len(cols))
	placeholders := make([]string, len(cols))
	for i, col := range cols {
		quotedCols[i] = d.QuoteIdentifier(col)
		placeholders[i] = d.Placeholder(i + 1)
	}

	pkSet := make(map[string]bool)
	for _, pk := range pkCols {
		key := strings.ToLower(pk)
		pkSet[key] = strings.HasSuffix(key, core.ID_ATTR_SUFFIX)
	}

	var updates []string
	count := 0
	for _, col := range cols {
		colLower := strings.ToLower(col)
		if pkSet[colLower] || dmodelcore.IsInsertableOnlyColumn(colLower) || dmodelcore.IsSystemUpdatableColumn(colLower) {
			continue
		}

		qCol := d.QuoteIdentifier(col)
		updates = append(updates, fmt.Sprintf("%s = VALUES(%s)", qCol, qCol))
		count++
	}

	var query, qCol string
	if count > 0 {
		qCol = d.QuoteIdentifier(dmodelcore.ToSnakeCase(core.VERSION_ATTR_NAME))
		updates = append(updates, fmt.Sprintf("%s = %s.%s + 1", qCol, d.QuoteIdentifier(table), qCol))
		qCol = d.QuoteIdentifier(dmodelcore.ToSnakeCase(core.LAST_UPDATED_AT_ATTR_NAME))
		updates = append(updates, fmt.Sprintf("%s = CURRENT_TIMESTAMP", qCol))
		qCol = d.QuoteIdentifier(dmodelcore.ToSnakeCase(core.LAST_UPDATED_BY_ATTR_NAME))
		updates = append(updates, fmt.Sprintf("%s = VALUES(%s)", qCol, qCol))
		query = fmt.Sprintf(
			"INSERT INTO %s (%s) VALUES (%s) ON DUPLICATE KEY UPDATE %s",
			d.QuoteIdentifier(table),
			strings.Join(quotedCols, ", "),
			strings.Join(placeholders, ", "),
			strings.Join(updates, ", "),
		)
	} else {
		qCol = d.QuoteIdentifier(dmodelcore.ToSnakeCase(core.LAST_UPDATED_BY_ATTR_NAME))
		updates = append(updates, fmt.Sprintf("%s = %s.%s", qCol, d.QuoteIdentifier(table), qCol))

		query = fmt.Sprintf(
			"INSERT INTO %s (%s) VALUES (%s) ON DUPLICATE KEY UPDATE %s",
			d.QuoteIdentifier(table),
			strings.Join(quotedCols, ", "),
			strings.Join(placeholders, ", "),
			strings.Join(updates, ", "),
		)
	}

	return query, true
}

