"""Exercise process identity checks with real children and delayed registration."""

import json
import os
import signal
import subprocess
import sys
import tempfile
import time
import unittest
import uuid
from pathlib import Path
from unittest.mock import patch

from stop_sessions import pin_pid, stop_pidfds, stop_sessions


class PIDIdentityTest(unittest.TestCase):
    def start_child(self) -> subprocess.Popen:
        child = subprocess.Popen(
            [
                sys.executable,
                "-c",
                "import time; time.sleep(60)",
                str(uuid.uuid4()),
                "--trailing-flag",
            ]
        )
        self.addCleanup(child.wait)
        self.addCleanup(child.kill)
        return child

    def test_registration_rejects_reused_pid(self) -> None:
        previous = self.start_child()
        replacement = self.start_child()
        previous.kill()
        previous.wait()
        # A recycled numeric PID now belongs to different test arguments.
        registration = {"pid": replacement.pid, "arguments": previous.args}
        subprocess.run(
            [sys.executable, str(Path(__file__).with_name("stop_sessions.py"))],
            input=json.dumps(registration) + "\n",
            text=True,
            check=True,
        )
        self.assertIsNone(replacement.poll())

    def test_exit_during_identity_check_closes_pidfd(self) -> None:
        child = self.start_child()
        opened = []
        pidfd_open = os.pidfd_open

        def pin_then_exit(pid: int) -> int:
            process = pidfd_open(pid)
            opened.append(process)
            child.kill()
            child.wait()
            return process

        with patch("stop_sessions.os.pidfd_open", side_effect=pin_then_exit):
            self.assertIsNone(pin_pid(child.pid, child.args))
        with self.assertRaises(OSError):
            os.fstat(opened[0])

    def test_matching_arguments_pin_only_the_child(self) -> None:
        child = self.start_child()
        process = pin_pid(child.pid, child.args)
        self.assertIsNotNone(process)
        try:
            signal.pidfd_send_signal(process, signal.SIGKILL)
            child.wait(timeout=5)
        finally:
            os.close(process)

    def test_kill_rejects_another_session(self) -> None:
        child = self.start_child()
        registration = {"pid": child.pid, "arguments": [*child.args[:-1], str(uuid.uuid4())]}
        result = subprocess.run(
            [sys.executable, str(Path(__file__).with_name("stop_sessions.py")), "--kill"],
            input=json.dumps(registration) + "\n",
            text=True,
            capture_output=True,
            check=False,
        )
        self.assertNotEqual(result.returncode, 0)
        self.assertIsNone(child.poll())

    def test_failed_connection_stops_unregistered_daemon(self) -> None:
        arguments = [sys.executable, "-c", "import time; time.sleep(60)", str(uuid.uuid4())]
        cleanup = subprocess.Popen(
            [sys.executable, str(Path(__file__).with_name("stop_sessions.py"))],
            stdin=subprocess.PIPE,
            text=True,
        )
        self.addCleanup(cleanup.wait)
        self.addCleanup(cleanup.kill)
        cleanup.stdin.write(json.dumps({"arguments": arguments}) + "\n")
        cleanup.stdin.flush()  # vocabulary:allow flush empties the pipe buffer
        child = subprocess.Popen(arguments)
        self.addCleanup(child.wait)
        self.addCleanup(child.kill)
        # No successful connection ever supplies the child's PID.
        cleanup.stdin.close()
        self.assertEqual(cleanup.wait(timeout=10), 0)
        self.assertEqual(child.wait(timeout=5), -signal.SIGKILL)

    def test_parent_exit_stops_launchers_and_daemons(self) -> None:
        for signum in (0, signal.SIGTERM, signal.SIGHUP):
            with self.subTest(signal=signum):
                self.assert_parent_cleanup(signum)

    def assert_parent_cleanup(self, signum: int) -> None:
        with tempfile.TemporaryDirectory(prefix="stop sessions ") as directory:
            root = Path(directory)
            # Shells keep these exact argv boundaries while waiting on stdin.
            (root / "daemon").write_text("read -r reply\n")
            (root / "launch").write_text(
                '/bin/bash daemon --session "$2" < input &\necho $! > daemon.pid\nread -r reply\n'
            )
            os.mkfifo(root / "input")
            fifo = os.open(root / "input", os.O_RDWR)
            self.addCleanup(os.close, fifo)
            session = str(uuid.uuid4())
            parent_code = """
import json, os, signal, subprocess, sys, time
cleanup = subprocess.Popen([sys.executable, sys.argv[1]], stdin=subprocess.PIPE, start_new_session=True)
cleanup.stdin.write((json.dumps({"arguments": ["/bin/bash", "daemon", "--session", sys.argv[2]]}) + "\\n").encode())
cleanup.stdin.flush()  # vocabulary:allow flush empties the pipe buffer
launcher = subprocess.Popen(["/bin/bash", "launch", "--session", sys.argv[2]], stdin=os.open("input", os.O_RDWR), start_new_session=True)
print(launcher.pid, flush=True)  # vocabulary:allow Python print names its buffer flush argument
while not os.path.exists("daemon.pid"):
    time.sleep(0.01)
if int(sys.argv[3]):
    os.killpg(os.getpgrp(), int(sys.argv[3]))
os._exit(2)
"""
            parent = subprocess.run(
                [
                    sys.executable,
                    "-c",
                    parent_code,
                    str(Path(__file__).with_name("stop_sessions.py").resolve()),
                    session,
                    str(signum),
                ],
                cwd=root,
                start_new_session=True,
                capture_output=True,
                text=True,
                timeout=10,
                check=False,
            )
            self.assertEqual(parent.returncode, -signum if signum else 2, parent.stderr)
            for pid in [int(parent.stdout), int((root / "daemon.pid").read_text())]:
                deadline = time.monotonic() + 5
                while Path(f"/proc/{pid}/stat").exists():
                    # An orphan can remain a zombie until the container's init reaps it.
                    if Path(f"/proc/{pid}/stat").read_text().split(") ", 1)[1].startswith("Z"):
                        break
                    self.assertLess(
                        time.monotonic(), deadline, f"test process {pid} escaped cleanup"
                    )
                    time.sleep(0.01)

    def test_session_kill_accepts_trailing_flags_and_rejects_session_prefixes(self) -> None:
        child = self.start_child()
        # A longer, complete argument is another session, not a match.
        wrong = [*child.args[:3], child.args[3] + "-other"]
        self.assertIsNone(pin_pid(child.pid, wrong))
        result = subprocess.run(
            [sys.executable, str(Path(__file__).with_name("stop_sessions.py")), "--kill"],
            input=json.dumps({"arguments": child.args[:4]}) + "\n",
            text=True,
            capture_output=True,
            check=False,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(child.wait(timeout=5), -signal.SIGKILL)

    def test_signals_stop_registered_children(self) -> None:
        for signum in (signal.SIGTERM, signal.SIGHUP):
            with self.subTest(signal=signum):
                child = self.start_child()
                cleanup = subprocess.Popen(
                    [sys.executable, str(Path(__file__).with_name("stop_sessions.py"))],
                    stdin=subprocess.PIPE,
                    text=True,
                    start_new_session=True,
                )
                self.addCleanup(cleanup.wait)
                self.addCleanup(cleanup.kill)
                cleanup.stdin.write(json.dumps({"arguments": child.args}) + "\n")
                cleanup.stdin.flush()  # vocabulary:allow flush empties the pipe buffer
                # Let the child install its handlers and read the registration.
                time.sleep(0.2)
                cleanup.send_signal(signum)
                self.assertEqual(cleanup.wait(timeout=15), 128 + signum)
                cleanup.stdin.close()
                self.assertEqual(child.wait(timeout=5), -signal.SIGKILL)

    def test_slow_exit_does_not_stop_remaining_cleanup(self) -> None:
        with (
            patch("stop_sessions.signal.pidfd_send_signal") as send_signal,
            patch("stop_sessions.select.select", side_effect=[([], [], []), ([12], [], [])]),
            patch("stop_sessions.os.close") as close,
            patch("stop_sessions.sys.stderr") as stderr,
        ):
            self.assertFalse(stop_pidfds([11, 12]))
            self.assertEqual(send_signal.call_count, 2)
            self.assertEqual(close.call_count, 2)
            self.assertTrue(stderr.write.called)

    def test_cleanup_rescans_launchers_before_daemons(self) -> None:
        with (
            patch("stop_sessions.pin_matching_pids", side_effect=[[11], [12], [], [13]]) as pin,
            patch("stop_sessions.stop_pidfds", return_value=True) as kill,
        ):
            self.assertTrue(stop_sessions({("binary", "daemon", "--session", "exact")}, []))
            self.assertEqual([call.args[0] for call in kill.call_args_list], [[11], [12], [13]])
            self.assertEqual(pin.call_args_list[-1].args[0][1], "daemon")


if __name__ == "__main__":
    unittest.main()
