# 旧版任务范围的人工复核

## 哪些记录需要复核

早期版本可能把公网临时放行、模型建议或派生任务的范围记为人工批准，重复写入也可能沿用首次说明。迁移 `0047` 依据数据库里的记录筛选历史授权。请在[停机升级](runner-leases-and-scope-review.md)期间只启动一个新面板执行迁移，预留表锁等待时间、事务日志和历史快照空间。

迁移检查原已批准的 `root_domain`、`subdomain`、`ip`、`cidr`、`company` 和 `collection`。符合下列任一条件时，原条目进入待复核状态。

- 来源不是 `manual`。
- 条目带有 `expanded` 标志。
- 首次创建时间不晚于本库应用迁移 `0044` 的时间。如果缺少该迁移的时间，所有符合类型的旧批准都按待复核处理。

创建时间无法证明批准时间。旧条目即使后来经过人工批准，也可能需要复核。上述分界假定应用与迁移记录一致。`review_hint` 中的 `legacy_public`、`legacy_model`、`legacy_derived`、`legacy_unverified` 只用于排查来源。人工填写的说明也可能命中，缺少这些提示同样不能证明已获批准。

迁移把原记录、说明和冻结成员保存在 `sandbox_scope_reviews`，撤下对应的实时授权和成员快照，为每个受影响的活动消费者生成一次撤权修订。非网络条目不受这次迁移影响。独立的任务允许规则、其他有效范围和显式公网放行设置仍需分别核查。若旧进程仍在运行，数据库变化本身不能证明旧连接已停止。

## 找到待复核记录

先在任务详情的范围列表查看 `pending_operator_review`。继承的范围需回到来源任务处理。管理员也可以在已完成迁移的授权数据库副本中用以下只读查询核对编号。查询省略明文说明、目标和成员值，结果仍应留在本部署内。

```sql
BEGIN TRANSACTION READ ONLY;

SELECT r.task_id, r.scope_id, s.kind, r.revision::text AS review_revision,
       r.hint AS review_hint, jsonb_array_length(r.frozen) AS frozen_count
FROM sandbox_scope_reviews AS r
JOIN task_scope AS s ON s.task_id = r.task_id AND s.id = r.scope_id
JOIN tasks AS t ON t.id = r.task_id
WHERE r.decision IS NULL AND t.deleted_at IS NULL
ORDER BY r.task_id, r.scope_id;

COMMIT;
```

`frozen_count` 是存档的成员条数，实际可恢复的数量可能更少。单个域名、地址或网段不依赖成员快照。

## 核对并作出决定

1. 在原任务逐条核对有效授权依据、历史目标和冻结成员。`GET /api/tasks/{id}/scope/{sid}/review` 返回 `original`、`frozen`、`review_hint`、`review_revision` 和响应头 `ETag`。历史数据可能包含明文，按管理员数据保管。接口只提供仍待复核的条目。
2. 选择批准或拒绝，并填写非空、最多 2000 字节的理由。接口使用同一路由的 POST，请求体包含 `decision`（`approve` 或 `reject`）和 `reason`。将读取时的 `ETag` 连同双引号原样传入 `If-Match`。缺失版本返回 428，版本无效或条目已变化返回 412。重新读取后再判断，不能给旧决定直接换上新版本。
3. 公司和集合只能恢复历史冻结清单中仍符合条件的成员。已删除、已改变、离开后重新加入或新加入的成员均不能凭历史批准获得权限。派生任务同样受来源任务冻结清单约束。没有可恢复成员时，批准返回 409，原决定尚未提交。保留待复核状态或基于独立依据拒绝旧授权。
4. 重新读取任务范围和 `GET /api/tasks/{id}/egress`。若 409 同时带有 `saved: true` 和 `revocation_pending: true`，决定已经保存，但旧执行资源的回收仍未确认。维持暂停，修复后端或存储问题后重试暂停。`revocation_confirmed_at` 只证明旧资源已回收，新连接仍需核实。

拒绝后条目标为 `review_rejected`。普通添加或批量批准不能重新激活该条目。确有新的授权依据时，在原任务单独操作。`POST /api/tasks/{id}/scope` 需要同一 `kind` 和 `value`、新的 `reason`、`grant_after_rejection: true` 以及该拒绝条目的带引号 `If-Match` 版本。公司和集合使用原编号字符串，本次会重新按当前清单取快照。新授权可能覆盖旧清单以外的成员，提交前需逐项核对。

原始记录、复核决定和另行授权的依据分开保存，随任务删除而清除。单管理员部署内的会话标记仅用于关联登录会话，不能识别具体人员。需要实名记录时，另存受控的人工审批记录。

## 归档恢复

第 4 版及以后的归档保留实时授权状态，恢复过程不会覆盖归档期间的变更。更早的归档只恢复可保留的覆盖记录，旧批准不会随之生效。缺少原成员快照时，不得把当前清单当作当年的已批准成员。恢复后既要核对待复核记录，也要核对仅供覆盖统计的历史范围。
