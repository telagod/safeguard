// Package tools implements the built-in minimal toolset: persistent `bash`
// and `str_replace_editor`.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	kernelTool "github.com/telagod/safeguard/kernel/tool"
)

const truncatedMessage = "<response clipped><NOTE>To save on context only part of this file has been shown to you. You should retry this tool after you have searched inside the file with `grep -n` in order to find the line numbers of what you are looking for.</NOTE>"

// EditorConfig configures the str_replace_editor tool.
type EditorConfig struct {
	// MaxOutputChars caps tool output (default 16000).
	MaxOutputChars int
	// Root, if non-empty, confines absolute paths to this directory. Empty means
	// unconfined inside the sandbox host (matching DSH minimal preset's local fs).
	Root string
	// Description overrides the default model-facing description.
	Description string
}

const defaultEditorDescription = `Custom editing tool for viewing, creating and editing files
* State is persistent across command calls and discussions with the user
* If ` + "`path`" + ` is a file, ` + "`view`" + ` displays the result of applying ` + "`cat -n`" + `. If ` + "`path`" + ` is a directory, ` + "`view`" + ` lists non-hidden files and directories up to 2 levels deep
* The ` + "`create`" + ` command cannot be used if the specified ` + "`path`" + ` already exists as a file
* If a ` + "`command`" + ` generates a long output, it will be truncated and marked with ` + "`<response clipped>`" + `

Notes for using the ` + "`str_replace`" + ` command:
* The ` + "`old_str`" + ` parameter should match EXACTLY one or more consecutive lines from the original file. Be mindful of whitespaces!
* If the ` + "`old_str`" + ` parameter is not unique in the file, the replacement will not be performed. Make sure to include enough context in ` + "`old_str`" + ` to make it unique
* The ` + "`new_str`" + ` parameter should contain the edited lines that should replace the ` + "`old_str`" + ``

// NewStrReplaceEditor builds the model-facing `str_replace_editor` tool.
func NewStrReplaceEditor(cfg EditorConfig) *kernelTool.Tool {
	if cfg.MaxOutputChars <= 0 {
		cfg.MaxOutputChars = 16000
	}
	if cfg.Description == "" {
		cfg.Description = defaultEditorDescription
	}
	return &kernelTool.Tool{
		Name:            "str_replace_editor",
		Description:     cfg.Description,
		ConcurrencySafe: false,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"enum":        []string{"view", "create", "str_replace", "insert"},
					"description": "The commands to run. Allowed options are: `view`, `create`, `str_replace`, `insert`.",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "Absolute path to file or directory, e.g. `/repo/file.py` or `/repo`.",
				},
				"file_text": map[string]any{
					"type":        "string",
					"description": "Required parameter of `create` command, with the content of the file to be created.",
				},
				"insert_line": map[string]any{
					"type":        "integer",
					"description": "Required parameter of `insert` command. The `new_str` will be inserted AFTER the line `insert_line` of `path`.",
				},
				"new_str": map[string]any{
					"type":        "string",
					"description": "Optional parameter of `str_replace` command containing the new string (if not given, no string will be added). Required parameter of `insert` command containing the string to insert.",
				},
				"old_str": map[string]any{
					"type":        "string",
					"description": "Required parameter of `str_replace` command containing the string in `path` to replace.",
				},
				"view_range": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "integer"},
					"description": "Optional parameter of `view` command when `path` points to a file. " +
						"If none is given, the full file is shown. If provided, the file will be shown in the indicated " +
						"line number range, e.g. [11, 12] will show lines 11 and 12. Indexing at 1 to start. Setting " +
						"`[start_line, -1]` shows all lines from `start_line` to the end of the file.",
				},
			},
			"required": []string{"command", "path"},
		},
		Execute: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var args editorArgs
			if err := json.Unmarshal(raw, &args); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			return runEditor(ctx, cfg, args)
		},
	}
}

type editorArgs struct {
	Command    string  `json:"command"`
	Path       string  `json:"path"`
	FileText   *string `json:"file_text"`
	InsertLine *int    `json:"insert_line"`
	NewStr     *string `json:"new_str"`
	OldStr     *string `json:"old_str"`
	ViewRange  []int   `json:"view_range"`
}

