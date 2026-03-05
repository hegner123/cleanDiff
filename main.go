package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
)

// Output types

type DiffResult struct {
	Summary DiffSummary `json:"summary"`
	Files   []FileDiff  `json:"files"`
}

type DiffSummary struct {
	FilesChanged int `json:"files_changed"`
	Insertions   int `json:"insertions"`
	Deletions    int `json:"deletions"`
}

type FileDiff struct {
	Path       string `json:"path"`
	OldPath    string `json:"old_path,omitempty"`
	Status     string `json:"status"`
	Insertions int    `json:"insertions"`
	Deletions  int    `json:"deletions"`
	Hunks      []Hunk `json:"hunks,omitempty"`
}

type Hunk struct {
	OldStart int      `json:"old_start"`
	OldCount int      `json:"old_count"`
	NewStart int      `json:"new_start"`
	NewCount int      `json:"new_count"`
	Header   string   `json:"header,omitempty"`
	Added    []string `json:"added,omitempty"`
	Removed  []string `json:"removed,omitempty"`
	Context  []string `json:"context,omitempty"`
}

// Config for diff operation

type Config struct {
	RepoPath     string
	Ref          string
	Staged       bool
	StatOnly     bool
	FileFilter   []string
	ContextLines int
	CLIMode      bool
}

// MCP JSON-RPC types

type JSONRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type JSONRPCResponse struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id"`
	Result  any    `json:"result,omitempty"`
	Error   *Error `json:"error,omitempty"`
}

type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type InitializeResult struct {
	ProtocolVersion string       `json:"protocolVersion"`
	ServerInfo      ServerInfo   `json:"serverInfo"`
	Capabilities    Capabilities `json:"capabilities"`
}

type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type Capabilities struct {
	Tools map[string]bool `json:"tools"`
}

type ToolsListResult struct {
	Tools []Tool `json:"tools"`
}

type Tool struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	InputSchema InputSchema `json:"inputSchema"`
}

type InputSchema struct {
	Type       string              `json:"type"`
	Properties map[string]Property `json:"properties"`
	Required   []string            `json:"required,omitempty"`
}

type Property struct {
	Type        string `json:"type"`
	Description string `json:"description"`
	Default     any    `json:"default,omitempty"`
}

type ToolCallParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

type ToolCallResult struct {
	Content []ContentItem `json:"content"`
}

type ContentItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func main() {
	config := parseFlags()

	if config.CLIMode {
		runCLI(config)
		return
	}

	runMCPServer()
}

func parseFlags() Config {
	config := Config{}

	flag.BoolVar(&config.CLIMode, "cli", false, "Run in CLI mode (default is MCP server mode)")
	flag.StringVar(&config.RepoPath, "path", ".", "Path to git repository")
	flag.StringVar(&config.Ref, "ref", "", "Git ref or range (e.g., HEAD~1, main..HEAD)")
	flag.BoolVar(&config.Staged, "staged", false, "Show staged changes (--cached)")
	flag.BoolVar(&config.StatOnly, "stat-only", false, "Only show file stats, no line content")
	flag.IntVar(&config.ContextLines, "context", 0, "Number of context lines (default 0 for compact output)")
	var fileFilter string
	flag.StringVar(&fileFilter, "files", "", "Comma-separated file paths to filter")

	flag.Parse()

	if fileFilter != "" {
		config.FileFilter = strings.Split(fileFilter, ",")
		for i := range config.FileFilter {
			config.FileFilter[i] = strings.TrimSpace(config.FileFilter[i])
		}
	}

	return config
}

// Exit codes
const (
	ExitSuccess   = 0
	ExitError     = 1
	ExitNoChanges = 2
)

func runCLI(config Config) {
	result, err := executeDiff(config)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(ExitError)
	}

	output, err := json.Marshal(result)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error marshaling JSON: %v\n", err)
		os.Exit(ExitError)
	}

	fmt.Println(string(output))

	if result.Summary.FilesChanged == 0 {
		os.Exit(ExitNoChanges)
	}
}

