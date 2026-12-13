package risk

import (
	"regexp"
	"strings"
)

// DDLParser extracts structured DDL operations from raw SQL migration contents.
type DDLParser struct {
	Engine string
}

// NewDDLParser creates a DDLParser for the given database engine (e.g. "postgres", "mysql", "sqlite").
func NewDDLParser(engine string) *DDLParser {
	if engine == "" {
		engine = "postgres"
	}
	return &DDLParser{Engine: strings.ToLower(engine)}
}

// Keep the table name in the first capture group for every ALTER TABLE action.
const alterTablePrefix = `(?i)^\s*ALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?(?:ONLY\s+)?([^\s;]+)\s+`

var (
	reDropTable      = regexp.MustCompile(`(?i)^\s*DROP\s+TABLE(?:\s+IF\s+EXISTS)?\s+([^\s;,]+)`)
	reTruncate       = regexp.MustCompile(`(?i)^\s*TRUNCATE(?:\s+TABLE)?\s+([^\s;,]+)`)
	reDropColumn     = regexp.MustCompile(alterTablePrefix + `DROP\s+(COLUMN\s+)?(?:IF\s+EXISTS\s+)?([^\s;,(]+)`)
	reAlterColType   = regexp.MustCompile(alterTablePrefix + `ALTER\s+(?:COLUMN\s+)?([^\s;]+)\s+TYPE\s+([^;,]+)`)
	reModifyColumn   = regexp.MustCompile(alterTablePrefix + `MODIFY\s+(?:COLUMN\s+)?([^\s;,]+)`)
	reChangeColumn   = regexp.MustCompile(alterTablePrefix + `CHANGE\s+(?:COLUMN\s+)?([^\s;]+)\s+([^\s;,]+)`)
	reDropForeignKey = regexp.MustCompile(alterTablePrefix + `DROP\s+FOREIGN\s+KEY\s+(?:IF\s+EXISTS\s+)?([^\s;,]+)`)
	reDropConstraint = regexp.MustCompile(alterTablePrefix + `DROP\s+CONSTRAINT\s+(?:IF\s+EXISTS\s+)?([^\s;,]+)`)
	reDropIndex      = regexp.MustCompile(`(?i)^\s*DROP\s+INDEX(?:\s+IF\s+EXISTS)?\s+([^\s;,]+)`)
	reCreateIndex    = regexp.MustCompile(`(?i)^\s*CREATE(?:\s+UNIQUE)?\s+INDEX(?:\s+CONCURRENTLY)?\s+(?:IF\s+NOT\s+EXISTS\s+)?([^\s;]+)\s+ON\s+([^\s;(]+)`)
	reAddColumn      = regexp.MustCompile(alterTablePrefix + `ADD\s+(COLUMN\s+)?(?:IF\s+NOT\s+EXISTS\s+)?([^\s;,(]+)`)
	reCreateTable    = regexp.MustCompile(`(?i)^\s*CREATE\s+TABLE(?:\s+IF\s+NOT\s+EXISTS)?\s+([^\s;(]+)`)
	reAddConstraint  = regexp.MustCompile(alterTablePrefix + `ADD\s+CONSTRAINT\s+([^\s;,]+)`)
	reRenameColumn   = regexp.MustCompile(alterTablePrefix + `RENAME\s+(?:COLUMN\s+)?([^\s;]+)\s+TO\s+([^\s;,]+)`)
	reRenameTable    = regexp.MustCompile(alterTablePrefix + `RENAME\s+TO\s+([^\s;,]+)`)
)

// StripCommentsAndTransactions removes SQL comments without changing quoted bodies.
// Uses PostgreSQL dialect by default (supporting nested block comments).
func StripCommentsAndTransactions(sql string) string {
	return StripCommentsAndTransactionsForEngine(sql, "postgres")
}

