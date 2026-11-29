"""Kill registered test processes when the test exits, including after a timeout.

Each JSON line supplies an argument prefix with a unique test session or
server directory. A PID registers an existing process; without it, cleanup
finds the session at EOF even if connection failed or the test timed out.
Validate after opening the pidfd so PID reuse between scanning and registration
cannot select another process.
"""

import json
import os
import select
import signal
import sys
from pathlib import Path


def pin_pid(pid: int, arguments: list[str]) -> int | None:
    """Return a pidfd only while the pinned process has the expected arguments."""
    try:
        process = os.pidfd_open(pid)
    except ProcessLookupError:
        return None
    accepted = False
    try:
        command_line = Path(f"/proc/{pid}/cmdline").read_bytes().split(b"\0")
        if command_line[: len(arguments)] != [os.fsencode(argument) for argument in arguments]:
            return None
        # If the pinned process exited before /proc was read, reject that read.
        signal.pidfd_send_signal(process, 0)
        accepted = True
        return process
    except (FileNotFoundError, ProcessLookupError):
        return None
    finally:
        if not accepted:
            os.close(process)


def pin_matching_pids(arguments: list[str]) -> list[int]:
    """Pin live processes with this exact test argument prefix."""
    pidfds = []
    for path in Path("/proc").iterdir():
        if not path.name.isdecimal():
            continue
        try:
            process = pin_pid(int(path.name), arguments)
        except PermissionError:
            continue
        if process is not None:
            pidfds.append(process)
    return pidfds


def stop_pidfds(pidfds: list[int]) -> bool:
    stopped = True
    for process in pidfds:
        try:
            signal.pidfd_send_signal(process, signal.SIGKILL)
            if not select.select([process], [], [], 10)[0]:
                print(
                    f"test process on pidfd {process} did not exit after SIGKILL", file=sys.stderr
                )
                stopped = False
        except ProcessLookupError:
            pass
        finally:
            os.close(process)
    return stopped


def stop_sessions(sessions: set[tuple[str, ...]], pidfds: list[int]) -> bool:
    stopped = True
    # Repeat across all sessions: a launcher can fork another launcher while
    # a different session is being scanned. Only a pass with none ends cleanup.
    while True:
        launchers = []
        for arguments in sessions:
            if arguments[1] == "daemon":
                launchers.extend(pin_matching_pids([arguments[0], "launch", *arguments[2:]]))
        if not launchers:
            break
        if not stop_pidfds(launchers):
            stopped = False
            break
    for arguments in sessions:
        pidfds.extend(pin_matching_pids(list(arguments)))
    return stop_pidfds(pidfds) and stopped


def stop_on_signal(signum: int, frame: object) -> None:
    # Further signals must not interrupt the finally block's cleanup.
    signal.signal(signal.SIGTERM, signal.SIG_IGN)
    signal.signal(signal.SIGHUP, signal.SIG_IGN)
    raise SystemExit(128 + signum)


def main() -> None:
    signal.signal(signal.SIGTERM, stop_on_signal)
    signal.signal(signal.SIGHUP, stop_on_signal)
    # Also detach for callers whose runtime cannot request setsid at spawn.
    if os.getsid(0) != os.getpid():
        os.setsid()
    pidfds = []
    sessions = set()
    try:
        for line in sys.stdin:
            registration = json.loads(line)
            arguments = registration["arguments"]
            if "pid" not in registration:
                if sys.argv[1:] == ["--kill"]:
                    matches = pin_matching_pids(arguments)
                    if len(matches) != 1:
                        for process in matches:
                            os.close(process)
                        raise SystemExit(f"expected one test daemon, found {len(matches)}")
                    pidfds.extend(matches)
                else:
                    sessions.add(tuple(arguments))
                continue
            process = pin_pid(registration["pid"], arguments)
            if process is not None:
                pidfds.append(process)
            elif sys.argv[1:] == ["--kill"]:
                raise SystemExit("the process no longer matches its test")
    finally:
        signal.signal(signal.SIGTERM, signal.SIG_IGN)
        signal.signal(signal.SIGHUP, signal.SIG_IGN)
        if not stop_sessions(sessions, pidfds):
            raise SystemExit(1)


if __name__ == "__main__":
    main()
