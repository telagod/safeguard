package db

import (
	"testing"
	"time"
)

// Start from the previous release, including unfinished work. A second
// opening must preserve all existing decisions and add no extra receipts.
func TestUpgradeReceiptsFrom0046AndReopen(t *testing.T) {
	dsn, old := scopeReviewUpgradeDB(t)
	if _, err := old.Exec(`
        INSERT INTO scheduled_jobs(name,goal_template,last_status,next_run_at)
        VALUES('old-claim','fixture','claimed',now()+interval '1 day');
        INSERT INTO scheduled_jobs(name,goal_template,agent_key,verify_funnel)
        VALUES('old-override','fixture','custom',true),('old-switch','fixture','auto',false);
        INSERT INTO scheduler_deliveries(trigger_id,agent_key,subscription_revision,event_kind,event_id)
        VALUES(20,'legacy',4,'finding',91);
        WITH c AS (
            INSERT INTO notification_channels(name,kind) VALUES('prior','webhook') RETURNING id
        ), e AS (
            INSERT INTO notification_events(kind,finding_id,snapshot,fanned_out)
            VALUES('finding_created',91,'{}',true),('finding_created',92,'{}',true)
            RETURNING id,finding_id
        )
        INSERT INTO notification_deliveries(event_id,channel_id,state,attempts,audience_version,sent_at)
        SELECT e.id,c.id,CASE WHEN e.finding_id=91 THEN 'sending' ELSE 'sent' END,1,1,
               CASE WHEN e.finding_id=92 THEN '2024-04-05 11:20:00Z'::timestamptz END
        FROM e,c;
        WITH l AS (
            INSERT INTO rsi_lessons(dedupe_key,kind,cue,action) VALUES('old-lesson','positive','local fixture','historical') RETURNING id
        )
        INSERT INTO rsi_lesson_evidence(lesson_id,source_kind,source_id,detail) SELECT id,'finding',91,'plain text' FROM l;
    `); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		func() {
			d, lease, err := OpenForDispatch(t.Context(), dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			defer lease.Close()
			if _, err := d.InitializeScheduler(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			for _, q := range []string{
				`SELECT count(*)=9 FROM schema_migrations WHERE version BETWEEN 47 AND 55`,
				`SELECT count(*)=1 FROM scheduled_job_runs r JOIN scheduled_jobs j ON j.id=r.job_id WHERE j.name='old-claim' AND j.last_status='interrupted' AND r.status='interrupted' AND r.scheduled_for IS NULL AND r.claimed_at IS NULL`,
				`SELECT count(*)=2 FROM scheduled_jobs WHERE name IN ('old-override','old-switch') AND NOT enabled AND last_status='unsupported_policy'`,
				`SELECT count(*)=1 FROM scheduler_deliveries WHERE agent_key='legacy' AND outcome='unknown' AND reason='unconfirmed' AND input_activity_id IS NULL AND conversation_id IS NULL`,
				`SELECT count(*)=1 FROM notification_deliveries WHERE state='sent' AND sent_at='2024-04-05 11:20:00Z' AND NOT held`,
				`SELECT count(*)=1 FROM rsi_lesson_evidence WHERE detail='plain text' AND source_digest IS NULL AND disposition_withdrawal IS NULL`,
			} {
				var ok bool
				if err := d.QueryRow(q).Scan(&ok); err != nil || !ok {
					t.Fatalf("open %d: %s: %v", i, q, err)
				}
			}
			rows, total, err := d.ListNotificationDeliveries(t.Context(), NotificationDeliveryFilter{PendingReview: true}, 1, 10)
			if err != nil || total != 1-i || len(rows) != total {
				t.Fatalf("open %d pending review %d: %v", i, total, err)
			}
			if i == 0 {
				r := rows[0]
				if !r.Held || !r.Unconfirmed || r.ClaimVersion != 0 || r.SentAt != nil {
					t.Fatal("unknown legacy attempt was not fenced")
				}
				if got, err := d.ClaimRealtimeDeliveries(t.Context(), r.ChannelID, 1, time.Minute); err != nil || len(got) != 0 {
					t.Fatal("reclaimed a legacy attempt", err)
				}
				if err := d.ReviewNotificationDelivery(t.Context(), r.ID, 0, "closed", "fixture decision", "administrator"); err != nil {
					t.Fatal(err)
				}
			} else {
				var n int
				if err := d.QueryRow(`SELECT count(*) FROM notification_delivery_reviews r JOIN notification_deliveries d ON r.delivery_id=d.id WHERE r.decision='closed' AND r.was_unconfirmed AND d.sent_at IS NULL AND d.held`).Scan(&n); err != nil || n != 1 {
					t.Fatal("lost review after reopen", err)
				}
			}
		}()
	}
}
