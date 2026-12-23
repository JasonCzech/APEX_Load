#!/usr/bin/env python3
"""`docker build` arguments for the optional mirror settings (deployments/ARTIFACTORY_BUILDS.md).

The settings are the APEXLOAD_BUILD_* environment variables, the same names the
Makefile and compose.mirror.yaml use. With none of them set there are no extra
arguments. Run as a script, it prints the arguments one per line.
"""
from __future__ import annotations

import os
import re
from pathlib import Path
from typing import Mapping

PREFIX = "APEXLOAD_BUILD_"
BUILD_ARGS = (
    "BASE_REGISTRY", "GOPROXY", "GOSUMDB", "NPM_CONFIG_REGISTRY", "APK_MIRROR", "APT_MIRROR",
    "APT_SECURITY_MIRROR", "PLAYWRIGHT_DOWNLOAD_HOST", "JFROG_USER", "JFROG_LOGIN_HOSTS",
)
SECRETS = {"jfrog_token": "JFROG_TOKEN_FILE", "artifactory_ca": "ARTIFACTORY_CA_FILE"}


def mirror_args(env: Mapping[str, str] | None = None) -> list[str]:
    """Arguments for a Dockerfile that declares the mirror build args."""
    env = os.environ if env is None else env
    args: list[str] = []
    for name in BUILD_ARGS:
        if value := env.get(PREFIX + name):
            args += ["--build-arg", f"{name}={value}"]
    for secret, name in SECRETS.items():
        if path := env.get(PREFIX + name):
            args += ["--secret", f"id={secret},src={path}"]
    return args


def base_image_args(dockerfile: Path, env: Mapping[str, str] | None = None) -> list[str]:
    """Arguments that pull the base images of a Dockerfile without mirror build args from BASE_REGISTRY."""
    env = os.environ if env is None else env
    registry = env.get(PREFIX + "BASE_REGISTRY")
    if not registry:
        return []
    args: list[str] = []
    for image in re.findall(r"(?m)^FROM\s+(\S+@sha256:[0-9a-f]{64})", dockerfile.read_text(encoding="utf-8")):
        args += ["--build-context", f"{image}=docker-image://{registry}/{image}"]
    return args


if __name__ == "__main__":
    for argument in mirror_args():
        print(argument)
