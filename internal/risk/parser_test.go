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
			sql:          "ALTER TABLE users DROP COLUMN IF EXISTS id;",
			expectedType: "DROP_COLUMN",
			targetTable:  "users",
			targetColumn: "id",
		},
		{
			sql:          `ALTER TABLE IF EXISTS ONLY "public"."users" DROP IF EXISTS "email";`,
			expectedType: "DROP_COLUMN",
			targetTable:  "users",
			targetColumn: "email",
		},
		{
			sql:          "ALTER TABLE users ADD COLUMN IF NOT EXISTS email TEXT;",
			expectedType: "ADD_COLUMN",
			targetTable:  "users",
			targetColumn: "email",
		},
		{
			sql:          "alter table if exists users add if not exists bio text;",
			expectedType: "ADD_COLUMN",
			targetTable:  "users",
			targetColumn: "bio",
		},
		{
			sql:          "ALTER TABLE ONLY orders DROP CONSTRAINT IF EXISTS fk_user;",
			expectedType: "DROP_CONSTRAINT",
			targetTable:  "orders",
		},
		{
			sql:          "ALTER TABLE ONLY orders ADD CONSTRAINT fk_user FOREIGN KEY (user_id) REFERENCES users(id);",
			expectedType: "ADD_CONSTRAINT",
			targetTable:  "orders",
		},
		{
			sql:          "ALTER TABLE ONLY orders ADD FOREIGN KEY (user_id) REFERENCES users(id);",
			expectedType: "GENERIC_DDL",
		},
		{
			sql:          "ALTER TABLE IF EXISTS users ADD PRIMARY KEY (id);",
			expectedType: "GENERIC_DDL",
		},
		{
			sql:          "ALTER TABLE ONLY users ADD UNIQUE (email);",
			expectedType: "GENERIC_DDL",
		},
		{
			sql:          "ALTER TABLE ONLY users ADD CHECK (id > 0);",
			expectedType: "GENERIC_DDL",
		},
		{
			sql:          "ALTER TABLE users ADD PRIMARY KEY (id);",
			expectedType: "GENERIC_DDL",
		},
		{
			sql:          "ALTER TABLE ONLY users DROP PRIMARY KEY;",
			expectedType: "GENERIC_DDL",
		},
		{
			sql:          "ALTER TABLE ONLY users ADD UNIQUE(email);",
			expectedType: "GENERIC_DDL",
		},
		{
			sql:          "ALTER TABLE ONLY users ADD CHECK(id > 0);",
			expectedType: "GENERIC_DDL",
		},
		{
			sql:          "ALTER TABLE settings ADD COLUMN key TEXT;",
			expectedType: "ADD_COLUMN",
			targetTable:  "settings",
			targetColumn: "key",
		},
		{
			sql:          "ALTER TABLE settings DROP COLUMN IF EXISTS key;",
			expectedType: "DROP_COLUMN",
			targetTable:  "settings",
			targetColumn: "key",
		},
		{
			sql:          "ALTER TABLE ONLY users ALTER COLUMN email TYPE VARCHAR(320);",
			expectedType: "ALTER_TYPE",
			targetTable:  "users",
			targetColumn: "email",
		},
		{
			sql:          "ALTER TABLE IF EXISTS users RENAME COLUMN email TO contact_email;",
			expectedType: "RENAME_COLUMN",
			targetTable:  "users",
			targetColumn: "email",
		},
		{
			sql:          `ALTER TABLE ONLY users ADD COLUMN "primary" BOOLEAN;`,
			expectedType: "ADD_COLUMN",
			targetTable:  "users",
			targetColumn: "primary",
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
		{
			sql:          "ALTER TABLE IF EXISTS orders DROP FOREIGN KEY IF EXISTS fk_customer_id;",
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
