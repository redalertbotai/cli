"""Shared helpers reused by routes and services."""


def format_status(component: str, status: str) -> str:
    return f"{component}: {status}"
