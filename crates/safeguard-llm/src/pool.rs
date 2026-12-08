use std::sync::Arc;
use std::time::Duration;

use crate::client::{BoxFuture, DynProvider, LlmProvider, ProviderCallMeta};
use crate::health::HealthRegistry;
use crate::policy::{ErrorAction, ErrorRule, decide, resolve_rules};
use crate::types::{LlmError, LlmRequest, LlmResponse};

#[derive(Clone)]
pub struct PoolMember {
    pub profile_id: i64,
    pub name: String,
    pub provider: DynProvider,
    pub rules: Vec<ErrorRule>,
}

pub struct FailoverPool {
    members: Vec<PoolMember>,
    health: Arc<HealthRegistry>,
    global_rules: Vec<ErrorRule>,
    max_same_retries: usize,
}

impl FailoverPool {
    pub fn new(
        members: Vec<PoolMember>,
        health: Arc<HealthRegistry>,
        global_rules: Vec<ErrorRule>,
    ) -> Self {
        Self {
            members,
            health,
            global_rules,
            max_same_retries: 2,
        }
    }

    pub fn is_empty(&self) -> bool {
        self.members.is_empty()
    }
}

impl LlmProvider for FailoverPool {
    fn complete<'a>(&'a self, req: &'a LlmRequest) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
        Box::pin(async move { self.complete_traced(req).await.map(|(resp, _)| resp) })
    }

    fn call_meta(&self) -> ProviderCallMeta {
        let Some(m) = self
            .members
            .iter()
            .find(|m| !self.health.is_open(m.profile_id))
            .or_else(|| self.members.first())
        else {
            return ProviderCallMeta::default();
        };
        let mut meta = m.provider.call_meta();
        if meta.profile_id.is_none() {
            meta.profile_id = Some(m.profile_id);
        }
        if meta.profile_name.is_empty() {
            meta.profile_name = m.name.clone();
        }
        meta
    }

    fn complete_traced<'a>(
        &'a self,
        req: &'a LlmRequest,
    ) -> BoxFuture<'a, Result<(LlmResponse, ProviderCallMeta), LlmError>> {
        Box::pin(async move {
            if self.members.is_empty() {
                return Err(LlmError::transport("no LLM profiles configured"));
            }

            // Try non-open members first; if every breaker is open, fall back to all.
            let mut candidates: Vec<&PoolMember> = self
                .members
                .iter()
                .filter(|m| !self.health.is_open(m.profile_id))
                .collect();
            if candidates.is_empty() {
                candidates = self.members.iter().collect();
            }

            let mut last_err: Option<LlmError> = None;

            for member in candidates {
                let effective = resolve_rules(&member.rules, &self.global_rules);
                let mut attempts = 0usize;
                loop {
                    match member.provider.complete_traced(req).await {
                        Ok((resp, mut meta)) => {
                            self.health.pass(member.profile_id);
                            if meta.profile_id.is_none() {
                                meta.profile_id = Some(member.profile_id);
                            }
                            if meta.profile_name.is_empty() {
                                meta.profile_name = member.name.clone();
                            }
                            return Ok((resp, meta));
                        }
                        Err(err) => {
                            let d = decide(&effective, err.status, &err.message);
                            let action = if d.found {
                                d.action
                            } else if err.transient {
                                ErrorAction::RetrySame
                            } else if matches!(err.status, Some(401..=404)) {
                                ErrorAction::Failover
                            } else {
                                ErrorAction::Reject
                            };

                            match action {
                                ErrorAction::Reject => return Err(err),
                                ErrorAction::RetrySame if attempts < self.max_same_retries => {
                                    attempts += 1;
                                    let backoff = Duration::from_millis(150 * (1 << attempts));
                                    tokio::time::sleep(backoff).await;
                                }
                                ErrorAction::RetrySame | ErrorAction::Failover => {
                                    let hard = if d.found {
                                        d.hard
                                    } else {
                                        matches!(err.status, Some(401..=403))
                                    };
                                    self.health.trip(member.profile_id, &err.message, hard);
                                    last_err = Some(err);
                                    break;
                                }
                            }
                        }
                    }
                }
            }

            Err(last_err.unwrap_or_else(|| LlmError::transport("all LLM pool members failed")))
        })
    }

    fn context_window_k(&self) -> i32 {
        self.members
            .iter()
            .find(|m| !self.health.is_open(m.profile_id))
            .or_else(|| self.members.first())
            .map(|m| m.provider.context_window_k())
            .unwrap_or(128)
    }

    fn supports_image(&self) -> bool {
        self.members
            .iter()
            .find(|m| !self.health.is_open(m.profile_id))
            .or_else(|| self.members.first())
            .is_some_and(|m| m.provider.supports_image())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::types::{Message, Usage};
    use std::sync::atomic::{AtomicUsize, Ordering};

    struct MockProvider {
        calls: AtomicUsize,
        fail_with: Option<(u16, &'static str)>,
        reply: &'static str,
    }

    impl LlmProvider for MockProvider {
        fn complete<'a>(
            &'a self,
            _req: &'a LlmRequest,
        ) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
            Box::pin(async move {
                self.calls.fetch_add(1, Ordering::SeqCst);
                if let Some((code, msg)) = self.fail_with {
                    return Err(LlmError::http(code, msg));
                }
                Ok(LlmResponse {
                    message: Message::assistant_text(self.reply),
                    usage: Usage::default(),
                    stop_reason: "stop".into(),
                })
            })
        }
    }

    #[tokio::test]
    async fn failover_pool_honors_per_profile_error_rules_and_trips_primary() {
        let reg = Arc::new(HealthRegistry::new(None, None));
        let p1 = Arc::new(MockProvider {
            calls: AtomicUsize::new(0),
            fail_with: Some((402, "quota exceeded")),
            reply: "",
        });
        let p2 = Arc::new(MockProvider {
            calls: AtomicUsize::new(0),
            fail_with: None,
            reply: "ok from backup",
        });

        let pool = FailoverPool::new(
            vec![
                PoolMember {
                    profile_id: 1,
                    name: "primary".into(),
                    provider: p1.clone(),
                    rules: vec![ErrorRule {
                        status: "402".into(),
                        action: ErrorAction::Failover,
                        hard_failure: true,
                    }],
                },
                PoolMember {
                    profile_id: 2,
                    name: "backup".into(),
                    provider: p2.clone(),
                    rules: vec![],
                },
            ],
            reg.clone(),
            vec![],
        );

        let req = LlmRequest {
            system: String::new(),
            messages: vec![Message::user("hi")],
            tools: vec![],
            max_tokens: None,
            session_id: None,
        };
        let resp = pool.complete(&req).await.unwrap();
        assert_eq!(resp.message.text(), "ok from backup");
        assert!(reg.is_open(1));
        assert!(!reg.is_open(2));

        // Second call must skip primary without calling it again
        let _ = pool.complete(&req).await.unwrap();
        assert_eq!(p1.calls.load(Ordering::SeqCst), 1);
        assert_eq!(p2.calls.load(Ordering::SeqCst), 2);
    }
}
