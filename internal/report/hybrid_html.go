// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package report

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// HybridModeFindingsThreshold switches large reports to hybrid mode so the
	// model focuses on executive synthesis while Go renders all findings safely.
	HybridModeFindingsThreshold = 100
	// HybridModeInputBytesThreshold switches large raw JSON payloads to hybrid mode.
	HybridModeInputBytesThreshold  = 256 * 1024
	hybridPromptMaxFindingsPerUnit = 30
)

//go:embed templates/hybrid-report.tmpl
var hybridReportTemplateText string

var hybridReportTemplate = template.Must(template.New("hybrid-report").Parse(hybridReportTemplateText))

// ShouldUseHybridMode reports whether the combined inputs are large enough to
// exceed safe single-pass agent HTML generation and should use hybrid rendering.
func ShouldUseHybridMode(materials []Material, totalInputBytes int) bool {
	if totalInputBytes > HybridModeInputBytesThreshold {
		return true
	}
	totalFindings := 0
	for _, m := range materials {
		totalFindings += len(m.Findings)
	}
	return totalFindings > HybridModeFindingsThreshold
}

// HybridAnalysis holds the structured executive synthesis returned by the LLM.
type HybridAnalysis struct {
	ExecutiveSummary          string              `json:"executive_summary"`
	UnitSummaries             []HybridUnitSummary `json:"unit_summaries"`
	KeyRiskThemes             []HybridRiskTheme   `json:"key_risk_themes"`
	GovernanceRecommendations []string            `json:"governance_recommendations"`
}

type HybridUnitSummary struct {
	UnitName   string   `json:"unit_name"`
	Conclusion string   `json:"conclusion"`
	Highlights []string `json:"highlights"`
}

type HybridRiskTheme struct {
	Title         string `json:"title"`
	Severity      string `json:"severity"`
	Description   string `json:"description"`
	Action        string `json:"action"`
	SeverityClass string `json:"-"`
	SeverityLabel string `json:"-"`
}

type hybridBrief struct {
	UnitCount int               `json:"unit_count"`
	Units     []hybridUnitBrief `json:"units"`
}

type hybridUnitBrief struct {
	Name              string               `json:"name"`
	Scope             string               `json:"scope"`
	Status            string               `json:"status"`
	SelectedFiles     int                  `json:"selected_files"`
	CompletedFiles    int                  `json:"completed_files"`
	FailedFiles       int                  `json:"failed_files"`
	FailedPaths       []string             `json:"failed_paths,omitempty"`
	FindingCount      int                  `json:"finding_count"`
	SeverityCounts    map[string]int       `json:"severity_counts"`
	CategoryCounts    map[string]int       `json:"category_counts"`
	KnowledgeDocs     []string             `json:"knowledge_docs,omitempty"`
	KnowledgeAccesses int                  `json:"knowledge_accesses"`
	TopFindings       []hybridFindingBrief `json:"top_findings"`
}

type hybridFindingBrief struct {
	Severity string `json:"severity"`
	Category string `json:"category,omitempty"`
	Path     string `json:"path"`
	Line     int    `json:"line,omitempty"`
	Summary  string `json:"summary"`
}

