#!/usr/bin/env python3
"""Lifecycle of the Docker HA lab stack (compose project `apexload-halab`).

  lab.py init      generate fresh secrets into the git-ignored state directory
  lab.py build     build the controller, generator and tools images from this checkout
                   (APEXLOAD_BUILD_* mirror settings: deployments/ARTIFACTORY_BUILDS.md)
  lab.py up        start a clean stack and wait until one controller is the admitted leader
  lab.py down      remove every lab container, network and volume
  lab.py status    print the lease row and each controller's view
  lab.py leftovers list anything of the lab that still exists (exit 1 if any)

The lab only ever names its own compose project; it does not read or write the
developer stack, its volumes or the database files at the repository root.
"""
from __future__ import annotations

import argparse
import base64
import json
import os
import secrets
import subprocess
import sys
import time
from pathlib import Path

import halab
from halab import LabError

sys.path.insert(0, str(halab.REPO / "scripts" / "docker"))
import mirror_args  # noqa: E402

BUILD_DIR = halab.STATE_DIR / "build"


def commit() -> str:
    return halab.run(["git", "-C", str(halab.REPO), "rev-parse", "--short=9", "HEAD"]).stdout.strip()


def dirty() -> bool:
    """True when the tooling ran from a tree with uncommitted changes."""
    return bool(halab.run(["git", "-C", str(halab.REPO), "status", "--porcelain"]).stdout.strip())


def _tooling_hash() -> str:
    import hashlib
    digest = hashlib.sha256()
    here = Path(__file__).parent
    files = sorted(here.glob("*.py")) + sorted(here.glob("*.sh")) + [
        halab.COMPOSE_FILE, halab.LAB_DIR / "toxiproxy" / "toxiproxy.json", halab.LAB_DIR / "edge" / "haproxy.cfg",
        halab.LAB_DIR / "target" / "target.py", halab.LAB_DIR / "sinks" / "sinks.py"]
    for path in files:
        digest.update(path.read_bytes())
    return digest.hexdigest()[:16]


# Fingerprint of the lab tooling as it was when this process loaded it.
TOOLING_SHA256 = _tooling_hash()


# Services compose runs on their own image when the variable is set
# (deployments/docker/ha-lab/compose.ha-lab.yaml: ${HALAB_CONTROLLER_IMAGE_N-...}).
SERVICE_IMAGE_OVERRIDES = {
    "controller-1": "HALAB_CONTROLLER_IMAGE_1", "controller-2": "HALAB_CONTROLLER_IMAGE_2",
    "controller-3": "HALAB_CONTROLLER_IMAGE_3", "controller-4": "HALAB_CONTROLLER_IMAGE_4",
    "generator-4": "HALAB_GENERATOR_IMAGE_4",
}


def image_setting(key: str, env: dict | None = None) -> str:
    """The image a lab variable names: the shell environment over lab.env, as compose resolves it."""
    if env is None:
        env = halab.load_env()
    return os.environ.get(key) or env.get(key, "")


def images_under_test() -> dict:
    """The exact images the stack runs: the tag names the commit they were built from.

    Compose lets the shell environment override the env file, so an image named there is the one
    the stack runs and the one recorded. A service run on its own image (SERVICE_IMAGE_OVERRIDES)
    is recorded under "overrides"."""
    env = halab.load_env()

    def inspect(tag: str) -> dict:
        result = halab.run(["docker", "image", "inspect", "--format", "{{.Id}} {{.Created}}", tag], check=False)
        image_id, _, created = result.stdout.strip().partition(" ")
        return {"tag": tag, "id": image_id, "created": created}

    out: dict = {}
    for role, key in (("controller", "HALAB_CONTROLLER_IMAGE"), ("generator", "HALAB_GENERATOR_IMAGE")):
        out[role] = inspect(image_setting(key, env))
    overrides = {}
    for service, key in SERVICE_IMAGE_OVERRIDES.items():
        if tag := image_setting(key, env):
            overrides[service] = inspect(tag)
    out["overrides"] = overrides
    return out


