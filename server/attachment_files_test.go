package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func chatAttachmentUpload(t *testing.T, s *Server, scope, id, name string) *httptest.ResponseRecorder {
	t.Helper()
	body, contentType := buildUploadMultipart(t, "file", name, "upload fixture")
	r := httptest.NewRequest(http.MethodPost, "/api/chat/upload?scope="+scope+"&id="+id, body)
	r.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()
	s.chatUpload(w, r)
	return w
}

func TestAttachmentFileChatDestinationsAndCollisions(t *testing.T) {
	m := &Manager{dir: t.TempDir(), tasks: map[string]*Task{"7": {ID: "7"}}, active: "7"}
	s := &Server{m: m, engine: NewEngine(m)}
	for _, tc := range []struct{ scope, id, rel string }{
		{"task", "active", "tasks/7/main/uploads"},
		{"session", "conv-4", "sessions/conv-4/uploads"},
		{"staging", "draft-1", "drafts/draft-1/uploads"},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			for _, want := range []string{"note.txt", "note-1.txt"} {
				w := chatAttachmentUpload(t, s, tc.scope, tc.id, "note.txt")
				var out struct {
					Attachments []chatAttachment `json:"attachments"`
				}
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Attachments) != 1 {
					t.Fatalf("upload: %d %s", w.Code, w.Body)
				}
				a := out.Attachments[0]
				if a.Name != want || a.Abs != filepath.Join(m.dir, tc.rel, want) || a.Path != "uploads/"+want {
					t.Fatalf("attachment: %+v", a)
				}
				if got, err := os.ReadFile(a.Abs); err != nil || string(got) != "upload fixture" {
					t.Fatalf("upload: %q %v", got, err)
				}
			}
		})
	}
}

func TestAttachmentFileAnchorsBeforeMkdir(t *testing.T) {
	m := &Manager{dir: t.TempDir(), tasks: map[string]*Task{"7": {ID: "7"}}}
	s := &Server{m: m, engine: NewEngine(m)}
	for _, tc := range []struct{ scope, id, dir string }{
		{"task", "7", "tasks"}, {"session", "conv-1", "sessions"}, {"staging", "draft-1", "drafts"},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			outside := t.TempDir()
			mustSymlink(t, outside, filepath.Join(m.dir, tc.dir))
			w := chatAttachmentUpload(t, s, tc.scope, tc.id, "note.txt")
			if w.Code == 200 {
				t.Fatal("upload accepted linked parent")
			}
			if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
				t.Fatalf("created directories before checking the root: %v %v", entries, err)
			}
		})
	}
}

func TestAttachmentFileParallelChatNames(t *testing.T) {
	dir, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	type result struct {
		name, body string
		err        error
	}
	const count = 8
	start := make(chan struct{})
	done := make(chan result, count)
	for i := range count {
		go func() {
			<-start
			body := strings.Repeat("x", i+1)
			name, err := writeUniqueChatUpload(dir, "same.txt", strings.NewReader(body), int64(len(body)))
			done <- result{name, body, err}
		}()
	}
	close(start)
	seen := map[string]bool{}
	for range count {
		r := <-done
		if r.err != nil || seen[r.name] {
			t.Errorf("collision: %+v", r)
			continue
		}
		seen[r.name] = true
		if data, err := dir.ReadFile(r.name); err != nil || string(data) != r.body {
			t.Errorf("wrong upload for %s: %q %v", r.name, data, err)
		}
	}
}

func TestAttachmentFileSingleLinkRequired(t *testing.T) {
	root, task := askOperatorRunDirs(t)
	s := newTestWorkspaceServer(root)
	original := filepath.Join(task, "i3", "shot.png")
	if err := os.Link(original, filepath.Join(task, "main", "duplicate.png")); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	if _, err := stageAskOperatorImage(root, 7, 3, "shot.png"); err == nil {
		t.Fatal("staged multi-link image")
	}
	for _, handler := range []http.HandlerFunc{s.wsRead, s.wsDownload} {
		w := wsDo(t, http.MethodGet, "/?path=tasks/7/i3/shot.png", handler)
		if w.Code == 200 || strings.Contains(w.Body.String(), "png of i3") {
			t.Fatalf("previewed a multi-link file: %d %s", w.Code, w.Body)
		}
	}
	if w := doUploadReq(t, s, "tasks/7/i3", "shot.png", "replacement"); w.Code == 200 {
		t.Fatal("overwrote multi-link file")
	}
	if data, err := os.ReadFile(original); err != nil || string(data) != "png of i3" {
		t.Fatalf("original: %q %v", data, err)
	}
}

