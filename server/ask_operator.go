package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/intercept"
	"github.com/telagod/safeguard/internal/localfiles"
)

const askOperatorMaxImage = 10 << 20

var askOperatorImageExt = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".gif": true}

var stagedImageDigest = regexp.MustCompile(`^ask-operator-[0-9]+-[0-9a-f]{8}-sha256-([0-9a-f]{64})\.(png|jpg|jpeg|webp|gif)$`)

// Use the reference stored with the activity. Buffer the same bytes which
// will be served so a later write to a shared legacy directory cannot change
// the result between verification and a range request. Old references have
// no digest and retain the ordinary single-link workspace file checks.
func verifiedOperatorPreview(file *os.File, rel string) (io.ReadSeeker, error) {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) != 4 || parts[0] != "tasks" || parts[2] != "uploads" {
		return file, nil
	}
	match := stagedImageDigest.FindStringSubmatch(parts[3])
	if match == nil {
		return file, nil
	}
	data, err := io.ReadAll(io.LimitReader(file, askOperatorMaxImage+1))
	if err != nil || len(data) > askOperatorMaxImage || fmt.Sprintf("%x", sha256.Sum256(data)) != match[1] {
		return nil, errPathEscape
	}
	return bytes.NewReader(data), nil
}

// toolAskOperator lets a worker formally request operator input (captcha, OTP,
// 2FA, a decision): the question and an optional screenshot land in the intent's
// transcript as a user-role turn with an attachment card, and the intent pauses.
// The operator replies through the existing message-to-worker flow; the reply
// resumes the run with the answer as the next input (#41).
func (s *Server) toolAskOperator() actool.CoreTool {
	return wrTool("ask_operator",
		"Ask the human operator for input you cannot obtain yourself (a captcha solution, an email/SMS OTP code, a 2FA answer, a decision, or an action only they can perform). The question appears in this intent's chat for the operator, optionally with a screenshot, and this intent then pauses; the operator's reply resumes this run with the answer as your next input. Ask precisely, and only when you are genuinely blocked. Do NOT use this tool for a sandbox egress policy denial or proxy failure (X-Safeguard-Egress-Error: policy_denied, upstream_timeout, upstream_unavailable, upstream_cooldown or target_rate_limited, a DNS lookup failure, or a private-address denial): record a blocked fact with the error and a revisit_condition, submit the intent handoff with outcome blocked_egress, and finish instead — ask_operator pauses the intent and stalls the task. For other environmental blocks only the operator can resolve (a missing binary or key, a permission this runtime lacks, a captcha/OTP/2FA), do not retry or work around it: include in the question the exact single command the operator should run in their own terminal, as one copy-pastable line, plus what to paste back, then wait.",
		map[string]any{
			"type": "object",
			"properties": map[string]any{
				"question": map[string]any{
					"type":        "string",
					"description": "What you need from the operator, precisely (e.g. 'enter the 6-digit code sent to x@y', 'solve the captcha in the attached screenshot'). For other environmental blocks only the operator can resolve: the exact single command they should run in their own terminal (one line, copy-pastable) and what to paste back. Never use this for a sandbox egress policy denial or proxy failure — record a blocked fact and submit the handoff with outcome blocked_egress instead.",
				},
				"image_path": map[string]any{
					"type":        "string",
					"description": "Optional path to a screenshot (png/jpg/jpeg/webp/gif, max 10MB) in your run directory, e.g. the browser_take_screenshot output. A relative path resolves from the run directory; an absolute path must be inside it. It is copied into the task uploads and shown to the operator.",
				},
			},
			"required": []any{"question"},
		},
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			var req struct {
				Question  string `json:"question"`
				ImagePath string `json:"image_path"`
			}
			_ = json.Unmarshal(in, &req)
			q := strings.TrimSpace(req.Question)
			if q == "" {
				return actool.Errorf("Error: question is required"), nil
			}
			ri := agent.RunInfoFrom(ctx)
			if ri.TaskID == 0 || ri.IntentID == 0 {
				return actool.Errorf("Error: ask_operator can only be used inside a worker intent run"), nil
			}
			taskID := fmt.Sprintf("%d", ri.TaskID)
			t := s.m.ResolveTask(taskID)
			if t == nil {
				return actool.Errorf("Error: task not found"), nil
			}
			att, err := stageAskOperatorImage(s.m.dir, ri.TaskID, ri.IntentID, req.ImagePath)
			if err != nil {
				return actool.Errorf("Error: " + err.Error()), nil
			}
			text := "OPERATOR INPUT REQUESTED: " + q + " (this intent is pausing; reply here to resume it with your answer)"
			if s.browser != nil {
				// The question releases the CAPTCHA block of this run's browser tools, and
				// a run that was driving the shared browser points the operator at it.
				holder, _ := browserRunHolder(ri, "worker")
				if s.browser.UsedRecentlyBy(holder) {
					text += " — the page is open in the shared browser: Function → Browser, Take over, then Hand back when done"
				}
				s.browser.NoteAsk(holder)
			}
			act := askOperatorActivity(text, att, targetDerivedHosts(q, goalTargets(t.Goal)))
			node := ri.IntentID
			act.NodeID = &node
			s.engine.emitActivity(t, act)
			// The control call runs on a detached context: pausing may cancel the
			// run's context, and the pause bookkeeping itself must complete.
			if _, err := s.applyIntentControl(context.Background(), t, ri.IntentID, "pause_handoff", firstLine(q, 120), ""); err != nil {
				return actool.Errorf("Error: question delivered but pausing the intent failed: " + err.Error()), nil
			}
			return actool.Text("Question delivered to the operator. This intent is pausing now: finish your current step, record everything you already know as facts, and stop. The operator's reply will resume this run and arrive as your next input."), nil
		})
}