func runMCPServer() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		<-sigChan
		fmt.Fprintln(os.Stderr, "Received shutdown signal, exiting gracefully...")
		cancel()
	}()

	scanner := bufio.NewScanner(os.Stdin)
	// Increase buffer for large responses
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 10*1024*1024)

	lineChan := make(chan string)
	errChan := make(chan error, 1)

	go func() {
		for scanner.Scan() {
			lineChan <- scanner.Text()
		}
		if err := scanner.Err(); err != nil {
			errChan <- err
		}
		close(lineChan)
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case err := <-errChan:
			fmt.Fprintf(os.Stderr, "Scanner error: %v\n", err)
			return
		case line, ok := <-lineChan:
			if !ok {
				return
			}
			if line == "" {
				continue
			}

			var req JSONRPCRequest
			if err := json.Unmarshal([]byte(line), &req); err != nil {
				sendError(nil, -32700, "Parse error")
				continue
			}

			handleRequest(req)
		}
	}
}

func handleRequest(req JSONRPCRequest) {
	isNotification := req.ID == nil

	switch req.Method {
	case "initialize":
		handleInitialize(req)
	case "notifications/initialized":
		return
	case "tools/list":
		handleToolsList(req)
	case "tools/call":
		handleToolsCall(req)
	default:
		if isNotification {
			return
		}
		sendError(req.ID, -32601, "Method not found")
	}
}

func handleInitialize(req JSONRPCRequest) {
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
	sendResponse(req.ID, result)
}

func handleToolsList(req JSONRPCRequest) {
	result := ToolsListResult{
		Tools: []Tool{
			{
				Name:        "cleanDiff",
				Description: "Compact git diff. Runs git diff and returns structured JSON with files changed, lines added/removed, and only the changed lines. Strips context padding by default. Cuts diff token cost by 60-80% compared to raw diff output.",
				InputSchema: InputSchema{
					Type: "object",
					Properties: map[string]Property{
						"path": {
							Type:        "string",
							Description: "Path to git repository. Defaults to current directory.",
						},
						"ref": {
							Type:        "string",
							Description: "Git ref or range. Examples: 'HEAD~1' (last commit vs working tree), 'HEAD~3..HEAD' (last 3 commits), 'main..feature' (branch comparison), 'abc123' (specific commit vs working tree). Empty for unstaged working tree changes.",
						},
						"staged": {
							Type:        "boolean",
							Description: "Show staged changes only (git diff --cached). Defaults to false.",
							Default:     false,
						},
						"stat_only": {
							Type:        "boolean",
							Description: "Only return file-level stats (insertions/deletions counts), omit line content. Defaults to false.",
							Default:     false,
						},
						"file_filter": {
							Type:        "array",
							Description: "Array of file paths to restrict the diff to. Optional.",
						},
						"context_lines": {
							Type:        "integer",
							Description: "Number of context lines around changes. Defaults to 0 for maximum compactness.",
							Default:     0,
						},
					},
				},
			},
		},
	}
	sendResponse(req.ID, result)
}

func handleToolsCall(req JSONRPCRequest) {
	var params ToolCallParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		sendError(req.ID, -32602, "Invalid params")
		return
	}

	if params.Name != "cleanDiff" {
		sendError(req.ID, -32602, "Unknown tool")
		return
	}

	config := Config{}

	if path, ok := params.Arguments["path"].(string); ok {
		config.RepoPath = path
	} else {
		config.RepoPath = "."
	}

	if ref, ok := params.Arguments["ref"].(string); ok {
		config.Ref = ref
	}

	if staged, ok := params.Arguments["staged"].(bool); ok {
		config.Staged = staged
	}

	if statOnly, ok := params.Arguments["stat_only"].(bool); ok {
		config.StatOnly = statOnly
	}

	if contextLines, ok := params.Arguments["context_lines"].(float64); ok {
		config.ContextLines = int(contextLines)
	}

	if fileFilter, ok := params.Arguments["file_filter"].([]any); ok {
		config.FileFilter = make([]string, 0, len(fileFilter))
		for _, f := range fileFilter {
			if str, ok := f.(string); ok {
				config.FileFilter = append(config.FileFilter, str)
			}
		}
	}

	result, err := executeDiff(config)
	if err != nil {
		sendError(req.ID, -32603, fmt.Sprintf("Diff failed: %v", err))
		return
	}

	jsonResult, err := json.Marshal(result)
	if err != nil {
		sendError(req.ID, -32603, "Failed to marshal result")
		return
	}

	response := ToolCallResult{
		Content: []ContentItem{
			{
				Type: "text",
				Text: string(jsonResult),
			},
		},
	}

	sendResponse(req.ID, response)
}

