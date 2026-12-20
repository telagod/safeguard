package notify

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func requireUnconfirmedDelivery(t *testing.T, sent int, err error) {
	t.Helper()
	if sent != 0 || err == nil || IsPermanent(err) || SafeToRetry(err) {
		t.Fatalf("expected an unconfirmed receipt, sent=%d permanent=%v retry=%v", sent, IsPermanent(err), SafeToRetry(err))
	}
	assertNoSecret(t, err.Error(), leakProbeToken)
}

func TestDeliveryRedirectOnlyPreservesCanonicalPOST(t *testing.T) {
	const path, query = "/in%62ox", "a=1&b=x%2By&a=2"
	const payload = `{"text":"synthetic"}`
	for _, form := range []string{"origin-relative", "absolute"} {
		t.Run(form, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := requests.Add(1)
				raw, err := io.ReadAll(r.Body)
				if err != nil || string(raw) != payload || r.Method != "POST" || r.URL.RawQuery != query ||
					r.Header.Get("Referer") != "" || r.Header.Get("X-Synthetic") != "test" {
					t.Error("redirect changed the original request or leaked the URL in a header")
				}
				if n == 1 {
					location := path + "/?" + query
					if form == "absolute" {
						location = "http://" + r.Host + location
					}
					w.Header().Set("Location", location)
					w.WriteHeader(http.StatusTemporaryRedirect)
					return
				}
				if n != 2 || r.URL.EscapedPath() != path+"/" {
					t.Error("unexpected path or multiple redirects")
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()
			sent, err := (webhookChannel{}).Send(t.Context(), map[string]any{
				"url": srv.URL + path + "?" + query, "headers": map[string]any{"X-Synthetic": "test"},
				"body_template": payload,
			}, batchMsg(2))
			if err != nil || sent != 2 || requests.Load() != 2 {
				t.Fatalf("expected one confirmed batch and a single normalization, sent=%d requests=%d err=%v", sent, requests.Load(), err)
			}
		})
	}
}

func TestDeliveryMalformedStatusDoesNotEchoPeerText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "HTTP/1.1 "+leakProbeToken+"\r\n\r\n")
	}))
	defer srv.Close()
	sent, err := (webhookChannel{}).Send(t.Context(), map[string]any{"url": srv.URL + "/send"}, singleMsg())
	requireUnconfirmedDelivery(t, sent, err)
}

func TestDeliveryPlatformRejectionsKeepOnlyCodes(t *testing.T) {
	for _, tc := range []struct {
		channel    Channel
		body, code string
		retry      bool
	}{
		{dingTalkChannel{}, `{"errcode":310000,"errmsg":"` + leakProbeToken + `"}`, "310000", false},
		{feishuChannel{}, `{"code":201,"msg":"` + leakProbeToken + `"}`, "201", false},
		{feishuChannel{}, `{"StatusCode":202,"StatusMessage":"` + leakProbeToken + `"}`, "202", false},
		{weComChannel{}, `{"errcode":45009,"errmsg":"` + leakProbeToken + `"}`, "45009", true},
		{telegramChannel{}, `{"ok":false,"error_code":429,"description":"` + leakProbeToken + `"}`, "429", true},
	} {
		t.Run(tc.channel.Kind()+"-"+tc.code, func(t *testing.T) {
			srv := replyServer(t, 200, tc.body)
			cfg := map[string]any{"webhook": srv.URL + "/send", "base_url": srv.URL, "bot_token": "synthetic", "chat_id": "1"}
			n, err := tc.channel.Send(t.Context(), cfg, singleMsg())
			if n != 0 || err == nil || SafeToRetry(err) != tc.retry || IsPermanent(err) == tc.retry ||
				!strings.Contains(err.Error(), tc.code) {
				t.Fatal("platform rejection code or retry classification changed")
			}
			assertNoSecret(t, err.Error(), leakProbeToken)
		})
	}
}

func TestDeliveryRedirectRefusalNeverPostsAgain(t *testing.T) {
	const query = "?key=" + leakProbeToken + "&v=a%2Bb"
	const original = "/send" + query
	const canonical = "/send/" + query
	for _, tc := range []struct {
		name, method, target string
		status               int
	}{
		{"301", "POST", canonical, 301},
		{"302", "POST", canonical, 302},
		{"303", "POST", canonical, 303},
		{"308", "POST", canonical, 308},
		{"GET", "GET", canonical, 307},
		{"PUT", "PUT", canonical, 307},
		{"PATCH", "PATCH", canonical, 307},
		{"unchanged", "POST", original, 307},
		{"route", "POST", "/another/" + query, 307},
		{"dot segment", "POST", "/another/../send/" + query, 307},
		{"extra slash", "POST", "/send//" + query, 307},
		{"encoded route", "POST", "/%73end/" + query, 307},
		{"scheme", "POST", "https://HOST" + canonical, 307},
		{"credentials", "POST", "http://user:" + leakProbeToken + "@HOST" + canonical, 307},
		{"query removed", "POST", "/send/", 307},
		{"query changed", "POST", canonical + "&x=1", 307},
		{"query encoding", "POST", "/send/?key=" + leakProbeToken + "&v=a%2bb", 307},
		{"fragment", "POST", canonical + "#section", 307},
		{"empty fragment", "POST", canonical + "#", 307},
		{"malformed", "POST", "/%XX/" + query, 307},
		{"no location", "POST", "", 307},
		{"duplicate location", "POST", canonical, 307},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requests.Add(1) != 1 {
					w.WriteHeader(http.StatusOK)
					return
				}
				if tc.target != "" {
					w.Header().Set("Location", strings.Replace(tc.target, "HOST", r.Host, 1))
				}
				if tc.name == "duplicate location" {
					w.Header().Add("Location", canonical)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, leakProbeToken)
			}))
			defer srv.Close()
			n, err := (webhookChannel{}).Send(t.Context(), map[string]any{"url": srv.URL + original, "method": tc.method}, batchMsg(2))
			requireUnconfirmedDelivery(t, n, err)
			if requests.Load() != 1 {
				t.Fatalf("refused redirect generated %d requests", requests.Load())
			}
		})
	}
}

func TestDeliveryAfterCanonicalRedirectRequiresAcknowledgement(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		reply  string
	}{
		{"another redirect", 307, ""},
		{"rate limit", 429, ""},
		{"rejection", 403, ""},
		{"timeout", 408, ""},
		{"gateway", 502, ""},
		{"platform rate limit", 200, `{"errcode":45009,"errmsg":"` + leakProbeToken + `"}`},
		{"platform refusal", 200, `{"errcode":93000,"errmsg":"` + leakProbeToken + `"}`},
		{"invalid reply", 200, leakProbeToken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requests.Add(1) == 1 {
					w.Header().Set("Location", "/notify/")
					w.WriteHeader(http.StatusTemporaryRedirect)
					return
				}
				w.Header().Set("Location", "/notify//")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.reply)
			}))
			defer srv.Close()
			n, err := (weComChannel{}).Send(t.Context(), map[string]any{"webhook": srv.URL + "/notify"}, singleMsg())
			requireUnconfirmedDelivery(t, n, err)
			if requests.Load() != 2 {
				t.Fatalf("expected only the initial request and the allowed 307, got %d", requests.Load())
			}
		})
	}
}
