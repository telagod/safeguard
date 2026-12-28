package server

import (
	"encoding/json"
	"net/http"

	"github.com/telagod/safeguard/next/notify"
)

// notifyKindMeta is the API view of one channel kind.
type notifyKindMeta = notify.KindMeta

// notifyView is the API view of a channel.
type notifyView = notify.View

func notifyKindMetaList() []notify.KindMeta { return notify.Meta() }

func decodeNotifyInput(r *http.Request) (notify.Input, error) {
	var in notify.Input
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := dec.Decode(&in); err != nil {
		return in, err
	}
	if in.Mode == "" {
		in.Mode = "realtime"
	}
	return in, nil
}
