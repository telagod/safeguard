package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telagod/safeguard/notify"
)

// Return the original quoted JSON value, including its precision and offset.
func (f *notifyFixture) channelTag(t *testing.T, id int64) string {
	t.Helper()
	w := f.request("GET", "/api/notify/channels", "")
	var list struct {
		Channels []struct {
			ID        int64           `json:"id"`
			UpdatedAt json.RawMessage `json:"updated_at"`
		} `json:"channels"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil {
		t.Fatal("could not list channel versions", w.Code)
	}
	for _, ch := range list.Channels {
		if ch.ID == id && len(ch.UpdatedAt) > 2 && ch.UpdatedAt[0] == '"' {
			return string(ch.UpdatedAt)
		}
	}
	t.Fatal("missing channel version")
	return ""
}

func (f *notifyFixture) signedChannelRequest(t *testing.T, method, path string, body io.Reader, tags ...string) *http.Request {
	t.Helper()
	token, err := signJWT(f.s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	t.Cleanup(cancel)
	req := httptest.NewRequestWithContext(ctx, method, path, body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	for _, tag := range tags {
		req.Header.Add("If-Match", tag)
	}
	return req
}

func (f *notifyFixture) channelRequest(t *testing.T, method, path, body string, tags ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := f.signedChannelRequest(t, method, path, strings.NewReader(body), tags...)
	w := httptest.NewRecorder()
	f.s.Handler().ServeHTTP(w, req)
	return w
}

type notifyPatchBody struct {
	io.Reader
	beforeRead func()
}

func (p *notifyPatchBody) Read(buf []byte) (int, error) {
	if p.beforeRead != nil {
		p.beforeRead()
		p.beforeRead = nil
	}
	return p.Reader.Read(buf)
}

func TestNotifyChannelConcurrentPatchCannotOverwriteRecipient(t *testing.T) {
	f := newNotifyFixture(t)
	first, second := newFakeWebhook(t), newFakeWebhook(t)
	id := f.createChannel(t, map[string]any{"name": "fixture", "kind": notify.KindDingTalk, "config": map[string]any{"webhook": first.URL}})
	path := fmt.Sprintf("/api/notify/channels/%d", id)
	tag := f.channelTag(t, id)
	// Commit another edit after the first handler has read its snapshot
	// and checked If-Match, while the request body is still arriving.
	body := &notifyPatchBody{
		Reader: strings.NewReader(`{"name":"stale edit"}`),
		beforeRead: func() {
			change := fmt.Sprintf(`{"config":{"webhook":%q,"secret":""}}`, second.URL)
			if w := f.channelRequest(t, "PATCH", path, change, tag); w.Code != http.StatusOK {
				t.Fatal("concurrent recipient change failed", w.Code)
			}
		},
	}
	req := f.signedChannelRequest(t, "PATCH", path, body, tag)
	w := httptest.NewRecorder()
	f.s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusPreconditionFailed || body.beforeRead != nil ||
		f.channel(t, id).Name != "fixture" || f.channelConfig(t, id)["webhook"] != second.URL {
		t.Fatal("concurrent edit overwrote the recipient", w.Code)
	}
}

func TestNotifyChannelRequiresReviewedTimestamp(t *testing.T) {
	f := newNotifyFixture(t)
	old, current := newFakeWebhook(t), newFakeWebhook(t)
	id := f.createChannel(t, map[string]any{"name": "fixture", "kind": notify.KindDingTalk, "config": map[string]any{"webhook": old.URL}})
	path := fmt.Sprintf("/api/notify/channels/%d", id)
	prior := f.channelTag(t, id)
	body := fmt.Sprintf(`{"config":{"webhook":%q,"secret":""}}`, current.URL)
	if w := f.channelRequest(t, "PATCH", path, body, prior); w.Code != http.StatusOK {
		t.Fatal("reviewed edit failed", w.Code)
	}
	tag := f.channelTag(t, id)
	if prior == tag {
		t.Fatal("destination changed without advancing the version")
	}
	for _, op := range []struct{ method, path, body string }{
		{"PATCH", path, `{"enabled":false}`}, {"DELETE", path, ""}, {"POST", path + "/test", ""},
	} {
		for i, tags := range [][]string{
			nil, {prior}, {"*"}, {""}, {strings.Trim(tag, `"`)}, {"W/" + tag}, {tag + "," + tag}, {tag, tag},
			{strings.Replace(tag, "T", `\u0054`, 1)},
		} {
			want := http.StatusPreconditionFailed
			if i == 0 {
				want = http.StatusPreconditionRequired
			}
			if w := f.channelRequest(t, op.method, op.path, op.body, tags...); w.Code != want {
				t.Fatalf("%s validator %d returned %d, want %d", op.method, i, w.Code, want)
			}
		}
	}
	if f.channelTag(t, id) != tag || !f.channel(t, id).IsEnabled() || old.count() != 0 || current.count() != 0 {
		t.Fatal("invalid version changed the channel or reached a receiver")
	}
	if w := f.channelRequest(t, "POST", path+"/test", "", tag); w.Code != http.StatusOK || current.count() != 1 || old.count() != 0 {
		t.Fatal("reviewed test did not reach exactly the selected destination", w.Code)
	}
	if w := f.channelRequest(t, "DELETE", path, "", tag); w.Code != http.StatusOK {
		t.Fatal("reviewed deletion failed", w.Code)
	}
}