// StripCommentsAndTransactionsForEngine removes SQL comments without changing quoted bodies,
// taking engine dialect differences into account (Postgres nested comments vs MySQL non-nested / executable comments).
func StripCommentsAndTransactionsForEngine(sql string, engine string) string {
	isMySQL := strings.EqualFold(engine, "mysql") || strings.EqualFold(engine, "mariadb")
	isPostgres := strings.EqualFold(engine, "postgres") || strings.EqualFold(engine, "postgresql") || engine == ""

	var out strings.Builder
	writeSpace := func() {
		if out.Len() > 0 && out.String()[out.Len()-1] != ' ' {
			out.WriteByte(' ')
		}
	}
	for i := 0; i < len(sql); {
		if sql[i] == '#' || (i+1 < len(sql) && sql[i:i+2] == "--") {
			if sql[i] == '#' {
				i++
			} else {
				i += 2
			}
			for i < len(sql) && sql[i] != '\n' && sql[i] != '\r' {
				i++
			}
			writeSpace()
			continue
		}

		// MySQL executable comments: /*! ... */ or /*!50000 ... */
		if isMySQL && i+2 < len(sql) && sql[i:i+3] == "/*!" {
			// MySQL executable comments are executed by the server!
			// Skip the /*! prefix and optional digits, but keep the code inside it.
			i += 3
			for i < len(sql) && sql[i] >= '0' && sql[i] <= '9' {
				i++
			}
			writeSpace()
			continue
		}

		if i+1 < len(sql) && sql[i:i+2] == "/*" {
			if isPostgres {
				depth := 1
				i += 2
				for i < len(sql) && depth > 0 {
					if i+1 < len(sql) && sql[i:i+2] == "/*" {
						depth++
						i += 2
						continue
					}
					if i+1 < len(sql) && sql[i:i+2] == "*/" {
						depth--
						i += 2
						continue
					}
					i++
				}
			} else {
				i += 2
				for i < len(sql) {
					if i+1 < len(sql) && sql[i:i+2] == "*/" {
						i += 2
						break
					}
					i++
				}
			}
			writeSpace()
			continue
		}

		// Skip closing delimiter of MySQL executable comment if encountered
		if isMySQL && i+1 < len(sql) && sql[i:i+2] == "*/" {
			i += 2
			writeSpace()
			continue
		}

		if isPostgres && sql[i] == '$' {
			end := i + 1
			for end < len(sql) && (sql[end] == '_' || (sql[end] >= 'a' && sql[end] <= 'z') || (sql[end] >= 'A' && sql[end] <= 'Z') || (sql[end] >= '0' && sql[end] <= '9')) {
				end++
			}
			if end < len(sql) && sql[end] == '$' {
				tag := sql[i : end+1]
				if closeAt := strings.Index(sql[end+1:], tag); closeAt >= 0 {
					closeAt += end + 1 + len(tag)
					out.WriteString(sql[i:closeAt])
					i = closeAt
					continue
				}
			}
		}
		if sql[i] == '\'' || sql[i] == '"' || sql[i] == '`' {
			quote := sql[i]
			out.WriteByte(sql[i])
			i++
			for i < len(sql) {
				out.WriteByte(sql[i])
				if sql[i] == quote {
					if i+1 < len(sql) && sql[i+1] == quote {
						out.WriteByte(sql[i+1])
						i += 2
						continue
					}
					i++
					break
				}
				if sql[i] == '\\' && quote == '\'' && i+1 < len(sql) {
					out.WriteByte(sql[i+1])
					i += 2
					continue
				}
				i++
			}
			continue
		}
		out.WriteByte(sql[i])
		i++
	}
	return strings.TrimSpace(out.String())
}

// SplitStatements splits a SQL string by semicolon into individual executable statements using Postgres dialect.
func SplitStatements(sql string) []string {
	return SplitStatementsForEngine(sql, "postgres")
}

// SplitStatementsForEngine splits a SQL string by semicolon into individual executable statements for a given engine.
func SplitStatementsForEngine(sql string, engine string) []string {
	cleaned := StripCommentsAndTransactionsForEngine(sql, engine)
	if cleaned == "" {
		return nil
	}

	var statements []string
	var current strings.Builder
	inSingleQuote := false
	inDoubleQuote := false
	inBacktickQuote := false
	inDollarQuote := false
	var dollarTag string
	isPostgres := strings.EqualFold(engine, "postgres") || strings.EqualFold(engine, "postgresql") || engine == ""

	runes := []rune(cleaned)
	n := len(runes)

	for i := 0; i < n; i++ {
		r := runes[i]

		// Handle PostgreSQL Dollar Quotes $$ or $tag$
		if isPostgres && !inSingleQuote && !inDoubleQuote && !inBacktickQuote {
			if r == '$' {
				if inDollarQuote {
					// Check if closing tag matches
					tagEnd := i
					for tagEnd < n && runes[tagEnd] != '$' {
						tagEnd++
					}
					// If we find closing delimiter
					if tagEnd < n && runes[tagEnd] == '$' {
						candidateTag := string(runes[i : tagEnd+1])
						if candidateTag == dollarTag {
							inDollarQuote = false
							dollarTag = ""
							current.WriteString(candidateTag)
							i = tagEnd
							continue
						}
					}
				} else {
					// Check opening tag
					tagEnd := i + 1
					for tagEnd < n && runes[tagEnd] != '$' && tagEnd-i < 30 {
						tagEnd++
					}
					if tagEnd < n && runes[tagEnd] == '$' {
						dollarTag = string(runes[i : tagEnd+1])
						inDollarQuote = true
						current.WriteString(dollarTag)
						i = tagEnd
						continue
					}
				}
			}
		}

		if !inDollarQuote {
			if r == '\\' && inSingleQuote && i+1 < n {
				current.WriteRune(r)
				i++
				current.WriteRune(runes[i])
				continue
			}
			if r == '\'' && !inDoubleQuote && !inBacktickQuote {
				inSingleQuote = !inSingleQuote
			} else if r == '"' && !inSingleQuote && !inBacktickQuote {
				inDoubleQuote = !inDoubleQuote
			} else if r == '`' && !inSingleQuote && !inDoubleQuote {
				inBacktickQuote = !inBacktickQuote
			}
		}

		if r == ';' && !inSingleQuote && !inDoubleQuote && !inBacktickQuote && !inDollarQuote {
			stmt := strings.TrimSpace(current.String())
			if stmt != "" && !isIgnoredStatement(stmt) {
				statements = append(statements, stmt)
			}
			current.Reset()
		} else {
			current.WriteRune(r)
		}
	}

	stmt := strings.TrimSpace(current.String())
	if stmt != "" && !isIgnoredStatement(stmt) {
		statements = append(statements, stmt)
	}

	return statements
}

