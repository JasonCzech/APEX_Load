package storage

// booleanColumnDDL renders the declared semantic type directly. A new boolean
// column no longer needs a matching column-name expression in rewriteSQL.
// SQLite retains its historical INTEGER affinity and numeric default; Postgres
// receives BOOLEAN and a boolean literal before the compatibility wrapper runs.
func (dialect storeDialect) booleanColumnDDL(notNull, defaultValue bool) string {
	typ, value := "INTEGER", "0"
	if defaultValue {
		value = "1"
	}
	if dialect == storeDialectPostgres {
		typ, value = "BOOLEAN", "FALSE"
		if defaultValue {
			value = "TRUE"
		}
	}
	if notNull {
		typ += " NOT NULL"
	}
	return typ + " DEFAULT " + value
}
