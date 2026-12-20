import sys, os, json
from pathlib import Path
from apm_cli.deps.github_downloader import GitHubPackageDownloader
from apm_cli.models.dependency.reference import DependencyReference
out = Path(sys.argv[1])
cases = json.load(open(sys.argv[2], encoding="utf-8"))
for c in cases:
    ref = DependencyReference.parse(c["ref"])
    d = GitHubPackageDownloader()
    content = c["content"].encode("utf-8") if isinstance(c["content"], str) else bytes(c["content"])
    d.download_raw_file = lambda dep_ref, path, r, _c=content: _c
    d._resolve_commit_sha_for_ref = lambda dep_ref, r: "0"*40
    target = out / c["id"]
    d.download_virtual_file_package(ref, target)
    print(c["id"], sorted(str(p.relative_to(target)).replace("\\","/") for p in target.rglob("*") if p.is_file()))
from apm_cli.utils.content_hash import compute_package_hash
for c in cases:
    print("HASH", c["id"], compute_package_hash(out / c["id"]))
