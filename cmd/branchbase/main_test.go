package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/branchbase/branchbase/internal/config"
	"github.com/branchbase/branchbase/internal/tui"
)

func TestStatusDatabaseNameNilConfig(t *testing.T) {
	t.Parallel()
	got := statusDatabaseName(nil, "feature-x")
	want := "myapp_dev_feature-x"
	if got != want {
		t.Fatalf("statusDatabaseName(nil, feature-x) = %q, want %q", got, want)
	}
}

func TestDriverParamsForConfig(t *testing.T) {
	t.Parallel()

	cfg := config.DefaultConfig()
	for name, lightweight := range map[string]bool{
		"default":     false,
		"lightweight": true,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			params := driverParamsForConfig(&cfg, lightweight)
			if got := params["host"]; got != cfg.Connection.Host {
				t.Fatalf("host = %v, want %v", got, cfg.Connection.Host)
			}
			if got := params["default_branch"]; got != cfg.Proxy.DefaultBranch {
				t.Fatalf("default_branch = %v, want %v", got, cfg.Proxy.DefaultBranch)
			}

			if lightweight {
				if got := params["max_open_conns"]; got != 1 {
					t.Fatalf("max_open_conns = %v, want 1", got)
				}
				if got := params["max_idle_conns"]; got != 1 {
					t.Fatalf("max_idle_conns = %v, want 1", got)
				}
				return
			}

			if _, ok := params["max_open_conns"]; ok {
				t.Fatal("default params must not override max_open_conns")
			}
			if _, ok := params["max_idle_conns"]; ok {
				t.Fatal("default params must not override max_idle_conns")
			}
		})
	}
}

func TestStatusDatabaseNameUsesConfig(t *testing.T) {
	t.Parallel()
	cfg := config.DefaultConfig()
	got := statusDatabaseName(&cfg, "feature-x")
	want := cfg.DatabaseNameForBranch("feature-x")
	if got != want {
		t.Fatalf("statusDatabaseName(&cfg, feature-x) = %q, want %q", got, want)
	}
}

func TestStatusOutputJSONMarshal(t *testing.T) {
	t.Parallel()
	info := statusOutput{
		Branch:         "main",
		Sanitized:      "main",
		Database:       "myapp_dev_main",
		Driver:         "postgres",
		ProxyPort:      5432,
		Backend:        "127.0.0.1:5433",
		HooksInstalled: true,
	}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	for _, key := range []string{"branch", "sanitized", "database", "driver", "proxy_port", "backend", "hooks_installed"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("missing key %q in JSON: %s", key, raw)
		}
	}
}

func TestBuildStatusMissingConfigDefaults(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// Not a git repo and no config — should still return graceful defaults, not panic.
	info, _ := buildStatus(dir)
	if info.Branch != "unknown" {
		t.Fatalf("branch = %q, want unknown", info.Branch)
	}
	if info.Driver != "postgres" {
		t.Fatalf("driver = %q, want postgres", info.Driver)
	}
	if info.Database == "" {
		t.Fatal("database should have a fallback value")
	}
	raw, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		t.Fatalf("MarshalIndent: %v", err)
	}
	if !json.Valid(raw) {
		t.Fatalf("invalid JSON: %s", raw)
	}
}

func TestBuildStatusWithConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Connection.BaseDatabase = "myapp_dev"
	cfg.Proxy.ListenPort = 5433
	cfg.Connection.Host = "127.0.0.1"
	cfg.Connection.Port = 5432
	if err := cfg.SaveJSON(filepath.Join(dir, ".branchbase.json")); err != nil {
		t.Fatalf("SaveJSON: %v", err)
	}
	// init a git repo on main so ResolveCurrentBranch works
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	// Without a real git repo ResolveCurrentBranch may fail — that's ok; focus on config fields.
	info, _ := buildStatus(dir)
	if info.Driver != "postgres" {
		t.Fatalf("driver = %q", info.Driver)
	}
	if info.ProxyPort != 5433 {
		t.Fatalf("proxy_port = %d, want 5433", info.ProxyPort)
	}
	if info.Backend != "127.0.0.1:5432" {
		t.Fatalf("backend = %q, want 127.0.0.1:5432", info.Backend)
	}
}

