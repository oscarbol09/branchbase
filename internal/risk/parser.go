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

var (
	reDropTable     = regexp.MustCompile(`(?i)^\s*DROP\s+TABLE(?:\s+IF\s+EXISTS)?\s+([^\s;,]+)`)
	reTruncate      = regexp.MustCompile(`(?i)^\s*TRUNCATE(?:\s+TABLE)?\s+([^\s;,]+)`)
	reDropColumn    = regexp.MustCompile(`(?i)^\s*ALTER\s+TABLE\s+([^\s;]+)\s+DROP\s+(?:COLUMN\s+)?([^\s;,]+)`)
	reAlterColType  = regexp.MustCompile(`(?i)^\s*ALTER\s+TABLE\s+([^\s;]+)\s+ALTER\s+(?:COLUMN\s+)?([^\s;]+)\s+TYPE\s+([^;,]+)`)
	reModifyColumn  = regexp.MustCompile(`(?i)^\s*ALTER\s+TABLE\s+([^\s;]+)\s+MODIFY\s+(?:COLUMN\s+)?([^\s;,]+)`)
	reChangeColumn  = regexp.MustCompile(`(?i)^\s*ALTER\s+TABLE\s+([^\s;]+)\s+CHANGE\s+(?:COLUMN\s+)?([^\s;]+)\s+([^\s;,]+)`)
	reDropForeignKey= regexp.MustCompile(`(?i)^\s*ALTER\s+TABLE\s+([^\s;]+)\s+DROP\s+FOREIGN\s+KEY\s+([^\s;,]+)`)
	reDropConstraint= regexp.MustCompile(`(?i)^\s*ALTER\s+TABLE\s+([^\s;]+)\s+DROP\s+CONSTRAINT\s+([^\s;,]+)`)
	reDropIndex     = regexp.MustCompile(`(?i)^\s*DROP\s+INDEX(?:\s+IF\s+EXISTS)?\s+([^\s;,]+)`)
	reCreateIndex   = regexp.MustCompile(`(?i)^\s*CREATE(?:\s+UNIQUE)?\s+INDEX(?:\s+CONCURRENTLY)?\s+(?:IF\s+NOT\s+EXISTS\s+)?([^\s;]+)\s+ON\s+([^\s;(]+)`)
	reAddColumn     = regexp.MustCompile(`(?i)^\s*ALTER\s+TABLE\s+([^\s;]+)\s+ADD\s+(?:COLUMN\s+)?([^\s;,]+)`)
	reCreateTable   = regexp.MustCompile(`(?i)^\s*CREATE\s+TABLE(?:\s+IF\s+NOT\s+EXISTS)?\s+([^\s;(]+)`)
	reAddConstraint = regexp.MustCompile(`(?i)^\s*ALTER\s+TABLE\s+([^\s;]+)\s+ADD\s+CONSTRAINT\s+([^\s;,]+)`)
	reRenameColumn  = regexp.MustCompile(`(?i)^\s*ALTER\s+TABLE\s+([^\s;]+)\s+RENAME\s+(?:COLUMN\s+)?([^\s;]+)\s+TO\s+([^\s;,]+)`)
	reRenameTable   = regexp.MustCompile(`(?i)^\s*ALTER\s+TABLE\s+([^\s;]+)\s+RENAME\s+TO\s+([^\s;,]+)`)
)

// postgresDollarQuoteEnd returns the offset after a complete dollar-quoted
// string at start, or -1 if the dollar sign is not an opening delimiter.
func postgresDollarQuoteEnd(sql string, start int) int {
	// PostgreSQL permits non-ASCII bytes in unquoted identifiers. A tag
	// follows the same rules, except that it cannot contain another '$'.
	isStart := func(b byte) bool {
		return b == '_' || b >= 0x80 || ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z')
	}
	isDigit := func(b byte) bool { return '0' <= b && b <= '9' }
	if start > 0 && (isStart(sql[start-1]) || isDigit(sql[start-1]) || sql[start-1] == '$') {
		return -1 // Part of an identifier, e.g. price$usd$net.
	}

	end := start + 1
	if end < len(sql) && isDigit(sql[end]) {
		return -1 // Positional parameter, e.g. $1.
	}
	for end < len(sql) && (isStart(sql[end]) || isDigit(sql[end])) {
		end++
	}
	if end == len(sql) || sql[end] != '$' {
		return -1
	}
	tag := sql[start : end+1]
	closeAt := strings.Index(sql[end+1:], tag)
	if closeAt < 0 {
		return -1
	}
	return end + 1 + closeAt + len(tag)
}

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
			if end := postgresDollarQuoteEnd(sql, i); end >= 0 {
				out.WriteString(sql[i:end])
				i = end
				continue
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
	isPostgres := strings.EqualFold(engine, "postgres") || strings.EqualFold(engine, "postgresql") || engine == ""

	for i := 0; i < len(cleaned); i++ {
		r := cleaned[i]
		if isPostgres && r == '$' && !inSingleQuote && !inDoubleQuote && !inBacktickQuote {
			if end := postgresDollarQuoteEnd(cleaned, i); end >= 0 {
				current.WriteString(cleaned[i:end])
				i = end - 1
				continue
			}
		}

		if r == '\\' && inSingleQuote && i+1 < len(cleaned) {
			current.WriteByte(r)
			i++
			current.WriteByte(cleaned[i])
			continue
		}
		if r == '\'' && !inDoubleQuote && !inBacktickQuote {
			inSingleQuote = !inSingleQuote
		} else if r == '"' && !inSingleQuote && !inBacktickQuote {
			inDoubleQuote = !inDoubleQuote
		} else if r == '`' && !inSingleQuote && !inDoubleQuote {
			inBacktickQuote = !inBacktickQuote
		}

		if r == ';' && !inSingleQuote && !inDoubleQuote && !inBacktickQuote {
			stmt := strings.TrimSpace(current.String())
			if stmt != "" && !isIgnoredStatement(stmt) {
				statements = append(statements, stmt)
			}
			current.Reset()
		} else {
			current.WriteByte(r)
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

// CleanIdentifier strips quotes or schema prefixes (e.g. `public."users"` -> `users`).
func CleanIdentifier(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.Trim(raw, `"'` + "`")
	if idx := strings.LastIndex(raw, "."); idx != -1 {
		raw = raw[idx+1:]
	}
	return strings.Trim(raw, `"'` + "`")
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
	if m := reDropColumn.FindStringSubmatch(trimmed); len(m) > 2 {
		col := CleanIdentifier(m[2])
		if !strings.EqualFold(col, "FOREIGN") && !strings.EqualFold(col, "CONSTRAINT") && !strings.EqualFold(col, "INDEX") && !strings.EqualFold(col, "KEY") {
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

	// 12. ADD COLUMN
	if m := reAddColumn.FindStringSubmatch(trimmed); len(m) > 2 {
		return DDLOperation{
			Type:         "ADD_COLUMN",
			TargetTable:  CleanIdentifier(m[1]),
			TargetColumn: CleanIdentifier(m[2]),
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
