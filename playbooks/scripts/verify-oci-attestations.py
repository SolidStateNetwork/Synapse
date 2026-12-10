#!/usr/bin/env python3
"""
verify-oci-attestations.py — Confirm BuildKit OCI exports carry provenance and SBOM.

Buildx `type=oci` archives attach attestations as image-index manifests. This
checker fails unless every archive contains an attestation manifest whose
in-toto blobs include a SLSA provenance predicate and an SBOM predicate
(SPDX or CycloneDX).
"""
from __future__ import annotations

import gzip
import json
import sys
import tarfile
from pathlib import Path

if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")

ATTESTATION_REF = "attestation-manifest"
PROVENANCE_MARKERS = ("slsa.dev/provenance", '"predicateType"')
SBOM_MARKERS = ("spdx.dev", "cyclonedx.org", '"spdxVersion"', '"bomFormat"')


def _as_text(data: bytes) -> str:
    if data.startswith(b"\x1f\x8b"):
        try:
            data = gzip.decompress(data)
        except OSError:
            pass
    return data.decode("utf-8", errors="replace")


def _blob(tar: tarfile.TarFile, digest: str) -> bytes:
    algo, hexdigest = digest.split(":", 1)
    member = f"blobs/{algo}/{hexdigest}"
    extracted = tar.extractfile(member)
    if extracted is None:
        raise RuntimeError(f"missing blob {member}")
    return extracted.read()


def _is_index(media_type: str) -> bool:
    return "image.index" in media_type or "manifest.list" in media_type


def _is_attestation(item: dict[str, object]) -> bool:
    annotations = item.get("annotations")
    if not isinstance(annotations, dict):
        return False
    return annotations.get("vnd.docker.reference.type") == ATTESTATION_REF


def _walk_index(
    tar: tarfile.TarFile,
    document: dict[str, object],
    seen: set[str],
    attestations: list[str],
    parts: list[str],
) -> None:
    manifests = document.get("manifests")
    if not isinstance(manifests, list):
        return
    for item in manifests:
        if not isinstance(item, dict):
            continue
        digest = item.get("digest")
        media_type = str(item.get("mediaType") or "")
        if not isinstance(digest, str) or digest in seen:
            continue
        if _is_attestation(item):
            seen.add(digest)
            attestations.append(digest)
            manifest_bytes = _blob(tar, digest)
            parts.append(_as_text(manifest_bytes))
            manifest = json.loads(manifest_bytes.decode("utf-8"))
            for layer in manifest.get("layers") or []:
                if not isinstance(layer, dict):
                    continue
                layer_digest = layer.get("digest")
                layer_media = str(layer.get("mediaType") or "")
                if not isinstance(layer_digest, str):
                    continue
                if "in-toto" in layer_media or "spdx" in layer_media or "cyclonedx" in layer_media:
                    parts.append(_as_text(_blob(tar, layer_digest)))
            continue
        if _is_index(media_type):
            seen.add(digest)
            nested = json.loads(_blob(tar, digest).decode("utf-8"))
            if isinstance(nested, dict):
                _walk_index(tar, nested, seen, attestations, parts)


def verify_archive(path: Path) -> None:
    if not path.is_file():
        raise RuntimeError(f"OCI archive not found: {path}")
    with tarfile.open(path, "r:*") as tar:
        index_file = tar.extractfile("index.json")
        if index_file is None:
            raise RuntimeError(f"{path} has no index.json")
        index = json.loads(index_file.read().decode("utf-8"))
        if not isinstance(index, dict):
            raise RuntimeError(f"{path} index.json is not an object")
        attestations: list[str] = []
        parts: list[str] = []
        _walk_index(tar, index, set(), attestations, parts)
        if not attestations:
            raise RuntimeError(f"{path} has no attestation manifest in its OCI index")
    lowered = "\n".join(parts).lower()
    if "provenance" not in lowered or not any(marker.lower() in lowered for marker in PROVENANCE_MARKERS):
        raise RuntimeError(f"{path} attestation blobs do not contain SLSA provenance")
    if not any(marker.lower() in lowered for marker in SBOM_MARKERS):
        raise RuntimeError(f"{path} attestation blobs do not contain an SBOM")
    print(f"OK {path} attestations={len(attestations)}")


def main(argv: list[str]) -> int:
    if len(argv) < 2:
        print("usage: verify-oci-attestations.py ARCHIVE [ARCHIVE...]", file=sys.stderr)
        return 2
    errors: list[str] = []
    for raw in argv[1:]:
        try:
            verify_archive(Path(raw))
        except (OSError, RuntimeError, json.JSONDecodeError, tarfile.TarError, KeyError, ValueError) as exc:
            errors.append(str(exc))
    if errors:
        print("OCI attestation check failed:", file=sys.stderr)
        for err in errors:
            print(f"  - {err}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
