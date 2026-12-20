package sqlite

import (
	"context"
	"os"
	"database/sql"
	_ "modernc.org/sqlite"
	"path/filepath"
	"testing"

	"github.com/branchbase/branchbase/internal/driver"
)

func TestFormatDBPathCustomDefaultBranch(t *testing.T) {
	t.Parallel()
	drv, err := New(Config{BasePath: "myapp_dev.db", DefaultBranch: "develop"})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	tests := []struct {
		branch   string
		expected string
	}{
		{"develop", "myapp_dev.db"},
		{"staging", "myapp_dev_staging.db"},
		{"main", "myapp_dev_main.db"},
		{"release/v1", "myapp_dev_release_v1.db"},
	}
	for _, tt := range tests {
		t.Run(tt.branch, func(t *testing.T) {
			t.Parallel()
			got := drv.formatDBPath(tt.branch)
			if got != tt.expected {
				t.Errorf("formatDBPath(%q) = %q; want %q", tt.branch, got, tt.expected)
			}
		})
	}
}

func TestDriverRegistration(t *testing.T) {
	drv, err := driver.GetDriver("sqlite", map[string]interface{}{
		"path": "test_app.db",
	})
	if err != nil {
		t.Fatalf("driver.GetDriver('sqlite') failed: %v", err)
	}
	if drv.Name() != "sqlite" {
		t.Fatalf("drv.Name() = %q, want 'sqlite'", drv.Name())
	}
}

func TestPing(t *testing.T) {
	tempDir := t.TempDir()
	basePath := filepath.Join(tempDir, "app.db")

	drv, err := New(Config{BasePath: basePath})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	ctx := context.Background()
	// Ping when file does not exist yet (parent dir exists and is writable)
	if err := drv.Ping(ctx); err != nil {
		t.Fatalf("Ping failed before file creation: %v", err)
	}

	// Create dummy file
	createDummyDB(t, basePath)

	// Ping when file exists and is readable
	if err := drv.Ping(ctx); err != nil {
		t.Fatalf("Ping failed after file creation: %v", err)
	}
}

func TestCreateBranchAndExists(t *testing.T) {
	tempDir := t.TempDir()
	basePath := filepath.Join(tempDir, "myapp_dev.db")

	drv, err := New(Config{BasePath: basePath})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	ctx := context.Background()

	// Source does not exist yet -> CreateBranch should fail
	if err := drv.CreateBranch(ctx, "main", "feature/auth"); err == nil {
		t.Fatal("expected error creating branch from non-existent source, got nil")
	}

	// Create source base file
	sourceContent := []byte("sqlite-header-test-data-block-12345")
	if err := os.WriteFile(basePath, sourceContent, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Check branch existence before cloning
	exists, err := drv.BranchExists(ctx, "feature/auth")
	if err != nil {
		t.Fatalf("BranchExists: %v", err)
	}
	if exists {
		t.Fatal("expected feature/auth to not exist before clone")
	}

	// Clone from main into feature/auth
	if err := drv.CreateBranch(ctx, "main", "feature/auth"); err != nil {
		t.Fatalf("CreateBranch failed: %v", err)
	}

	// Check branch existence after cloning
	exists, err = drv.BranchExists(ctx, "feature/auth")
	if err != nil {
		t.Fatalf("BranchExists: %v", err)
	}
	if !exists {
		t.Fatal("expected feature/auth to exist after clone")
	}

	// Target file name must be sanitized: feature/auth -> myapp_dev_feature_auth.db
	targetPath := filepath.Join(tempDir, "myapp_dev_feature_auth.db")
	clonedContent, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatalf("ReadFile(targetPath): %v", err)
	}
	if string(clonedContent) != string(sourceContent) {
		t.Fatalf("cloned content = %q, want %q", string(clonedContent), string(sourceContent))
	}
}

func TestDataIsolation(t *testing.T) {
	tempDir := t.TempDir()
	basePath := filepath.Join(tempDir, "myapp_dev.db")

	drv, err := New(Config{BasePath: basePath})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	ctx := context.Background()
	initialContent := []byte("original-unmutated-main-database")
	if err := os.WriteFile(basePath, initialContent, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Create branch
	if err := drv.CreateBranch(ctx, "main", "feature/payments"); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}

	// Mutate branch database
	branchPath := filepath.Join(tempDir, "myapp_dev_feature_payments.db")
	mutatedContent := []byte("mutated-payments-branch-data-modified-rows")
	if err := os.WriteFile(branchPath, mutatedContent, 0o644); err != nil {
		t.Fatalf("WriteFile branch: %v", err)
	}

	// Assert source database was NOT modified
	sourceAfter, err := os.ReadFile(basePath)
	if err != nil {
		t.Fatalf("ReadFile source: %v", err)
	}
	if string(sourceAfter) != string(initialContent) {
		t.Fatalf("source database mutated! got %q, want %q", string(sourceAfter), string(initialContent))
	}
}