func (c EditorConfig) resolvePath(p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", errors.New("path must be a non-empty string")
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("The path %s is not an absolute path, it should start with `/`. Maybe you meant /%s?", p, p)
	}
	clean := filepath.Clean(p)
	if c.Root == "" {
		return clean, nil
	}
	rootAbs, err := filepath.Abs(c.Root)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(rootAbs, clean)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %s is outside workspace root %s", p, c.Root)
	}
	// Reject symlinks that escape the workspace root.
	if resolved, rerr := filepath.EvalSymlinks(clean); rerr == nil {
		relR, err := filepath.Rel(rootAbs, resolved)
		if err != nil || relR == ".." || strings.HasPrefix(relR, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("path %s resolves outside workspace root", p)
		}
	}
	return clean, nil
}

func clip(content string, max int) string {
	runes := []rune(content)
	if len(runes) <= max {
		return content
	}
	return string(runes[:max]) + truncatedMessage
}

func runEditor(ctx context.Context, cfg EditorConfig, a editorArgs) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	target, err := cfg.resolvePath(a.Path)
	if err != nil {
		return "", err
	}
	switch a.Command {
	case "view":
		return editorView(ctx, target, a.ViewRange, cfg.MaxOutputChars)
	case "create":
		if a.FileText == nil {
			return "", errors.New("Parameter `file_text` is required for command: create")
		}
		return editorCreate(target, *a.FileText)
	case "str_replace":
		if a.OldStr == nil {
			return "", errors.New("Parameter `old_str` is required for command: str_replace")
		}
		newStr := ""
		if a.NewStr != nil {
			newStr = *a.NewStr
		}
		return editorReplace(target, *a.OldStr, newStr)
	case "insert":
		if a.InsertLine == nil {
			return "", errors.New("Parameter `insert_line` is required for command: insert")
		}
		if a.NewStr == nil {
			return "", errors.New("Parameter `new_str` is required for command: insert")
		}
		return editorInsert(target, *a.InsertLine, *a.NewStr)
	default:
		return "", fmt.Errorf("unknown command %q: allowed options are `view`, `create`, `str_replace`, `insert`", a.Command)
	}
}

func editorView(ctx context.Context, path string, viewRange []int, maxChars int) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("The path %s does not exist. Please provide a valid path.", path)
		}
		return "", err
	}
	if info.IsDir() {
		if len(viewRange) != 0 {
			return "", errors.New("The `view_range` parameter is not allowed when `path` points to a directory.")
		}
		return listDirectory(path, maxChars)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("cannot view %q: not a regular file or directory", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	content := string(raw)
	allLines := strings.Split(content, "\n")
	lines := allLines
	initialLine := 1
	finalLine := len(allLines)
	prompt := fmt.Sprintf("Here's the content of %s with line numbers (which has a total of %d lines)", path, len(allLines))
	if viewRange != nil {
		if len(viewRange) != 2 {
			return "", errors.New("Invalid `view_range`. It should be a list of two integers.")
		}
		initialLine = viewRange[0]
		finalLine = viewRange[1]
		if initialLine < 1 || initialLine > len(allLines) {
			return "", fmt.Errorf("Invalid `view_range`: [%d, %d]. Its first element `%d` should be within the range of lines of the file: [1, %d]", initialLine, finalLine, initialLine, len(allLines))
		}
		if finalLine > len(allLines) {
			return "", fmt.Errorf("Invalid `view_range`: [%d, %d]. Its second element `%d` should be smaller than the number of lines in the file: `%d`", initialLine, finalLine, finalLine, len(allLines))
		}
		if finalLine != -1 && finalLine < initialLine {
			return "", fmt.Errorf("Invalid `view_range`: [%d, %d]. Its second element `%d` should be larger or equal than its first `%d`", initialLine, finalLine, finalLine, initialLine)
		}
		if finalLine == -1 {
			lines = allLines[initialLine-1:]
		} else {
			lines = allLines[initialLine-1 : finalLine]
		}
		prompt += fmt.Sprintf(" with view_range=[%d, %d]", initialLine, finalLine)
	}
	var sb strings.Builder
	sb.WriteString(prompt)
	sb.WriteString(":\n")
	for i, line := range lines {
		if i > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, "%6d  %s", initialLine+i, line)
	}
	sb.WriteByte('\n')
	return clip(sb.String(), maxChars), nil
}

