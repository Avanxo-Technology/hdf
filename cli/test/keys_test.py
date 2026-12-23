"""Tests of internal/pack/agent/keys/keys.py. test/e2e.sh runs them in the
image of the hdf-keys container, which has mitmproxy."""

import base64
import json
import os
import sys
import unittest

from mitmproxy.test import tflow, tutils

STANDARD = ["authorization", "x-api-key", "private-token"]
os.environ.update(
    HDF_KEYS=json.dumps([
        {"name": "GH_TOKEN", "hosts": ["api.github.com", "github.com"], "headers": STANDARD, "strict": True, "user": "x-access-token"},
        {"name": "TRACKER", "hosts": ["tracker.example.test"], "headers": STANDARD, "strict": True},
        {"name": "QA", "hosts": ["qa.example.test"], "headers": ["api-key"], "strict": False},
        {"name": "QA_BASIC_AUTH", "hosts": ["qa.example.test"], "headers": ["authorization"], "strict": False, "pair": True},
        {"name": "EMPTY", "hosts": ["empty.example.test"], "headers": STANDARD, "strict": True},
    ]),
    TRACKER="real-tr",
    GH_TOKEN="real-gh", QA="real-qa", QA_BASIC_AUTH="user:p:w d", EMPTY="",
)
sys.path.insert(0, "/")
import keys  # noqa: E402

P = keys.PREFIX


def basic(pair):
    return "Basic " + base64.b64encode(pair.encode()).decode()


def send(host, headers=None, sni=None, method="GET", path="/path"):
    flow = tflow.tflow(req=tutils.treq(method=method.encode(), path=path.encode(), host="hdf.invalid", authority=b"", headers=()))
    flow.request.headers["host"] = host
    for k, v in (headers or {}).items():
        flow.request.headers.set_all(k, v if isinstance(v, list) else [v])
    flow.client_conn.sni = sni or host
    keys.Keys().requestheaders(flow)
    return flow


class KeysTest(unittest.TestCase):
    def sent(self, flow, host):
        self.assertIsNone(flow.response)
        self.assertEqual((flow.request.scheme, flow.request.host, flow.request.port), ("https", host, 443))
        return flow.request.headers

    def refused(self, flow):
        self.assertEqual(flow.response.status_code, 403)
        self.assertNotIn("real", flow.response.text)

    def test_puts_the_key_in(self):
        h = self.sent(send("api.github.com", {"Authorization": f"Bearer {P}GH_TOKEN", "Cookie": "s=1"}), "api.github.com")
        self.assertEqual(h["authorization"], "Bearer real-gh")
        self.assertNotIn("cookie", h)
        h = self.sent(send("github.com", {"Authorization": basic(f"x-access-token:{P}GH_TOKEN")}), "github.com")
        self.assertEqual(h["authorization"], basic("x-access-token:real-gh"))

    def test_a_pair_and_a_name_that_begins_with_another(self):
        h = self.sent(send("qa.example.test", {"Authorization": basic(f"{P}QA_BASIC_AUTH:{P}QA_BASIC_AUTH"), "Api-Key": f"{P}QA"}), "qa.example.test")
        self.assertEqual((h["authorization"], h["api-key"]), (basic("user:p:w d"), "real-qa"))

    def test_without_a_credential(self):
        self.assertNotIn("authorization", self.sent(send("github.com"), "github.com"))

    def test_a_key_goes_to_its_own_hosts_only(self):
        h = self.sent(send("qa.example.test", {"Authorization": f"Bearer {P}GH_TOKEN"}), "qa.example.test")
        self.assertEqual(h["authorization"], f"Bearer {P}GH_TOKEN")
        self.refused(send("other.example.test", {"Authorization": f"Bearer {P}GH_TOKEN"}))
        self.refused(send("github.com", {"Authorization": f"Bearer {P}GH_TOKEN"}, sni="qa.example.test"))

    def test_refuses_another_account(self):
        for name in ("Authorization", "X-Api-Key", "Private-Token"):
            self.refused(send("api.github.com", {name: "Bearer other"}))
        self.refused(send("api.github.com", {"Authorization": "Bearer other", "X-Api-Key": f"{P}GH_TOKEN"}))
        self.refused(send("empty.example.test", {"Authorization": f"Bearer {P}EMPTY"}))

    def test_refuses_another_account_next_to_the_placeholder(self):
        for value in (f"Bearer\tother {P}GH_TOKEN", f"ghp_other {P}GH_TOKEN", f"Bearer other, {P}GH_TOKEN", f"Bearer other{P}GH_TOKEN", ["Bearer other", f"Bearer {P}GH_TOKEN"], basic(f"{P}GH_TOKEN:other")):
            self.refused(send("github.com", {"Authorization": value}))

    def test_the_user_of_basic_credentials(self):
        # GitHub may take a token as the user: the agent does not choose it.
        for pair in (f"other:{P}GH_TOKEN", f"{P}GH_TOKEN:", f"{P}GH_TOKEN:x-oauth-basic"):
            h = self.sent(send("github.com", {"Authorization": basic(pair)}), "github.com")
            self.assertEqual(h["authorization"], basic("x-access-token:real-gh"))
        h = self.sent(send("tracker.example.test", {"Authorization": basic(f"a@example.test:{P}TRACKER")}), "tracker.example.test")
        self.assertEqual(h["authorization"], basic("a@example.test:real-tr"))

    def test_leaves_the_headers_that_servers_repeat(self):
        for name in ("Origin", "Accept", "User-Agent", "Anthropic-Beta", "X-Other"):
            for host, key in (("api.github.com", "GH_TOKEN"), ("qa.example.test", "QA")):
                h = self.sent(send(host, {name: P + key}), host)
                self.assertEqual(h[name], P + key)
        h = self.sent(send("qa.example.test", {"Authorization": f"Bearer {P}QA"}), "qa.example.test")
        self.assertEqual(h["authorization"], f"Bearer {P}QA")

    def test_refuses_an_address_as_path(self):
        self.refused(send("github.com", {"Authorization": f"Bearer {P}GH_TOKEN"}, path="https://evil.test/"))

    def test_refuses_trace(self):
        self.refused(send("github.com", method="TRACE"))


if __name__ == "__main__":
    unittest.main()
