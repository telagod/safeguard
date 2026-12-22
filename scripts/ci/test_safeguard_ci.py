import argparse
import unittest

import safeguard_ci as ci


class TargetParsingTests(unittest.TestCase):
    def test_url_host(self):
        self.assertEqual(ci.parse_target("https://app.example.test:8443/path"), ("app.example.test", "domain"))

    def test_bare_host(self):
        self.assertEqual(ci.parse_target("example.test"), ("example.test", "domain"))

    def test_ip(self):
        self.assertEqual(ci.parse_target("http://192.0.2.10:8080"), ("192.0.2.10", "ip"))

    def test_empty_rejected(self):
        with self.assertRaises(ValueError):
            ci.parse_target("  ")


class GateTests(unittest.TestCase):
    def test_severity_rank(self):
        self.assertGreater(ci.severity_rank("critical"), ci.severity_rank("high"))
        self.assertEqual(ci.severity_rank("unknown"), 0)

    def test_gate_filters_invalid_and_low(self):
        findings = [
            {"id": 1, "severity": "high", "status": "confirmed"},
            {"id": 2, "severity": "low", "status": "confirmed"},
            {"id": 3, "severity": "critical", "status": "false_positive"},
            {"id": 4, "severity": "medium", "status": "pending"},
        ]
        gated = ci.gate_findings(findings, "high", False)
        self.assertEqual([f["id"] for f in gated], [1])

    def test_none_gate_never_fails(self):
        findings = [{"id": 1, "severity": "critical", "status": "confirmed"}]
        self.assertEqual(ci.gate_findings(findings, "none", False), [])

    def test_verified_only(self):
        findings = [
            {"id": 1, "severity": "high", "status": "confirmed", "verification_status": "verified"},
            {"id": 2, "severity": "high", "status": "confirmed", "verification_status": "unverified"},
            {"id": 3, "severity": "high", "status": "confirmed", "funnel_verdict": "confirmed"},
        ]
        gated = ci.gate_findings(findings, "high", True)
        self.assertEqual([f["id"] for f in gated], [1, 3])


class TaskPayloadTests(unittest.TestCase):
    def test_payload_contains_scope_and_goal(self):
        args = argparse.Namespace(
            target="https://example.test", goal="", name="ci-test",
            task_timeout=900, llm_profiles="3,2",
        )
        payload = ci.build_task_payload(args, 42, "example.test")
        self.assertEqual(payload["company_ids"], [42])
        self.assertEqual(payload["name"], "ci-test")
        self.assertEqual(payload["timeout_seconds"], 900)
        self.assertEqual(payload["llm_profile_ids"], [3, 2])
        self.assertIn("example.test", payload["goal"])


if __name__ == "__main__":
    unittest.main()