func TestAttachmentFileUnconfirmedUploadNeverOverwrites(t *testing.T) {
	root := t.TempDir()
	s := newTestWorkspaceServer(root)
	if w := doUploadReq(t, s, "", "report.txt", "first"); w.Code != http.StatusOK {
		t.Fatalf("initial upload: %d %s", w.Code, w.Body)
	}
	if w := doUploadReq(t, s, "", "report.txt", "second"); w.Code != http.StatusConflict {
		t.Fatalf("duplicate upload: %d %s", w.Code, w.Body)
	}
	if data, err := os.ReadFile(filepath.Join(root, "report.txt")); err != nil || string(data) != "first" {
		t.Fatalf("original: %q %v", data, err)
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := writeNewAttachment(dir, "short", strings.NewReader("a"), 2, 0o640); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("short write: %v", err)
	}
	if _, err := dir.Stat("short"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial output remains: %v", err)
	}
}

func TestAttachmentFileOperatorReferenceVerifiesServedBytes(t *testing.T) {
	root, task := askOperatorRunDirs(t)
	s := newTestWorkspaceServer(root)
	attachments, err := stageAskOperatorImage(root, 7, 3, "shot.png")
	if err != nil {
		t.Fatal(err)
	}
	activity := askOperatorActivity("question", attachments, nil)
	var transcript struct {
		Attachments []chatAttachment `json:"attachments"`
	}
	if err := json.Unmarshal([]byte(activity.Detail), &transcript); err != nil || len(transcript.Attachments) != 1 {
		t.Fatalf("missing persisted reference: %v", err)
	}
	ref := transcript.Attachments[0].Path
	endpoint := "/?path=" + url.QueryEscape("tasks/7/"+ref)
	p := s.openWorkspacePreview(httptest.NewRecorder(), httptest.NewRequest("GET", endpoint, nil))
	if p == nil {
		t.Fatal("could not open valid staged image")
	}
	defer p.file.Close()
	copyPath := filepath.Join(task, ref)
	if err := os.WriteFile(copyPath, []byte("changed!"), 0o640); err != nil {
		t.Fatal(err)
	}
	if data, err := io.ReadAll(p.content); err != nil || string(data) != "png of i3" {
		t.Fatalf("sent a different image after verification: %q %v", data, err)
	}
	for _, handler := range []http.HandlerFunc{s.wsRead, s.wsDownload} {
		w := wsDo(t, http.MethodGet, endpoint, handler)
		if w.Code != http.StatusConflict || strings.Contains(w.Body.String(), "changed!") {
			t.Fatalf("previewed a modified upload: %d %s", w.Code, w.Body)
		}
	}
	if err := os.Remove(copyPath); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, filepath.Join("..", "main", "shot.png"), copyPath)
	if w := wsDo(t, http.MethodGet, endpoint, s.wsDownload); w.Code == 200 || strings.Contains(w.Body.String(), "png of main") {
		t.Fatalf("accepted an alias in place of a staged reference: %d %s", w.Code, w.Body)
	}
}

func TestAttachmentFileRejectsTaskAliasAndPreservesLegacyReference(t *testing.T) {
	root, task := askOperatorRunDirs(t)
	mustSymlink(t, "7", filepath.Join(root, "tasks", "8"))
	if _, err := stageAskOperatorImage(root, 8, 3, "shot.png"); err == nil {
		t.Fatal("staged from a different task")
	}
	name := "ask-operator-12345678-fad01234.png"
	mustWriteFile(t, filepath.Join(task, "uploads", name), "legacy fixture")
	s := newTestWorkspaceServer(root)
	w := wsDo(t, http.MethodGet, "/?path=tasks/7/uploads/"+name, s.wsDownload)
	if w.Code != http.StatusOK || w.Body.String() != "legacy fixture" {
		t.Fatalf("legacy reference: %d %s", w.Code, w.Body)
	}
}