// commandTargets reads the network endpoints of a free text with the gate's
// command-string rules (intercept.ExtractTargets on a Bash command): URLs with a
// scheme, IP literals, IP:port, host:port and CIDR. A bare host name is not read.
func commandTargets(s string) []intercept.Target {
	in, _ := json.Marshal(map[string]string{"command": s})
	return intercept.ExtractTargets("Bash", in)
}

// goalTargets returns the goal endpoints a question is compared against: the
// commandTargets of the goal plus the bare host names the goal gate accepts
// (goalDomainRE), which commandTargets does not read. A goalDomainRE match
// covers two labels only (app.example.com matches as app.example), so each match
// is widened to its whole dotted name; port and path are left out and the name
// is lowercased.
func goalTargets(goal string) []intercept.Target {
	out := commandTargets(goal)
	end := 0
	for _, m := range goalDomainRE.FindAllStringIndex(goal, -1) {
		if m[0] < end {
			continue // inside a name already taken
		}
		start := m[0]
		for start > 0 && isHostByte(goal[start-1]) {
			start--
		}
		end = m[0]
		for end < len(goal) && isHostByte(goal[end]) {
			end++
		}
		if h := strings.ToLower(strings.Trim(goal[start:end], ".-")); h != "" {
			out = append(out, intercept.Target{Kind: intercept.TargetDomain, Host: h})
		}
	}
	return out
}

