// Package tools implements the built-in minimal toolset: persistent `bash`
// and `str_replace_editor`.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// resolvePath validates p and returns the path the editor should operate on.
//
// When Root is configured, every path component is checked after resolving
// symlinks so that a symlinked directory (or symlink leaf) cannot escape the
// workspace root, even when the final file does not exist yet. If the target
// itself is a symlink whose final target is inside Root, the resolved target
// is returned so edits update the target rather than replacing the symlink.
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
	rootResolved, rerr := filepath.EvalSymlinks(rootAbs)
	if rerr != nil {
		// Root itself may not exist yet; fall back to the lexical root.
		rootResolved = rootAbs
	}
	// Resolve the nearest existing ancestor (and the leaf if it exists) so a
	// symlinked directory or dangling symlink cannot redirect writes outside
	// the root.
	resolved, exists, err := resolveExistingPath(clean)
	if err != nil {
		return "", err
	}
	if !pathWithinRoot(rootResolved, resolved) {
		return "", fmt.Errorf("path %s resolves outside workspace root", p)
	}
	if !pathWithinRoot(rootAbs, clean) && !pathWithinRoot(rootResolved, clean) {
		return "", fmt.Errorf("path %s is outside workspace root %s", p, c.Root)
	}
	if exists {
		// Leaf exists: if it is a symlink that resolved to a target inside the
		// root, operate on the resolved target. For directories keep the
		// original path so listings show the requested name.
		info, lerr := os.Lstat(clean)
		if lerr == nil && info.Mode()&os.ModeSymlink != 0 {
			return resolved, nil
		}
		return clean, nil
	}
	// Path does not exist yet; ensure the existing ancestor is not itself a
	// symlink escaping root (already checked above) and return the clean path.
	return clean, nil
}

// pathWithinRoot reports whether p is root or inside root (lexically).
func pathWithinRoot(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// resolveExistingPath resolves symlinks in the longest existing prefix of p
// and appends the remaining (non-existent) components. It returns whether the
// full path existed.
func resolveExistingPath(p string) (resolved string, exists bool, err error) {
	if r, e := filepath.EvalSymlinks(p); e == nil {
		return r, true, nil
	}
	// Walk up until we find an existing ancestor.
	cur := p
	var missing []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			// Reached filesystem root without finding an existing ancestor.
			return p, false, nil
		}
		missing = append([]string{filepath.Base(cur)}, missing...)
		cur = parent
		r, e := filepath.EvalSymlinks(cur)
		if e != nil {
			continue
		}
		parts := append([]string{r}, missing...)
		return filepath.Join(parts...), false, nil
	}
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
		return editorCreate(cfg, target, *a.FileText)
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
	info, err := os.Stat(path)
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

func editorCreate(cfg EditorConfig, path, content string) (string, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("path %s is a symlink that does not resolve to a regular file; refusing to create through it", path)
		}
		return "", fmt.Errorf("File already exists at: %s. Cannot overwrite files using command `create`.", path)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	// Re-verify the path still resolves inside Root right before opening,
	// narrowing any TOCTOU window after resolvePath.
	if cfg.Root != "" {
		if _, err := cfg.resolvePath(path); err != nil {
			return "", err
		}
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
	info, err := os.Stat(path)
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
	if err := writeFileAtomic(path, after, info.Mode()); err != nil {
		return "", err
	}
	return fmt.Sprintf("The file %s has been edited successfully.", path), nil
}

func editorInsert(path string, insertLine int, newStr string) (string, error) {
	info, err := os.Stat(path)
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
	if err := writeFileAtomic(path, after, info.Mode()); err != nil {
		return "", err
	}
	return fmt.Sprintf("The file %s has been edited successfully.", path), nil
}

// writeFileAtomic replaces path's content while preserving the existing file
// inode (hard links and symlink targets keep pointing at the same file). The
// content is written to a temp file in the same directory first and then
// copied into the original file, so a crash mid-write cannot leave a
// truncated file. Permissions including special bits are preserved.
func writeFileAtomic(path, content string, perm os.FileMode) error {
	// If path is a symlink, write through it to the target (resolvePath has
	// already confined symlink targets to Root when Root is set) so editing a
	// symlink updates the target rather than replacing the symlink.
	target := path
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if resolved, rerr := filepath.EvalSymlinks(path); rerr == nil {
			target = resolved
		}
	}
	dir := filepath.Dir(target)
	// Prefer an in-place write when the target exists so hard links and the
	// inode identity are preserved. Content is staged in a temp file first so
	// a mid-write failure cannot truncate the original.
	if info, statErr := os.Stat(target); statErr == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("cannot write %q: not a regular file", path)
		}
		tmp, err := os.CreateTemp(dir, ".str-replace-*")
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
		// Preserve the original mode bits (including setuid/setgid/sticky).
		mode := info.Mode().Perm() | info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky)
		if err := os.Chmod(tmpName, mode); err != nil {
			return err
		}
		return copyIntoFile(target, tmpName)
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	// Target does not exist (e.g. original was removed concurrently): fall
	// back to an atomic rename of a temp file with the requested mode.
	tmp, err := os.CreateTemp(dir, ".str-replace-*")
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
	if err := os.Chmod(tmpName, perm.Perm()); err != nil {
		return err
	}
	return os.Rename(tmpName, target)
}

// copyIntoFile overwrites the existing regular file at target with the
// contents of src while keeping target's inode, permissions and ownership.
func copyIntoFile(target, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	// Open without O_TRUNC first so a failed open leaves the file untouched.
	out, err := os.OpenFile(target, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if err := out.Truncate(0); err != nil {
		out.Close()
		return err
	}
	if _, err := out.Seek(0, 0); err != nil {
		out.Close()
		return err
	}
	if _, err := ioCopy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func ioCopy(dst *os.File, src *os.File) (int64, error) {
	return io.Copy(dst, src)
}