func isIgnoredStatement(stmt string) bool {
	upper := strings.ToUpper(strings.TrimSpace(stmt))
	switch upper {
	case "BEGIN", "COMMIT", "ROLLBACK", "BEGIN TRANSACTION", "COMMIT TRANSACTION":
		return true
	default:
		return strings.HasPrefix(upper, "SAVEPOINT ")
	}
}

// tableClauseKeywords start ALTER TABLE ADD or DROP clauses that are not column names.
var tableClauseKeywords = map[string]bool{
	"CHECK":      true,
	"CONSTRAINT": true,
	"EXCLUDE":    true,
	"FOREIGN":    true,
	"FULLTEXT":   true,
	"INDEX":      true,
	"KEY":        true,
	"PARTITION":  true,
	"PRIMARY":    true,
	"SPATIAL":    true,
	"UNIQUE":     true,
}

// isTableClauseKeyword reports whether an ADD or DROP target is a clause keyword
// rather than a column. After an explicit COLUMN keyword, or when quoted as in
// "primary", the target is always a column name.
func isTableClauseKeyword(columnKeyword, raw string) bool {
	if columnKeyword != "" || strings.ContainsAny(raw, "\"'`") {
		return false
	}
	return tableClauseKeywords[strings.ToUpper(strings.TrimSpace(raw))]
}

// CleanIdentifier strips quotes or schema prefixes (e.g. `public."users"` -> `users`).
func CleanIdentifier(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.Trim(raw, `"'`+"`")
	if idx := strings.LastIndex(raw, "."); idx != -1 {
		raw = raw[idx+1:]
	}
	return strings.Trim(raw, `"'`+"`")
}

// ParseDiff parses all SQL statements and classifies individual DDL operations.
func (p *DDLParser) ParseDiff(sqlContent string) ([]DDLOperation, error) {
	statements := SplitStatementsForEngine(sqlContent, p.Engine)
	var operations []DDLOperation

	for idx, stmt := range statements {
		op := p.classifyStatement(stmt, idx+1)
		operations = append(operations, op)
	}

	return operations, nil
}