func listDirectory(root string, maxChars int) (string, error) {
	var rows []string
	var walk func(dir string, depth int) error
	walk = func(dir string, depth int) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "__pycache__" {
				continue
			}
			full := filepath.Join(dir, name)
			kind := "?"
			if e.IsDir() {
				kind = "d"
			} else if e.Type().IsRegular() {
				kind = "f"
			}
			rows = append(rows, fmt.Sprintf("%s\t%s", kind, full))
			if e.IsDir() && depth < 2 {
				if err := walk(full, depth+1); err != nil && !errors.Is(err, fs.ErrPermission) {
					return err
				}
			}
		}
		return nil
	}
	rows = append(rows, "d\t"+root)
	if err := walk(root, 1); err != nil {
		return "", err
	}
	sort.Slice(rows, func(i, j int) bool {
		pi := rows[i][strings.IndexByte(rows[i], '\t')+1:]
		pj := rows[j][strings.IndexByte(rows[j], '\t')+1:]
		return pi < pj
	})
	listing := clip(strings.Join(rows, "\n")+"\n", maxChars)
	return fmt.Sprintf("Here're the files and directories up to 2 levels deep in %s, excluding hidden items, node_modules, and Python cache directories:\n%s\n", root, listing), nil
}

func editorCreate(path, content string) (string, error) {
	if _, err := os.Lstat(path); err == nil {
		return "", fmt.Errorf("File already exists at: %s. Cannot overwrite files using command `create`.", path)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	// O_EXCL prevents racing a concurrent creation.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	_, werr := f.WriteString(content)
	cerr := f.Close()
	if werr != nil {
		return "", werr
	}
	if cerr != nil {
		return "", cerr
	}
	return fmt.Sprintf("New file created successfully at: %s", path), nil
}

func matchOffsets(content, search string) []int {
	var out []int
	offset := 0
	for {
		idx := strings.Index(content[offset:], search)
		if idx < 0 {
			return out
		}
		out = append(out, offset+idx)
		offset += idx + len(search)
	}
}

func editorReplace(path, oldStr, newStr string) (string, error) {
	if oldStr == "" {
		return "", errors.New("Parameter `old_str` is empty for command: str_replace")
	}
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("The path %s does not exist. Please provide a valid path.", path)
		}
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("The path %s is a directory and only the `view` command can be used on directories", path)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("cannot edit %q: not a regular file", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	before := string(raw)
	offsets := matchOffsets(before, oldStr)
	if len(offsets) == 0 {
		return "", fmt.Errorf("No replacement was performed, old_str `%s` did not appear verbatim in %s.", oldStr, path)
	}
	if len(offsets) > 1 {
		var lines []string
		for _, off := range offsets {
			ln := strings.Count(before[:off], "\n") + 1
			lines = append(lines, fmt.Sprint(ln))
		}
		return "", fmt.Errorf("No replacement was performed. Multiple occurrences of old_str `%s` in lines [%s]. Please ensure it is unique", oldStr, strings.Join(lines, ", "))
	}
	off := offsets[0]
	after := before[:off] + newStr + before[off+len(oldStr):]
	if err := writeFileAtomic(path, after, info.Mode().Perm()); err != nil {
		return "", err
	}
	return fmt.Sprintf("The file %s has been edited successfully.", path), nil
}

func editorInsert(path string, insertLine int, newStr string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("The path %s does not exist. Please provide a valid path.", path)
		}
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("The path %s is a directory and only the `view` command can be used on directories", path)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("cannot insert into %q: not a regular file", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(raw), "\n")
	if insertLine < 0 || insertLine > len(lines) {
		return "", fmt.Errorf("Invalid `insert_line` parameter: %d. It should be within the range of lines of the file: [0, %d]", insertLine, len(lines))
	}
	parts := make([]string, 0, len(lines)+1)
	parts = append(parts, lines[:insertLine]...)
	parts = append(parts, strings.Split(newStr, "\n")...)
	parts = append(parts, lines[insertLine:]...)
	after := strings.Join(parts, "\n")
	if err := writeFileAtomic(path, after, info.Mode().Perm()); err != nil {
		return "", err
	}
	return fmt.Sprintf("The file %s has been edited successfully.", path), nil
}

func writeFileAtomic(path, content string, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".str-replace-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
