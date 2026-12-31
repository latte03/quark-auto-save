import importlib.util
import pathlib
import types
import unittest


MODULE_PATH = pathlib.Path(__file__).parents[1] / "scripts" / "qas_client.py"
SPEC = importlib.util.spec_from_file_location("qas_client", MODULE_PATH)
qas_client = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(qas_client)


class FakeClient:
    def __init__(self):
        self.sent = None
        self.task = {
            "index": 1,
            "id": "0123456789abcdef0123456789abcdef",
            "taskname": "天赋",
            "watch": {"title": "天赋"},
            "watch_state": {"status": "preview"},
        }

    def find_task(self, name):
        return self.task

    def put_task(self, index, task):
        for key in qas_client.DERIVED_TASK_KEYS:
            task.pop(key, None)
        self.sent = task
        return [task]


class RecordingClient:
    def __init__(self):
        self.calls = []

    def call(self, method, path, payload=None):
        self.calls.append((method, path, payload))
        if path == "/api/tasks":
            task = dict(payload["task"])
            task["index"] = 0
            return {"tasks": [task]}
        if path == "/api/run":
            return {"run_id": "run-1"}
        raise AssertionError(f"unexpected call: {method} {path}")


class WatchPayloadTests(unittest.TestCase):
    def test_derived_keys_include_watch_state(self):
        self.assertIn("watch_state", qas_client.DERIVED_TASK_KEYS)

    def test_update_preserves_watch_and_stable_id(self):
        client = FakeClient()
        args = types.SimpleNamespace(
            name="天赋",
            payload='{"watch":{"title":"天赋","season":2},"id":"tampered"}',
        )
        qas_client.cmd_update(client, args)
        self.assertEqual(client.sent["id"], client.task["id"])
        self.assertEqual(client.sent["watch"]["season"], 2)
        self.assertNotIn("watch_state", client.sent)

    def test_add_creates_watch_without_client_id_or_derived_state(self):
        client = RecordingClient()
        args = types.SimpleNamespace(
            payload=(
                '{"id":"tampered","taskname":"天赋","savepath":"/tv",'
                '"watch":{"title":"天赋","season":2},"watch_state":{"status":"ok"}}'
            ),
            run=False,
            write=False,
            wait=False,
        )
        qas_client.cmd_add(client, args)
        method, path, payload = client.calls[0]
        self.assertEqual((method, path), ("POST", "/api/tasks"))
        self.assertNotIn("id", payload["task"])
        self.assertNotIn("watch_state", payload["task"])
        self.assertEqual(payload["task"]["watch"]["season"], 2)

    def test_run_payload_preserves_watch(self):
        client = RecordingClient()
        args = types.SimpleNamespace(
            payload='{"taskname":"临时","savepath":"/tv","watch":{"title":"临时"}}',
            target=None,
            all=False,
            write=False,
            wait=False,
        )
        qas_client.cmd_run(client, args)
        method, path, payload = client.calls[0]
        self.assertEqual((method, path), ("POST", "/api/run"))
        self.assertEqual(payload["task"]["watch"]["title"], "临时")


if __name__ == "__main__":
    unittest.main()