// BuildHybridAnalysisPrompt constructs a compact JSON brief and Chinese synthesis
// prompt so the LLM produces executive insights without loading all raw JSON.
func BuildHybridAnalysisPrompt(materials []Material) (string, string, error) {
	brief := hybridBrief{
		UnitCount: len(materials),
		Units:     make([]hybridUnitBrief, 0, len(materials)),
	}
	for index, m := range materials {
		unitName := materialUnitName(m, index)
		sevCounts := map[string]int{"critical": 0, "high": 0, "medium": 0, "low": 0}
		catCounts := make(map[string]int)
		for _, f := range m.Findings {
			sev := strings.ToLower(strings.TrimSpace(f.Severity))
			if _, ok := sevCounts[sev]; ok {
				sevCounts[sev]++
			}
			cat := strings.TrimSpace(f.Category)
			if cat != "" {
				catCounts[cat]++
			}
		}
		kb := extractHybridKnowledge(m.Sections.KnowledgeSources)
		docNames := make([]string, 0, len(kb.Documents))
		for _, d := range kb.Documents {
			docNames = append(docNames, d.Path)
		}
		failedPaths := make([]string, 0, len(m.Coverage.Failed))
		for _, item := range m.Coverage.Failed {
			failedPaths = append(failedPaths, item.Path)
		}
		brief.Units = append(brief.Units, hybridUnitBrief{
			Name:              unitName,
			Scope:             formatScopeLabel(m.Scope),
			Status:            string(m.Review.Status),
			SelectedFiles:     len(m.Coverage.Selected),
			CompletedFiles:    len(m.Coverage.Completed) + len(m.Coverage.Reused),
			FailedFiles:       len(m.Coverage.Failed),
			FailedPaths:       failedPaths,
			FindingCount:      len(m.Findings),
			SeverityCounts:    sevCounts,
			CategoryCounts:    catCounts,
			KnowledgeDocs:     docNames,
			KnowledgeAccesses: kb.TotalAccesses,
			TopFindings:       selectTopFindingBriefs(m.Findings, hybridPromptMaxFindingsPerUnit),
		})
	}
	rawBrief, err := json.MarshalIndent(brief, "", "  ")
	if err != nil {
		return "", "", fmt.Errorf("marshal hybrid report brief: %w", err)
	}

	systemPrompt := "You are a principal engineering reviewer writing concise Chinese executive summaries for an offline code review HTML report. Base every statement strictly on the provided structured summary. Do not invent counts, files, or findings. Output ONLY a valid JSON object matching the requested schema, without Markdown fences or extra prose."
	userPrompt := "Based on the following structured code review summary, output a JSON object in Simplified Chinese with this exact schema:\n" +
		"{\n" +
		"  \"executive_summary\": \"2-4 sentences summarizing overall delivery risk, coverage, and top priorities\",\n" +
		"  \"unit_summaries\": [\n" +
		"    {\"unit_name\": \"exact unit name from input\", \"conclusion\": \"1-2 sentence assessment\", \"highlights\": [\"key risk point 1\", \"key risk point 2\"]}\n" +
		"  ],\n" +
		"  \"key_risk_themes\": [\n" +
		"    {\"title\": \"theme name\", \"severity\": \"critical|high|medium|low\", \"description\": \"concise explanation with affected areas\", \"action\": \"concrete remediation priority\"}\n" +
		"  ],\n" +
		"  \"governance_recommendations\": [\"actionable engineering/process recommendation 1\", \"recommendation 2\"]\n" +
		"}\n\n" +
		"Keep key_risk_themes between 3 and 6 items and governance_recommendations between 3 and 5 items.\n\n" +
		"Input summary JSON:\n" + string(rawBrief)
	return systemPrompt, userPrompt, nil
}

// ParseHybridAnalysis parses the LLM JSON response, tolerating optional fenced blocks.
func ParseHybridAnalysis(raw string) (HybridAnalysis, error) {
	cleaned := strings.TrimSpace(raw)
	if strings.HasPrefix(cleaned, "```") {
		if idx := strings.Index(cleaned, "\n"); idx >= 0 {
			cleaned = cleaned[idx+1:]
		}
		if end := strings.LastIndex(cleaned, "```"); end >= 0 {
			cleaned = cleaned[:end]
		}
		cleaned = strings.TrimSpace(cleaned)
	}
	if start := strings.Index(cleaned, "{"); start >= 0 {
		if end := strings.LastIndex(cleaned, "}"); end > start {
			cleaned = cleaned[start : end+1]
		}
	}
	var out HybridAnalysis
	if err := json.Unmarshal([]byte(cleaned), &out); err != nil {
		return HybridAnalysis{}, fmt.Errorf("parse AI executive summary JSON: %w", err)
	}
	for i := range out.KeyRiskThemes {
		sev := strings.ToLower(strings.TrimSpace(out.KeyRiskThemes[i].Severity))
		out.KeyRiskThemes[i].SeverityClass, out.KeyRiskThemes[i].SeverityLabel = hybridSeverityDisplay(sev)
	}
	return out, nil
}

type hybridTemplateData struct {
	Title                  string
	UnitCount              int
	GeneratedAt            string
	TotalFindings          int
	CriticalCount          int
	HighCount              int
	MediumCount            int
	LowCount               int
	TotalSelected          int
	TotalCompleted         int
	TotalFailed            int
	CoveragePercent        string
	TotalKnowledgeAccesses int
	TotalKnowledgeDocs     int
	Analysis               HybridAnalysis
	Units                  []hybridUnitView
	FailedFiles            []hybridFailedFileView
	FindingsJSON           template.JS
}