func TestFormatBytes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		bytes int64
		want  string
	}{
		{500, "500 B"},
		{1024, "1.0 KB"},
		{1536, "1.5 KB"},
		{1024 * 1024, "1.0 MB"},
		{1024 * 1024 * 1024, "1.0 GB"},
	}
	for _, tt := range tests {
		got := formatBytes(tt.bytes)
		if got != tt.want {
			t.Errorf("formatBytes(%d) = %q, want %q", tt.bytes, got, tt.want)
		}
	}
}

func TestRunSwitchAndListWithSqlite(t *testing.T) {
	dir := t.TempDir()

	// 1. Create base sqlite database
	baseDB := filepath.Join(dir, "app_dev.db")
	if err := os.WriteFile(baseDB, []byte("SQLite format 3\x00base-content"), 0644); err != nil {
		t.Fatalf("failed to create base db: %v", err)
	}

	// 2. Write config pointing to sqlite
	cfg := config.DefaultConfig()
	cfg.Driver = "sqlite"
	cfg.Connection.BaseDatabase = baseDB
	cfg.Connection.Path = baseDB
	cfg.Proxy.DefaultBranch = "main"

	if err := cfg.SaveJSON(filepath.Join(dir, ".branchbase.json")); err != nil {
		t.Fatalf("SaveJSON: %v", err)
	}

	// 3. runSwitch with --no-create
	runSwitch(dir, "feature/dry-test", true)
	branchDBPath := filepath.Join(dir, "app_dev_feature_dry_test.db")
	if _, err := os.Stat(branchDBPath); !os.IsNotExist(err) {
		t.Fatalf("expected %s not to exist after switch --no-create", branchDBPath)
	}

	// 4. runSwitch normal (should provision database)
	runSwitch(dir, "feature/auth-v1", false)
	authDBPath := filepath.Join(dir, "app_dev_feature_auth_v1.db")
	if _, err := os.Stat(authDBPath); err != nil {
		t.Fatalf("expected %s to exist after switch, got err: %v", authDBPath, err)
	}

	// 5. runSwitch again (idempotent, already exists)
	runSwitch(dir, "feature/auth-v1", false)

	// 6. runList (both table and json)
	runList(dir, false)
	runList(dir, true)
}

func initGitRepo(t *testing.T, dir string) {
	t.Helper()

	commands := [][]string{
		{"init", "-b", "main"},
		{"config", "user.name", "BranchBase Tests"},
		{"config", "user.email", "branchbase-tests@example.invalid"},
		{"commit", "--allow-empty", "-m", "initial"},
	}
	for _, args := range commands {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
		}
	}
}

