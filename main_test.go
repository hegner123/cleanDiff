package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseHunkHeader(t *testing.T) {
	tests := []struct {
		name                                     string
		input                                    string
		wantOldStart, wantOldCount, wantNewStart int
		wantNewCount                             int
		wantHeader                               string
	}{
		{
			name:         "standard hunk",
			input:        "@@ -10,5 +12,8 @@ func main()",
			wantOldStart: 10, wantOldCount: 5,
			wantNewStart: 12, wantNewCount: 8,
			wantHeader: "func main()",
		},
		{
			name:         "single line",
			input:        "@@ -1 +1 @@",
			wantOldStart: 1, wantOldCount: 1,
			wantNewStart: 1, wantNewCount: 1,
			wantHeader: "",
		},
		{
			name:         "zero count",
			input:        "@@ -0,0 +1,3 @@ new file",
			wantOldStart: 0, wantOldCount: 0,
			wantNewStart: 1, wantNewCount: 3,
			wantHeader: "new file",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldStart, oldCount, newStart, newCount, header := parseHunkHeader(tt.input)
			if oldStart != tt.wantOldStart || oldCount != tt.wantOldCount ||
				newStart != tt.wantNewStart || newCount != tt.wantNewCount {
				t.Errorf("ranges: got %d,%d +%d,%d; want %d,%d +%d,%d",
					oldStart, oldCount, newStart, newCount,
					tt.wantOldStart, tt.wantOldCount, tt.wantNewStart, tt.wantNewCount)
			}
			if header != tt.wantHeader {
				t.Errorf("header: got %q; want %q", header, tt.wantHeader)
			}
		})
	}
}

func TestParseRange(t *testing.T) {
	tests := []struct {
		input     string
		wantStart int
		wantCount int
	}{
		{"-10,5", 10, 5},
		{"+1,3", 1, 3},
		{"-1", 1, 1},
		{"+0,0", 0, 0},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			start, count := parseRange(tt.input)
			if start != tt.wantStart || count != tt.wantCount {
				t.Errorf("got %d,%d; want %d,%d", start, count, tt.wantStart, tt.wantCount)
			}
		})
	}
}

func TestParseGitDiffPath(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"diff --git a/main.go b/main.go", "main.go"},
		{"diff --git a/src/utils.go b/src/utils.go", "src/utils.go"},
		{"diff --git a/path with spaces b/path with spaces", "path with spaces"},
	}

	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			got := parseGitDiffPath(tt.input)
			if got != tt.want {
				t.Errorf("got %q; want %q", got, tt.want)
			}
		})
	}
}

func TestParseDiff(t *testing.T) {
	raw := `diff --git a/main.go b/main.go
index abc..def 100644
--- a/main.go
+++ b/main.go
@@ -10,3 +10,4 @@ package main
 func main() {
-	fmt.Println("hello")
+	fmt.Println("hello world")
+	fmt.Println("goodbye")
 }
diff --git a/new.go b/new.go
new file mode 100644
--- /dev/null
+++ b/new.go
@@ -0,0 +1,3 @@
+package main
+
+func init() {}
diff --git a/old.go b/old.go
deleted file mode 100644
--- a/old.go
+++ /dev/null
@@ -1,2 +0,0 @@
-package main
-
`

	files := parseDiff(raw, false)

	if len(files) != 3 {
		t.Fatalf("expected 3 files, got %d", len(files))
	}

	// First file: modified
	f := files[0]
	if f.Path != "main.go" {
		t.Errorf("file 0 path: got %q; want %q", f.Path, "main.go")
	}
	if f.Status != "modified" {
		t.Errorf("file 0 status: got %q; want %q", f.Status, "modified")
	}
	if f.Insertions != 2 || f.Deletions != 1 {
		t.Errorf("file 0 stats: got +%d/-%d; want +2/-1", f.Insertions, f.Deletions)
	}
	if len(f.Hunks) != 1 {
		t.Fatalf("file 0 hunks: got %d; want 1", len(f.Hunks))
	}
	h := f.Hunks[0]
	if len(h.Added) != 2 {
		t.Errorf("hunk added: got %d; want 2", len(h.Added))
	}
	if len(h.Removed) != 1 {
		t.Errorf("hunk removed: got %d; want 1", len(h.Removed))
	}

	// Second file: added
	if files[1].Status != "added" {
		t.Errorf("file 1 status: got %q; want %q", files[1].Status, "added")
	}
	if files[1].Insertions != 3 {
		t.Errorf("file 1 insertions: got %d; want 3", files[1].Insertions)
	}

	// Third file: deleted
	if files[2].Status != "deleted" {
		t.Errorf("file 2 status: got %q; want %q", files[2].Status, "deleted")
	}
	if files[2].Deletions != 2 {
		t.Errorf("file 2 deletions: got %d; want 2", files[2].Deletions)
	}
}