type hybridUnitView struct {
	Name            string
	ScopeLabel      string
	StatusClass     string
	StatusLabel     string
	Selected        int
	Completed       int
	Failed          int
	CoveragePercent string
	Critical        int
	High            int
	Medium          int
	Low             int
	FindingCount    int
	ElapsedLabel    string
	Model           string
	Knowledge       hybridKnowledgeView
}

type hybridKnowledgeView struct {
	StatusLabel    string
	DirectoryLabel string
	TotalAccesses  int
	FailureCount   int
	Documents      []hybridKnowledgeDocView
	Note           string
}

type hybridKnowledgeDocView struct {
	Path      string
	ReadCount int
}

type hybridFailedFileView struct {
	UnitName string
	Path     string
	Reason   string
}

type hybridFindingJSON struct {
	Unit           string   `json:"unit"`
	Severity       string   `json:"severity"`
	Category       string   `json:"category,omitempty"`
	Path           string   `json:"path"`
	StartLine      int      `json:"start_line,omitempty"`
	EndLine        int      `json:"end_line,omitempty"`
	Committers     []string `json:"committers,omitempty"`
	Summary        string   `json:"summary"`
	Evidence       string   `json:"evidence,omitempty"`
	Recommendation string   `json:"recommendation,omitempty"`
}

// RenderHybridHTML renders a complete, self-contained offline HTML report combining
// AI-generated executive synthesis with deterministic statistics and all findings.
func RenderHybridHTML(materials []Material, analysis HybridAnalysis, generatedAt time.Time) (string, error) {
	if len(materials) == 0 {
		return "", fmt.Errorf("render hybrid HTML requires at least one material")
	}
	for i := range analysis.KeyRiskThemes {
		if analysis.KeyRiskThemes[i].SeverityClass == "" {
			sev := strings.ToLower(strings.TrimSpace(analysis.KeyRiskThemes[i].Severity))
			analysis.KeyRiskThemes[i].SeverityClass, analysis.KeyRiskThemes[i].SeverityLabel = hybridSeverityDisplay(sev)
		}
	}

	var data hybridTemplateData
	data.UnitCount = len(materials)
	data.GeneratedAt = generatedAt.Local().Format("2006-01-02 15:04:05")
	data.Analysis = analysis

	allFindings := make([]hybridFindingJSON, 0)
	unitNames := make([]string, 0, len(materials))

	for index, m := range materials {
		unitName := materialUnitName(m, index)
		unitNames = append(unitNames, unitName)

		selected := len(m.Coverage.Selected)
		completed := len(m.Coverage.Completed) + len(m.Coverage.Reused)
		failed := len(m.Coverage.Failed)
		data.TotalSelected += selected
		data.TotalCompleted += completed
		data.TotalFailed += failed

		var crit, high, med, low int
		for _, f := range m.Findings {
			sev := strings.ToLower(strings.TrimSpace(f.Severity))
			switch sev {
			case "critical":
				crit++
			case "high":
				high++
			case "medium":
				med++
			case "low":
				low++
			}
			summary := strings.TrimSpace(f.Display.SummaryZH)
			if summary == "" {
				summary = strings.TrimSpace(f.SourceContent)
			}
			allFindings = append(allFindings, hybridFindingJSON{
				Unit:           unitName,
				Severity:       sev,
				Category:       strings.TrimSpace(f.Category),
				Path:           f.Path,
				StartLine:      f.StartLine,
				EndLine:        f.EndLine,
				Committers:     f.CommitterNames,
				Summary:        summary,
				Evidence:       f.Evidence.Code,
				Recommendation: f.Recommendation.Code,
			})
		}

		data.TotalFindings += len(m.Findings)
		data.CriticalCount += crit
		data.HighCount += high
		data.MediumCount += med
		data.LowCount += low

		kb := extractHybridKnowledge(m.Sections.KnowledgeSources)
		data.TotalKnowledgeAccesses += kb.TotalAccesses
		data.TotalKnowledgeDocs += len(kb.Documents)

		statusClass, statusLabel := hybridStatusDisplay(string(m.Review.Status))
		data.Units = append(data.Units, hybridUnitView{
			Name:            unitName,
			ScopeLabel:      formatScopeLabel(m.Scope),
			StatusClass:     statusClass,
			StatusLabel:     statusLabel,
			Selected:        selected,
			Completed:       completed,
			Failed:          failed,
			CoveragePercent: formatPercent(completed, selected),
			Critical:        crit,
			High:            high,
			Medium:          med,
			Low:             low,
			FindingCount:    len(m.Findings),
			ElapsedLabel:    formatElapsedMS(m.Review.ElapsedMS),
			Model:           m.Review.Model,
			Knowledge:       kb,
		})

		for _, item := range m.Coverage.Failed {
			data.FailedFiles = append(data.FailedFiles, hybridFailedFileView{
				UnitName: unitName,
				Path:     item.Path,
				Reason:   item.Reason,
			})
		}
	}

	sort.SliceStable(allFindings, func(i, j int) bool {
		ri, rj := severityRank(allFindings[i].Severity), severityRank(allFindings[j].Severity)
		if ri != rj {
			return ri < rj
		}
		if allFindings[i].Unit != allFindings[j].Unit {
			return allFindings[i].Unit < allFindings[j].Unit
		}
		return allFindings[i].Path < allFindings[j].Path
	})

	data.CoveragePercent = formatPercent(data.TotalCompleted, data.TotalSelected)
	if len(unitNames) == 1 {
		data.Title = fmt.Sprintf("%s 代码审查报告", unitNames[0]) // allow-non-english: Chinese HTML report title
	} else {
		data.Title = fmt.Sprintf("%s 联合代码审查报告", strings.Join(unitNames, " + ")) // allow-non-english: Chinese HTML report title
	}

	findingsBytes, err := json.Marshal(allFindings)
	if err != nil {
		return "", fmt.Errorf("encode findings JSON for HTML: %w", err)
	}
	// Escape </script> so embedded JSON cannot prematurely close the script tag.
	safeJSON := strings.ReplaceAll(string(findingsBytes), "</", `<\/`)
	data.FindingsJSON = template.JS(safeJSON)

	var buf bytes.Buffer
	if err := hybridReportTemplate.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("execute hybrid HTML template: %w", err)
	}
	return buf.String(), nil
}

