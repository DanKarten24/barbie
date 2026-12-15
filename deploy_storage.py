"""Deployment disk guard and rotation for Barbie. Never delete volumes."""
import json
import shutil
import subprocess
import sys
from pathlib import Path

GIB = 1024 ** 3
MIN_FREE = 4 * GIB
KEEP = 5
PREFIXES = ("barbie-app:before-", "barbie-app:pre-")


def docker(*args):
    return subprocess.check_output(["docker", *args], text=True).strip()


def check_space():
    root = Path(docker("info", "--format", "{{.DockerRootDir}}"))
    for path in (Path.cwd(), root, root.parent / "containerd"):
        if path == root.parent / "containerd" and not path.exists():
            continue
        free = shutil.disk_usage(path).free
        print(f"{path}: {free / GIB:.2f} GiB free", flush=True)
        if free < MIN_FREE:
            raise SystemExit(f"Build stopped: {path} needs at least {MIN_FREE // GIB} GiB free")


def running_image():
    cid = docker("compose", "ps", "-q", "app")
    if not cid:
        return None
    return docker("inspect", "-f", "{{.Image}}", cid)


def preserve_running():
    image = running_image()
    if not image:
        return
    tags = json.loads(docker("image", "inspect", "-f", "{{json .RepoTags}}", image))
    if not any(t.startswith(PREFIXES) for t in tags or []):
        docker("tag", image, "barbie-app:before-" + image.removeprefix("sha256:"))


def rotation(images, current):
    # Docker's Created timestamps are UTC. Count distinct builds, not aliases.
    kept, remove = set(), []
    for image in sorted(images, key=lambda x: (x["Created"], x["Id"]), reverse=True):
        tags = sorted(t for t in image["RepoTags"] or [] if t.startswith(PREFIXES))
        if not tags:
            continue
        if image["Id"] == current:
            continue
        if len(kept) < KEEP:
            kept.add(image["Id"])
            tags = tags[1:]
        remove.extend((image["Id"], t) for t in tags)
    return kept, remove


def cleanup(preview=False):
    current = running_image()
    if not current or current != docker("image", "inspect", "-f", "{{.Id}}", "barbie-app:latest"):
        raise SystemExit("Rotation skipped: running app does not match barbie-app:latest")
    ids = sorted(set(docker("image", "ls", "--no-trunc", "-q", "barbie-app").splitlines()))
    images = json.loads(docker("image", "inspect", *ids))
    kept, remove = rotation(images, current)
    print("Retain:", sorted(x[7:19] for x in kept), "old tags:", len(remove), flush=True)
    if preview:
        return
    for image, tag in remove:
        if docker("image", "inspect", "-f", "{{.Id}}", tag) != image:
            raise SystemExit(f"Refusing to delete reassigned tag {tag}")
        docker("image", "rm", tag)
    # Default prune affects only dangling, unused images carrying our label.
    for command in (
        ("image", "prune", "-f", "--filter", "label=barbie.stage=build"),
        # Host build cache only. Never prune tagged images, containers or volumes.
        ("builder", "prune", "-af", "--filter", "until=24h", "--keep-storage", "2GB"),
    ):
        result = docker(*command)
        if result:
            print(result.splitlines()[-1])
    print(f"Free after cleanup: {shutil.disk_usage('.').free / GIB:.2f} GiB")


if __name__ == "__main__":
    if sys.argv[1:] == ["check"]:
        check_space()
    elif sys.argv[1:] == ["preserve"]:
        preserve_running()
    elif sys.argv[1:] == ["cleanup"]:
        cleanup()
    elif sys.argv[1:] == ["preview"]:
        cleanup(preview=True)
    else:
        raise SystemExit("Usage: deploy_storage.py check|preserve|preview|cleanup")