func TestParseDiffStatOnly(t *testing.T) {
	raw := `diff --git a/main.go b/main.go
index abc..def 100644
--- a/main.go
+++ b/main.go
@@ -1,2 +1,3 @@
 line1
+new line
 line2
`
	files := parseDiff(raw, true)

	if len(files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(files))
	}
	if files[0].Hunks != nil {
		t.Errorf("stat_only should nil hunks, got %v", files[0].Hunks)
	}
	if files[0].Insertions != 1 {
		t.Errorf("insertions: got %d; want 1", files[0].Insertions)
	}
}

func TestParseDiffRename(t *testing.T) {
	raw := `diff --git a/old_name.go b/new_name.go
similarity index 95%
rename from old_name.go
rename to new_name.go
index abc..def 100644
--- a/old_name.go
+++ b/new_name.go
@@ -1,2 +1,2 @@
-old line
+new line
 same
`
	files := parseDiff(raw, false)

	if len(files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(files))
	}
	if files[0].Status != "renamed" {
		t.Errorf("status: got %q; want %q", files[0].Status, "renamed")
	}
	if files[0].OldPath != "old_name.go" {
		t.Errorf("old_path: got %q; want %q", files[0].OldPath, "old_name.go")
	}
	if files[0].Path != "new_name.go" {
		t.Errorf("path: got %q; want %q", files[0].Path, "new_name.go")
	}
}

