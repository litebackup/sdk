"""Checks the Python SDK against testdata/contract/names/sdk-names.json, the names every SDK shares."""

from __future__ import annotations

import inspect
import json
from pathlib import Path
from typing import Any

import pytest

import litebackup
from litebackup import AsyncFailover, AsyncLitebackup, Failover, Litebackup

SDK_NAMES: dict[str, Any] = json.loads(
    (Path(__file__).resolve().parents[2] / "testdata" / "contract" / "names" / "sdk-names.json").read_text()
)


@pytest.mark.parametrize(
    ("client_class", "failover_class"), [(Litebackup, Failover), (AsyncLitebackup, AsyncFailover)], ids=["sync", "async"]
)
def test_shared_operation_methods(
    client_class: type[Litebackup] | type[AsyncLitebackup], failover_class: type[Failover] | type[AsyncFailover]
) -> None:
    """Every operation is a method of its group, and failover.* a method of the handle failovers.start returns."""
    client = client_class(socket_path="/nonexistent/client.sock")
    for entry in SDK_NAMES["operations"]:
        group, method = entry["operation"].split(".")
        owner = failover_class if group == "failover" else getattr(client, group, None)
        assert callable(getattr(owner, method, None)), f"{client_class.__name__}: {entry['operation']}"


def test_async_iterators_and_awaited_calls() -> None:
    """On the async client, list, versions, and watch are async iterators and every other call is awaited."""
    client = AsyncLitebackup(socket_path="/nonexistent/client.sock")
    iterators = {"backups.list", "databases.list", "databases.versions", "events.watch"}
    for entry in SDK_NAMES["operations"]:
        group, method = entry["operation"].split(".")
        if group == "failover" or entry["operation"] == "databases.pool":
            continue
        call = getattr(getattr(client, group), method)
        if entry["operation"] in iterators:
            assert inspect.isasyncgenfunction(call), entry["operation"]
        else:
            assert inspect.iscoroutinefunction(call), entry["operation"]


def test_shared_type_exports() -> None:
    for type_name in SDK_NAMES["types"]:
        assert type_name in litebackup.__all__, type_name
        assert isinstance(getattr(litebackup, type_name), type), type_name


def has_name(spelling: str) -> bool:
    """Whether the SDK has a name in sdk-names.json's notation: Type.name for a attribute_name of an exported type, or an export."""
    owner_name, _, attribute_name = spelling.rpartition(".")
    if not owner_name:
        return attribute_name in litebackup.__all__ and hasattr(litebackup, attribute_name)
    owner = getattr(litebackup, owner_name)
    annotated = any(attribute_name in vars(cls).get("__annotations__", {}) for cls in owner.__mro__)
    return annotated or hasattr(owner, attribute_name)


def test_language_spellings() -> None:
    """Each concept the languages spell their own way has Python's spelling, where Python has one."""
    for entry in SDK_NAMES["spellings"]:
        spelling = entry["python"]
        if spelling is not None:
            assert has_name(spelling), (entry["concept"], spelling)


def test_removed_names() -> None:
    """The 1.x names Python must no longer have."""
    for spelling in SDK_NAMES["removed"]["python"]:
        owner_name, _, _attribute_name = spelling.rpartition(".")
        if owner_name and not hasattr(litebackup, owner_name):
            continue
        assert not has_name(spelling), spelling
        assert not hasattr(litebackup.errors, spelling), spelling


def test_group_classes_are_exported() -> None:
    client = Litebackup(socket_path="/nonexistent/client.sock")
    async_client = AsyncLitebackup(socket_path="/nonexistent/client.sock")
    for group in ("backups", "databases", "failovers", "replicas", "events", "session"):
        assert type(getattr(client, group)).__name__ in litebackup.__all__, group
        assert type(getattr(async_client, group)).__name__ in litebackup.__all__, group


def test_internals_are_not_exported() -> None:
    """Generated protocol types, release and binary discovery, and the wire lists stay private."""
    for name in (
        "release",
        "litebackup_binary",
        "install_command",
        "session_socket",
        "SYSTEM_CONFIGURATION_PATH",
        "DatabaseStatusList",
        "EventList",
        "VersionList",
        "Rules",
    ):
        assert name not in litebackup.__all__, name
        assert not hasattr(litebackup, name), name
