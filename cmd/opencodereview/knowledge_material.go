// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"

	"github.com/alibaba/open-code-review/internal/knowledge"
	"github.com/alibaba/open-code-review/internal/report"
)

type knowledgeAccessSummary struct {
	TotalAccesses  int `json:"total_accesses"`
	ReadCount      int `json:"read_count"`
	SearchCount    int `json:"search_count"`
	FindCount      int `json:"find_count"`
	FailureCount   int `json:"failure_count"`
	ChangedCount   int `json:"changed_count"`
	InheritedCount int `json:"inherited_count"`
}

type knowledgeReadDocument struct {
	Path      string `json:"path"`
	ReadCount int    `json:"read_count"`
	Partial   bool   `json:"partial,omitempty"`
	Changed   bool   `json:"changed,omitempty"`
	Inherited bool   `json:"inherited,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
}

type knowledgeFailureRecord struct {
	Operation string `json:"operation"`
	Path      string `json:"path"`
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
	Changed   bool   `json:"changed,omitempty"`
	Inherited bool   `json:"inherited,omitempty"`
}

type knowledgeMaterialData struct {
	SourceType        string                   `json:"source_type"`
	Directory         string                   `json:"directory"`
	Summary           knowledgeAccessSummary   `json:"summary"`
	Documents         []knowledgeReadDocument  `json:"documents,omitempty"`
	Failures          []knowledgeFailureRecord `json:"failures,omitempty"`
	ApplicationStatus string                   `json:"application_status"`
	ReadingStatus     string                   `json:"reading_status"`
	Limitations       []string                 `json:"limitations"`
}

func knowledgeRelativePath(root, path string) string {
	if root == "" || path == "" {
		return path
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

func nativeKnowledgeSection(base *knowledge.Base) report.Section {
	if base == nil {
		return knowledgeSourcesSection()
	}
	accesses := base.Snapshot()
	if len(accesses) == 0 {
		return notCollectedSection("A knowledge directory was configured, but no knowledge access was observed.")
	}

	var summary knowledgeAccessSummary
	summary.TotalAccesses = len(accesses)
	docByPath := make(map[string]*knowledgeReadDocument)
	var failures []knowledgeFailureRecord

	for _, access := range accesses {
		if access.Inherited {
			summary.InheritedCount++
		}
		if access.Changed {
			summary.ChangedCount++
		}
		switch access.Operation {
		case "file_read":
			if access.Status == "read" {
				summary.ReadCount++
				relPath := knowledgeRelativePath(base.Root, access.Path)
				doc, exists := docByPath[relPath]
				if !exists {
					doc = &knowledgeReadDocument{
						Path:    relPath,
						Partial: access.Partial,
					}
					docByPath[relPath] = doc
				}
				doc.ReadCount++
				if !access.Partial {
					doc.Partial = false
				}
				if access.Changed {
					doc.Changed = true
				}
				if access.Inherited {
					doc.Inherited = true
				}
				if access.SHA256 != "" {
					doc.SHA256 = access.SHA256
				}
			}
		case "code_search":
			summary.SearchCount++
		case "file_find":
			summary.FindCount++
		}

		if access.Status == "failed" || access.Changed {
			if access.Status == "failed" {
				summary.FailureCount++
			}
			failures = append(failures, knowledgeFailureRecord{
				Operation: access.Operation,
				Path:      knowledgeRelativePath(base.Root, access.Path),
				Status:    access.Status,
				Reason:    access.Reason,
				Changed:   access.Changed,
				Inherited: access.Inherited,
			})
		}
	}

	documents := make([]knowledgeReadDocument, 0, len(docByPath))
	for _, doc := range docByPath {
		documents = append(documents, *doc)
	}
	sort.Slice(documents, func(i, j int) bool {
		return documents[i].Path < documents[j].Path
	})

	readingStatus := "not_read"
	if summary.ReadCount > 0 {
		readingStatus = "read_observed"
	}

	payload := knowledgeMaterialData{
		SourceType:        "native_tools",
		Directory:         base.Root,
		Summary:           summary,
		Documents:         documents,
		Failures:          failures,
		ApplicationStatus: "not_verified",
		ReadingStatus:     readingStatus,
		Limitations: []string{
			"Tool access records show what was retrieved, not whether knowledge was correctly applied. Search and partial reads do not establish full-document coverage. Changes are checked against metadata of files actually read; the directory is not snapshotted.",
		},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return report.Section{Status: report.StatusFailed, Reason: "Could not serialize knowledge access evidence."}
	}
	if summary.FailureCount > 0 || summary.ChangedCount > 0 {
		return report.Section{Status: report.StatusFailed, Reason: "Knowledge access failed or a previously read source changed; available evidence is retained.", Data: data}
	}
	return report.Section{Status: report.StatusProvided, Data: data}
}
