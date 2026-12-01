"""The bench client pod must not allow privilege escalation, and must not mount a ServiceAccount token."""
import pathlib
import unittest

import yaml

MANIFEST = pathlib.Path(__file__).parent / "cmp.yaml"


class CmpManifest(unittest.TestCase):
    def setUp(self):
        self.pod = yaml.safe_load(MANIFEST.read_text())

    def test_no_service_account_token(self):
        self.assertIs(self.pod["spec"]["automountServiceAccountToken"], False)

    def test_every_container_refuses_privilege_escalation(self):
        containers = self.pod["spec"]["containers"]
        self.assertTrue(containers)
        for c in containers:
            sc = c.get("securityContext") or {}
            self.assertIs(sc.get("allowPrivilegeEscalation"), False, c["name"])


if __name__ == "__main__":
    unittest.main()