func writePruneSQLiteConfig(t *testing.T, dir string) {
	t.Helper()

	baseDB := filepath.Join(dir, "dev.db")
	if err := os.WriteFile(baseDB, []byte("base-db-content"), 0644); err != nil {
		t.Fatalf("write base db: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.Driver = "sqlite"
	cfg.Connection.BaseDatabase = baseDB
	cfg.Connection.Path = baseDB
	cfg.Proxy.DefaultBranch = "main"
	if err := cfg.SaveJSON(filepath.Join(dir, ".branchbase.json")); err != nil {
		t.Fatalf("save config: %v", err)
	}
}

func runPruneFailureHelper(t *testing.T, dir string) (string, int) {
	t.Helper()

	cmd := exec.Command(os.Args[0], "-test.run=^TestRunPruneGitResolutionFailureHelper$")
	cmd.Env = append(os.Environ(),
		"BRANCHBASE_PRUNE_HELPER=1",
		"BRANCHBASE_PRUNE_DIR="+dir,
	)
	output, err := cmd.CombinedOutput()
	if err == nil {
		return string(output), 0
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("run prune helper: %v", err)
	}
	return string(output), exitErr.ExitCode()
}

func TestRunPruneGitResolutionFailureHelper(t *testing.T) {
	if os.Getenv("BRANCHBASE_PRUNE_HELPER") != "1" {
		return
	}
	runPrune(os.Getenv("BRANCHBASE_PRUNE_DIR"), true, false)
}

func TestRunPruneFailsWhenActiveBranchCannotBeResolved(t *testing.T) {
	dir := t.TempDir()
	writePruneSQLiteConfig(t, dir)

	// Case 1: No .git directory at all
	output, exitCode := runPruneFailureHelper(t, dir)
	if exitCode != 1 {
		t.Fatalf("exit code = %d, want 1\noutput:\n%s", exitCode, output)
	}
	if !strings.Contains(output, "Failed to resolve active Git branch") {
		t.Fatalf("missing active branch resolution error:\n%s", output)
	}
	if strings.Contains(output, "All branch databases are up to date") {
		t.Fatalf("prune reported a false success after Git resolution failed:\n%s", output)
	}

	// Case 2: Detached HEAD state
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	// Write 40-character raw commit hash representing detached HEAD
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("0123456789abcdef0123456789abcdef01234567\n"), 0644); err != nil {
		t.Fatalf("write detached HEAD: %v", err)
	}

	outputDetached, exitCodeDetached := runPruneFailureHelper(t, dir)
	if exitCodeDetached != 1 {
		t.Fatalf("detached HEAD exit code = %d, want 1\noutput:\n%s", exitCodeDetached, outputDetached)
	}
	if !strings.Contains(outputDetached, "Failed to resolve active Git branch") {
		t.Fatalf("missing active branch resolution error for detached HEAD:\n%s", outputDetached)
	}
}

func TestRunPruneFailsWhenMergedBranchesCannotBeResolved(t *testing.T) {
	dir := t.TempDir()
	writePruneSQLiteConfig(t, dir)

	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(filepath.Join(gitDir, "refs", "heads"), 0755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0644); err != nil {
		t.Fatalf("write HEAD: %v", err)
	}
	// Keep a local main ref discoverable by the filesystem fallback, but make it
	// invalid so `git branch --merged main` fails deterministically.
	if err := os.WriteFile(filepath.Join(gitDir, "refs", "heads", "main"), []byte("not-a-commit\n"), 0644); err != nil {
		t.Fatalf("write main ref: %v", err)
	}

	output, exitCode := runPruneFailureHelper(t, dir)
	if exitCode != 1 {
		t.Fatalf("exit code = %d, want 1\noutput:\n%s", exitCode, output)
	}
	if !strings.Contains(output, "Failed to resolve merged Git branches") {
		t.Fatalf("missing merged branch resolution error:\n%s", output)
	}
	if strings.Contains(output, "All branch databases are up to date") {
		t.Fatalf("prune reported a false success after Git resolution failed:\n%s", output)
	}
}

func TestRunPruneWithSqlite(t *testing.T) {
	dir := t.TempDir()

	// 1. Initialize a real repository so merged-branch resolution is meaningful.
	initGitRepo(t, dir)

	baseDB := filepath.Join(dir, "dev.db")
	_ = os.WriteFile(baseDB, []byte("base-db-content"), 0644)

	cfg := config.DefaultConfig()
	cfg.Driver = "sqlite"
	cfg.Connection.BaseDatabase = baseDB
	cfg.Connection.Path = baseDB
	cfg.Proxy.DefaultBranch = "main"
	_ = cfg.SaveJSON(filepath.Join(dir, ".branchbase.json"))

	// Create an orphaned branch database (no git branch exists for it)
	orphanedDB := filepath.Join(dir, "dev_orphaned_feat.db")
	_ = os.WriteFile(orphanedDB, []byte("orphaned-content"), 0644)

	// 2. runPrune dry-run: should not delete
	runPrune(dir, true, false)
	if _, err := os.Stat(orphanedDB); err != nil {
		t.Fatalf("dry run must not delete database: %v", err)
	}

	// 3. runPrune force: should delete orphaned database
	runPrune(dir, false, true)
	if _, err := os.Stat(orphanedDB); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be deleted after force prune", orphanedDB)
	}
}

