package db

import "context"

// A support is specific to the source disposition, evidence revision,
// latest completed retest and exact derived text. Use the same projections on
// extraction and selection. Do not store another copy of any source content.
const latestLessonRetest = `
 LEFT JOIN LATERAL (
   SELECT id,verdict FROM finding_retests
   WHERE finding_id=f.id AND status='completed' AND verdict<>''
   ORDER BY id DESC LIMIT 1
 ) r ON true
`

const lessonSourceRevision = `sha256(convert_to(jsonb_build_array(
 f.id,f.task_id,f.node_id,f.status,f.vulnclass,f.name,f.summary,f.severity,
 f.evidence_version,f.verification_revision,r.id,r.verdict
 )::text,'UTF8'))`

// When a support changes version, retain the earlier row as withdrawn. A
// repeat extraction of the same source creates neither a new row nor a new
// version. The caller serializes changes to a lesson through upsertLessonQ.
const bindLessonEvidence = `
 WITH binding AS (
   SELECT sha256(convert_to(jsonb_build_array(
       encode($5::bytea,'hex'),$2::text,$3::bigint,$4::text,
       $6::text,$7::text,$8::text,$9::bigint,$10::bigint
   )::text,'UTF8')) AS digest
 ), superseded AS (
   UPDATE rsi_lesson_evidence e SET withdrawn_at=now()
   FROM rsi_lessons l
   WHERE e.lesson_id=l.id AND l.kind=$6 AND e.source_kind=$2 AND e.source_id=$3 AND e.withdrawn_at IS NULL
     AND (e.lesson_id<>$1 OR e.source_digest IS DISTINCT FROM (SELECT digest FROM binding) OR e.detail IS DISTINCT FROM $4)
   RETURNING e.id,e.lesson_id
 ), retired AS (
   UPDATE rsi_lessons l SET status='retired',updated_at=now()
   WHERE l.id IN (SELECT lesson_id FROM superseded WHERE lesson_id<>$1)
     AND NOT EXISTS (SELECT 1 FROM rsi_lesson_evidence e WHERE e.lesson_id=l.id AND e.withdrawn_at IS NULL
                     AND e.id NOT IN (SELECT id FROM superseded))
 )
 INSERT INTO rsi_lesson_evidence(lesson_id,source_kind,source_id,detail,source_digest)
 SELECT $1,$2,$3,$4,b.digest FROM binding b CROSS JOIN (SELECT count(*) FROM superseded) s
 ON CONFLICT (lesson_id,source_kind,source_id) WHERE withdrawn_at IS NULL DO NOTHING
`

// Source scope must still be a single approved company (or genuinely generic).
// The original category/company are part of the binding, so ON DELETE SET NULL
// can never turn a formerly scoped row into a reusable generic one. Verify
// supports before ranking. Only the selected rows are aggregated for display.
const selectCurrentLessons = `
 WITH target AS (
   SELECT t.category_id,
          ARRAY(SELECT company_id FROM task_scope
                WHERE task_id=t.id AND kind='company' AND approved_by_operator AND company_id IS NOT NULL) AS companies
   FROM tasks t WHERE t.id=$1 AND t.deleted_at IS NULL AND t.archived_at IS NULL
 ), candidates AS (
   SELECT l.id,l.kind,l.cue,l.action,l.category_id,l.company_id,l.status FROM rsi_lessons l CROSS JOIN target t
   WHERE l.status IN ('adopted','candidate')
     AND ((cardinality(t.companies)=0 AND l.company_id IS NULL) OR l.company_id=ANY(t.companies))
     AND (l.category_id IS NULL OR l.category_id=t.category_id)
     AND (COALESCE(cardinality($3::bigint[]),0)=0 OR l.id=ANY($3::bigint[]))
 ), valid AS (
   SELECT e.lesson_id,e.id,e.source_kind,e.source_id
   FROM candidates l
   JOIN rsi_lesson_evidence e ON e.lesson_id=l.id AND e.withdrawn_at IS NULL AND e.source_digest IS NOT NULL
   LEFT JOIN finding_retests cited ON e.source_kind='retest' AND cited.id=e.source_id
   JOIN findings f ON f.id=CASE e.source_kind WHEN 'finding' THEN e.source_id WHEN 'retest' THEN cited.finding_id END
   JOIN tasks t ON t.id=f.task_id AND t.deleted_at IS NULL AND t.archived_at IS NULL
     AND t.category_id IS NOT DISTINCT FROM l.category_id
   JOIN LATERAL (
     SELECT count(*) AS company_rows,
            count(company_id) FILTER (WHERE approved_by_operator) AS n,
            min(company_id) FILTER (WHERE approved_by_operator) AS company_id
     FROM task_scope WHERE task_id=t.id AND kind='company'
   ) src ON src.n<=1 AND src.company_id IS NOT DISTINCT FROM l.company_id
     AND (l.company_id IS NOT NULL OR src.company_rows=0)
   ` + latestLessonRetest + `
   WHERE (e.source_kind='finding' OR r.id=cited.id)
     AND e.source_digest=sha256(convert_to(jsonb_build_array(
       encode(` + lessonSourceRevision + `,'hex'),e.source_kind,e.source_id,e.detail,
       l.kind,l.cue,l.action,COALESCE(l.category_id,0),COALESCE(l.company_id,0)
     )::text,'UTF8'))
 ), ranked AS (
   SELECT l.id,l.kind,l.cue,l.action,l.category_id,l.company_id,l.status,s.support
   FROM candidates l JOIN (SELECT lesson_id,count(*) AS support FROM valid GROUP BY lesson_id) s ON s.lesson_id=l.id
   ORDER BY (l.company_id IS NOT NULL) DESC,(l.category_id IS NOT NULL) DESC,
            CASE l.kind WHEN 'positive' THEN 0 WHEN 'negative' THEN 1 ELSE 2 END,
            s.support DESC,l.id DESC
   LIMIT $2
 ), selected AS (
   SELECT v.*,row_number() OVER (PARTITION BY v.lesson_id ORDER BY v.source_kind,v.source_id) AS position
   FROM ranked l JOIN valid v ON v.lesson_id=l.id
 ), details AS (
   SELECT v.lesson_id,jsonb_agg(v.source_kind || ':' || v.source_id::text ||
          CASE WHEN e.detail<>'' THEN ' (' || e.detail || ')' ELSE '' END ORDER BY v.position) AS evidence
   FROM selected v JOIN rsi_lesson_evidence e ON e.id=v.id
   WHERE v.position<=$4 GROUP BY v.lesson_id
 )
 SELECT COALESCE(l.id,0),COALESCE(l.kind,''),COALESCE(l.cue,''),COALESCE(l.action,''),
        COALESCE(l.category_id,0),COALESCE(l.company_id,0),COALESCE(l.status,''),
        COALESCE(l.support,0),COALESCE(d.evidence,'[]'::jsonb)
 FROM target t LEFT JOIN ranked l ON true LEFT JOIN details d ON d.lesson_id=l.id
 ORDER BY (l.company_id IS NOT NULL) DESC,(l.category_id IS NOT NULL) DESC,
          CASE l.kind WHEN 'positive' THEN 0 WHEN 'negative' THEN 1 ELSE 2 END,
          l.support DESC,l.id DESC
`

