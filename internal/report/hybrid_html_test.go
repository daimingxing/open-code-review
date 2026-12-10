// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package report

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/alibaba/open-code-review/internal/session"
)

func TestShouldUseHybridMode(t *testing.T) {
	small := Material{Findings: make([]Finding, 10)}
	if ShouldUseHybridMode([]Material{small}, 10*1024) {
		t.Fatal("small material should keep agent mode")
	}
	if !ShouldUseHybridMode([]Material{small}, HybridModeInputBytesThreshold+1) {
		t.Fatal("large byte payload should trigger hybrid mode")
	}
	many := Material{Findings: make([]Finding, HybridModeFindingsThreshold+1)}
	if !ShouldUseHybridMode([]Material{many}, 1024) {
		t.Fatal("high finding count should trigger hybrid mode")
	}
}

func TestParseHybridAnalysisStripsFences(t *testing.T) {
	raw := "```json\n{\"executive_summary\":\"ok\",\"unit_summaries\":[{\"unit_name\":\"jk\",\"conclusion\":\"c\",\"highlights\":[\"h1\"]}],\"key_risk_themes\":[{\"title\":\"SQL\",\"severity\":\"high\",\"description\":\"d\",\"action\":\"a\"}],\"governance_recommendations\":[\"g1\"]}\n```"
	got, err := ParseHybridAnalysis(raw)
	if err != nil {
		t.Fatalf("ParseHybridAnalysis failed: %v", err)
	}
	if got.ExecutiveSummary != "ok" || len(got.KeyRiskThemes) != 1 || got.KeyRiskThemes[0].SeverityClass != "high" {
		t.Fatalf("unexpected analysis: %+v", got)
	}
}

func TestRenderHybridHTMLSupportsLegacyKnowledgeAndAggregatesLimitations(t *testing.T) {
	legacyKB, _ := json.Marshal(map[string]any{
		"directory":      "D:\\kb\\frontend",
		"reading_status": "read_observed",
		"accesses": []map[string]any{
			{"operation": "file_read", "path": "D:\\kb\\frontend\\xr-rules.md", "status": "read"},
			{"operation": "file_read", "path": "D:\\kb\\frontend\\xr-rules.md", "status": "read"},
		},
	})
	m := Material{
		SchemaVersion: MaterialSchemaVersion,
		Review: ReviewMetadata{
			RunID:     "run-1",
			Status:    session.StatePartial,
			ElapsedMS: 120000,
			Model:     "test-model",
		},
		Repository: Repository{Name: "jk_web"},
		Scope:      Scope{Mode: "range", RequestedFrom: "dev-1129", RequestedHead: "dev-1206"},
		Findings: []Finding{
			{
				ID:             "sha256:1",
				Path:           "src/App.vue",
				StartLine:      10,
				Severity:       "high",
				Category:       "security",
				SourceContent:  "unsafe </script> injection",
				CommitterNames: []string{"alice"},
			},
		},
		Coverage: session.Coverage{
			Selected:  []session.CoverageItem{{ItemID: "1", Path: "src/App.vue"}, {ItemID: "2", Path: "src/Bad.vue"}},
			Completed: []session.CoverageItem{{ItemID: "1", Path: "src/App.vue"}},
			Failed:    []session.CoverageItem{{ItemID: "2", Path: "src/Bad.vue", Reason: "timeout"}},
		},
		Sections: MaterialSections{
			KnowledgeSources: Section{Status: StatusProvided, Data: legacyKB},
		},
		Limitations: []Limitation{
			{Source: "coverage.failed.2", Status: StatusFailed, Reason: "timeout"},
			{Source: "findings.sha256:1.recommendation", Status: StatusNotCollected, Reason: "missing fix"},
			{Source: "findings.sha256:2.recommendation", Status: StatusNotCollected, Reason: "missing fix"},
		},
	}

	sys, user, err := BuildHybridAnalysisPrompt([]Material{m})
	if err != nil || sys == "" || !strings.Contains(user, "jk_web") || !strings.Contains(user, "xr-rules.md") {
		t.Fatalf("unexpected prompt: err=%v user=%s", err, user)
	}

	htmlDoc, err := RenderHybridHTML([]Material{m}, HybridAnalysis{
		ExecutiveSummary: "overall summary",
		KeyRiskThemes:    []HybridRiskTheme{{Title: "XSS", Severity: "high", Description: "desc", Action: "fix"}},
	}, time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("RenderHybridHTML failed: %v", err)
	}
	if !strings.Contains(htmlDoc, "<!DOCTYPE html>") || !strings.Contains(htmlDoc, "overall summary") || !strings.Contains(htmlDoc, "xr-rules.md") {
		t.Fatalf("rendered HTML missing core sections")
	}
	if strings.Contains(htmlDoc, "unsafe </script> injection") {
		t.Fatalf("rendered HTML failed to escape </script> inside embedded JSON")
	}
	if !strings.Contains(htmlDoc, "src/Bad.vue") || strings.Contains(htmlDoc, "findings.recommendation") {
		t.Fatalf("rendered HTML should show failed files without exposing internal limitation field names")
	}
}
