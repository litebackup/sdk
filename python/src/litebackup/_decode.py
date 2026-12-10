"""Decoding JSON answers into result dataclasses.

Unknown fields are ignored and missing ones take their type's zero value, so a
newer daemon's answers keep decoding. A closed field's unknown value decodes to
its set's UNKNOWN, an ``ErrorCode | str`` field keeps one it does not list as the string, and a generated
Literal field keeps it. A field's ``wire``
metadata names its wire field; a ``timedelta`` field reads whole milliseconds;
a ``bool`` field reads null as False; ``empty_is_none`` reads "" as None.
"""

from __future__ import annotations

import dataclasses
import enum
import types
import typing
from datetime import datetime, timedelta
from typing import Any, TypeVar

Model = TypeVar("Model")


_field_type_cache: dict[type[Any], dict[str, Any]] = {}


def _field_types(cls: type[Any]) -> dict[str, Any]:
    hints = _field_type_cache.get(cls)
    if hints is None:
        hints = _field_type_cache[cls] = typing.get_type_hints(cls)
    return hints


def _is_closed_set(annotation: Any) -> bool:
    return isinstance(annotation, type) and issubclass(annotation, enum.StrEnum)


def _zero(annotation: Any) -> Any:
    origin = typing.get_origin(annotation)
    if origin in (types.UnionType, typing.Union):
        return None
    if origin is list or annotation is list:
        return []
    if origin is dict or annotation is dict:
        return {}
    if origin is typing.Literal:
        return ""
    if _is_closed_set(annotation):
        return annotation("unknown")
    if dataclasses.is_dataclass(annotation) and isinstance(annotation, type):
        return decode(annotation, {})
    return {str: "", int: 0, float: 0.0, bool: False, timedelta: timedelta(0)}.get(annotation)


def _value(annotation: Any, value: Any) -> Any:
    if value is None:
        return False if annotation is bool else None
    origin = typing.get_origin(annotation)
    if origin in (types.UnionType, typing.Union):
        candidates = [argument for argument in typing.get_args(annotation) if argument is not type(None)]
        if len(candidates) == 1:
            return _value(candidates[0], value)
        return _open_set_value(candidates, value)
    if origin is list:
        (item,) = typing.get_args(annotation)
        return [_value(item, element) for element in value]
    if dataclasses.is_dataclass(annotation) and isinstance(annotation, type):
        return decode(annotation, value)
    if _is_closed_set(annotation):
        return annotation(value if isinstance(value, str) else "unknown")
    if annotation is timedelta and isinstance(value, int | float) and not isinstance(value, bool):
        return timedelta(milliseconds=value)
    if annotation is datetime and isinstance(value, str):
        return datetime.fromisoformat(value)
    if annotation is float and isinstance(value, int):
        return float(value)
    return value


def _open_set_value(candidates: list[Any], value: Any) -> Any:
    """A value of an open set, ``ErrorCode | str``: the set's entry when it lists the value, else the string as sent."""
    sets = [candidate for candidate in candidates if _is_closed_set(candidate)]
    if len(sets) != 1 or str not in candidates or not isinstance(value, str):
        return value
    try:
        return sets[0](value)
    except ValueError:
        return value


def decode(cls: type[Model], value: Any) -> Model:
    """Builds a dataclass from decoded JSON."""
    if not isinstance(value, dict):
        raise TypeError(f"expected an object for {cls.__name__}, got {type(value).__name__}")
    hints = _field_types(cls)
    arguments: dict[str, Any] = {}
    for field in dataclasses.fields(cls):  # type: ignore[arg-type]
        annotation = hints[field.name]
        wire_name = field.metadata.get("wire", field.name)
        if wire_name in value:
            decoded = _value(annotation, value[wire_name])
            if decoded == "" and field.metadata.get("empty_is_none"):
                decoded = None
            arguments[field.name] = decoded
        elif field.default is dataclasses.MISSING and field.default_factory is dataclasses.MISSING:
            arguments[field.name] = _zero(annotation)
    return cls(**arguments)