func isHostByte(c byte) bool {
	return c == '.' || c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// targetDerivedHosts returns the hosts an ask_operator question names that are
// not among the goal targets, without duplicates, in order of appearance (audit
// F12). Such a host came from somewhere other than the operator's goal, most
// likely from destination content the worker read. Hosts are compared without the
// port. An empty goal list makes every named host count.
func targetDerivedHosts(question string, goal []intercept.Target) []string {
	inGoal := map[string]bool{}
	for _, g := range goal {
		inGoal[g.Host] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, t := range commandTargets(question) {
		if !inGoal[t.Host] && !seen[t.Host] {
			seen[t.Host] = true
			out = append(out, t.Host)
		}
	}
	return out
}

// askOperatorActivity builds the transcript turn of a request. derived lists the
// hosts of targetDerivedHosts: when there are any, they are stored as a field of
// the Detail payload for the operator UI, which tags the request with them. The
// text is unchanged, and the request is delivered and paused the same way.
func askOperatorActivity(text string, att []chatAttachment, derived []string) db.Activity {
	a := userActivityWithAttachments("worker", text, att)
	if len(derived) > 0 {
		if att == nil {
			att = []chatAttachment{} // the UI reads the JSON form only with an attachments array
		}
		blob, _ := json.Marshal(map[string]any{"text": text, "attachments": att, "target_derived_hosts": derived})
		a.Detail = string(blob)
	}
	return a
}

// askOperatorImageRel maps image_path onto a path relative to the task root.
// Relative paths resolve from runName, the run directory of the agent that asks
// (i<intentID>, or main). An absolute path must be inside that run directory.
// ".." segments, paths outside the run directory and non-images are refused.
func askOperatorImageRel(taskDir, runName, src string) (string, error) {
	src = strings.TrimSpace(src)
	ext := strings.ToLower(filepath.Ext(src))
	if !askOperatorImageExt[ext] {
		return "", fmt.Errorf("image_path must be a png/jpg/jpeg/webp/gif file, got %q", filepath.Base(src))
	}
	if slices.Contains(strings.Split(filepath.ToSlash(src), "/"), "..") {
		return "", fmt.Errorf("image_path must stay inside the run directory")
	}
	var rel string
	if filepath.IsAbs(src) {
		r, err := filepath.Rel(taskDir, filepath.Clean(src))
		if err != nil {
			return "", fmt.Errorf("image_path must stay inside the run directory")
		}
		rel = r
	} else {
		rel = filepath.Join(runName, src)
	}
	if !filepath.IsLocal(rel) || (rel != runName && !strings.HasPrefix(rel, runName+string(filepath.Separator))) {
		return "", fmt.Errorf("image_path must stay inside the run directory")
	}
	return rel, nil
}

// The first component is the run directory selected by askOperatorImageRel.
// Each component must be real. Even links to another run are refused.
func openAskOperatorImage(root *os.Root, rel string, lst os.FileInfo) (*os.File, error) {
	f, err := localfiles.OpenRegular(root, rel, lst)
	if err != nil {
		return nil, fmt.Errorf("image not readable")
	}
	return f, nil
}

// askOperatorUploadsRoot returns tasks/<id>/uploads as a root anchored at the
// task directory. A symlink or anything else that is not a directory is refused:
// the copy would be written through it.
func askOperatorUploadsRoot(taskRoot *os.Root) (*os.Root, error) {
	uploads, err := localfiles.OpenDir(taskRoot, "uploads", 0o755)
	if err != nil {
		return nil, fmt.Errorf("the task uploads directory is not a directory")
	}
	return uploads, nil
}

// askOperatorStageTries bounds the names tried for one staged copy.
const askOperatorStageTries = 5

// askOperatorStageName returns the file name of a staged copy. It cannot be
// predicted, so it cannot be prepared in uploads/ ahead of the copy. A variable for
// the tests.
var askOperatorStageName = func(suffix string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("ask-operator-%d-%x%s", time.Now().UnixNano(), b, suffix)
}

// stageAskOperatorImage copies the referenced image into the task's uploads dir
// (tasks/<id>/uploads, where the transcript attachment card resolves) and returns
// the attachment descriptor. The image is read from the run directory of the agent
// that asks: tasks/<id>/i<intentID> for a worker, tasks/<id>/main without an intent.
// Only the panel needs to read the copy. Operator screenshots can contain
// sensitive context, including when uploads inherits the executor group.
// Create a 0600 file and never open or replace an existing name.
// Empty src returns no attachment.
func stageAskOperatorImage(dataDir string, taskID, intentID int64, src string) ([]chatAttachment, error) {
	src = strings.TrimSpace(src)
	if src == "" {
		return nil, nil
	}
	taskRel := filepath.Join("tasks", strconv.FormatInt(taskID, 10))
	runName := "main"
	if intentID > 0 {
		runName = "i" + strconv.FormatInt(intentID, 10)
	}
	// Every lookup is anchored at the task directory: a run directory or an
	// intermediate directory swapped for a symlink cannot leave the task.
	dataRoot, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, fmt.Errorf("image not readable")
	}
	defer dataRoot.Close()
	taskRoot, err := localfiles.OpenDataDir(dataRoot, taskRel, 0)
	if err != nil {
		return nil, fmt.Errorf("image not readable")
	}
	defer taskRoot.Close()
	rel, err := askOperatorImageRel(filepath.Join(dataDir, taskRel), runName, src)
	if err != nil {
		return nil, err
	}
	in, err := openAskOperatorImage(taskRoot, rel, nil)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return nil, fmt.Errorf("image not readable")
	}
	if st.Size() > askOperatorMaxImage {
		return nil, fmt.Errorf("image too large (%s, max 10MB)", humanBytes(st.Size()))
	}
	content, err := io.ReadAll(io.LimitReader(in, askOperatorMaxImage+1))
	if err != nil {
		return nil, fmt.Errorf("image not readable")
	}
	size := int64(len(content))
	if size > askOperatorMaxImage {
		return nil, fmt.Errorf("image too large (%s, max 10MB)", humanBytes(size))
	}
	if after, err := in.Stat(); err != nil || !localfiles.SingleLink(in, after) || size != st.Size() || size != after.Size() || !st.ModTime().Equal(after.ModTime()) {
		return nil, fmt.Errorf("image changed while it was read")
	}
	uploads, err := askOperatorUploadsRoot(taskRoot)
	if err != nil {
		return nil, err
	}
	defer uploads.Close()
	// The activity stores this exact reference. A legacy uploads directory
	// can remain writable by the executor after restore, so previews verify
	// the digest in that reference before serving the buffered bytes.
	suffix := fmt.Sprintf("-sha256-%x%s", sha256.Sum256(content), strings.ToLower(filepath.Ext(rel)))
	for try := 1; ; try++ {
		name := askOperatorStageName(suffix)
		err = writeNewAttachment(uploads, name, bytes.NewReader(content), size, 0o600)
		if err == nil {
			if !sameOpenDirectory(dataRoot, filepath.Join(taskRel, "uploads"), uploads) {
				return nil, fmt.Errorf("task uploads directory changed")
			}
			return []chatAttachment{{Name: name, Path: "uploads/" + name, Size: size}}, nil
		}
		if !errors.Is(err, fs.ErrExist) || try == askOperatorStageTries {
			return nil, fmt.Errorf("could not stage image: %s", safeFSErr(err))
		}
	}
}
