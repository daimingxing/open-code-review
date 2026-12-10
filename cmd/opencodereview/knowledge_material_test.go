// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alibaba/open-code-review/internal/knowledge"
	"github.com/alibaba/open-code-review/internal/report"
)

func TestKnowledgeMaterialCLIReadFailureChangeAndResume(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(map[bool]string{false: "failure-and-resume", true: "changed-after-read"}[changed], func(t *testing.T) {
			setTestHome(t, t.TempDir())
			repo, kb := knowledgeTestRepo(t, true)
			path := filepath.Join(kb, "contract.md")
			var rounds atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req map[string]any
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					http.Error(w, "decode", 400)
					return
				}
				if !reportRequestHasTools(req) {
					writeReportText(w, 10, 5, "Summary: value changed\nIssues\nNone")
					return
				}
				switch rounds.Add(1) {
				case 1:
					writeReportToolCalls(w, 10, 5, reportToolCall("missing", "file_read", map[string]any{"file_path": filepath.Join(kb, "missing.md")}))
				case 2:
					if !strings.Contains(lastKnowledgeTool(req), "not found") {
						t.Error("missing read was not fed back")
					}
					writeReportToolCalls(w, 10, 5, reportToolCall("read", "file_read", map[string]any{"file_path": path, "start_line": 2, "end_line": 2}))
				case 3:
					if !strings.Contains(lastKnowledgeTool(req), "2|disk-contract") {
						t.Error("no real partial read")
					}
					if changed {
						if err := os.WriteFile(path, []byte("changed during review\n"), 0600); err != nil {
							t.Error(err)
						}
					}
					writeReportToolCalls(w, 10, 5, reportToolCall("done", "task_done", map[string]any{"state": "DONE"}))
				default:
					t.Error("unexpected model round during reuse")
					writeReportToolCalls(w, 10, 5, reportToolCall("done", "task_done", map[string]any{"state": "DONE"}))
				}
			}))
			defer server.Close()
			configureReportLLM(t, server.URL)
			materialPath := filepath.Join(t.TempDir(), "material.json")
			args := []string{"--repo", repo, "--commit", "HEAD", "--knowledge-dir", kb, "--effort", "low", "--concurrency", "1", "--no-filter", "--format", "json", "--report", materialPath}
			stdout, stderr, err := runReportReview(t, args...)
			if err != nil {
				t.Fatalf("review: %v %s", err, stderr)
			}
			readMaterial := func(path string) report.Material {
				t.Helper()
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				material, err := report.DecodeMaterial(data)
				if err != nil {
					t.Fatal(err)
				}
				return material
			}
			material := readMaterial(materialPath)
			section := material.Sections.KnowledgeSources
			if section.Status != report.StatusFailed || section.Reason == "" {
				t.Fatalf("missing limitation: %+v", section)
			}
			var data knowledgeMaterialData
			if err := json.Unmarshal(section.Data, &data); err != nil {
				t.Fatal(err)
			}
			wantFailures := 1
			if changed {
				wantFailures = 2
			}
			if data.Summary.TotalAccesses != 2 || data.Summary.ReadCount != 1 || data.Summary.FailureCount != 1 ||
				len(data.Documents) != 1 || data.Documents[0].Path != "contract.md" || data.Documents[0].ReadCount != 1 ||
				!data.Documents[0].Partial || data.Documents[0].SHA256 == "" || data.Documents[0].Changed != changed ||
				len(data.Failures) != wantFailures || data.Failures[0].Path != "missing.md" || data.Failures[0].Status != "failed" ||
				data.ApplicationStatus != "not_verified" {
				t.Fatalf("incorrect source facts: %+v", data)
			}
			if changed {
				return
			}
			var output jsonOutput
			if err := json.Unmarshal([]byte(stdout), &output); err != nil {
				t.Fatal(err)
			}
			resumedPath := filepath.Join(t.TempDir(), "resumed.json")
			resumedArgs := append([]string{}, args...)
			resumedArgs[len(resumedArgs)-1] = resumedPath
			_, stderr, err = runReportReview(t, append(resumedArgs, "--resume", output.Manifest.RunID)...)
			if err != nil {
				t.Fatalf("resume report: %v %s", err, stderr)
			}
			resumed := readMaterial(resumedPath)
			var resumedData knowledgeMaterialData
			if err := json.Unmarshal(resumed.Sections.KnowledgeSources.Data, &resumedData); err != nil {
				t.Fatal(err)
			}
			if resumedData.Summary.InheritedCount != 2 || len(resumedData.Documents) != 1 || !resumedData.Documents[0].Inherited ||
				len(resumedData.Failures) != 1 || !resumedData.Failures[0].Inherited || rounds.Load() != 3 {
				t.Fatalf("lost/repeated source reads on resume: %+v rounds=%d", resumedData, rounds.Load())
			}
		})
	}
}