func sendResponse(id any, result any) {
	resp := JSONRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	}
	data, err := json.Marshal(resp)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to marshal response: %v\n", err)
		return
	}
	fmt.Println(string(data))
}

func sendError(id any, code int, message string) {
	resp := JSONRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: &Error{
			Code:    code,
			Message: message,
		},
	}
	data, err := json.Marshal(resp)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to marshal error response: %v\n", err)
		return
	}
	fmt.Println(string(data))
}

// executeDiff runs git diff and parses the output into structured JSON.
func executeDiff(config Config) (*DiffResult, error) {
	args := buildGitArgs(config)

	cmd := exec.Command("git", args...)
	if config.RepoPath != "" && config.RepoPath != "." {
		cmd.Dir = config.RepoPath
	}

	output, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("git diff failed: %s", string(exitErr.Stderr))
		}
		return nil, fmt.Errorf("git diff failed: %w", err)
	}

	rawDiff := string(output)
	if rawDiff == "" {
		return &DiffResult{
			Summary: DiffSummary{},
			Files:   []FileDiff{},
		}, nil
	}

	files := parseDiff(rawDiff, config.StatOnly)

	totalInsertions := 0
	totalDeletions := 0
	for _, f := range files {
		totalInsertions += f.Insertions
		totalDeletions += f.Deletions
	}

	return &DiffResult{
		Summary: DiffSummary{
			FilesChanged: len(files),
			Insertions:   totalInsertions,
			Deletions:    totalDeletions,
		},
		Files: files,
	}, nil
}

func buildGitArgs(config Config) []string {
	args := []string{"diff"}

	// Context lines: use -U flag
	args = append(args, fmt.Sprintf("-U%d", config.ContextLines))

	if config.Staged {
		args = append(args, "--cached")
	}

	if config.Ref != "" {
		args = append(args, config.Ref)
	}

	// Separator before file paths
	if len(config.FileFilter) > 0 {
		args = append(args, "--")
		args = append(args, config.FileFilter...)
	}

	return args
}

// parseDiff parses unified diff output into structured FileDiff slices.
func parseDiff(raw string, statOnly bool) []FileDiff {
	var files []FileDiff
	lines := strings.Split(raw, "\n")

	i := 0
	for i < len(lines) {
		line := lines[i]

		// Look for "diff --git" header
		if !strings.HasPrefix(line, "diff --git ") {
			i++
			continue
		}

		file := FileDiff{
			Status: "modified",
			Hunks:  []Hunk{},
		}

		// Parse "diff --git a/path b/path"
		file.Path = parseGitDiffPath(line)

		i++

		// Parse metadata lines (index, old mode, new mode, similarity, rename, etc.)
		for i < len(lines) && !strings.HasPrefix(lines[i], "diff --git ") && !strings.HasPrefix(lines[i], "@@") && !strings.HasPrefix(lines[i], "--- ") {
			metaLine := lines[i]

			if strings.HasPrefix(metaLine, "new file mode") {
				file.Status = "added"
			} else if strings.HasPrefix(metaLine, "deleted file mode") {
				file.Status = "deleted"
			} else if strings.HasPrefix(metaLine, "rename from ") {
				file.Status = "renamed"
				file.OldPath = strings.TrimPrefix(metaLine, "rename from ")
			} else if strings.HasPrefix(metaLine, "rename to ") {
				file.Path = strings.TrimPrefix(metaLine, "rename to ")
			} else if strings.HasPrefix(metaLine, "copy from ") {
				file.Status = "copied"
				file.OldPath = strings.TrimPrefix(metaLine, "copy from ")
			} else if strings.HasPrefix(metaLine, "copy to ") {
				file.Path = strings.TrimPrefix(metaLine, "copy to ")
			}

			i++
		}

		// Skip --- and +++ lines
		if i < len(lines) && strings.HasPrefix(lines[i], "--- ") {
			i++
		}
		if i < len(lines) && strings.HasPrefix(lines[i], "+++ ") {
			i++
		}

		// Parse hunks
		for i < len(lines) && !strings.HasPrefix(lines[i], "diff --git ") {
			if !strings.HasPrefix(lines[i], "@@") {
				i++
				continue
			}

			hunk, nextIdx := parseHunk(lines, i)
			file.Insertions += len(hunk.Added)
			file.Deletions += len(hunk.Removed)

			if !statOnly {
				file.Hunks = append(file.Hunks, hunk)
			}

			i = nextIdx
		}

		// If stat_only, nil out hunks to omit from JSON
		if statOnly {
			file.Hunks = nil
		}

		files = append(files, file)
	}

	return files
}

