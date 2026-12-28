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
	// Workdir is the sandbox working directory for the editor subprocess
	// (relative path resolution and filesystem confinement context).
	Workdir string
	// Root, when non-empty, confines every editor path inside this sandbox
	// directory (checked with os.path.realpath so symlink escapes fail closed).
	Root string
}

// editorRequestChunkBytes is the maximum base64 payload carried by one
// environment variable. The runner validates env values at 8 KiB per variable
// (sandbox.MaxEnvValueBytes), so chunks stay well below that limit.
const editorRequestChunkBytes = 4096

// editorPayloadEnvPrefix names the env vars that carry the base64 JSON request
// in chunks (KERNEL_REQ_0, KERNEL_REQ_1, ..., KERNEL_REQ_PARTS). Passing the
// payload in the environment rather than in argv avoids Linux's per-argument
// MAX_ARG_STRLEN (128 KiB) limit and all shell quoting concerns.
const editorPayloadEnvPrefix = "KERNEL_REQ_"

// editorPayloadPartsEnv names the env var holding the chunk count.
const editorPayloadPartsEnv = "KERNEL_REQ_PARTS"

// editorPythonScript is a small Python script executed INSIDE the sandbox for
// each str_replace_editor command, so file reads/writes never touch the host.
// It is passed directly as python3's argv[1] (a fixed, small constant), while
// the request JSON is reassembled from the chunked environment variables.
//
// File mutations are atomic: content is written to a temp file in the same
// directory with the original file mode and then os.replace()d over the
// target, so a kill/timeout/disk-full can never truncate the original.
const editorPythonScript = `import sys, os, json, base64

max_out = int(os.environ.get("KERNEL_MAX_OUT", "16000"))
TRUNC = "<response clipped><NOTE>To save on context only part of this file has been shown to you. You should retry this tool after you have searched inside the file with grep -n in order to find the line numbers of what you are looking for.</NOTE>"

def clip(s):
    return s if len(s) <= max_out else s[:max_out] + TRUNC

root_dir = os.environ.get("KERNEL_EDITOR_ROOT", "")

def enforce_root(path):
    if not root_dir:
        return
    rp = os.path.realpath(path)
    rr = os.path.realpath(root_dir)
    if rp != rr and not rp.startswith(rr + os.sep):
        raise RuntimeError("path %s escapes confined root %s" % (path, rr))

def load_request():
    parts = int(os.environ.get("KERNEL_REQ_PARTS", "0"))
    if parts <= 0:
        raise RuntimeError("missing editor request payload")
    chunks = []
    for i in range(parts):
        v = os.environ.get("KERNEL_REQ_%d" % i)
        if v is None:
            raise RuntimeError("missing editor request chunk %d" % i)
        chunks.append(v)
    return json.loads(base64.b64decode("".join(chunks)).decode("utf-8"))

def require_reg(path):
    if os.path.isdir(path):
        raise RuntimeError("The path %s does not exist or is a directory." % path)
    if not os.path.exists(path):
        raise RuntimeError("The path %s does not exist. Please provide a valid path." % path)
    if not os.path.isfile(path):
        raise RuntimeError("cannot edit %s: not a regular file" % path)

def write_atomic(path, content, mode):
    d = os.path.dirname(path) or "."
    tmp = None
    try:
        import tempfile
        fd, tmp = tempfile.mkstemp(prefix=".str-replace-", dir=d)
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            f.write(content)
        os.chmod(tmp, mode)
        os.replace(tmp, path)
        tmp = None
    finally:
        if tmp is not None:
            try:
                os.unlink(tmp)
            except OSError:
                pass

try:
    req = load_request()
    cmd = req.get("command", "")
    path = req.get("path", "")
    if not path or not os.path.isabs(path):
        sys.stderr.write("The path %s is not an absolute path, it should start with '/'." % path)
        sys.exit(1)
    enforce_root(path)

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
        if os.path.lexists(path):
            raise RuntimeError("File already exists at: %s. Cannot overwrite files using command create." % path)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o644)
        try:
            with os.fdopen(fd, "w", encoding="utf-8") as f:
                f.write(ft)
        except Exception:
            try:
                os.unlink(path)
            except OSError:
                pass
            raise
        out = "New file created successfully at: %s" % path
    elif cmd == "str_replace":
        old = req.get("old_str")
        if not old:
            raise RuntimeError("Parameter old_str is required for command: str_replace")
        new = req.get("new_str") or ""
        require_reg(path)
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
        write_atomic(path, after, st.st_mode & 0o777)
        out = "The file %s has been edited successfully." % path
    elif cmd == "insert":
        il = req.get("insert_line")
        ns = req.get("new_str")
        if il is None:
            raise RuntimeError("Parameter insert_line is required for command: insert")
        if ns is None:
            raise RuntimeError("Parameter new_str is required for command: insert")
        require_reg(path)
        with open(path, "r", encoding="utf-8", errors="replace") as f:
            lines = f.read().split("\n")
        il = int(il)
        if il < 0 or il > len(lines):
            raise RuntimeError("Invalid insert_line parameter: %d (range [0, %d])" % (il, len(lines)))
        after = "\n".join(lines[:il] + ns.split("\n") + lines[il:])
        st = os.stat(path)
        write_atomic(path, after, st.st_mode & 0o777)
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
			env, err := editorRequestEnv(cfg.MaxOutputChars, cfg.Root, raw)
			if err != nil {
				return "", err
			}
			res, err := cfg.Client.Exec(ctx, ExecRequest{
				Argv:      []string{"python3", "-c", editorPythonScript},
				Env:       env,
				Workdir:   cfg.Workdir,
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
				if msg == "" {
					msg = fmt.Sprintf("editor command failed with exit code %d", res.ExitCode)
				}
				return "", fmt.Errorf("%s", msg)
			}
			return res.Stdout, nil
		},
	}
}

// editorRequestEnv builds the environment passed to the sandbox Python process:
// KERNEL_MAX_OUT plus the base64-encoded request JSON split across
// KERNEL_REQ_0..N-1 chunks, with KERNEL_REQ_PARTS holding the count.
func editorRequestEnv(maxOutputChars int, editorRoot string, raw json.RawMessage) (map[string]string, error) {
	b64 := base64.StdEncoding.EncodeToString(raw)
	parts := (len(b64) + editorRequestChunkBytes - 1) / editorRequestChunkBytes
	if parts == 0 {
		parts = 1
	}
	env := make(map[string]string, parts+2)
	if editorRoot != "" {
		env["KERNEL_EDITOR_ROOT"] = editorRoot
	}
	env["KERNEL_MAX_OUT"] = fmt.Sprintf("%d", maxOutputChars)
	env[editorPayloadPartsEnv] = fmt.Sprintf("%d", parts)
	for i := 0; i < parts; i++ {
		start := i * editorRequestChunkBytes
		end := start + editorRequestChunkBytes
		if end > len(b64) {
			end = len(b64)
		}
		env[fmt.Sprintf("%s%d", editorPayloadEnvPrefix, i)] = b64[start:end]
	}
	return env, nil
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