func TestKnowledgeMaterialDistinguishesConfigurationAndLookup(t *testing.T) {
	base, err := knowledge.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if section := nativeKnowledgeSection(nil); section.Status != report.StatusNotCollected {
		t.Fatalf("unconfigured: %+v", section)
	}
	if section := nativeKnowledgeSection(base); section.Status != report.StatusNotCollected {
		t.Fatalf("unused directory: %+v", section)
	}
	base.Record(knowledge.Access{Operation: "file_find", Path: base.Root, Status: "listed", Partial: true})
	section := nativeKnowledgeSection(base)
	if section.Status != report.StatusProvided || !strings.Contains(string(section.Data), `"reading_status":"not_read"`) {
		t.Fatalf("lookup is not a document read: %+v", section)
	}
}

func TestKnowledgeMaterialAggregatesRepeatedReads(t *testing.T) {
	dir := t.TempDir()
	base, err := knowledge.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	docA := filepath.Join(dir, "rules.md")
	docB := filepath.Join(dir, "sub", "guide.md")
	if err := os.MkdirAll(filepath.Dir(docB), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docA, []byte("rule content\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docB, []byte("guide content\n"), 0600); err != nil {
		t.Fatal(err)
	}
	infoA, err := os.Stat(docA)
	if err != nil {
		t.Fatal(err)
	}
	infoB, err := os.Stat(docB)
	if err != nil {
		t.Fatal(err)
	}
	base.Record(knowledge.Access{Operation: "file_find", Path: dir, Status: "listed"})
	base.Record(knowledge.Access{Operation: "code_search", Path: dir, Status: "searched"})
	base.Record(knowledge.Access{Operation: "file_read", Path: docA, Status: "read", Partial: true, SHA256: "sha-a1", Size: infoA.Size(), Modified: infoA.ModTime().UnixNano()})
	base.Record(knowledge.Access{Operation: "file_read", Path: docA, Status: "read", Partial: false, SHA256: "sha-a2", Size: infoA.Size(), Modified: infoA.ModTime().UnixNano()})
	base.Record(knowledge.Access{Operation: "file_read", Path: docB, Status: "read", Partial: true, SHA256: "sha-b1", Size: infoB.Size(), Modified: infoB.ModTime().UnixNano()})

	section := nativeKnowledgeSection(base)
	if section.Status != report.StatusProvided {
		t.Fatalf("status = %s, want provided", section.Status)
	}
	var data knowledgeMaterialData
	if err := json.Unmarshal(section.Data, &data); err != nil {
		t.Fatal(err)
	}
	if data.Summary.TotalAccesses != 5 || data.Summary.ReadCount != 3 || data.Summary.SearchCount != 1 || data.Summary.FindCount != 1 || data.Summary.FailureCount != 0 {
		t.Fatalf("unexpected summary: %+v", data.Summary)
	}
	if len(data.Failures) != 0 || len(data.Documents) != 2 {
		t.Fatalf("unexpected documents/failures: %+v", data)
	}
	if data.Documents[0].Path != "rules.md" || data.Documents[0].ReadCount != 2 || data.Documents[0].Partial || data.Documents[0].SHA256 != "sha-a2" {
		t.Fatalf("unexpected doc[0]: %+v", data.Documents[0])
	}
	if data.Documents[1].Path != "sub/guide.md" || data.Documents[1].ReadCount != 1 || !data.Documents[1].Partial {
		t.Fatalf("unexpected doc[1]: %+v", data.Documents[1])
	}
}