// parseGitDiffPath extracts the file path from "diff --git a/path b/path".
func parseGitDiffPath(line string) string {
	// Format: "diff --git a/path b/path"
	parts := strings.SplitN(line, " b/", 2)
	if len(parts) == 2 {
		return parts[1]
	}
	// Fallback: strip "diff --git a/" prefix
	trimmed := strings.TrimPrefix(line, "diff --git a/")
	spaceIdx := strings.Index(trimmed, " ")
	if spaceIdx >= 0 {
		return trimmed[:spaceIdx]
	}
	return trimmed
}

// parseHunk parses a single @@ hunk and returns the hunk plus the next line index.
func parseHunk(lines []string, startIdx int) (Hunk, int) {
	hunk := Hunk{}
	line := lines[startIdx]

	// Parse "@@ -oldStart,oldCount +newStart,newCount @@ header"
	hunk.OldStart, hunk.OldCount, hunk.NewStart, hunk.NewCount, hunk.Header = parseHunkHeader(line)

	i := startIdx + 1
	for i < len(lines) {
		l := lines[i]

		if strings.HasPrefix(l, "diff --git ") || strings.HasPrefix(l, "@@") {
			break
		}

		if strings.HasPrefix(l, "+") {
			hunk.Added = append(hunk.Added, l[1:])
		} else if strings.HasPrefix(l, "-") {
			hunk.Removed = append(hunk.Removed, l[1:])
		} else if strings.HasPrefix(l, " ") {
			hunk.Context = append(hunk.Context, l[1:])
		} else if l == "\\ No newline at end of file" {
			// Skip this marker
		}

		i++
	}

	return hunk, i
}

// parseHunkHeader parses "@@ -10,5 +12,8 @@ optional header text"
func parseHunkHeader(line string) (oldStart, oldCount, newStart, newCount int, header string) {
	// Strip leading "@@" and find closing "@@"
	rest := strings.TrimPrefix(line, "@@ ")
	closingIdx := strings.Index(rest, " @@")
	if closingIdx == -1 {
		return 0, 0, 0, 0, ""
	}

	rangeStr := rest[:closingIdx]
	header = strings.TrimSpace(rest[closingIdx+3:])

	// Parse "-oldStart,oldCount +newStart,newCount"
	parts := strings.Fields(rangeStr)
	if len(parts) >= 1 {
		oldStart, oldCount = parseRange(parts[0])
	}
	if len(parts) >= 2 {
		newStart, newCount = parseRange(parts[1])
	}

	return
}

// parseRange parses "-10,5" or "+12,8" into start and count.
func parseRange(s string) (int, int) {
	// Strip leading - or +
	s = strings.TrimLeft(s, "-+")

	parts := strings.SplitN(s, ",", 2)
	start, _ := strconv.Atoi(parts[0])
	count := 1
	if len(parts) == 2 {
		count, _ = strconv.Atoi(parts[1])
	}
	return start, count
}