func TestListBranches(t *testing.T) {
	tempDir := t.TempDir()
	basePath := filepath.Join(tempDir, "myapp_dev.db")

	drv, err := New(Config{BasePath: basePath})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	ctx := context.Background()
	createDummyDB(t, basePath)
	createDummyDB(t, filepath.Join(tempDir, "myapp_dev_feat1.db"))
	createDummyDB(t, filepath.Join(tempDir, "myapp_dev_feat2.db"))
	// Sidecar and unrelated files should be ignored
	createDummyDB(t, filepath.Join(tempDir, "myapp_dev_feat1.db-wal"))
	createDummyDB(t, filepath.Join(tempDir, "unrelated.txt"))

	branches, err := drv.ListBranches(ctx)
	if err != nil {
		t.Fatalf("ListBranches failed: %v", err)
	}

	if len(branches) != 3 {
		t.Fatalf("got %d branches, want 3", len(branches))
	}

	branchMap := make(map[string]driver.BranchInfo)
	for _, b := range branches {
		branchMap[b.Name] = b
	}

	mainBranch, ok := branchMap["main"]
	if !ok {
		t.Fatal("missing 'main' branch in list")
	}
	if !mainBranch.IsProtected {
		t.Fatal("expected 'main' branch to be marked as protected")
	}

	feat1, ok := branchMap["feat1"]
	if !ok {
		t.Fatal("missing 'feat1' branch in list")
	}
	if feat1.IsProtected {
		t.Fatal("expected 'feat1' branch to NOT be protected")
	}
}

func TestListBranchesExtensionlessBase(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"mydb", "mydb_feature_one", "mydb_backup.tar.gz", "mydb_schema.sql", "mydb_notes.txt"} {
		createDummyDB(t, filepath.Join(dir, name))
	}

	drv, err := New(Config{BasePath: filepath.Join(dir, "mydb")})
	if err != nil {
		t.Fatal(err)
	}
	branches, err := drv.ListBranches(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]bool{"main": true, "feature_one": false}
	for _, branch := range branches {
		protected, ok := want[branch.Name]
		if !ok || branch.IsProtected != protected {
			t.Errorf("unexpected branch: %+v", branch)
		}
		delete(want, branch.Name)
	}
	if len(want) != 0 {
		t.Errorf("missing branches: %v", want)
	}
}

func TestDeleteBranchProtection(t *testing.T) {
	tempDir := t.TempDir()
	basePath := filepath.Join(tempDir, "myapp_dev.db")

	drv, err := New(Config{BasePath: basePath})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	ctx := context.Background()
	createDummyDB(t, basePath)

	// Attempting to delete main must fail with protection error
	for _, protected := range []string{"main", "master", "default", ""} {
		if err := drv.DeleteBranch(ctx, protected); err == nil {
			t.Fatalf("expected error deleting protected branch %q, got nil", protected)
		}
	}

	// Base file must still exist
	if _, err := os.Stat(basePath); err != nil {
		t.Fatalf("base database was deleted: %v", err)
	}

	// Create and then delete ephemeral branch
	if err := drv.CreateBranch(ctx, "main", "temp-branch"); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	branchPath := filepath.Join(tempDir, "myapp_dev_temp_branch.db")
	if _, err := os.Stat(branchPath); err != nil {
		t.Fatalf("branch file does not exist before delete: %v", err)
	}

	if err := drv.DeleteBranch(ctx, "temp-branch"); err != nil {
		t.Fatalf("DeleteBranch failed: %v", err)
	}

	if _, err := os.Stat(branchPath); !os.IsNotExist(err) {
		t.Fatalf("expected branch file to be deleted, err: %v", err)
	}
}

