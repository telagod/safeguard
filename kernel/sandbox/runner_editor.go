package sandbox

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	kernelTool "github.com/telagod/safeguard/kernel/tool"
)

// RunnerEditorConfig configures str_replace_editor executed inside the sandbox.
type RunnerEditorConfig struct {
	Client         *RunnerClient
	MaxOutputChars int
	Description    string
}

// editorPythonScript is a small Python script executed INSIDE the sandbox for
// each str_replace_editor command, so file reads/writes never touch the host.
const editorPythonScript = `import sys, os, json

max_out = int(os.environ.get("KERNEL_MAX_OUT", "16000"))
TRUNC = "<response clipped><NOTE>To save on context only part of this file has been shown to you. You should retry this tool after you have searched inside the file with grep -n in order to find the line numbers of what you are looking for.</NOTE>"

def clip(s):
    return s if len(s) <= max_out else s[:max_out] + TRUNC

req = json.loads(sys.argv[1])
cmd = req.get("command", "")
path = req.get("path", "")
if not path or not os.path.isabs(path):
    sys.stderr.write("The path %s is not an absolute path, it should start with '/'." % path)
    sys.exit(1)

try:
    if cmd == "view":
        if not os.path.exists(path):
            raise RuntimeError("The path %s does not exist. Please provide a valid path." % path)
        vr = req.get("view_range")
        if os.path.isdir(path):
            if vr:
                raise RuntimeError("The view_range parameter is not allowed when path points to a directory.")
            rows = ["d\t" + path]
            def visit(d, depth):
                for name in sorted(os.listdir(d)):
                    if name.startswith(".") or name in ("node_modules", "__pycache__"):
                        continue
                    full = os.path.join(d, name)
                    if os.path.isdir(full):
                        rows.append("d\t" + full)
                        if depth < 2:
                            visit(full, depth + 1)
                    elif os.path.isfile(full):
                        rows.append("f\t" + full)
            visit(path, 1)
            rows.sort(key=lambda r: r.split("\t", 1)[1])
            listing = clip("\n".join(rows) + "\n")
            out = "Here're the files and directories up to 2 levels deep in %s, excluding hidden items, node_modules, and Python cache directories:\n%s\n" % (path, listing)
        elif os.path.isfile(path):
            with open(path, "r", encoding="utf-8", errors="replace") as f:
                content = f.read()
            lines = content.split("\n")
            n = len(lines)
            initial, final = 1, n
            prompt = "Here's the content of %s with line numbers (which has a total of %d lines)" % (path, n)
            if vr is not None and len(vr) > 0:
                if len(vr) != 2:
                    raise RuntimeError("Invalid view_range. It should be a list of two integers.")
                initial, final = int(vr[0]), int(vr[1])
                if initial < 1 or initial > n:
                    raise RuntimeError("Invalid view_range: first element out of range [1, %d]" % n)
                if final != -1 and final < initial:
                    raise RuntimeError("Invalid view_range: second element must be >= first element")
                prompt += " with view_range=[%d, %d]" % (initial, final)
            chunk = lines[initial-1:] if final == -1 else lines[initial-1:final]
            numbered = "\n".join("%6d  %s" % (initial + i, l) for i, l in enumerate(chunk))
            out = clip(prompt + ":\n" + numbered + "\n")
        else:
            raise RuntimeError("cannot view %s: not a regular file or directory" % path)
    elif cmd == "create":
        ft = req.get("file_text")
        if ft is None:
            raise RuntimeError("Parameter file_text is required for command: create")
        if os.path.exists(path):
            raise RuntimeError("File already exists at: %s. Cannot overwrite files using command create." % path)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o644)
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            f.write(ft)
        out = "New file created successfully at: %s" % path
    elif cmd == "str_replace":
        old = req.get("old_str")
        if not old:
            raise RuntimeError("Parameter old_str is required for command: str_replace")
        new = req.get("new_str") or ""
        if os.path.isdir(path) or not os.path.exists(path):
            raise RuntimeError("The path %s does not exist or is a directory." % path)
        with open(path, "r", encoding="utf-8", errors="replace") as f:
            before = f.read()
        offsets = []
        idx = 0
        while True:
            idx = before.find(old, idx)
            if idx < 0:
                break
            offsets.append(idx)
            idx += len(old)
        if not offsets:
            raise RuntimeError("No replacement was performed, old_str %s did not appear verbatim in %s." % (old, path))
        if len(offsets) > 1:
            ln = [str(before.count("\n", 0, o) + 1) for o in offsets]
            raise RuntimeError("No replacement was performed. Multiple occurrences of old_str %s in lines [%s]. Please ensure it is unique" % (old, ", ".join(ln)))
        off = offsets[0]
        after = before[:off] + new + before[off + len(old):]
        st = os.stat(path)
        with open(path, "w", encoding="utf-8") as f:
            f.write(after)
        os.chmod(path, st.st_mode & 0o777)
        out = "The file %s has been edited successfully." % path
    elif cmd == "insert":
        il = req.get("insert_line")
        ns = req.get("new_str")
        if il is None:
            raise RuntimeError("Parameter insert_line is required for command: insert")
        if ns is None:
            raise RuntimeError("Parameter new_str is required for command: insert")
        with open(path, "r", encoding="utf-8", errors="replace") as f:
            lines = f.read().split("\n")
        il = int(il)
        if il < 0 or il > len(lines):
            raise RuntimeError("Invalid insert_line parameter: %d (range [0, %d])" % (il, len(lines)))
        after = "\n".join(lines[:il] + ns.split("\n") + lines[il:])
        with open(path, "w", encoding="utf-8") as f:
            f.write(after)
        out = "The file %s has been edited successfully." % path
    else:
        raise RuntimeError("unknown command %s" % cmd)
    sys.stdout.write(out)
except Exception as e:
    sys.stderr.write(str(e))
    sys.exit(1)
`

