---
name: deep-penetration
description: Post-foothold deep exploitation across authorized databases, configs, environment variables, middleware, internal orchestration consoles, and object storage. Invoke immediately once an initial RCE, LFI, SSRF, SQLi, actuator, secret, or admin foothold is confirmed to extract verified, high-impact proof rather than stopping at shallow surface evidence.
tools: [record_fact, report_finding, update_finding_intel, save_task_credential, list_task_credentials, emit_lead, traffic_search, traffic_get]
---

# Deep Penetration & Post-Foothold Extraction

Use this playbook when an initial weakness or valid credential opens access to application internals, middleware, cloud/storage endpoints, or databases. **Respect authorized scope and non-destructive boundaries: sample minimum proof rows and never modify/delete production data.**

## 1. Configuration, Secret & Runtime Environment Harvesting
When you achieve file-read, SSRF, Actuator, RCE, or admin-panel access:
- **Process & app configuration**: inspect `/proc/self/environ`, `/proc/self/cmdline`, `.env`, `application.yml`/`properties`, `config.php`, `settings.py`, `docker-compose.yml`, `kubeconfig`, `~/.aws/credentials`, `~/.ssh/id_*`, `~/.git-credentials`.
- **Spring / JVM**: test `/actuator/env`, `/actuator/heapdump`, `/actuator/mappings`, `/actuator/gateway/routes`, `/jolokia`; decode masked or encrypted config properties only with authorized runtime context.
- **Orchestration & service discovery**: check Nacos (`/nacos/v1/cs/configs`), Consul (`/v1/kv/?recurse`), etcd (`/v3/kv/range`), Apollo, Vault, Nomad, Ray Dashboard, Airflow, Jupyter, Grafana (`/api/datasources`), Dify / Flowise / Langflow / n8n.
- **Immediate write-back**: every live DB DSN, API key, JWT secret, SSH key, or cloud key MUST be saved via `save_task_credential` AND reported cleanly (or enriched via `update_finding_intel`) + turned into sibling targets via `emit_lead`.

## 2. Database & Cache Read-Through (Bounded Sampling)
When SQLi, exposed DB port (`3306`, `5432`, `6379`, `27017`, `9200`, `8123`), or DSN credentials work:
- **Enumerate structure first**: current database/role/privilege (`SELECT current_user, version()`, `SHOW DATABASES`, `INFO keyspace`, `_cat/indices`).
- **Sample bounded, high-signal tables only**: inspect table/collection lists first, then `LIMIT 5` on high-value user/admin/token/config/order tables to prove real unauthorized data access — **do NOT `SELECT *` giant tables or write/drop data**.
- **Privilege features**: check file read/write or command execution capabilities non-destructively (e.g., PG `pg_read_file` / superuser flags, MySQL `secure_file_priv`, Redis `CONFIG GET dir` read-only check without modifying disk if risky).

## 3. Object Storage & Artifact Bucket Assessment
When S3 / OSS / COS / MinIO / GCS endpoints or storage keys appear:
- Check anonymous or credentialed `ListObjectsV2` / `?list-type=2`, bucket ACL/policy read-only checks, and targeted suffix inspection (`.env`, `.sql`, `.bak`, `backup`, `config`, `kubeconfig`, `.pem`).
- Never bulk-download archives; verify one minimal sample object to establish confidentiality impact (`N buckets / M sensitive keys accessible; sample verified`).

## 4. Escalating Weak Footholds Into Full PoCs
- **SSRF -> Internal Control Plane**: pivot systematically to internal localhost/LAN ports exposed inside the same authorized host/container (`80`, `8080`, `8500`, `2375`, `10250`, `6379`, `9200`) and bind HTTP proof traffic.
- **SSTI / Deserialization / Expression Injection**: advance beyond `7*7` arithmetic to deterministic read-only command execution (`id; hostname`) or class/env proof.
- **Quality gate**: cite exact denominator/sample metrics ("3 database schemas, 12 tables enumerated; 5 sample user rows read; JWT signing secret confirmed") and a clean `verify_cmd`.