func materialUnitName(m Material, index int) string {
	if name := strings.TrimSpace(m.Repository.Name); name != "" {
		return name
	}
	return fmt.Sprintf("unit-%d", index+1)
}

func formatScopeLabel(s Scope) string {
	if s.RequestedFrom != "" && s.RequestedHead != "" {
		return s.RequestedFrom + " -> " + s.RequestedHead
	}
	if s.ExactRange != "" {
		return s.ExactRange
	}
	if s.Mode != "" {
		return s.Mode
	}
	return "-"
}

func formatPercent(completed, selected int) string {
	if selected <= 0 {
		return "0%"
	}
	pct := float64(completed) * 100 / float64(selected)
	if completed == selected {
		return "100%"
	}
	return fmt.Sprintf("%.1f%%", pct)
}

func formatElapsedMS(ms int64) string {
	if ms <= 0 {
		return "-"
	}
	d := time.Duration(ms) * time.Millisecond
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%.1f min", d.Minutes())
}

func severityRank(sev string) int {
	switch sev {
	case "critical":
		return 0
	case "high":
		return 1
	case "medium":
		return 2
	case "low":
		return 3
	default:
		return 4
	}
}

func hybridSeverityDisplay(sev string) (string, string) {
	switch sev {
	case "critical":
		return "critical", "严重" // allow-non-english: Chinese HTML report badge label
	case "high":
		return "high", "高危" // allow-non-english: Chinese HTML report badge label
	case "medium":
		return "medium", "中危" // allow-non-english: Chinese HTML report badge label
	case "low":
		return "low", "低危" // allow-non-english: Chinese HTML report badge label
	default:
		return "other", "其他" // allow-non-english: Chinese HTML report badge label
	}
}

func hybridStatusDisplay(status string) (string, string) {
	switch strings.ToLower(status) {
	case "complete":
		return "complete", "已完成" // allow-non-english: Chinese HTML report status label
	case "partial":
		return "partial", "部分完成" // allow-non-english: Chinese HTML report status label
	default:
		return "failed", status
	}
}

