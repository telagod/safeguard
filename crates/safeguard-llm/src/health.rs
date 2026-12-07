use std::sync::Arc;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use arc_swap::ArcSwap;
use dashmap::DashMap;
use serde::Serialize;

const DEFAULT_SOFT_TRIP_AFTER: i32 = 3;
const DEFAULT_LADDER_SECS: &[i64] = &[60, 300, 1800];

#[derive(Debug, Clone, Default, Serialize)]
pub struct BreakerState {
    pub fails: i32,
    pub trips: i32,
    pub open_until: i64,
    pub last_error: String,
    pub last_at: i64,
}

impl BreakerState {
    pub fn is_open(&self, now_secs: i64) -> bool {
        self.open_until > now_secs
    }
}

#[derive(Debug, Clone, Copy)]
pub struct BreakerPolicy {
    pub soft_trip_after: i32,
    pub fixed_cooldown_secs: Option<i64>,
}

impl Default for BreakerPolicy {
    fn default() -> Self {
        Self {
            soft_trip_after: DEFAULT_SOFT_TRIP_AFTER,
            fixed_cooldown_secs: None,
        }
    }
}

pub type PersistFn = Arc<dyn Fn(i64, BreakerState) + Send + Sync>;
pub type ForgetFn = Arc<dyn Fn(i64) + Send + Sync>;

pub struct HealthRegistry {
    states: DashMap<i64, BreakerState>,
    policy: ArcSwap<BreakerPolicy>,
    persist: Option<PersistFn>,
    forget: Option<ForgetFn>,
}

impl HealthRegistry {
    pub fn new(persist: Option<PersistFn>, forget: Option<ForgetFn>) -> Self {
        Self {
            states: DashMap::new(),
            policy: ArcSwap::from_pointee(BreakerPolicy::default()),
            persist,
            forget,
        }
    }

    pub fn set_policy(&self, soft_trip_after: i32, fixed_cooldown: Option<Duration>) {
        self.policy.store(Arc::new(BreakerPolicy {
            soft_trip_after,
            fixed_cooldown_secs: fixed_cooldown
                .filter(|d| !d.is_zero())
                .map(|d| d.as_secs().max(1) as i64),
        }));
    }

    pub fn restore(&self, profile_id: i64, state: BreakerState) {
        self.states.insert(profile_id, state);
    }

    pub fn is_open(&self, profile_id: i64) -> bool {
        let now = now_secs();
        self.states
            .get(&profile_id)
            .is_some_and(|st| st.is_open(now))
    }

    pub fn get(&self, profile_id: i64) -> BreakerState {
        self.states
            .get(&profile_id)
            .map(|st| st.clone())
            .unwrap_or_default()
    }

    pub fn snapshot(&self) -> Vec<(i64, BreakerState)> {
        self.states
            .iter()
            .map(|e| (*e.key(), e.value().clone()))
            .collect()
    }

    pub fn pass(&self, profile_id: i64) {
        if self.states.remove(&profile_id).is_some()
            && let Some(forget) = &self.forget
        {
            forget(profile_id);
        }
    }

    pub fn reset_all(&self) {
        let keys: Vec<i64> = self.states.iter().map(|e| *e.key()).collect();
        self.states.clear();
        if let Some(forget) = &self.forget {
            for k in keys {
                forget(k);
            }
        }
    }

    /// Record a failed call. Returns `true` if this call opened the breaker.
    pub fn trip(&self, profile_id: i64, err_msg: &str, hard: bool) -> bool {
        let now = now_secs();
        let policy = self.policy.load();
        let soft_limit = if policy.soft_trip_after == 0 {
            DEFAULT_SOFT_TRIP_AFTER
        } else {
            policy.soft_trip_after.max(0)
        };

        let mut tripped = false;
        let snapshot = {
            let mut entry = self.states.entry(profile_id).or_default();
            entry.fails += 1;
            entry.last_error = err_msg.chars().take(400).collect();
            entry.last_at = now;
            if hard || (soft_limit > 0 && entry.fails >= soft_limit) {
                entry.trips += 1;
                let cool = policy.fixed_cooldown_secs.unwrap_or_else(|| {
                    let idx = (entry.trips - 1).max(0) as usize;
                    DEFAULT_LADDER_SECS
                        .get(idx)
                        .copied()
                        .unwrap_or(*DEFAULT_LADDER_SECS.last().unwrap())
                });
                entry.open_until = now + cool;
                entry.fails = 0;
                tripped = true;
            }
            entry.clone()
        };

        if let Some(persist) = &self.persist {
            persist(profile_id, snapshot);
        }
        tripped
    }
}

fn now_secs() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn health_registry_soft_and_hard_trips_and_pass_resets() {
        let reg = HealthRegistry::new(None, None);
        assert!(!reg.trip(1, "429", false));
        assert!(!reg.trip(1, "429", false));
        assert!(reg.trip(1, "429", false));
        assert!(reg.is_open(1));

        reg.pass(1);
        assert!(!reg.is_open(1));

        // Hard trip opens immediately
        assert!(reg.trip(2, "402", true));
        assert!(reg.is_open(2));
    }
}
