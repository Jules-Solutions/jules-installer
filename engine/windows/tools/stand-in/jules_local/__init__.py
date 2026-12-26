"""A stand-in for jules-local, the parts step 45 meets: Test-JulesLocalOldCache.ps1 installs it with the real uv.

It behaves as jules-local does where that matters here: where its cache lies, what a start does with the cache file of an
earlier version, where it looks for a key, and what it sends when it finds one. The same test runs against the real
jules-local with -JulesLocalVendor.
"""

VERSION = "9.9.9"
