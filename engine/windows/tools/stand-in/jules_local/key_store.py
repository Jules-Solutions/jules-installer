"""The key store of the system. The stand-in never asks the real one: it would answer with the key of whoever runs it."""


def platform_key_lookup() -> tuple[str | None, str]:
    return None, "os-store:miss"