func TestCreateBranchRefusesLiveWALAndSHMSidecars(t *testing.T) {
	tempDir := t.TempDir()
	basePath := filepath.Join(tempDir, "myapp_dev.db")

	drv, err := New(Config{BasePath: basePath})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	ctx := context.Background()
	createDummyDB(t, basePath)
	_ = os.WriteFile(basePath+"-wal", []byte("wal-bytes"), 0o644)
	_ = os.WriteFile(basePath+"-shm", []byte("shm-bytes"), 0o644)

	if err := drv.CreateBranch(ctx, "main", "wal-test"); err == nil {
		t.Fatal("expected CreateBranch to refuse a source with live SQLite sidecars")
	}

	targetDB := filepath.Join(tempDir, "myapp_dev_wal_test.db")
	if _, err := os.Stat(targetDB); !os.IsNotExist(err) {
		t.Fatalf("target database should not be created when source has sidecars, got stat error %v", err)
	}
}


func TestDeleteBranchCleansJournalSidecar(t *testing.T) {
	tempDir := t.TempDir()
	basePath := filepath.Join(tempDir, "myapp_dev.db")

	drv, err := New(Config{BasePath: basePath})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	ctx := context.Background()
	createDummyDB(t, basePath)

	// Create branch
	branchName := "feature-journal-test"
	if err := drv.CreateBranch(ctx, "main", branchName); err != nil {
		t.Fatalf("CreateBranch failed: %v", err)
	}

	branchPath := filepath.Join(tempDir, "myapp_dev_feature_journal_test.db")
	journalPath := branchPath + "-journal"
	if err := os.WriteFile(journalPath, []byte("dummy-journal-data"), 0o644); err != nil {
		t.Fatalf("failed to write dummy journal: %v", err)
	}

	// Delete branch
	if err := drv.DeleteBranch(ctx, branchName); err != nil {
		t.Fatalf("DeleteBranch failed: %v", err)
	}

	// Journal should be cleaned up
	if _, err := os.Stat(journalPath); !os.IsNotExist(err) {
		t.Fatalf("expected -journal file to be deleted by DeleteBranch, but it still exists (err=%v)", err)
	}

	// Recreating the branch should succeed cleanly
	if err := drv.CreateBranch(ctx, "main", branchName); err != nil {
		t.Fatalf("recreating branch failed due to leftover sidecar: %v", err)
	}
}


func createDummyDB(t *testing.T, path string) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("failed to open mock db: %v", err)
	}
	defer func() {
		_ = db.Close()
	}()
	_, err = db.Exec("CREATE TABLE IF NOT EXISTS dummy (id INTEGER);")
	if err != nil {
		t.Fatalf("failed to init mock db: %v", err)
	}
}

func TestSqliteNewEmptyPath(t *testing.T) {
	t.Parallel()
	_, err := New(Config{BasePath: ""})
	if err == nil {
		t.Fatal("expected error on empty BasePath, got nil")
	}
}

func TestSqliteRegistrationBaseDatabase(t *testing.T) {
	t.Parallel()
	drv, err := driver.GetDriver("sqlite", map[string]interface{}{
		"base_database": "orders",
	})
	if err != nil {
		t.Fatalf("failed to get sqlite driver: %v", err)
	}
	sDrv, ok := drv.(*SqliteDriver)
	if !ok {
		t.Fatalf("expected *SqliteDriver, got %T", drv)
	}
	if sDrv.cfg.BasePath != "orders.db" {
		t.Errorf("expected BasePath 'orders.db', got %q", sDrv.cfg.BasePath)
	}
}

func TestSqliteContextCancellation(t *testing.T) {
	t.Parallel()
	tempDir := t.TempDir()
	basePath := filepath.Join(tempDir, "cancel_test.db")
	createDummyDB(t, basePath)

	drv, err := New(Config{BasePath: basePath})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	if err := drv.Ping(ctx); err == nil {
		t.Error("expected error from Ping with cancelled context, got nil")
	}
	if _, err := drv.BranchExists(ctx, "feature"); err == nil {
		t.Error("expected error from BranchExists with cancelled context, got nil")
	}
	if err := drv.CreateBranch(ctx, "main", "feature"); err == nil {
		t.Error("expected error from CreateBranch with cancelled context, got nil")
	}
	if err := drv.DeleteBranch(ctx, "feature"); err == nil {
		t.Error("expected error from DeleteBranch with cancelled context, got nil")
	}
	if _, err := drv.ListBranches(ctx); err == nil {
		t.Error("expected error from ListBranches with cancelled context, got nil")
	}
}

func TestSqlitePingDirectoryError(t *testing.T) {
	t.Parallel()
	tempDir := t.TempDir()
	// BasePath is a directory, not a database file
	drv, err := New(Config{BasePath: tempDir})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	if err := drv.Ping(context.Background()); err == nil {
		t.Error("expected error when BasePath is a directory, got nil")
	}
}

