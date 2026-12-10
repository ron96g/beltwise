"""Creates the Kubernetes Secrets the applied definitions reference, from a local .env (ADR-0132).

Invoked by hack/kind/secrets.sh with the `kubectl get repositories,sources,modelproviders -A -o json` document on
stdin. The factory resolves a secretRef {name, key} from a Secret in the referencing resource's namespace and falls
back to FACTORY_SECRET_<NAME>_<KEY> only when the Secret is absent; in a cluster the Secret is what matters.
"""
import base64
import json
import re
import subprocess
import sys

env_file, ctx, kubectl = sys.argv[1], sys.argv[2], sys.argv[3]

env = {}
for line in open(env_file):
    line = line.strip()
    if not line or line.startswith("#") or "=" not in line:
        continue
    key, _, value = line.partition("=")
    value = value.strip().strip('"').strip("'")
    if value:
        env[key.strip()] = value


def env_var(name, key):
    """Mirror of the factory's secret.EnvVar: FACTORY_SECRET_<NAME>_<KEY>, uppercased, non-alphanumerics -> '_'."""
    return re.sub(r"[^A-Z0-9]", "_", f"FACTORY_SECRET_{name}_{key}".upper())


def secret_ref(item):
    spec, kind = item.get("spec", {}), item["kind"]
    if kind == "Repository":
        return (spec.get("git") or {}).get("secretRef")
    if kind == "Source":
        return (spec.get("connection") or {}).get("secretRef")
    return spec.get("secretRef")  # ModelProvider


secrets, missing, docs = {}, [], []
for item in json.load(sys.stdin)["items"]:
    ref = secret_ref(item)
    if not ref or not ref.get("name") or not ref.get("key"):
        continue
    ns = item["metadata"].get("namespace", "default")
    var = env_var(ref["name"], ref["key"])
    if var not in env:
        missing.append((item["kind"], item["metadata"]["name"], ref["name"], ref["key"], var))
        continue
    secrets.setdefault((ns, ref["name"]), {})[ref["key"]] = env[var]

for (ns, name), data in sorted(secrets.items()):
    docs.append({
        "apiVersion": "v1",
        "kind": "Secret",
        "type": "Opaque",
        "metadata": {"name": name, "namespace": ns},
        "data": {k: base64.b64encode(v.encode()).decode() for k, v in data.items()},
    })

if docs:
    out = subprocess.run(
        [kubectl, "--context", ctx, "apply", "-f", "-"],
        input=json.dumps({"apiVersion": "v1", "kind": "List", "items": docs}),
        text=True, capture_output=True,
    )
    print(out.stdout.strip() or out.stderr.strip())
    if out.returncode != 0:
        sys.exit(out.returncode)
    for (ns, name), data in sorted(secrets.items()):
        print(f"  {ns}/{name}: {', '.join(sorted(data))}")
else:
    print("no Secret to create: none of the referenced secretRefs has a value in the env file")

if missing:
    print("\nskipped (no value in the env file; the resource stays unusable until it is set):")
    for kind, res, sname, key, var in missing:
        print(f"  {kind}/{res} -> Secret {sname} key {key} ({var})")
