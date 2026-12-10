# Definition fixtures (ADR-0195)

A pinned snapshot of the factory definitions the acceptance tests run the engine against. The definitions themselves
live in the `software-factory-manifests` repository; this repository never reads it (C32). The snapshot is test data:
refresh a file here deliberately when a test needs a newer definition, never by a link to the manifests repository.
Content assertions about the authored definitions (skill examples against schemas, vocabulary, Source types) are
definition tests in the manifests repository.

The manifests commit the snapshot was taken from is in `FIXTURE_SOURCE`. Refresh it with

```sh
python tools/refresh_fixture.py ../software-factory-manifests   # a checkout at the commit you want
```

which copies the files already in the fixture (`base/` for definitions, `overlays/kind/` for repositories and sources)
and rewrites `FIXTURE_SOURCE`. Add a file by copying it in once; the script keeps it current. Tests and CI never run it.
