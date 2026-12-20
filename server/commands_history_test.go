package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestModelHistoryRejectsInvalidPagesBeforeReading(t *testing.T) {
	for _, q := range []string{"size=0", "size=-1", "size=201", "page=-1", "page=", "page=1&page=2", "task=2&task=3", "task=%zz", "page=%2B1", "size=12.5", "page=9223372036854775807&size=200", "size=123456789012345678901234567890"} {
		w := httptest.NewRecorder()
		(&Server{}).pgListLLMRecords(w, httptest.NewRequest(http.MethodGet, "/model-history?"+q, nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s returned %d", q, w.Code)
		}
	}
}

func TestTriggerHistoryRejectsAmbiguousCursors(t *testing.T) {
	for _, v := range []string{"", "0", "-1", "1&before_delivery_id=2", "%zz", "1.5", "%2B1", "9223372036854775808"} {
		w := httptest.NewRecorder()
		(&Server{}).pgListTriggers(w, httptest.NewRequest(http.MethodGet, "/api/agents/test/triggers?before_delivery_id="+v, nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("invalid cursor %q: %d", v, w.Code)
		}
	}
}
