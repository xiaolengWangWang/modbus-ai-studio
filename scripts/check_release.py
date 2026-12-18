"""Compare this release's modules with a published tag and check the packaged Windows app."""
import argparse
import hashlib
import json
from pathlib import Path
import subprocess
import tempfile
import zipfile


def indirect(path):
    spec = json.loads(subprocess.check_output(["go", "mod", "edit", "-json", str(path)]))
    return {m["Path"]: m["Version"] for m in spec.get("Require") or [] if m.get("Indirect")}


def audit(base):
    for name in ("go.mod", "go.sum"):
        old = subprocess.check_output(["git", "show", f"{base}:{name}"])
        if old == Path(name).read_bytes():
            print(f"{name}: unchanged from {base}")
            continue
        subprocess.run(["git", "diff", base, "--", name], check=True)
        if name == "go.mod":
            with tempfile.TemporaryDirectory() as tmp:
                previous = Path(tmp) / "go.mod"
                previous.write_bytes(old)
                before, after = indirect(previous), indirect(name)
                for mod in sorted(before.keys() | after.keys()):
                    if before.get(mod) != after.get(mod):
                        print(f"indirect {mod}: {before.get(mod)} -> {after.get(mod)}")


def check(path, exe, limit):
    with zipfile.ZipFile(path) as archive:
        matches = [x for x in archive.infolist() if Path(x.filename).name == exe]
        if len(matches) != 1:
            raise SystemExit(f"{path}: expected exactly one {exe}")
        data = archive.read(matches[0])
    pe = int.from_bytes(data[60:64], "little")
    if not data.startswith(b"MZ") or data[pe:pe+6] != b"PE\0\0d\x86":
        raise SystemExit(f"{path}: invalid Windows x64 executable")
    digest = hashlib.sha256(data).hexdigest()
    print(f"{path}: {exe} bytes={len(data)} limit={limit} sha256={digest}")
    if limit is not None and len(data) > limit:
        raise SystemExit("Windows executable exceeds size limit")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("base")
    parser.add_argument("standard", type=Path)
    parser.add_argument("--compat", type=Path)
    args = parser.parse_args()
    audit(args.base)
    check(args.standard, "ModbusAIStudio.exe", 31457280)
    if args.compat:
        # No separate compatibility limit is registered. Record actual bytes.
        check(args.compat, "ModbusAIStudio.exe", None)
