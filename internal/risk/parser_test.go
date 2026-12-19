package risk

import (
	"testing"
)

func TestStripCommentsAndTransactions(t *testing.T) {
	sql := `
		-- This is a comment
		/* Multi-line
		   comment */
		ALTER TABLE users DROP COLUMN email;
		-- Another comment
	`
	cleaned := StripCommentsAndTransactions(sql)
	expected := "ALTER TABLE users DROP COLUMN email;"
	if cleaned != expected {
		t.Errorf("StripCommentsAndTransactions failed: got %q, expected %q", cleaned, expected)
	}
}

func TestStripCommentsAndTransactionsDialects(t *testing.T) {
	// 1. MySQL: Block comments do not nest. The first */ ends the comment.
	mysqlSQL := "/* /* */ DROP TABLE users; -- */"
	mysqlCleaned := StripCommentsAndTransactionsForEngine(mysqlSQL, "mysql")
	if mysqlCleaned != "DROP TABLE users;" {
		t.Errorf("expected MySQL non-nested comment to yield 'DROP TABLE users;', got %q", mysqlCleaned)
	}

	// 2. MySQL: Executable comments /*! ... */ should retain the SQL statement
	mysqlExecSQL := "/*!50000 DROP TABLE users */;"
	mysqlExecCleaned := StripCommentsAndTransactionsForEngine(mysqlExecSQL, "mysql")
	if mysqlExecCleaned != "DROP TABLE users ;" {
		t.Errorf("expected MySQL executable comment to retain statement, got %q", mysqlExecCleaned)
	}

	// 3. PostgreSQL: Block comments DO nest
	pgSQL := "/* outer /* inner */ still outer */ DROP TABLE users;"
	pgCleaned := StripCommentsAndTransactionsForEngine(pgSQL, "postgres")
	if pgCleaned != "DROP TABLE users;" {
		t.Errorf("expected Postgres nested comment to yield 'DROP TABLE users;', got %q", pgCleaned)
	}
}

func TestSplitStatements(t *testing.T) {
	sql := `
		BEGIN;
		CREATE TABLE users (id SERIAL PRIMARY KEY, name TEXT);
		INSERT INTO users (name) VALUES ('hello; world');
		ALTER TABLE users ADD COLUMN age INT;
		COMMIT;
	`
	stmts := SplitStatements(sql)
	if len(stmts) != 3 {
		t.Fatalf("expected 3 executable statements (excluding BEGIN/COMMIT), got %d: %v", len(stmts), stmts)
	}
}

func TestPostgresDollarQuotesAndParameters(t *testing.T) {
	const drop = "DROP TABLE obsolete_archive"
	tests := []struct {
		name  string
		first string
	}{
		{"parameters", "UPDATE employees SET salary = salary * 1.1 WHERE dept_id = $1 AND level = $2"},
		{"repeated parameters", "SELECT $1, $2, $1, $2"},
		{"numbered parameter beside quote", "SELECT $1, $$one;two$$"},
		{"identifier", "SELECT price$usd$net FROM products"},
		{"untagged", "DO $$ BEGIN PERFORM 1; END $$"},
		{"tagged", "DO $_body2$ BEGIN PERFORM $1; END $_body2$"},
		{"case sensitive", "SELECT $tag$one$TAG$;two$tag$"},
		{"long tag", "SELECT $a_long_tag_beyond_thirty_characters$one;two$a_long_tag_beyond_thirty_characters$"},
		{"non-ASCII tag", "SELECT $数据$one;--two$数据$"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sql := tt.first + "; " + drop + ";"
			stmts := SplitStatements(sql)
			if len(stmts) != 2 || stmts[0] != tt.first || stmts[1] != drop {
				t.Fatalf("unexpected statements: %q", stmts)
			}
			ops, err := NewDDLParser("postgres").ParseDiff(sql)
			if err != nil {
				t.Fatal(err)
			}
			if len(ops) != 2 || ops[1].Type != "DROP_TABLE" || ops[1].TargetTable != "obsolete_archive" {
				t.Fatalf("expected a separate DROP TABLE operation, got %+v", ops)
			}
		})
	}
}