func TestRunHookTriggerWithSqlite(t *testing.T) {
	dir := t.TempDir()

	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	_ = os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/feature/hook-prewarm\n"), 0644)

	baseDB := filepath.Join(dir, "myapp.db")
	_ = os.WriteFile(baseDB, []byte("myapp-content"), 0644)

	cfg := config.DefaultConfig()
	cfg.Driver = "sqlite"
	cfg.Connection.BaseDatabase = baseDB
	cfg.Connection.Path = baseDB
	cfg.Strategy.SnapshotOnSwitch = true
	cfg.Proxy.DefaultBranch = "main"
	_ = cfg.SaveJSON(filepath.Join(dir, ".branchbase.json"))

	runHookTrigger(dir, nil)

	prewarmedDB := filepath.Join(dir, "myapp_feature_hook_prewarm.db")
	if _, err := os.Stat(prewarmedDB); err != nil {
		t.Fatalf("expected pre-warmed database %s to exist: %v", prewarmedDB, err)
	}
}

func TestRunHookTriggerFileCheckoutSkipped(t *testing.T) {
	dir := t.TempDir()

	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	_ = os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/feature/file-checkout\n"), 0644)

	baseDB := filepath.Join(dir, "myapp.db")
	_ = os.WriteFile(baseDB, []byte("myapp-content"), 0644)

	cfg := config.DefaultConfig()
	cfg.Driver = "sqlite"
	cfg.Connection.BaseDatabase = baseDB
	cfg.Connection.Path = baseDB
	cfg.Strategy.SnapshotOnSwitch = true
	cfg.Proxy.DefaultBranch = "main"
	_ = cfg.SaveJSON(filepath.Join(dir, ".branchbase.json"))

	// Post-checkout with flag "0" (single file checkout) should skip prewarming
	argsWithHookName := []string{"post-checkout", "HEAD~1", "HEAD", "0"}
	runHookTrigger(dir, argsWithHookName)

	targetDB := filepath.Join(dir, "myapp_feature_file_checkout.db")
	if _, err := os.Stat(targetDB); !os.IsNotExist(err) {
		t.Fatalf("expected database %s not to be created on file checkout flag '0'", targetDB)
	}

	// Direct 3 args with flag "0" should also skip
	argsDirect := []string{"HEAD~1", "HEAD", "0"}
	runHookTrigger(dir, argsDirect)

	if _, err := os.Stat(targetDB); !os.IsNotExist(err) {
		t.Fatalf("expected database %s not to be created on direct flag '0'", targetDB)
	}
}