func TestNotifyChannelTestPinsDestinationUntilReceipt(t *testing.T) {
	f := newNotifyFixture(t)
	next := newFakeWebhook(t)
	var count atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if count.Add(1) == 1 {
			close(started)
		}
		select {
		case <-r.Context().Done():
			return
		case <-release:
			_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
		}
	}))
	defer hook.Close()
	unblock := func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}
	defer unblock()
	id := f.createChannel(t, map[string]any{"name": "fixture", "kind": notify.KindDingTalk, "config": map[string]any{"webhook": hook.URL}})
	path := fmt.Sprintf("/api/notify/channels/%d", id)
	tag := f.channelTag(t, id)
	result := make(chan int, 1)
	req := f.signedChannelRequest(t, "POST", path+"/test", nil, tag)
	handler := f.s.Handler()
	go func() {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		result <- w.Code
	}()
	select {
	case <-started:
	case code := <-result:
		t.Fatal("test did not reach the synthetic receiver", code)
	case <-time.After(5 * time.Second):
		t.Fatal("test receiver was never contacted")
	}
	var editable bool
	if err := f.pg.QueryRowContext(t.Context(), `SELECT EXISTS (
		SELECT 1 FROM notification_channels WHERE id=$1 FOR UPDATE SKIP LOCKED)`, id).Scan(&editable); err != nil || editable {
		t.Fatal("another connection could change the destination before acknowledgement", err)
	}
	if w := f.channelRequest(t, "DELETE", path, "", tag); w.Code != http.StatusConflict {
		t.Fatalf("deletion with a test in flight returned %d", w.Code)
	}
	unblock()
	if code := <-result; code != http.StatusOK {
		t.Fatal("reviewed test failed", code)
	}
	body := fmt.Sprintf(`{"config":{"webhook":%q,"secret":""}}`, next.URL)
	if w := f.channelRequest(t, "PATCH", path, body, tag); w.Code != http.StatusOK {
		t.Fatal("channel remained locked after acknowledgement", w.Code)
	}
	if w := f.channelRequest(t, "POST", path+"/test", "", tag); w.Code != http.StatusPreconditionFailed ||
		count.Load() != 1 || next.count() != 0 {
		t.Fatal("test followed a changed destination", w.Code)
	}
	var n int
	if err := f.pg.QueryRow("SELECT count(*) FROM notification_deliveries WHERE channel_id=$1", id).Scan(&n); err != nil || n != 0 {
		t.Fatal("test created queued work", err)
	}
}
