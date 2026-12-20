package risk

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCachedRiskUsesCurrentPolicyAndFile(t *testing.T) {
	root := t.TempDir()
	policy := filepath.Join(root, "strict.yml")
	if err := os.WriteFile(policy, []byte("always_critical: [CREATE TABLE]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	const sql = "CREATE TABLE products (id INT PRIMARY KEY);"
	for _, tc := range []struct {
		file, engine, policy string
		level                RiskLevel
		hit                  bool
	}{
		{"first.sql", "postgres", "", RiskLow, false},
		{"renamed.sql", "postgres", policy, RiskCritical, true},
		{"again.sql", "postgres", policy, RiskCritical, true},
		{"relaxed.sql", "postgres", "", RiskLow, true},
		{"mysql.sql", "mysql", policy, RiskCritical, false},
		{"mysql-relaxed.sql", "mysql", "", RiskLow, true},
	} {
		// Reopen the persisted cache as a separate CLI invocation would.
		a, err := NewRiskAnalyzer(AnalyzeOptions{RepoRoot: root, PolicyPath: tc.policy, Engine: tc.engine, Offline: true})
		if err != nil {
			t.Fatal(err)
		}
		got, err := a.AnalyzeSQL(context.Background(), tc.file, sql)
		if err != nil {
			t.Fatal(err)
		}
		if got.File != tc.file || got.Engine != tc.engine || got.Level != tc.level || (got.Source == "cache") != tc.hit {
			t.Errorf("got file=%q engine=%q level=%s source=%q, want %q %q %s cache=%t", got.File, got.Engine, got.Level, got.Source, tc.file, tc.engine, tc.level, tc.hit)
		}
		critical := tc.level == RiskCritical
		if got.Destructive != critical || slices.Contains(got.Flags, "always_critical rule: CREATE TABLE") != critical {
			t.Errorf("destructive=%t flags=%v, want critical=%t", got.Destructive, got.Flags, critical)
		}
	}
}

func TestLoadPolicyNormalizesRiskLevelsBeforeApplyingDefaults(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "policy.yml")
	if err := os.WriteFile(file, []byte("on_risk:\n  low: block\n  ' MeDiuM ': confirm\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := LoadPolicy(root, file)
	if err != nil {
		t.Fatal(err)
	}
	for level, want := range map[RiskLevel]PolicyAction{
		RiskLow: ActionBlock, RiskMedium: ActionConfirm, RiskHigh: ActionConfirm, RiskCritical: ActionBlock,
	} {
		if got := p.Evaluate(&MigrationRisk{Level: level, Confidence: 1}).Action; got != want {
			t.Errorf("on_risk[%s] = %s, want %s", level, got, want)
		}
	}
}

func TestPolicyRejectsAmbiguousRiskLevels(t *testing.T) {
	for _, rules := range []map[string]string{
		{"hgh": "block"},
		{"high": "warn", "HIGH": "block"},
	} {
		p := DefaultPolicy()
		p.OnRisk = rules
		if err := p.Validate(); err == nil {
			t.Errorf("accepted invalid on_risk rules: %v", rules)
		}
	}
}