func TestRunTUIWithSqlite(t *testing.T) {
	dir := t.TempDir()

	baseDB := filepath.Join(dir, "app_tui.db")
	if err := os.WriteFile(baseDB, []byte("SQLite format 3\x00tui-content"), 0644); err != nil {
		t.Fatalf("failed to create base db: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.Driver = "sqlite"
	cfg.Connection.BaseDatabase = baseDB
	cfg.Connection.Path = baseDB
	cfg.Proxy.DefaultBranch = "main"

	if err := cfg.SaveJSON(filepath.Join(dir, ".branchbase.json")); err != nil {
		t.Fatalf("SaveJSON: %v", err)
	}

	drv, err := getDriverForConfig(&cfg, false)
	if err != nil {
		t.Fatalf("getDriverForConfig: %v", err)
	}
	defer func() {
		_ = drv.Close()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Simulate user typing 'q' immediately to exit TUI
	input := strings.NewReader("q\n")
	var output bytes.Buffer

	if err := tui.Run(ctx, dir, &cfg, drv, input, &output); err != nil {
		t.Fatalf("tui.Run failed: %v", err)
	}

	outStr := output.String()
	if !strings.Contains(outStr, "BranchBase Dashboard") {
		t.Fatalf("expected output to contain dashboard header, got: %s", outStr)
	}
}

func TestRunInitWithDockerComposeAutoDetection(t *testing.T) {
	dir := t.TempDir()

	composeContent := `
services:
  db:
    image: postgres:15
    ports:
      - "5433:5432"
    environment:
      POSTGRES_USER: compose_user
      POSTGRES_PASSWORD: compose_password
      POSTGRES_DB: compose_app_dev
`
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte(composeContent), 0644); err != nil {
		t.Fatalf("failed to write compose file: %v", err)
	}

	_ = runInit(dir, true)

	cfgPath := filepath.Join(dir, ".branchbase.json")
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		t.Fatalf("expected .branchbase.json to be created")
	}

	loaded, err := config.LoadConfig(dir)
	if err != nil {
		t.Fatalf("failed to load generated config: %v", err)
	}

	if loaded.Driver != "postgres" {
		t.Errorf("loaded.Driver = %q, want postgres", loaded.Driver)
	}
	if loaded.Connection.Port != 5433 {
		t.Errorf("loaded.Connection.Port = %d, want 5433", loaded.Connection.Port)
	}
	if loaded.Connection.User != "compose_user" {
		t.Errorf("loaded.Connection.User = %q, want compose_user", loaded.Connection.User)
	}
	if loaded.Connection.BaseDatabase != "compose_app_dev" {
		t.Errorf("loaded.Connection.BaseDatabase = %q, want compose_app_dev", loaded.Connection.BaseDatabase)
	}
}

func TestRunInitPortCollisionWarning(t *testing.T) {
	dir := t.TempDir()

	composeContent := `
services:
  db:
    image: postgres:15
    ports:
      - "5432:5432"
    environment:
      POSTGRES_DB: collide_dev
`
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte(composeContent), 0644); err != nil {
		t.Fatalf("failed to write compose file: %v", err)
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	old := os.Stdout
	os.Stdout = w
	runErr := runInit(dir, true)
	_ = w.Close()
	os.Stdout = old
	if runErr != nil {
		t.Fatalf("runInit: %v", runErr)
	}
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(r); err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "Port Collision Detected") {
		t.Fatalf("expected collision warning in init output, got: %s", out)
	}
	if !strings.Contains(out, "5433:5432") {
		t.Fatalf("expected remap suggestion 5433:5432, got: %s", out)
	}

	loaded, err := config.LoadConfig(dir)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if loaded.Connection.Port != 5432 {
		t.Errorf("Connection.Port = %d, want 5432", loaded.Connection.Port)
	}
	if loaded.Proxy.ListenPort != 5432 {
		t.Errorf("Proxy.ListenPort = %d, want 5432", loaded.Proxy.ListenPort)
	}
}

func TestRunInitSkipHooks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	err := runInit(dir, true)
	if err != nil {
		t.Fatalf("expected runInit with skipHooks=true to succeed, got: %v", err)
	}

	cfgPath := filepath.Join(dir, ".branchbase.json")
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		t.Fatalf("expected .branchbase.json to be created")
	}
}

func TestRunInitPartialFailureOutsideGitRepo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	err := runInit(dir, false)
	if err == nil {
		t.Fatalf("expected runInit outside git repo with skipHooks=false to return error")
	}

	// Configuration file should still exist (partial initialization)
	cfgPath := filepath.Join(dir, ".branchbase.json")
	if _, statErr := os.Stat(cfgPath); statErr != nil {
		t.Fatalf("expected .branchbase.json to exist despite hook installation failure: %v", statErr)
	}
}

func TestRunInitFullSuccessInGitRepo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	initGitRepo(t, dir)

	err := runInit(dir, false)
	if err != nil {
		t.Fatalf("expected runInit inside git repo to succeed, got: %v", err)
	}

	cfgPath := filepath.Join(dir, ".branchbase.json")
	if _, statErr := os.Stat(cfgPath); statErr != nil {
		t.Fatalf("expected .branchbase.json to exist: %v", statErr)
	}

	hookFile := filepath.Join(dir, ".git", "hooks", "post-checkout")
	if _, statErr := os.Stat(hookFile); statErr != nil {
		t.Fatalf("expected post-checkout hook to be installed: %v", statErr)
	}
}

