package db

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestTriggerPolicyOnlyOneWritePerReviewedRow(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()
	key := fmt.Sprintf("policy_%d", time.Now().UnixNano())
	if _, err := d.CreateAgent(key, "synthetic", ""); err != nil {
		t.Fatal(err)
	}
	defer d.DeleteAgent(key)
	original, err := d.GetTriggerPolicy(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.GetAgentByKey(key); err != nil {
		t.Fatal(err)
	}
	failed, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := d.SaveReviewedTriggerPolicy(failed, key, original.Revision, "serial", "none", 2, false); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled write must not be reported as saved", err)
	}
	if _, _, hit, _ := d.getCachedAgent(key, time.Now()); hit {
		t.Fatal("uncertain result retained the pre-write policy")
	}
	if _, err := d.GetAgentByKey(key); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for _, limit := range []int{2, 3} {
		go func() {
			_, err := d.SaveReviewedTriggerPolicy(ctx, key, original.Revision, "parallel", "none", limit, false)
			results <- err
		}()
	}
	a, b := <-results, <-results
	if a == nil {
		a, b = b, a
	}
	if b != nil || !errors.Is(a, ErrTriggerPolicyChanged) {
		t.Fatalf("competing writes: %v / %v", a, b)
	}
	current, err := d.GetTriggerPolicy(ctx, key)
	if err != nil || current.Revision == original.Revision || current.MaxParallel < 2 || current.MaxParallel > 3 {
		t.Fatalf("saved=%+v err=%v", current, err)
	}
	if agent, err := d.GetAgentByKey(key); err != nil || agent == nil || agent.TriggerMaxParallel != current.MaxParallel {
		t.Fatal("old agent cache after policy write", err)
	}
	if _, err := d.SaveReviewedTriggerPolicy(ctx, key, current.Revision, "parallel", "none", 0, false); !errors.Is(err, ErrTriggerPolicyInvalid) {
		t.Fatal("unconfirmed zero", err)
	}
	if err := d.SetAgentTriggerBehavior(key, "parallel", "none", -1); !errors.Is(err, ErrTriggerPolicyInvalid) {
		t.Fatal("negative limit", err)
	}
	if err := d.SetAgentTriggerBehavior(key, original.RunMode, original.MergeMode, original.MaxParallel); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SaveReviewedTriggerPolicy(ctx, key, original.Revision, "parallel", "none", 0, true); !errors.Is(err, ErrTriggerPolicyChanged) {
		t.Fatal("prior revision revived after restoring preferences", err)
	}
	if err := d.DeleteAgent(key); err != nil {
		t.Fatal(err)
	}
	if _, err := d.CreateAgent(key, "replacement", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SaveReviewedTriggerPolicy(ctx, key, original.Revision, "parallel", "none", 0, true); !errors.Is(err, ErrTriggerPolicyChanged) {
		t.Fatal("new agent accepted old version", err)
	}
}