func selectTopFindingBriefs(findings []Finding, limit int) []hybridFindingBrief {
	if len(findings) == 0 || limit <= 0 {
		return nil
	}
	ordered := make([]Finding, len(findings))
	copy(ordered, findings)
	sort.SliceStable(ordered, func(i, j int) bool {
		return severityRank(strings.ToLower(ordered[i].Severity)) < severityRank(strings.ToLower(ordered[j].Severity))
	})
	if len(ordered) > limit {
		ordered = ordered[:limit]
	}
	out := make([]hybridFindingBrief, 0, len(ordered))
	for _, f := range ordered {
		summary := strings.TrimSpace(f.Display.SummaryZH)
		if summary == "" {
			summary = strings.TrimSpace(f.SourceContent)
		}
		summary = truncateRunes(summary, 160)
		out = append(out, hybridFindingBrief{
			Severity: strings.ToLower(strings.TrimSpace(f.Severity)),
			Category: strings.TrimSpace(f.Category),
			Path:     f.Path,
			Line:     f.StartLine,
			Summary:  summary,
		})
	}
	return out
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "..."
}

func extractHybridKnowledge(sec Section) hybridKnowledgeView {
	if sec.Status == StatusNotCollected || len(sec.Data) == 0 {
		return hybridKnowledgeView{
			StatusLabel:    "未采集", // allow-non-english: Chinese HTML report status label
			DirectoryLabel: "-",
			Note:           sec.Reason,
		}
	}
	var parsed struct {
		Directory string `json:"directory"`
		Summary   *struct {
			TotalAccesses int `json:"total_accesses"`
			FailureCount  int `json:"failure_count"`
			ChangedCount  int `json:"changed_count"`
		} `json:"summary"`
		Documents []struct {
			Path      string `json:"path"`
			ReadCount int    `json:"read_count"`
		} `json:"documents"`
		Accesses []struct {
			Operation string `json:"operation"`
			Path      string `json:"path"`
			Status    string `json:"status"`
			Changed   bool   `json:"changed"`
		} `json:"accesses"`
		ReadingStatus string `json:"reading_status"`
	}
	if err := json.Unmarshal(sec.Data, &parsed); err != nil {
		return hybridKnowledgeView{
			StatusLabel:    string(sec.Status),
			DirectoryLabel: "-",
			Note:           sec.Reason,
		}
	}

	dirLabel := "-"
	if parsed.Directory != "" {
		dirLabel = filepath.Base(parsed.Directory)
	}
	view := hybridKnowledgeView{
		StatusLabel:    "已查阅", // allow-non-english: Chinese HTML report status label
		DirectoryLabel: dirLabel,
	}
	if parsed.ReadingStatus == "not_read" {
		view.StatusLabel = "已检索未读取文档" // allow-non-english: Chinese HTML report status label
	}

	if parsed.Summary != nil {
		view.TotalAccesses = parsed.Summary.TotalAccesses
		view.FailureCount = parsed.Summary.FailureCount + parsed.Summary.ChangedCount
		for _, d := range parsed.Documents {
			view.Documents = append(view.Documents, hybridKnowledgeDocView{Path: d.Path, ReadCount: d.ReadCount})
		}
		return view
	}

	// Backward compatibility for legacy report JSON containing raw accesses.
	view.TotalAccesses = len(parsed.Accesses)
	counts := make(map[string]int)
	for _, a := range parsed.Accesses {
		if a.Status == "failed" || a.Changed {
			view.FailureCount++
		}
		if a.Operation == "file_read" && a.Status == "read" {
			rel := a.Path
			if parsed.Directory != "" {
				if r, err := filepath.Rel(parsed.Directory, a.Path); err == nil && !strings.HasPrefix(r, "..") {
					rel = filepath.ToSlash(r)
				}
			}
			counts[rel]++
		}
	}
	for p, c := range counts {
		view.Documents = append(view.Documents, hybridKnowledgeDocView{Path: p, ReadCount: c})
	}
	sort.Slice(view.Documents, func(i, j int) bool {
		return view.Documents[i].Path < view.Documents[j].Path
	})
	return view
}