// NewRunnerEditorTool builds a str_replace_editor tool running inside the runner sandbox.
func NewRunnerEditorTool(cfg RunnerEditorConfig) *kernelTool.Tool {
	if cfg.MaxOutputChars <= 0 {
		cfg.MaxOutputChars = 16000
	}
	schemaTool := localEditorSchema(cfg.Description)
	return &kernelTool.Tool{
		Name:            schemaTool.Name,
		Description:     schemaTool.Description,
		Parameters:      schemaTool.Parameters,
		ConcurrencySafe: false,
		Execute: func(ctx context.Context, raw json.RawMessage) (string, error) {
			// Validate required args locally first for crisp error messages.
			var check struct {
				Command string `json:"command"`
				Path    string `json:"path"`
			}
			_ = json.Unmarshal(raw, &check)
			if check.Path == "" {
				return "", fmt.Errorf("path must be a non-empty absolute path")
			}
			if check.Command == "" {
				return "", fmt.Errorf("command is required")
			}
			b64Code := base64.StdEncoding.EncodeToString([]byte(editorPythonScript))
			b64Args := base64.StdEncoding.EncodeToString(raw)
			cmdStr := fmt.Sprintf("KERNEL_MAX_OUT=%d python3 -c \"$(echo %s | base64 -d)\" \"$(echo %s | base64 -d)\"",
				cfg.MaxOutputChars, b64Code, b64Args)
			res, err := cfg.Client.Exec(ctx, ExecRequest{
				Argv:      []string{"bash", "-c", cmdStr},
				TimeoutMS: 60_000,
			})
			if err != nil {
				return "", err
			}
			if res.ExitCode != 0 {
				msg := strings.TrimSpace(res.Stderr)
				if msg == "" {
					msg = strings.TrimSpace(res.Stdout)
				}
				return "", fmt.Errorf("%s", msg)
			}
			return res.Stdout, nil
		},
	}
}

func localEditorSchema(desc string) *kernelTool.Tool {
	// Reuse schema from a default local tool without running it.
	t := schemaOnlyEditor(desc)
	return t
}

func schemaOnlyEditor(desc string) *kernelTool.Tool {
	if desc == "" {
		desc = `Custom editing tool for viewing, creating and editing files. Runs inside the sandbox.`
	}
	return &kernelTool.Tool{
		Name:        "str_replace_editor",
		Description: desc,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type": "string", "enum": []string{"view", "create", "str_replace", "insert"},
					"description": "The commands to run. Allowed options are: `view`, `create`, `str_replace`, `insert`.",
				},
				"path":        map[string]any{"type": "string", "description": "Absolute path to file or directory, e.g. `/workspace/file.py`."},
				"file_text":   map[string]any{"type": "string", "description": "Required parameter of `create` command."},
				"insert_line": map[string]any{"type": "integer", "description": "Required parameter of `insert` command."},
				"new_str":     map[string]any{"type": "string", "description": "Required for `str_replace` (optional) and `insert`."},
				"old_str":     map[string]any{"type": "string", "description": "Required parameter of `str_replace` command."},
				"view_range":  map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Optional [start, end] line range for `view`."},
			},
			"required": []string{"command", "path"},
		},
	}
}