def init(force: bool = False) -> None:
    halab.STATE_DIR.mkdir(parents=True, exist_ok=True)
    os.chmod(halab.STATE_DIR, 0o700)
    peer_key = halab.STATE_DIR / "peer.key"
    if not peer_key.exists() or force:
        peer_key.write_text(secrets.token_hex(32) + "\n", encoding="utf-8")
        # Readable inside rootless UID 65532 controller containers via Compose secret mount.
        os.chmod(peer_key, 0o644)
    if halab.ENV_FILE.exists() and not force:
        print(f"secrets already present: {halab.ENV_FILE}")
        return
    sha = os.environ.get("HALAB_IMAGE_TAG") or commit()
    values = {
        "HALAB_POSTGRES_PASSWORD": secrets.token_urlsafe(24),
        "HALAB_REDIS_PASSWORD": secrets.token_urlsafe(24),
        "HALAB_WRAPPING_KEY": base64.b64encode(secrets.token_bytes(32)).decode(),
        "HALAB_CONTROLLER_IMAGE": f"apexload-halab-controller:{sha}",
        "HALAB_GENERATOR_IMAGE": f"apexload-halab-generator:{sha}",
    }
    halab.ENV_FILE.write_text("".join(f"{k}={v}\n" for k, v in values.items()), encoding="utf-8")
    os.chmod(halab.ENV_FILE, 0o600)
    print(f"wrote fresh lab secrets to {halab.ENV_FILE} (git-ignored; never commit or paste them)")


def build() -> None:
    env = halab.load_env()
    BUILD_DIR.mkdir(parents=True, exist_ok=True)
    ignore = (halab.REPO / ".dockerignore").read_text(encoding="utf-8")
    jobs = (
        ("controller", halab.REPO / "Dockerfile.controller", env["HALAB_CONTROLLER_IMAGE"]),
        ("generator", halab.REPO / "Dockerfile", env["HALAB_GENERATOR_IMAGE"]),
    )
    sha = commit()
    for binary, dockerfile, image in jobs:
        copy = BUILD_DIR / f"Dockerfile.{binary}"
        copy.write_bytes(dockerfile.read_bytes())  # verbatim copy of the checkout's Dockerfile
        (BUILD_DIR / f"Dockerfile.{binary}.dockerignore").write_text(ignore, encoding="utf-8")
        print(f"building {image} from {dockerfile.name} ...", flush=True)
        subprocess.run(["docker", "build", *mirror_args.mirror_args(),
                        "--build-arg", f"BINARY={binary}", "--build-arg", "VERSION=halab",
                        "--build-arg", f"COMMIT={sha}", "-t", image, "-f", str(copy), str(halab.REPO)], check=True)
    subprocess.run(["docker", "build", *mirror_args.mirror_args(),
                    "--build-context", f"mirror={halab.REPO / 'scripts' / 'docker'}",
                    "-t", halab.TOOLS_IMAGE, str(halab.LAB_DIR / "tools")], check=True)
    # apexctl for the CI exit-code scenario (J2); a host binary, not an image.
    (halab.STATE_DIR / "bin").mkdir(exist_ok=True)
    subprocess.run(["go", "build", "-o", str(halab.STATE_DIR / "bin" / "apexctl"), "./cmd/apexctl"], cwd=halab.REPO, check=True)


def lease_row() -> dict | None:
    try:
        raw = halab.psql(
            "SELECT owner_id, generation, extract(epoch from expires_at), extract(epoch from updated_at), "
            "extract(epoch from clock_timestamp()) FROM scheduler_leases WHERE name='controller-execution-leader'")
    except LabError:
        return None
    if not raw:
        return None
    owner, generation, expires, updated, now = raw.split("\t")
    return {"owner": owner, "generation": int(generation), "expires_in": round(float(expires) - float(now), 3),
            "renewed_ago": round(float(now) - float(updated), 3), "db_now": float(now)}


def slot_leases() -> list[dict]:
    try:
        raw = halab.psql(
            "SELECT name, owner_id, generation, extract(epoch from expires_at), extract(epoch from updated_at), "
            "extract(epoch from clock_timestamp()) FROM scheduler_leases "
            "WHERE name='controller-execution-leader' OR name LIKE 'controller-execution-slot-%' ORDER BY name")
    except LabError:
        return []
    out: list[dict] = []
    for line in raw.splitlines():
        if not line.strip():
            continue
        name, owner, generation, expires, updated, now = line.split("\t")
        slot = 0 if name == "controller-execution-leader" else int(name.rsplit("-", 1)[-1])
        out.append({
            "name": name, "slot": slot, "owner": owner, "holder": owner.split("/", 1)[0],
            "generation": int(generation),
            "expires_in": round(float(expires) - float(now), 3),
            "renewed_ago": round(float(now) - float(updated), 3),
            "db_now": float(now),
        })
    return out


def controller_view(service: str) -> dict:
    base = halab.controller_url(service)
    health, _, _ = halab.http("GET", base + "/api/v1/system/health", timeout=2)
    ready, _, _ = halab.http("GET", base + "/api/v1/system/readiness", timeout=3)
    status, body = halab.http_json("GET", base + "/api/v1/system/execution-readiness", timeout=2)
    view = {"health": health, "readiness": ready, "execution": status}
    if isinstance(body, dict):
        view.update({"leader": body.get("execution_leader"), "recovering": body.get("recovering")})
    return view