func TestExtractConfigFlag(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		args         []string
		wantPath     string
		wantRemArgs  []string
	}{
		{
			name:        "global flag before command",
			args:        []string{"--config", "/tmp/custom.yaml", "status", "--json"},
			wantPath:    "/tmp/custom.yaml",
			wantRemArgs: []string{"status", "--json"},
		},
		{
			name:        "short flag before command",
			args:        []string{"-c", "/tmp/custom.yaml", "status"},
			wantPath:    "/tmp/custom.yaml",
			wantRemArgs: []string{"status"},
		},
		{
			name:        "global flag with equals before command",
			args:        []string{"--config=/tmp/custom.yaml", "status"},
			wantPath:    "/tmp/custom.yaml",
			wantRemArgs: []string{"status"},
		},
		{
			name:        "short flag with equals",
			args:        []string{"-c=/tmp/custom.yaml", "proxy"},
			wantPath:    "/tmp/custom.yaml",
			wantRemArgs: []string{"proxy"},
		},
		{
			name:        "flag after command",
			args:        []string{"switch", "feature/auth", "--config", "/tmp/custom.yaml", "--no-create"},
			wantPath:    "/tmp/custom.yaml",
			wantRemArgs: []string{"switch", "feature/auth", "--no-create"},
		},
		{
			name:        "no config flag",
			args:        []string{"status", "--json"},
			wantPath:    "",
			wantRemArgs: []string{"status", "--json"},
		},
		{
			name:        "trailing flag without value",
			args:        []string{"status", "--config"},
			wantPath:    "",
			wantRemArgs: []string{"status"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gotPath, gotRem := extractConfigFlag(tt.args)
			if gotPath != tt.wantPath {
				t.Errorf("extractConfigFlag() gotPath = %q, want %q", gotPath, tt.wantPath)
			}
			if len(gotRem) != len(tt.wantRemArgs) {
				t.Fatalf("extractConfigFlag() gotRem len = %d, want %d: %v vs %v", len(gotRem), len(tt.wantRemArgs), gotRem, tt.wantRemArgs)
			}
			for i := range gotRem {
				if gotRem[i] != tt.wantRemArgs[i] {
					t.Errorf("gotRem[%d] = %q, want %q", i, gotRem[i], tt.wantRemArgs[i])
				}
			}
		})
	}
}

func TestBuildStatusWithCustomConfigPath(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	initGitRepo(t, dir)

	customConfigPath := filepath.Join(dir, "monorepo-branchbase.yaml")
	content := []byte(`
driver: mysql
connection:
  host: 10.0.0.5
  port: 3307
  user: custom_admin
  base_database: monorepo_dev
proxy:
  listen_port: 6543
  default_branch: trunk
`)
	if err := os.WriteFile(customConfigPath, content, 0644); err != nil {
		t.Fatalf("write custom config: %v", err)
	}

	info, err := buildStatus(dir, customConfigPath)
	if err != nil {
		t.Fatalf("buildStatus with custom config failed: %v", err)
	}

	if info.Driver != "mysql" {
		t.Errorf("expected driver 'mysql', got %q", info.Driver)
	}
	if info.ProxyPort != 6543 {
		t.Errorf("expected proxy port 6543, got %d", info.ProxyPort)
	}
	if info.Backend != "10.0.0.5:3307" {
		t.Errorf("expected backend '10.0.0.5:3307', got %q", info.Backend)
	}
	if !strings.HasPrefix(info.Database, "monorepo_dev") {
		t.Errorf("expected database prefix 'monorepo_dev', got %q", info.Database)
	}
}

func TestBuildStatusWithCustomConfigPathNotFound(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	missingPath := filepath.Join(dir, "non-existent-config.yaml")
	_, err := buildStatus(dir, missingPath)
	if err == nil {
		t.Fatal("expected error when custom config file does not exist, got nil")
	}
}

func TestCustomConfigFileEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping binary build in short mode")
	}

	tempDir := t.TempDir()
	bin := filepath.Join(tempDir, "branchbase")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = "."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	repoDir := t.TempDir()
	initGitRepo(t, repoDir)

	// Create custom config outside the repo directory
	customCfg := filepath.Join(tempDir, "external-config.yaml")
	yamlContent := []byte(`
driver: sqlite
connection:
  base_database: external_app.db
proxy:
  listen_port: 8888
  default_branch: main
`)
	if err := os.WriteFile(customCfg, yamlContent, 0644); err != nil {
		t.Fatalf("failed to write external config: %v", err)
	}

	// 1. Test: branchbase --config <path> status --json
	cmd1 := exec.Command(bin, "--config", customCfg, "status", "--json")
	cmd1.Dir = repoDir
	out1, err := cmd1.CombinedOutput()
	if err != nil {
		t.Fatalf("branchbase --config status failed: %v\n%s", err, out1)
	}
	var res1 statusOutput
	if err := json.Unmarshal(out1, &res1); err != nil {
		t.Fatalf("failed to unmarshal JSON output: %v\n%s", err, out1)
	}
	if res1.Driver != "sqlite" {
		t.Errorf("expected driver 'sqlite', got %q", res1.Driver)
	}
	if res1.ProxyPort != 8888 {
		t.Errorf("expected proxy_port 8888, got %d", res1.ProxyPort)
	}

	// 2. Test: branchbase status -c <path> --json (flag after command)
	cmd2 := exec.Command(bin, "status", "-c", customCfg, "--json")
	cmd2.Dir = repoDir
	out2, err := cmd2.CombinedOutput()
	if err != nil {
		t.Fatalf("branchbase status -c failed: %v\n%s", err, out2)
	}
	var res2 statusOutput
	if err := json.Unmarshal(out2, &res2); err != nil {
		t.Fatalf("failed to unmarshal JSON output: %v\n%s", err, out2)
	}
	if res2.Driver != "sqlite" {
		t.Errorf("expected driver 'sqlite', got %q", res2.Driver)
	}
	if res2.ProxyPort != 8888 {
		t.Errorf("expected proxy_port 8888, got %d", res2.ProxyPort)
	}

	gitIn(t, repoDir, "checkout", "--detach", "HEAD")
	cmd := exec.Command(bin, "status", "--json", "--config", customCfg)
	cmd.Dir = repoDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("status with detached HEAD: %v\n%s", err, out)
	}
	var detached statusOutput
	if err := json.Unmarshal(out, &detached); err != nil || detached.Branch != "unknown" || detached.Driver != "sqlite" {
		t.Fatalf("unexpected detached status: %s (%v)", out, err)
	}
}