func (p *DDLParser) classifyStatement(stmt string, line int) DDLOperation {
	trimmed := strings.TrimSpace(stmt)

	// 1. DROP TABLE
	if m := reDropTable.FindStringSubmatch(trimmed); len(m) > 1 {
		return DDLOperation{
			Type:        "DROP_TABLE",
			TargetTable: CleanIdentifier(m[1]),
			RawSQL:      trimmed,
			LineNumber:  line,
		}
	}

	// 2. TRUNCATE
	if m := reTruncate.FindStringSubmatch(trimmed); len(m) > 1 {
		return DDLOperation{
			Type:        "TRUNCATE",
			TargetTable: CleanIdentifier(m[1]),
			RawSQL:      trimmed,
			LineNumber:  line,
		}
	}

	// 3. DROP FOREIGN KEY (MySQL)
	if m := reDropForeignKey.FindStringSubmatch(trimmed); len(m) > 2 {
		return DDLOperation{
			Type:        "DROP_CONSTRAINT",
			TargetTable: CleanIdentifier(m[1]),
			RawSQL:      trimmed,
			LineNumber:  line,
		}
	}

	// 4. DROP CONSTRAINT
	if m := reDropConstraint.FindStringSubmatch(trimmed); len(m) > 2 {
		return DDLOperation{
			Type:        "DROP_CONSTRAINT",
			TargetTable: CleanIdentifier(m[1]),
			RawSQL:      trimmed,
			LineNumber:  line,
		}
	}

	// 5. DROP COLUMN
	if m := reDropColumn.FindStringSubmatch(trimmed); len(m) > 3 {
		col := CleanIdentifier(m[3])
		if !isTableClauseKeyword(m[2], m[3]) {
			return DDLOperation{
				Type:         "DROP_COLUMN",
				TargetTable:  CleanIdentifier(m[1]),
				TargetColumn: col,
				RawSQL:       trimmed,
				LineNumber:   line,
			}
		}
	}

	// 6. ALTER COLUMN TYPE
	if m := reAlterColType.FindStringSubmatch(trimmed); len(m) > 2 {
		return DDLOperation{
			Type:         "ALTER_TYPE",
			TargetTable:  CleanIdentifier(m[1]),
			TargetColumn: CleanIdentifier(m[2]),
			RawSQL:       trimmed,
			LineNumber:   line,
		}
	}

	// 7. MODIFY COLUMN (MySQL)
	if m := reModifyColumn.FindStringSubmatch(trimmed); len(m) > 2 {
		return DDLOperation{
			Type:         "ALTER_TYPE",
			TargetTable:  CleanIdentifier(m[1]),
			TargetColumn: CleanIdentifier(m[2]),
			RawSQL:       trimmed,
			LineNumber:   line,
		}
	}

	// 8. CHANGE COLUMN (MySQL)
	if m := reChangeColumn.FindStringSubmatch(trimmed); len(m) > 3 {
		return DDLOperation{
			Type:         "ALTER_TYPE",
			TargetTable:  CleanIdentifier(m[1]),
			TargetColumn: CleanIdentifier(m[2]),
			RawSQL:       trimmed,
			LineNumber:   line,
		}
	}

	// 9. RENAME COLUMN
	if m := reRenameColumn.FindStringSubmatch(trimmed); len(m) > 2 {
		return DDLOperation{
			Type:         "RENAME_COLUMN",
			TargetTable:  CleanIdentifier(m[1]),
			TargetColumn: CleanIdentifier(m[2]),
			RawSQL:       trimmed,
			LineNumber:   line,
		}
	}

	// 10. RENAME TABLE
	if m := reRenameTable.FindStringSubmatch(trimmed); len(m) > 2 {
		return DDLOperation{
			Type:        "RENAME_TABLE",
			TargetTable: CleanIdentifier(m[1]),
			RawSQL:      trimmed,
			LineNumber:  line,
		}
	}

	// 9. DROP INDEX
	if m := reDropIndex.FindStringSubmatch(trimmed); len(m) > 1 {
		return DDLOperation{
			Type:        "DROP_INDEX",
			TargetTable: CleanIdentifier(m[1]),
			RawSQL:      trimmed,
			LineNumber:  line,
		}
	}

	// 10. CREATE INDEX
	if m := reCreateIndex.FindStringSubmatch(trimmed); len(m) > 2 {
		return DDLOperation{
			Type:        "ADD_INDEX",
			TargetTable: CleanIdentifier(m[2]),
			RawSQL:      trimmed,
			LineNumber:  line,
		}
	}

	// 11. ADD CONSTRAINT
	if m := reAddConstraint.FindStringSubmatch(trimmed); len(m) > 2 {
		return DDLOperation{
			Type:        "ADD_CONSTRAINT",
			TargetTable: CleanIdentifier(m[1]),
			RawSQL:      trimmed,
			LineNumber:  line,
		}
	}

	// 12. ADD COLUMN. Unnamed table constraints such as ADD PRIMARY KEY fall
	// through to GENERIC_DDL so they still get a manual-review HIGH rating.
	if m := reAddColumn.FindStringSubmatch(trimmed); len(m) > 3 && !isTableClauseKeyword(m[2], m[3]) {
		return DDLOperation{
			Type:         "ADD_COLUMN",
			TargetTable:  CleanIdentifier(m[1]),
			TargetColumn: CleanIdentifier(m[3]),
			RawSQL:       trimmed,
			LineNumber:   line,
		}
	}

	// 13. CREATE TABLE
	if m := reCreateTable.FindStringSubmatch(trimmed); len(m) > 1 {
		return DDLOperation{
			Type:        "CREATE_TABLE",
			TargetTable: CleanIdentifier(m[1]),
			RawSQL:      trimmed,
			LineNumber:  line,
		}
	}

	// Default fallback generic operation
	return DDLOperation{
		Type:       "GENERIC_DDL",
		RawSQL:     trimmed,
		LineNumber: line,
	}
}