def admitted_leaders() -> list[str]:
    return [name for name in halab.active_controllers() if controller_view(name).get("execution") == 200]


def wait_for_leader(timeout: float = 180) -> str:
    deadline = time.time() + timeout
    while time.time() < deadline:
        leaders = admitted_leaders()
        if len(leaders) == 1:
            return leaders[0]
        time.sleep(1)
    raise LabError(f"no single admitted leader within {timeout}s (saw {admitted_leaders()})")


def up(services: list[str] | None = None, wait: bool = True) -> str | None:
    halab.load_env()
    if leftovers(quiet=True):
        raise LabError("the lab already has containers, networks or volumes; run `lab.py down` first for a clean stack")
    started = time.time()
    halab.compose("up", "-d", "--no-build", "--quiet-pull", *(services or []), timeout=600)
    halab.record_event("lab", action="up", services=services or "all")
    if not wait:
        return None
    leader = wait_for_leader()
    halab.record_event("lab", action="ready", leader=leader, seconds=round(time.time() - started, 1))
    print(f"stack up in {time.time() - started:.1f}s; admitted leader: {leader}")
    return leader


def down() -> None:
    result = halab.compose("--profile", "scaleout-4", "down", "-v", "--remove-orphans", "--timeout", "5", timeout=300, check=False)
    # One-shot tools containers carry the project label but are not compose services.
    stray = halab.run(["docker", "ps", "-aq", "--filter", f"label=com.docker.compose.project={halab.PROJECT}"]).stdout.split()
    if stray:
        halab.run(["docker", "rm", "-f", *stray], check=False)
    unlabeled = unlabeled_lab_volumes()
    volume_rm = halab.run(["docker", "volume", "rm", "-f", *unlabeled], check=False) if unlabeled else None
    for marker in halab.STATE_DIR.glob(f"netem-{halab.PROJECT}-controller-*"):  # this instance's only
        marker.unlink(missing_ok=True)
    halab.record_event("lab", action="down")
    left = leftovers(quiet=True)
    if left:
        stderr = "\n".join(r.stderr.strip() for r in (result, volume_rm) if r is not None and r.stderr.strip())
        raise LabError(f"teardown left {len(left)} lab resources behind ({left[0]}, ...): {stderr[-300:]}")


def unlabeled_lab_volumes() -> list[str]:
    """Volumes named in this instance's Compose namespace (`<project>_...`) that Compose did not create."""
    names = halab.run(["docker", "volume", "ls", "--format", "{{.Name}}"]).stdout.split()
    prefix = f"{halab.PROJECT}_"
    labeled = set(halab.run(["docker", "volume", "ls", "--filter", f"label=com.docker.compose.project={halab.PROJECT}",
                             "--format", "{{.Name}}"]).stdout.split())
    return [name for name in names if name.startswith(prefix) and name not in labeled]


def leftovers(quiet: bool = False) -> list[str]:
    found: list[str] = []
    for kind, args in (("container", ["ps", "-a"]), ("network", ["network", "ls"]), ("volume", ["volume", "ls"])):
        names = halab.run(["docker", *args, "--filter", f"label=com.docker.compose.project={halab.PROJECT}",
                           "--format", "{{.Names}}" if kind == "container" else "{{.Name}}"]).stdout.split()
        found += [f"{kind}:{name}" for name in names]
    # A volume made under the lab's name outside Compose (e.g. `docker run -v apexload-halab_x:/m`)
    # has no project label, yet Compose reuses it on the next `up`: carried-over state would leak
    # into a fresh lab.
    found += [f"volume:{name}" for name in unlabeled_lab_volumes() if f"volume:{name}" not in found]
    if not quiet:
        print("\n".join(found) if found else "nothing left of the lab")
    return found


def status() -> None:
    print(json.dumps({
        "lease": lease_row(),
        "slot_leases": slot_leases(),
        "controllers": {name: controller_view(name) for name in halab.active_controllers()},
    }, indent=2))


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("init").add_argument("--force", action="store_true")
    for name in ("build", "up", "down", "status", "leftovers"):
        sub.add_parser(name)
    args = parser.parse_args(argv)
    try:
        if args.command == "init":
            init(args.force)
        elif args.command == "build":
            build()
        elif args.command == "up":
            up()
        elif args.command == "down":
            down()
        elif args.command == "status":
            status()
        elif args.command == "leftovers":
            return 1 if leftovers() else 0
    except (LabError, subprocess.CalledProcessError) as err:
        print(f"lab: {err}", file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(main())