func TestBuildGitArgs(t *testing.T) {
	tests := []struct {
		name   string
		config Config
		want   []string
	}{
		{
			name:   "default",
			config: Config{},
			want:   []string{"diff", "-U0"},
		},
		{
			name:   "staged",
			config: Config{Staged: true},
			want:   []string{"diff", "-U0", "--cached"},
		},
		{
			name:   "ref",
			config: Config{Ref: "HEAD~1"},
			want:   []string{"diff", "-U0", "HEAD~1"},
		},
		{
			name:   "context lines",
			config: Config{ContextLines: 3},
			want:   []string{"diff", "-U3"},
		},
		{
			name:   "file filter",
			config: Config{FileFilter: []string{"main.go", "util.go"}},
			want:   []string{"diff", "-U0", "--", "main.go", "util.go"},
		},
		{
			name:   "all options",
			config: Config{Staged: true, Ref: "HEAD~1", ContextLines: 2, FileFilter: []string{"a.go"}},
			want:   []string{"diff", "-U2", "--cached", "HEAD~1", "--", "a.go"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildGitArgs(tt.config)
			if len(got) != len(tt.want) {
				t.Fatalf("len: got %d (%v); want %d (%v)", len(got), got, len(tt.want), tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("arg[%d]: got %q; want %q", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestExecuteDiffIntegration(t *testing.T) {
	// Create a temp git repo
	dir := t.TempDir()

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@test.com",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@test.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}

	// Init repo, create initial commit
	runGit("init")
	runGit("config", "user.name", "test")
	runGit("config", "user.email", "test@test.com")

	err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hello\nworld\n"), 0644)
	if err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "initial")

	// Make a change
	err = os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hello\nuniverse\n"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	// Test unstaged diff
	result, err := executeDiff(Config{RepoPath: dir})
	if err != nil {
		t.Fatalf("executeDiff failed: %v", err)
	}

	if result.Summary.FilesChanged != 1 {
		t.Errorf("files_changed: got %d; want 1", result.Summary.FilesChanged)
	}
	if result.Summary.Insertions != 1 {
		t.Errorf("insertions: got %d; want 1", result.Summary.Insertions)
	}
	if result.Summary.Deletions != 1 {
		t.Errorf("deletions: got %d; want 1", result.Summary.Deletions)
	}
	if result.Files[0].Path != "hello.txt" {
		t.Errorf("path: got %q; want %q", result.Files[0].Path, "hello.txt")
	}

	// Test staged diff
	runGit("add", ".")
	result, err = executeDiff(Config{RepoPath: dir, Staged: true})
	if err != nil {
		t.Fatalf("executeDiff staged failed: %v", err)
	}
	if result.Summary.FilesChanged != 1 {
		t.Errorf("staged files_changed: got %d; want 1", result.Summary.FilesChanged)
	}

	// Test no changes
	runGit("commit", "-m", "second")
	result, err = executeDiff(Config{RepoPath: dir})
	if err != nil {
		t.Fatalf("executeDiff no changes failed: %v", err)
	}
	if result.Summary.FilesChanged != 0 {
		t.Errorf("no changes files_changed: got %d; want 0", result.Summary.FilesChanged)
	}

	// Test ref diff
	result, err = executeDiff(Config{RepoPath: dir, Ref: "HEAD~1"})
	if err != nil {
		t.Fatalf("executeDiff ref failed: %v", err)
	}
	if result.Summary.FilesChanged != 1 {
		t.Errorf("ref files_changed: got %d; want 1", result.Summary.FilesChanged)
	}

	// Test stat_only
	result, err = executeDiff(Config{RepoPath: dir, Ref: "HEAD~1", StatOnly: true})
	if err != nil {
		t.Fatalf("executeDiff stat_only failed: %v", err)
	}
	if result.Files[0].Hunks != nil {
		t.Errorf("stat_only should have nil hunks")
	}
}

func TestJSONOutput(t *testing.T) {
	result := &DiffResult{
		Summary: DiffSummary{
			FilesChanged: 1,
			Insertions:   2,
			Deletions:    1,
		},
		Files: []FileDiff{
			{
				Path:       "main.go",
				Status:     "modified",
				Insertions: 2,
				Deletions:  1,
				Hunks: []Hunk{
					{
						OldStart: 10,
						OldCount: 3,
						NewStart: 10,
						NewCount: 4,
						Added:    []string{"line1", "line2"},
						Removed:  []string{"old"},
					},
				},
			},
		},
	}

	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}

	// Verify it round-trips
	var decoded DiffResult
	err = json.Unmarshal(data, &decoded)
	if err != nil {
		t.Fatal(err)
	}

	if decoded.Summary.FilesChanged != 1 {
		t.Errorf("round-trip files_changed: got %d; want 1", decoded.Summary.FilesChanged)
	}
	if len(decoded.Files) != 1 {
		t.Fatalf("round-trip files: got %d; want 1", len(decoded.Files))
	}
	if len(decoded.Files[0].Hunks[0].Added) != 2 {
		t.Errorf("round-trip added: got %d; want 2", len(decoded.Files[0].Hunks[0].Added))
	}

	// Verify omitempty works
	jsonStr := string(data)
	if strings.Contains(jsonStr, "old_path") {
		t.Errorf("old_path should be omitted when empty")
	}
	if strings.Contains(jsonStr, "context") {
		t.Errorf("context should be omitted when empty")
	}
}

func TestMCPProtocol(t *testing.T) {
	// Test initialize response structure
	req := JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      float64(1),
		Method:  "initialize",
	}

	// Capture what handleInitialize would produce
	result := InitializeResult{
		ProtocolVersion: "2024-11-05",
		ServerInfo: ServerInfo{
			Name:    "cleanDiff",
			Version: "1.0.0",
		},
		Capabilities: Capabilities{
			Tools: map[string]bool{
				"list": true,
				"call": true,
			},
		},
	}

	resp := JSONRPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  result,
	}

	data, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}

	var decoded JSONRPCResponse
	err = json.Unmarshal(data, &decoded)
	if err != nil {
		t.Fatal(err)
	}

	if decoded.JSONRPC != "2.0" {
		t.Errorf("jsonrpc: got %q; want %q", decoded.JSONRPC, "2.0")
	}
	if decoded.Error != nil {
		t.Errorf("unexpected error: %v", decoded.Error)
	}
}