func TestCommandHelpDoesNotRunCommands(t *testing.T) {
	bin := buildBranchbase(t)
	for _, args := range [][]string{
		{"init", "--help"}, {"switch", "-h"}, {"hooks", "install", "--help"},
		{"risk", "analyze", "--help"}, {"prune", "--force", "-h"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.Command(bin, args...)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "branchbase "+args[0]) {
				t.Fatalf("expected command usage: %v\n%s", err, out)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 0 {
				t.Fatalf("help changed working directory: %v (%v)", entries, err)
			}
		})
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func buildBranchbase(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping binary build in short mode")
	}
	bin := filepath.Join(t.TempDir(), "branchbase")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = "."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

func TestLoadRiskConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	cfg, err := loadRiskConfig(dir, "")
	if err != nil {
		t.Fatalf("a repo without a config is not an error: %v", err)
	}
	if cfg != nil {
		t.Fatal("expected no config without a custom path")
	}

	if _, err := loadRiskConfig(dir, filepath.Join(dir, "missing.yaml")); err == nil {
		t.Fatal("expected an error for a missing custom config")
	}

	custom := filepath.Join(dir, "custom.yaml")
	if err := os.WriteFile(custom, []byte("driver: sqlite\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = loadRiskConfig(dir, custom)
	if err != nil {
		t.Fatalf("loadRiskConfig with a custom path: %v", err)
	}
	if cfg == nil || cfg.Driver != "sqlite" {
		t.Fatalf("config = %+v, want driver sqlite", cfg)
	}
}

func TestRiskHonorsCustomConfig(t *testing.T) {
	bin := buildBranchbase(t)
	repoDir := t.TempDir()
	initGitRepo(t, repoDir)

	migration := filepath.Join(repoDir, "migrations", "001_add_users.sql")
	if err := os.MkdirAll(filepath.Dir(migration), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(migration, []byte("ALTER TABLE users ADD COLUMN email TEXT;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repoDir, "add", ".")
	gitIn(t, repoDir, "commit", "-m", "migration")

	t.Run("missing config is an error", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing.yaml")
		cmd := exec.Command(bin, "--config", missing, "risk", "analyze", migration, "--offline", "--json")
		cmd.Dir = repoDir
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err == nil {
			t.Fatalf("expected a failure, stdout %s", stdout.String())
		}
		if !strings.Contains(stderr.String(), "configuration") {
			t.Fatalf("stderr %q", stderr.String())
		}
	})

	t.Run("custom default branch is honored", func(t *testing.T) {
		custom := filepath.Join(t.TempDir(), "custom.yaml")
		if err := os.WriteFile(custom, []byte("proxy:\n  default_branch: no-such-branch\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bin, "--config", custom, "risk", "check", "--offline", "--json")
		cmd.Dir = repoDir
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err == nil {
			t.Fatalf("expected a failure, stdout %s", stdout.String())
		}
		if !strings.Contains(stderr.String(), "cannot resolve default branch") {
			t.Fatalf("stderr %q", stderr.String())
		}
	})
}

func TestRiskCheckJSONKeepsStdoutClean(t *testing.T) {
	bin := buildBranchbase(t)
	repoDir := t.TempDir()
	initGitRepo(t, repoDir)
	gitIn(t, repoDir, "checkout", "-b", "feature")

	migration := filepath.Join(repoDir, "migrations", "001_drop_users.sql")
	if err := os.MkdirAll(filepath.Dir(migration), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(migration, []byte("DROP TABLE users;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repoDir, "add", ".")
	gitIn(t, repoDir, "commit", "-m", "drop users")

	cmd := exec.Command(bin, "risk", "check", "--offline", "--json")
	cmd.Dir = repoDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err == nil {
		t.Fatalf("a blocking migration should fail, stdout %s", stdout.String())
	}
	var report map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if !strings.Contains(stderr.String(), "blocked") {
		t.Fatalf("stderr %q", stderr.String())
	}
}

func TestTUIExitsCleanlyOnSignal(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping binary build in short mode")
	}
	if runtime.GOOS == "windows" {
		t.Skip("windows cannot send SIGTERM to a child process")
	}

	tempDir := t.TempDir()
	bin := filepath.Join(tempDir, "branchbase")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	repoDir := t.TempDir()
	initGitRepo(t, repoDir)
	configFile := filepath.Join(tempDir, "config.yaml")
	if err := os.WriteFile(configFile, []byte("driver: sqlite\nconnection:\n  base_database: app.db\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			cmd := exec.CommandContext(ctx, bin, "--config", configFile, "tui")
			cmd.Dir = repoDir
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			// An open pipe that never sends a key keeps the TUI waiting for input.
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatalf("stdin pipe: %v", err)
			}
			defer func() { _ = stdin.Close() }()
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatalf("stdout pipe: %v", err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatalf("start: %v", err)
			}

			// The first render means the signal handler is installed.
			var screen strings.Builder
			buf := make([]byte, 4096)
			for !strings.Contains(screen.String(), "BranchBase Dashboard") {
				n, err := stdout.Read(buf)
				screen.Write(buf[:n])
				if err != nil {
					t.Fatalf("TUI ended before its first render: %v\n%s", err, stderr.String())
				}
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatalf("signal: %v", err)
			}
			if _, err := io.Copy(io.Discard, stdout); err != nil {
				t.Fatalf("read output: %v", err)
			}
			if err := cmd.Wait(); err != nil {
				t.Fatalf("exit after %s: %v\n%s", sig, err, stderr.String())
			}
			if stderr.Len() != 0 {
				t.Errorf("unexpected stderr: %s", stderr.String())
			}
		})
	}
}