func TestDDLParserOperations(t *testing.T) {
	parser := NewDDLParser("postgres")

	tests := []struct {
		sql          string
		expectedType string
		targetTable  string
		targetColumn string
	}{
		{
			sql:          "DROP TABLE IF EXISTS legacy_users;",
			expectedType: "DROP_TABLE",
			targetTable:  "legacy_users",
		},
		{
			sql:          "TRUNCATE TABLE sessions;",
			expectedType: "TRUNCATE",
			targetTable:  "sessions",
		},
		{
			sql:          `ALTER TABLE "public"."users" DROP COLUMN "email";`,
			expectedType: "DROP_COLUMN",
			targetTable:  "users",
			targetColumn: "email",
		},
		{
			sql:          "ALTER TABLE orders ALTER COLUMN amount TYPE NUMERIC(12,2);",
			expectedType: "ALTER_TYPE",
			targetTable:  "orders",
			targetColumn: "amount",
		},
		{
			sql:          "CREATE INDEX CONCURRENTLY idx_users_email ON users (email);",
			expectedType: "ADD_INDEX",
			targetTable:  "users",
		},
		{
			sql:          "ALTER TABLE orders ADD CONSTRAINT fk_orders_user FOREIGN KEY (user_id) REFERENCES users(id);",
			expectedType: "ADD_CONSTRAINT",
			targetTable:  "orders",
		},
		{
			sql:          "CREATE TABLE customers (id INT);",
			expectedType: "CREATE_TABLE",
			targetTable:  "customers",
		},
		{
			sql:          "ALTER TABLE users ADD COLUMN phone VARCHAR(20);",
			expectedType: "ADD_COLUMN",
			targetTable:  "users",
			targetColumn: "phone",
		},
		// MySQL Dialect tests
		{
			sql:          "ALTER TABLE products MODIFY COLUMN price DECIMAL(10,2);",
			expectedType: "ALTER_TYPE",
			targetTable:  "products",
			targetColumn: "price",
		},
		{
			sql:          "ALTER TABLE products CHANGE COLUMN old_sku new_sku VARCHAR(50);",
			expectedType: "ALTER_TYPE",
			targetTable:  "products",
			targetColumn: "old_sku",
		},
		{
			sql:          "ALTER TABLE orders DROP FOREIGN KEY fk_customer_id;",
			expectedType: "DROP_CONSTRAINT",
			targetTable:  "orders",
		},
		// SQLite Dialect tests
		{
			sql:          "ALTER TABLE items RENAME COLUMN desc TO description;",
			expectedType: "RENAME_COLUMN",
			targetTable:  "items",
			targetColumn: "desc",
		},
		{
			sql:          "ALTER TABLE old_items RENAME TO new_items;",
			expectedType: "RENAME_TABLE",
			targetTable:  "old_items",
		},
	}

	for _, tt := range tests {
		ops, err := parser.ParseDiff(tt.sql)
		if err != nil {
			t.Fatalf("ParseDiff failed for %q: %v", tt.sql, err)
		}
		if len(ops) != 1 {
			t.Fatalf("expected 1 operation for %q, got %d", tt.sql, len(ops))
		}
		op := ops[0]
		if op.Type != tt.expectedType {
			t.Errorf("SQL %q -> Type got %q, expected %q", tt.sql, op.Type, tt.expectedType)
		}
		if tt.targetTable != "" && op.TargetTable != tt.targetTable {
			t.Errorf("SQL %q -> Table got %q, expected %q", tt.sql, op.TargetTable, tt.targetTable)
		}
		if tt.targetColumn != "" && op.TargetColumn != tt.targetColumn {
			t.Errorf("SQL %q -> Column got %q, expected %q", tt.sql, op.TargetColumn, tt.targetColumn)
		}
	}
}