// VisitInjectedLessonActions streams the task's prior injected actions in
// descending byte length so longer revisions are removed first. Match retired
// actions too. No actions from merely observed (shadow) usage may be removed.
// There is no total row cutoff. Keep each in-memory batch bounded. An invalid
// oversized action must fail the read, never silently truncate the deny list.
const lessonActionBatch = 256

func (d *DB) VisitInjectedLessonActions(ctx context.Context, taskID int64, visit func([]string) error) error {
	rows, err := d.QueryContext(ctx, `
 SELECT body FROM (
   SELECT DISTINCT CASE WHEN octet_length(l.action)<=$2 THEN l.action END AS body
   FROM rsi_lesson_usage u JOIN rsi_lessons l ON l.id=u.lesson_id
   WHERE u.task_id=$1 AND u.mode='inject' AND l.action<>''
 ) a ORDER BY octet_length(body) DESC NULLS FIRST,body`, taskID, lessonActionMax*4)
	if err != nil {
		return err
	}
	defer rows.Close()
	var batch []string
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			return err
		}
		batch = append(batch, action)
		if len(batch) == lessonActionBatch {
			if err := visit(batch); err != nil {
				return err
			}
			batch = nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(batch) > 0 {
		return visit(batch)
	}
	return nil
}

// The dedupe key is the historical scope witness, even after ON DELETE SET
// NULL. An extraction must not reclassify an existing finding into another
// company or a generic lesson. Remember withdrawals separately for each
// lesson kind. A later opposite disposition must not hide a manual withdrawal.
type lessonSourceKey struct {
	sourceKind string
	id         int64
	lessonKind string
}

type lessonSourceGuard struct {
	blocked   map[int64]bool
	withdrawn map[lessonSourceKey]bool
}

func lessonSourceRestrictions(ctx context.Context, q sqlExecQuerier, taskID, categoryID, companyID int64, ids []int64) (lessonSourceGuard, error) {
	guard := lessonSourceGuard{blocked: map[int64]bool{}, withdrawn: map[lessonSourceKey]bool{}}
	rows, err := q.QueryContext(ctx, `
 WITH page AS (
   SELECT id FROM findings WHERE task_id=$1 AND id=ANY($2::bigint[])
 ), sources AS (
   SELECT f.id AS finding_id,'finding' AS kind,f.id AS source_id FROM page f
   UNION ALL
   SELECT f.id,'retest',r.id FROM page f `+latestLessonRetest+` WHERE r.id IS NOT NULL
 )
 SELECT s.finding_id,s.kind,s.source_id,e.withdrawn_at IS NOT NULL AND e.disposition_withdrawal IS NOT TRUE,
        e.dedupe_key,e.kind,e.cue,e.action
 FROM sources s
 JOIN LATERAL (
   SELECT DISTINCT ON (l.kind) l.kind,l.dedupe_key,l.cue,l.action,
          h.withdrawn_at,h.disposition_withdrawal
   FROM rsi_lesson_evidence h JOIN rsi_lessons l ON l.id=h.lesson_id
   WHERE h.source_kind=s.kind AND h.source_id=s.source_id
   ORDER BY l.kind,h.id DESC
 ) e ON true`, taskID, ids)
	if err != nil {
		return guard, err
	}
	defer rows.Close()
	for rows.Next() {
		var fid int64
		var key lessonSourceKey
		var withdrawn bool
		var dedupe, cue, action string
		if err = rows.Scan(&fid, &key.sourceKind, &key.id, &withdrawn, &dedupe, &key.lessonKind, &cue, &action); err != nil {
			return guard, err
		}
		if dedupe != lessonDedupeKey(key.lessonKind, categoryID, companyID, cue, action) &&
			dedupe != legacyLessonDedupeKey(key.lessonKind, categoryID, companyID, cue, action) {
			guard.blocked[fid] = true
		}
		if withdrawn {
			guard.withdrawn[key] = true
		}
	}
	return guard, rows.Err()
}
