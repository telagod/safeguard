---
name: lateral-movement
description: Expand verified credentials, tokens, certificates, configs, and host/container footholds horizontally across sibling subdomains, APIs, Kubernetes/Docker services, CI/CD, Git, and SSO/IAM boundaries. Invoke whenever capability_handles or harvested credentials exist to uncover multi-service blast radius safely and without noisy spraying.
tools: [record_fact, report_finding, update_finding_intel, save_task_credential, list_task_credentials, emit_lead, traffic_search, traffic_get]
---

# Cross-Surface Credential Reuse & Lateral Movement

Use this playbook to systematically determine the **true lateral blast radius** of any confirmed credential, token, session cookie, API key, TLS/SAN clue, or internal foothold without noisy brute-forcing.

## 1. Extract Pivot Indicators from Artifacts
Before sending probes, mine all captured findings, traffic, and configs:
- Certificate SANs (`openssl s_client` / `httpx` TLS SAN), `robots.txt`, HTML/JS source maps, OpenAPI specs, CORS `Access-Control-Allow-Origin` headers, `X-Forwarded-*` backends, redirect chains, and SSO `issuer`/`client_id` metadata.
- Database connection strings, object-storage endpoints, CI/CD runner URLs (GitLab/Jenkins/Harbor/Registry/ArgoCD/SonarQube), message brokers, and admin portals sharing the root domain or ASN.
- Existing `capability_handles` in task brief (`list_task_credentials`, `get_task_blackboard`).

## 2. Targeted, Low-Noise Credential & Token Verification
Never conduct blind password spraying that triggers account lockouts:
- Verify the **exact captured identity/token** only against logically related sibling surfaces:
  - JWT signing secrets / OAuth tokens -> sibling API subdomains (`/api`, `/admin`, `/v2`, `/graphql`, `/internal`).
  - Database / Redis / SSH / Basic-Auth credentials -> discovered sibling staging/dev/admin services or bastion hosts within authorized scope.
  - Cloud / AI / SaaS keys (`AWS`, `GCP`, `OpenAI`, `GitHub`, `GitLab`, `Harbor`, `Slack`, `Alibaba/Tencent`) -> read-only identity/permission check (`sts get-caller-identity`, `/user`, `/api/v4/user`, `/v1/models`) respecting global/task block rules.
- Keep attempts strictly bounded (`<= 3` sibling hosts per unverified guess unless directly referenced by config/SAN). If access is denied (`401/403`) cleanly record dead end / negative fact instead of retrying repeatedly.

## 3. Authorized Pivoting Through Verified Footholds
When an authorized host/RCE/SSH foothold reaches adjacent subnets inside scope:
- Enumerate reachable services cleanly through the existing foothold (`ip route`, `/etc/hosts`, listening sockets `ss -tulnp`, targeted single-port TCP checks) — avoid massive `nmap` floods across unverified subnets.
- Check for Kubernetes cross-namespace service access, shared Redis/DB credentials across microservices, or IAM assume-role / OAuth trust relationships between apps.

## 4. Blackboard & Playbook Write-Back
- Emit every newly unlocked sibling target with `emit_lead` (including exact `source_finding_id` or `handle_id`, EV rationale, and candidate endpoint).
- Call `update_finding_intel` on the seed finding to populate `related_resources` with every confirmed lateral host/service.
- File separate `report_finding` records only for genuinely distinct entry points or cross-service compromise chains with reproducible commands and measured blast-radius denominator (`verified 3 of 5 sibling services accept admin JWT`).
